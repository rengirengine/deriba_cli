using System.Diagnostics;
using System.Text.Json.Nodes;
using System.Text.RegularExpressions;
using Deribad.Tests.Support;

namespace Deribad.Tests.Integration;

/// <summary>These tests start and stop the complete daemon, and they end its worker.</summary>
[TestClass]
public sealed partial class LifeTests : IntegrationTest
{
    [TestMethod]
    public async Task An_active_alert_survives_a_crash_of_the_worker_and_a_restart_of_the_recorder()
    {
        WriteConfiguration(edgeTrigger: "yes");
        await StartDaemonAsync();
        const string RaisedLine = "down|Local.Down|loss: 100%|rtt: U|127.0.0.1|1|";
        Assert.AreEqual(RaisedLine, await FirstAlertLineAsync());
        JsonNode statusBefore = await StatusAfterAsync(0);
        string alertsBefore = statusBefore["targets"]![1]!["active_alerts"]!.ToJsonString();
        int pingsBefore = await CountPingsAsync();

        // The daemon closes this connection first. The metrics port therefore remains in the state TIME_WAIT when the
        // daemon is restarted below.
        Assert.AreEqual(200, (await RequestMetricsAddressAsync("GET", "/metrics")).Status);

        // The worker is killed to simulate a crash. The next worker must not load the changed file, because the daemon
        // has not reloaded it.
        WriteConfiguration(otherTargets: $"++ Added\nhost = 127.0.0.1\nport = {OpenPort}");
        long crashedAt = Clock.NowUnixSeconds;
        SendSignal("KILL", await WorkerProcessIdAsync());

        JsonNode status = await StatusAfterAsync(crashedAt + 4);
        Assert.HasCount(2, status["targets"]!.AsArray());
        Assert.AreEqual(0, (double)status["targets"]![0]!["last_minute"]!["loss_percent"]!);
        Assert.AreEqual(alertsBefore, status["targets"]![1]!["active_alerts"]!.ToJsonString());
        Assert.AreEqual((long)statusBefore["started_at_unix_seconds"]!, (long)status["started_at_unix_seconds"]!);

        Assert.AreEqual(
            (string)statusBefore["network"]!["description"]!, (string)status["network"]!["description"]!);

        Assert.IsGreaterThan(pingsBefore, await CountPingsAsync());
        Assert.AreEqual(200, (await RequestMetricsAddressAsync("GET", "/metrics")).Status);

        Assert.AreSequenceEqual(["daemon_started", "alert_raised", "worker_exited"], EventKinds());
        JsonNode exited = ReadEvents()[^1];
        Assert.AreEqual("exited", (string)exited["reason"]!);
        Assert.AreEqual(137, (int)exited["exit_status"]!);

        // A restarted daemon does not repeat the events of old records.
        await StopDaemonAsync();
        WriteConfiguration(edgeTrigger: "yes");
        long restartedAt = Clock.NowUnixSeconds;
        await StartDaemonAsync();
        status = await StatusAfterAsync(restartedAt + 4);
        Assert.AreEqual(alertsBefore, status["targets"]![1]!["active_alerts"]!.ToJsonString());

        Assert.AreSequenceEqual(
            ["daemon_started", "alert_raised", "worker_exited", "daemon_stopped", "daemon_started"], EventKinds());

        Assert.AreSequenceEqual([RaisedLine], AlertLines());
    }

    // The worker continues the newest file of the log and does not record the unchanged network again. The log also
    // contains a file from before the time since which the daemon requests the earlier records.
    [TestMethod]
    public async Task A_restarted_recorder_knows_the_network_from_a_log_of_several_hours()
    {
        await StartDaemonAsync();
        string networkBefore = (await StatusWhenAsync(HasNetwork))["network"]!.ToJsonString();
        await StopDaemonAsync();
        AddEarlierLogFile(startedAtUnixSeconds: Clock.NowUnixSeconds - (5 * 3600));

        long restartedAt = Clock.NowUnixSeconds;
        await StartDaemonAsync();
        Assert.AreEqual(networkBefore, (await StatusAfterAsync(restartedAt))["network"]?.ToJsonString());
    }

