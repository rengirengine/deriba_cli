using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class RunEventsTests : EventLogTestBase, IDisposable
{
    private const string Started =
        """{"event_kind":"daemon_started","description":"Started.","occurred_at_unix_seconds":1700000000}""" + "\n";

    private const string Raised =
        """{"event_kind":"alert_raised","description":"Raised.","occurred_at_unix_seconds":1700000300}""" + "\n";

    private const string Stopped =
        """{"event_kind":"daemon_stopped","description":"Stopped.","occurred_at_unix_seconds":1700000600}""" + "\n";

    private const string EventWithoutTime =
        """{"event_kind":"alert_raised","description":"An event without a time."}""" + "\n";

    private const string NotRecorded =
        " The recorder could not record the end of its previous run, for example because of a power failure.";

    // The test replaces {time} with the time of the event Raised in the time zone of the computer.
    private const string LatestEventIsRaised = " The latest event of that run is from {time}.";

    private readonly CancellationTokenSource stopRequest = new();

    public void Dispose()
    {
        stopRequest.Dispose();
    }

    // Each row contains the log of the previous daemon and the sentences that the next one must add.
    [TestMethod]
    [DataRow("", "")]
    [DataRow(Started + Stopped, "")]
    [DataRow(Started + Raised, NotRecorded + LatestEventIsRaised)]
    [DataRow(Started + Raised + """{"event_kind":"daemon_sto""", NotRecorded + LatestEventIsRaised)]
    [DataRow(EventWithoutTime, NotRecorded)]
    public async Task A_start_reports_a_previous_recorder_that_did_not_record_its_stop(
        string log, string expectedSentences)
    {
        File.WriteAllText(EventLogPath, log);
        EventLog eventLog = await StartEventLogAsync();
        RunEvents runEvents = await StartRunEventsAsync(eventLog);
        await runEvents.PrepareStartAsync("The recorder started.", "/test/config", []);
        // Other services can record events before the start is recorded.
        await eventLog.RecordAsync(new RecorderEvent("test_event", "An event of this recorder."));
        await runEvents.RecordStartAsync();

        JsonObject started = EventLogFile.LatestEventIn(EventLogPath)!;
        Assert.AreEqual("daemon_started", KindOf(started));
        Assert.AreEqual("/test/config", (string)started["configuration_path"]!);
        Assert.IsEmpty(started["warnings"]!.AsArray());

        Assert.AreEqual(
            "The recorder started." + expectedSentences.Replace("{time}", Clock.LocalTime(1_700_000_300)),
            DescriptionOf(started));

        Assert.AreEqual(expectedSentences == "", (bool)started["previous_stop_was_recorded"]!);
    }

    // The previous daemon may still be stopping when the next one starts. Its worker releases the data directory
    // shortly before the daemon records its stop. The start waits only half a second for it.
    [TestMethod]
    [DoNotParallelize]
    public async Task A_start_waits_a_moment_for_the_stop_of_the_previous_recorder()
    {
        async Task StopPreviousDaemonAsync()
        {
            await Task.Delay(100);
            await File.AppendAllTextAsync(EventLogPath, Stopped);
        }

        File.WriteAllText(EventLogPath, Raised);
        RunEvents runEvents = await StartRunEventsAsync(await StartEventLogAsync());
        Task previousDaemon = StopPreviousDaemonAsync();
        await RecordStartAsync(runEvents, "line 3: a warning");
        await previousDaemon;

        IReadOnlyList<JsonObject> written = ReadEvents(EventLogPath);

        Assert.AreSequenceEqual(
            ["alert_raised", "daemon_stopped", "daemon_started", "configuration_warning"], written.Select(KindOf));

        Assert.IsTrue((bool)written[2]["previous_stop_was_recorded"]!);
        Assert.AreEqual("line 3: a warning", (string)written[2]["warnings"]![0]!);
        Assert.AreEqual("line 3: a warning", DescriptionOf(written[3]));
    }

    // The supervisor restarts both services after a crash of the event log.
    [TestMethod]
    public async Task A_recorder_records_one_start_and_one_stop()
    {
        EventLog eventLog = NewEventLog((path, content, mode) =>
        {
            if (content.AsSpan().IndexOf("a crash"u8) >= 0)
            {
                throw new InvalidOperationException("a crash");
            }

            WriteSynchronously(path, content, mode);
        });

        var runEvents = new RunEvents(eventLog, EventLogPath, stopRequest.Token);
        var supervisor = new Supervisor([eventLog, runEvents], Log);
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> run = supervisor.RunAsync(stopRequest.Token);
        await RecordStartAsync(runEvents);
        await RecordStartAsync(runEvents);

        Task firstRunOfService = runEvents.ExecuteTask!;
        await eventLog.RecordAsync(new RecorderEvent("test_event", "a crash"));
        await Waiting.UntilAsync(() => runEvents.ExecuteTask != firstRunOfService && runEvents.IsRunning);
        await RecordStartAsync(runEvents);
        await stopRequest.CancelAsync();
        Assert.IsTrue(await run);
        await supervisor.StopAsync();

        await RecordStartAsync(await StartRunEventsAsync(await StartEventLogAsync()));
        IReadOnlyList<JsonObject> written = ReadEvents(EventLogPath);

        Assert.AreSequenceEqual(["daemon_started", "daemon_stopped", "daemon_started"], written.Select(KindOf));
        Assert.IsTrue((bool)written[2]["previous_stop_was_recorded"]!);
    }

    [TestMethod]
    [DataRow(true, "stopped", "The recorder stopped.")]
    [DataRow(false, "internal_error",
        "The recorder stopped because of repeated internal errors, whose details are in the recorder log.")]
    public async Task The_event_of_a_stop_contains_its_reason(
        bool isStopRequested, string expectedReason, string expectedDescription)
    {
        RunEvents runEvents = await StartRunEventsAsync(await StartEventLogAsync());
        await RecordStartAsync(runEvents);

        if (isStopRequested)
        {
            await stopRequest.CancelAsync();
        }

        await runEvents.StopAsync();
        JsonObject stopped = ReadEvents(EventLogPath)[^1];
        Assert.AreEqual("daemon_stopped", KindOf(stopped));
        Assert.AreEqual(expectedReason, (string)stopped["reason"]!);
        Assert.AreEqual(expectedDescription, DescriptionOf(stopped));
    }

    // An external disk can need several seconds for the first write after a period of inactivity. The usual limit for
    // the stop of a service is 5 seconds.
    [TestMethod]
    public async Task A_stop_waits_for_a_slow_event_log()
    {
        EventLog eventLog = await StartEventLogAsync(write: (path, content, mode) =>
        {
            if (content.AsSpan().IndexOf("daemon_stopped"u8) >= 0)
            {
                Thread.Sleep(5_500);
            }

            WriteSynchronously(path, content, mode);
        });

        RunEvents runEvents = await StartRunEventsAsync(eventLog);
        await RecordStartAsync(runEvents);
        await runEvents.StopAsync();
        Assert.AreSequenceEqual(["daemon_started", "daemon_stopped"], ReadEvents(EventLogPath).Select(KindOf));
    }

    // This occurs, for example, if the daemon could not open its socket.
    [TestMethod]
    public async Task A_recorder_that_did_not_start_does_not_record_a_stop()
    {
        RunEvents runEvents = await StartRunEventsAsync(await StartEventLogAsync());
        await runEvents.PrepareStartAsync("The recorder started.", "/test/config", []);
        await runEvents.StopAsync();
        Assert.IsFalse(File.Exists(EventLogPath));
    }

    // The supervisor stops its services in the reverse order. Therefore, the events of all other services precede
    // daemon_stopped.
    [TestMethod]
    public void The_service_starts_directly_after_the_event_log()
    {
        var settings = new DaemonSettings
        {
            ConfigurationPath = PathOf("config"),
            DefaultDataDirectory = TestDirectory,
            DaemonSocketPath = PathOf("socket"),
            EventLogPath = EventLogPath,
            StateDirectory = TestDirectory,
            WorkerProgram = "deriba",
        };

        using var daemon = new Daemon(settings, Log);
        Assert.IsInstanceOfType<EventLog>(daemon.Services[0]);
        Assert.IsInstanceOfType<RunEvents>(daemon.Services[1]);
    }

    private async Task<RunEvents> StartRunEventsAsync(EventLog eventLog)
    {
        var runEvents = new RunEvents(eventLog, EventLogPath, stopRequest.Token);
        await runEvents.StartAsync(CancellationToken.None);
        return runEvents;
    }

    // Records the start in the same order as the daemon.
    private static async Task RecordStartAsync(RunEvents runEvents, params string[] warnings)
    {
        await runEvents.PrepareStartAsync("The recorder started.", "/test/config", warnings);
        await runEvents.RecordStartAsync();
    }
}
