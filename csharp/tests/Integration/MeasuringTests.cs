using System.Diagnostics;
using System.Text.Json.Nodes;
using Deribad.Programs;
using Deribad.Tests.Support;

namespace Deribad.Tests.Integration;

[TestClass]
public sealed class MeasuringTests : IntegrationTest
{
    [TestMethod]
    public async Task The_recorder_measures_the_targets_alerts_and_reports_the_results()
    {
        await StartDaemonAsync();

        // The alert is raised, because all pings to the closed port are lost.
        Assert.AreEqual("down|Local.Down|loss: 100%|rtt: U|127.0.0.1|", await FirstAlertLineAsync());

        JsonNode status = await StatusAfterAsync(0);
        Assert.AreEqual(2, (int)status["measured_target_count"]!);
        Assert.AreEqual(ConfigurationPath, (string)status["configuration_path"]!);
        Assert.AreEqual($"127.0.0.1:{MetricsPort}", (string)status["metrics_address"]!);
        Assert.IsTrue((bool)status["is_serving_metrics"]!);
        Assert.AreNotEqual("", (string)status["daemon_version"]!);
        Assert.AreNotEqual("", (string)status["worker_version"]!);

        JsonNode up = status["targets"]![0]!;
        Assert.AreEqual("Local.Up", (string)up["target_identifier"]!);
        Assert.AreEqual(0, (double)up["last_minute"]!["loss_percent"]!);
        Assert.IsGreaterThan(0, (double)up["last_minute"]!["median_milliseconds"]!);
        Assert.AreEqual("127.0.0.1", (string)up["last_minute"]!["address"]!);
        Assert.IsEmpty(up["active_alerts"]!.AsArray());

        JsonNode down = status["targets"]![1]!;
        Assert.AreEqual("Local.Down", (string)down["target_identifier"]!);
        Assert.AreEqual("127.0.0.1", (string)down["host"]!);
        Assert.AreEqual("TCPPing", (string)down["probe_type"]!);
        Assert.AreEqual(1, (double)down["interval_seconds"]!);
        Assert.AreEqual(100, (double)down["last_minute"]!["loss_percent"]!);
        Assert.AreEqual("refused", (string)down["last_minute"]!["reason"]!);
        Assert.IsNull(down["last_minute"]!["median_milliseconds"]);

        JsonNode alert = down["active_alerts"]!.AsArray().Single()!;
        Assert.AreEqual("down", (string)alert["alert_name"]!);
        long raisedAt = (long)alert["raised_at_unix_seconds"]!;
        Assert.AreEqual(0, raisedAt % 2);
        Assert.IsLessThanOrEqualTo((long)status["measured_until_unix_seconds"]!, raisedAt);

        // The values of the network and the link depend on the computer, so only their types are checked.
        Assert.AreNotEqual("", (string)status["network"]!["description"]!);
        Assert.IsGreaterThan(0, (long)status["network"]!["since_unix_seconds"]!);
        Assert.AreNotEqual("", (string)status["link"]!["interface_name"]!);
        Assert.IsGreaterThan(0, (long)status["link"]!["observed_at_unix_seconds"]!);
        Assert.IsTrue(status["link"]!.AsObject().ContainsKey("wifi"));
        Assert.IsTrue(status["link"]!.AsObject().ContainsKey("received_bits_per_second"));
    }

    [TestMethod]
    public async Task The_metrics_are_available_on_both_addresses()
    {
        await StartDaemonAsync();
        await StatusWhenAsync(status => status["targets"]![1]!["active_alerts"]!.AsArray().Count > 0);
        HttpExchange metrics = await RequestAsync("GET", "/metrics");
        Assert.Contains("deriba_packet_loss_ratio{target=\"Local.Up\"} 0.0\n", metrics.Body);
        Assert.Contains("deriba_packet_loss_ratio{target=\"Local.Down\"} 1.0\n", metrics.Body);
        Assert.Contains("deriba_alert_active{target=\"Local.Down\",alert=\"down\"} 1\n", metrics.Body);
        Assert.DoesNotContain("deriba_alert_active{target=\"Local.Up\"", metrics.Body);

        // The TCP address serves no other endpoint.
        HttpExchange metricsOverTcp = await RequestMetricsAddressAsync("GET", "/metrics");
        Assert.Contains("deriba_packet_loss_ratio{target=\"Local.Down\"} 1.0\n", metricsOverTcp.Body);
        Assert.AreEqual(404, (await RequestMetricsAddressAsync("POST", "/v1/stop")).Status);
    }