    [TestMethod]
    public async Task The_recorder_responds_while_no_worker_can_start_and_measures_afterwards()
    {
        // The program fails while the file `broken` exists.
        string brokenPath = PathOf("broken");

        WorkerProgram = WriteProgram("breakable-worker", $"""
            #!/bin/sh
            if [ -e "{brokenPath}" ]; then exit 3; fi
            exec "{WorkerProgram}" "$@"
            """);

        await StartDaemonAsync();
        await StatusWhenAsync(HasActiveAlert);
        await File.WriteAllTextAsync(brokenPath, "");
        SendSignal("KILL", await WorkerProcessIdAsync());

        const string Problem = "the process that sends the pings ended unexpectedly with the exit status 3 " +
            "(the recorder log may contain its output)";

        JsonNode status = await StatusWhenAsync(current => (string?)current["worker_problem"] == Problem);
        Assert.IsTrue(HasActiveAlert(status));
        HttpExchange refused = await RequestAsync("POST", "/v1/reload");
        Assert.AreEqual(422, refused.Status);

        Assert.AreEqual(
            $"{Problem}. The recorder continues to use the previous configuration. " +
            "Restart the recorder with `deriba stop` and `deriba start` to load the changed file",
            refused.ErrorMessage);

        // A second daemon does not start and does not record events.
        IReadOnlyList<string> kinds = EventKinds();
        (int exitStatus, string output) = await RunDaemonAsync();
        Assert.AreEqual(1, exitStatus);

        Assert.EndsWith(
            $"\nderibad: another recorder is already running and uses the socket {SocketPath}. " +
            "Stop it with `deriba stop`\n",
            output);

        Assert.AreSequenceEqual(kinds, EventKinds());

        File.Delete(brokenPath);
        Assert.IsNull((await StatusAfterAsync(Clock.NowUnixSeconds))["worker_problem"]);

        Assert.AreSequenceEqual(
            [137, 3],
            ReadEvents().Where(one => (string)one["event_kind"]! == "worker_exited")
                .Select(one => (int)one["exit_status"]!));
    }

    // At most 8 alert programs run at the same time. These programs wait until the end of the test.
    [TestMethod]
    public async Task A_stop_records_the_notifications_that_still_wait_and_then_the_stop()
    {
        WriteProgram("alert-program", "#!/bin/sh\nexec sleep 60\n");

        IEnumerable<string> otherTargets =
            Enumerable.Range(1, 9).Select(number => $"++ Down{number}\nhost = 127.0.0.1\nport = {ClosedPort}\n");

        WriteConfiguration(edgeTrigger: "yes", otherTargets: string.Concat(otherTargets));
        await StartDaemonAsync();
        await Waiting.UntilAsync(() => EventKinds().Count(kind => kind == "alert_raised") == 10);
        await StopDaemonAsync();

        Assert.AreSequenceEqual(
            ["notification_failed", "notification_failed", "daemon_stopped"], EventKinds().Skip(11));
    }

    // systemd sends the stop signal to the daemon and the worker at the same time.
    [TestMethod]
    public async Task A_stop_is_quick_when_the_worker_has_received_the_signal_to_stop_as_well()
    {
        await StartDaemonAsync();
        await StatusAfterAsync(0);
        int workerProcessId = await WorkerProcessIdAsync();
        var stopTime = Stopwatch.StartNew();
        SendSignal("TERM", DaemonProcessId);
        SendSignal("TERM", workerProcessId);
        Assert.AreEqual(0, await DaemonExit.WaitAsync(Waiting.Limit));
        Assert.IsLessThan(TimeSpan.FromSeconds(3), stopTime.Elapsed);
        IReadOnlyList<string> kinds = EventKinds();
        Assert.AreEqual("daemon_stopped", kinds[^1]);
        Assert.DoesNotContain("worker_exited", kinds);
    }

