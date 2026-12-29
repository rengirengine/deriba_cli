using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Measuring;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class StatusServiceTests
{
    // deriba status reads the fields by name. The test therefore compares the document with the example in the
    // documentation.
    [TestMethod]
    public async Task The_status_document_is_the_one_of_the_documentation()
    {
        long testStartedAtUnixSeconds = Clock.NowUnixSeconds;
        using StatusService status = await StartAsync("127.0.0.1:9375");
        await status.ConfigureAsync([DocumentedMeasurements.Target]);

        foreach (WorkerRecord record in DocumentedMeasurements.Records)
        {
            await status.ApplyAsync(record);
        }

        StatusDocument document = await status.DocumentAsync(
            DocumentedMeasurements.ActiveAlerts, "0.9.0", workerProblem: null, isServingMetrics: true);

        Assert.IsInRange(testStartedAtUnixSeconds, Clock.NowUnixSeconds, document.StartedAtUnixSeconds);

        JsonNode expected = Assert.ContainsSingle(Documentation.ReadJson("api.md", "## GET /v1/status"));
        expected["daemon_process_id"] = Environment.ProcessId;
        expected["daemon_version"] = StatusService.DaemonVersion;
        expected["started_at_unix_seconds"] = document.StartedAtUnixSeconds;
        JsonAssert.AreEqual(expected, JsonSerializer.SerializeToNode(document, Json.Types.StatusDocument));
    }

    [TestMethod]
    public async Task The_status_document_has_null_for_everything_that_the_recorder_does_not_know_yet()
    {
        using StatusService status = await StartAsync(metricsAddress: null);
        await status.ConfigureAsync([Target("A") with { RouteIntervalSeconds = 5 }]);

        StatusDocument document = await status.DocumentAsync(
            new Dictionary<string, IReadOnlyList<ActiveAlert>>(),
            "0.9.0",
            "the worker exited",
            isServingMetrics: false);

        JsonNode json = JsonSerializer.SerializeToNode(document, Json.Types.StatusDocument)!;
        Assert.AreEqual("the worker exited", json["worker_problem"]!.GetValue<string>());
        Assert.IsFalse(json["is_serving_metrics"]!.GetValue<bool>());

        foreach (string field in
            new[] { "metrics_address", "measured_until_unix_seconds", "last_wake", "network", "link" })
        {
            Assert.IsTrue(json.AsObject().TryGetPropertyValue(field, out JsonNode? value), $"{field} is missing");
            Assert.IsNull(value, field);
        }

        JsonAssert.AreEqual(
            new JsonArray(new JsonObject
            {
                ["target_identifier"] = "A",
                ["host"] = "a.example",
                ["probe_name"] = "ICMP",
                ["probe_type"] = "ICMP",
                ["interval_seconds"] = 1,
                ["route_interval_seconds"] = 5,
                ["last_minute"] = null,
                ["active_alerts"] = new JsonArray(),
            }),
            json["targets"]);
    }

    [TestMethod]
    public async Task The_service_returns_the_events_of_a_record_and_of_a_problem()
    {
        using StatusService status = await StartAsync(metricsAddress: null);
        await status.ConfigureAsync([Target("A")]);
        MeasurementState.Change change = await status.ApplyAsync(TargetsRecord(MinuteStart(0), Target("A")));
        Assert.IsEmpty(change.Events);
        Assert.IsNull(change.MinuteForAlerts);

        TargetMinute blocked = BlockedTargetMinute("A", "the firewall refuses it");
        change = await status.ApplyAsync(Minute(0, blocked));
        Assert.AreEqual("measuring_failed", Assert.ContainsSingle(change.Events).Kind);
        Assert.AreEqual(MinuteStart(0), change.MinuteForAlerts?.StartUnixSeconds);
        Assert.AreSequenceEqual([blocked], change.MinuteForAlerts!.Targets);

        RecorderEvent? failed = await status.PutProblemAsync("no space left on device");
        Assert.AreEqual("storage_failed", failed?.Kind);
        Assert.IsNull(await status.PutProblemAsync("no space left on device"));
        MeasurementState measurements = await status.MeasurementsAsync();
        Assert.IsTrue(measurements.StorageFails);
    }

    private static async Task<StatusService> StartAsync(string? metricsAddress)
    {
        var status = new StatusService("/Users/me/.config/deriba/config", metricsAddress);
        await status.StartAsync(CancellationToken.None);
        return status;
    }
}