    [TestMethod]
    public async Task The_recorder_sends_a_test_notification_and_records_a_note()
    {
        await StartDaemonAsync();

        // The test delivery uses the first target with this alert and sets DERIBA_ALERT_TEST=1 for the alert program.
        HttpExchange tested = await RequestAsync("POST", "/v1/alerts/test", """{"alert_name": "down"}""");
        Assert.AreEqual(200, tested.Status, tested.Body);
        JsonNode delivery = tested.Json["deliveries"]!.AsArray().Single()!;
        Assert.AreEqual("Local.Up", (string)delivery["target_identifier"]!);
        Assert.AreEqual("|" + AlertProgram, (string)delivery["recipient"]!);
        Assert.IsTrue((bool)delivery["succeeded"]!);

        Assert.IsTrue(AlertLines().Any(line =>
            line.StartsWith("down|Local.Up|", StringComparison.Ordinal)
            && line.EndsWith("|127.0.0.1|test|", StringComparison.Ordinal)));

        HttpExchange recorded = await RequestAsync(
            "POST",
            "/v1/events",
            """{"event_kind": "note", "description": " Moved the router. ", "details": {"room": "hallway"}}""");

        Assert.AreEqual(200, recorded.Status, recorded.Body);
        JsonNode note = recorded.Json["event"]!;
        Assert.AreEqual("note", (string)note["event_kind"]!);
        Assert.AreEqual("Moved the router.", (string)note["description"]!);
        Assert.AreEqual("hallway", (string)note["room"]!);
        Assert.IsTrue(ReadEvents().Any(one => JsonNode.DeepEquals(one, note)));

        HttpExchange refused =
            await RequestAsync("POST", "/v1/events", """{"event_kind": "alert_raised", "description": "x"}""");

        Assert.AreEqual(400, refused.Status);
    }

    [TestMethod]
    public async Task The_recorder_reloads_the_configuration_and_stops()
    {
        await StartDaemonAsync();
        await StatusAfterAsync(0);

        // After a reload with an invalid configuration, the measurement continues with the previous one.
        await File.WriteAllTextAsync(ConfigurationPath, "*** Targets ***\nprobe = Nope\n+ A\nhost = a\n");
        HttpExchange refused = await RequestAsync("POST", "/v1/reload");
        Assert.AreEqual(422, refused.Status);
        Assert.Contains("Nope", refused.ErrorMessage);
        Assert.Contains("previous configuration", refused.ErrorMessage);
        Assert.AreEqual(2, (int)(await StatusAfterAsync(Clock.NowUnixSeconds))["measured_target_count"]!);

        WriteConfiguration(otherTargets: $"++ Again\nhost = 127.0.0.1\nport = {OpenPort}");
        HttpExchange reloaded = await RequestAsync("POST", "/v1/reload");
        Assert.AreEqual(200, reloaded.Status, reloaded.Body);
        Assert.AreEqual(3, (int)reloaded.Json["measured_target_count"]!);
        Assert.AreEqual("""["Local.Again"]""", reloaded.Json["added_target_identifiers"]!.ToJsonString());
        Assert.AreEqual("[]", reloaded.Json["removed_target_identifiers"]!.ToJsonString());

        // The minute of the reload can end before the first ping to the new target.
        JsonNode status = await StatusAfterAsync(Clock.NowUnixSeconds + 4);
        Assert.AreEqual(0, (double)status["targets"]![2]!["last_minute"]!["loss_percent"]!);

        await StopDaemonAsync();
        Assert.IsFalse(File.Exists(SocketPath));
        IReadOnlyList<string> kinds = EventKinds();
        Assert.AreEqual("daemon_started", kinds[0]);
        Assert.AreEqual("daemon_stopped", kinds[^1]);
        Assert.Contains("alert_matched", kinds);
        Assert.Contains("configuration_reload_failed", kinds);
        Assert.Contains("configuration_reloaded", kinds);
        Assert.DoesNotContain("worker_exited", kinds);

        // `deriba records` reads the results without the daemon.
        string[] targetIdentifiers = await MeasuredTargetsOfLastMinuteAsync();
        Assert.AreSequenceEqual(["Local.Up", "Local.Down", "Local.Again"], targetIdentifiers);
    }