    // `deriba start --foreground` receives the same signals and stops the daemon with SIGTERM.
    [TestMethod]
    public async Task The_signals_of_a_terminal_do_not_end_the_recorder()
    {
        await StartDaemonAsync();
        SendSignal("INT", DaemonProcessId);
        SendSignal("HUP", DaemonProcessId);
        await StatusAfterAsync(Clock.NowUnixSeconds);
        await StopDaemonAsync();
        Assert.AreEqual("daemon_stopped", EventKinds()[^1]);
    }

    [TestMethod]
    public async Task A_recorder_without_targets_starts_at_once()
    {
        await File.WriteAllTextAsync(
            ConfigurationPath, "*** Probes ***\n+ TCPPing\n*** Targets ***\nprobe = TCPPing\n");

        var startTime = Stopwatch.StartNew();
        await StartDaemonAsync();
        Assert.IsLessThan(TimeSpan.FromSeconds(10), startTime.Elapsed);
        JsonNode status = (await RequestAsync("GET", "/v1/status")).Json;
        Assert.AreEqual(0, (int)status["measured_target_count"]!);
        Assert.IsEmpty(status["targets"]!.AsArray());
        Assert.IsNull(status["measured_until_unix_seconds"]);
    }

    [TestMethod]
    public async Task A_start_after_a_power_failure_reports_that_the_previous_run_did_not_record_its_stop()
    {
        // The log of the previous run does not end with daemon_stopped, and its last line is incomplete.
        await File.WriteAllTextAsync(EventLogPath, """
            {"event_kind":"daemon_started","description":"Started.","occurred_at_unix_seconds":1700000000}
            {"event_kind":"alert_raised","description":"Raised.","occurred_at_unix_seconds":1700000300}
            {"event_kind":"alert_cle
            """);

        await StartDaemonAsync();
        JsonNode started = ReadEvents().Last(one => (string)one["event_kind"]! == "daemon_started");
        Assert.IsFalse((bool)started["previous_stop_was_recorded"]!);

        Assert.Contains(
            "The recorder could not record the end of its previous run, for example because of a power failure. " +
            $"The latest event of that run is from {Clock.LocalTime(1_700_000_300)}.",
            (string)started["description"]!);
    }

    [TestMethod]
    public async Task A_start_removes_the_mails_that_an_earlier_run_left_behind()
    {
        string messagePath = PathOf("outgoing-mail/message-0123456789abcdef.txt");
        Directory.CreateDirectory(PathOf("outgoing-mail"));
        await File.WriteAllTextAsync(messagePath, "To: ops@example.org\r\n");
        await StartDaemonAsync();
        Assert.IsFalse(File.Exists(messagePath));
    }

    [TestMethod]
    public async Task The_recorder_continues_after_its_standard_output_has_failed()
    {
        await StartDaemonWithFailingOutputAsync();

        for (int number = 1; number <= 3; number++)
        {
            string note = $$"""{"event_kind": "note", "description": "Note {{number}}."}""";
            Assert.AreEqual(200, (await RequestAsync("POST", "/v1/events", note)).Status);
        }

        HttpExchange stopping = await RequestAsync("POST", "/v1/stop");
        Assert.AreEqual(202, stopping.Status);
        Assert.AreEqual(DaemonProcessId, (int)stopping.Json["daemon_process_id"]!);
        Assert.AreEqual(0, await DaemonExit.WaitAsync(Waiting.Limit));
        Assert.IsFalse(File.Exists(SocketPath));
        Assert.AreSequenceEqual(
            ["daemon_started", "note", "note", "note", "daemon_stopped"], EventKindsWithoutAlerts());
    }

    // `deriba start --foreground` passes on every Ctrl-C as SIGTERM.
    [TestMethod]
    public async Task Further_stop_signals_do_not_change_the_exit_status()
    {
        await StartDaemonAsync();

        int daemonProcessId = DaemonProcessId;

        while (IsRunning(daemonProcessId))
        {
            TrySendSignal("TERM", daemonProcessId);
        }

        Assert.AreEqual(0, await DaemonExit.WaitAsync(Waiting.Limit));
        Assert.IsFalse(File.Exists(SocketPath));
        Assert.AreSequenceEqual(["daemon_started", "daemon_stopped"], EventKindsWithoutAlerts());
    }

    // `deriba start` prints the text that the daemon writes to standard error.
    [TestMethod]
    public async Task The_recorder_refuses_to_start_when_its_first_worker_cannot_measure()
    {
        string workerProgram = WorkerProgram;
        WorkerProgram = "/nonexistent/deriba";
        (int exitStatus, string output) = await RunDaemonAsync();
        Assert.AreEqual(1, exitStatus);
        const string Problem = "the program /nonexistent/deriba does not exist";
        Assert.Contains($" [error] The recorder could not start: {Problem}", output);
        Assert.Contains($"\nderibad: {Problem}", output);

        WorkerProgram = workerProgram;
        await File.WriteAllTextAsync(ConfigurationPath, "*** Targets ***\nprobe = Nope\n+ A\nhost = a\n");
        (exitStatus, output) = await RunDaemonAsync();
        Assert.AreEqual(1, exitStatus);
        Assert.MatchesRegex(UnknownProbe(), output);
        Assert.IsFalse(File.Exists(EventLogPath));
    }

    [GeneratedRegex("^deribad: .*config:[0-9]+: unknown probe \"Nope\"", RegexOptions.Multiline)]
    private static partial Regex UnknownProbe();

    private static bool HasActiveAlert(JsonNode status)
    {
        return status["targets"]!.AsArray().Any(target => target!["active_alerts"]!.AsArray().Count > 0);
    }

    private static bool HasNetwork(JsonNode status)
    {
        return status["network"] is not null;
    }

    // Inserts a file before the files of the ping log. The names of the files begin with their numbers.
    private void AddEarlierLogFile(long startedAtUnixSeconds)
    {
        string directory = Path.Combine(DataDirectory, "pings");
        long recordNumber = startedAtUnixSeconds * 1000;

        foreach (string path in Directory.GetFiles(directory).OrderDescending(StringComparer.Ordinal))
        {
            string name = Path.GetFileName(path);
            int fileNumber = int.Parse(name[..6], System.Globalization.CultureInfo.InvariantCulture);
            const string PreviousNumber = "\"previous_record_number\":";

            // The value 0 means that the log begins with this file.
            string content = File.ReadAllText(path).Replace(
                PreviousNumber + "0,", $"{PreviousNumber}{recordNumber},", StringComparison.Ordinal);

            File.WriteAllText(path, content);
            File.Move(path, Path.Combine(directory, $"{fileNumber + 1:D6}{name[6..]}"));
        }

        var started = new JsonObject
        {
            ["record_number"] = recordNumber,
            ["kind"] = "file_started",
            ["format"] = 1,
            ["unix_seconds"] = startedAtUnixSeconds,
            ["previous_record_number"] = 0,
            ["targets"] = new JsonArray(),
            ["network"] = null,
        };

        string hour = Clock.Iso8601(startedAtUnixSeconds)[..13];
        File.WriteAllText(Path.Combine(directory, $"000001_{hour}.jsonl"), started.ToJsonString() + "\n");
    }

    // Returns the number of pings to Local.Up since the start of the daemon.
    private async Task<int> CountPingsAsync()
    {
        const string Metric = "deriba_pings_total{target=\"Local.Up\"} ";
        string metrics = (await RequestAsync("GET", "/metrics")).Body;
        string line = metrics.Split('\n').Single(text => text.StartsWith(Metric, StringComparison.Ordinal));
        return int.Parse(line[Metric.Length..], System.Globalization.CultureInfo.InvariantCulture);
    }
}