    [TestMethod]
    public async Task A_reload_that_measures_a_target_in_another_way_clears_its_alert()
    {
        WriteConfiguration(edgeTrigger: "yes");
        await StartDaemonAsync();
        const string RaisedLine = "down|Local.Down|loss: 100%|rtt: U|127.0.0.1|1|";
        Assert.AreEqual(RaisedLine, await FirstAlertLineAsync());

        WriteConfiguration(edgeTrigger: "yes", downPort: OpenPort);
        HttpExchange reloaded = await RequestAsync("POST", "/v1/reload");
        Assert.AreEqual(200, reloaded.Status, reloaded.Body);
        Assert.AreEqual("[]", reloaded.Json["added_target_identifiers"]!.ToJsonString());
        Assert.AreEqual("[]", reloaded.Json["removed_target_identifiers"]!.ToJsonString());

        JsonNode cleared = ReadEvents().Single(one => (string)one["event_kind"]! == "alert_cleared");
        Assert.AreEqual("Local.Down", (string)cleared["target_identifier"]!);
        Assert.AreEqual("target_changed", (string)cleared["reason"]!);
        await Waiting.UntilAsync(() => AlertLines().Count == 2);
        Assert.EndsWith("|127.0.0.1|0|", AlertLines()[1]);

        // The minute of the reload contains results of both ports and is ignored. Until the next minute has ended, the
        // status contains the target without results.
        JsonNode down = (await StatusAfterAsync(Clock.NowUnixSeconds + 4))["targets"]![1]!;
        Assert.AreEqual(0, (double)down["last_minute"]!["loss_percent"]!);
        Assert.IsEmpty(down["active_alerts"]!.AsArray());
        Assert.HasCount(2, AlertLines());
    }

    // The directory of the ping log is replaced with a file. The worker then keeps its results in memory.
    [TestMethod]
    public async Task A_recorder_starts_and_measures_while_the_worker_cannot_write_to_the_disk()
    {
        Directory.CreateDirectory(DataDirectory);
        await File.WriteAllTextAsync(Path.Combine(DataDirectory, "pings"), "");
        var startTime = Stopwatch.StartNew();
        await StartDaemonAsync();
        Assert.IsLessThan(TimeSpan.FromSeconds(10), startTime.Elapsed);
        JsonNode up = (await StatusAfterAsync(0))["targets"]![0]!;
        Assert.AreEqual(0, (double)up["last_minute"]!["loss_percent"]!);
        JsonNode failed = ReadEvents().First(one => (string)one["event_kind"]! == "storage_failed");
        Assert.Contains("not a directory", (string)failed["error_message"]!);
    }

    // The home directory and the XDG directories are set to the directory of the test, which contains the data
    // directory of the daemon.
    private async Task<string[]> MeasuredTargetsOfLastMinuteAsync()
    {
        string[] names = ["HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"];

        using var deriba = ChildProcess.Start(
            WorkerProgram,
            ["records", "--config", ConfigurationPath],
            "/dev/null",
            names.ToDictionary(name => name, _ => TestDirectory));

        string output = await new StreamReader(deriba.Output).ReadToEndAsync();
        Assert.AreEqual(0, await deriba.ExitStatus, output);

        JsonNode minute = output.Split('\n', StringSplitOptions.RemoveEmptyEntries)
            .Select(line => JsonNode.Parse(line)!)
            .Last(record => (string)record["kind"]! == "minute");

        return [.. minute["targets"]!.AsArray().Select(target => (string)target!["target_identifier"]!)];
    }
}
