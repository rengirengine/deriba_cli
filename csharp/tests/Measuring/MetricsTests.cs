using Deribad.Alerts;
using Deribad.Measuring;
using Deribad.Protocol;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Measuring;

[TestClass]
public sealed class MetricsTests
{
    // The example contains 2340 pings, of which 12 were lost. The latest of these 39 minutes lost 3 pings.
    [TestMethod]
    public void The_metrics_are_those_of_the_documentation()
    {
        MinuteRecord latest = DocumentedMeasurements.LatestMinute;

        IEnumerable<WorkerRecord> earlierMinutes = Enumerable.Range(1, 38).Select(index =>
            MinuteAt(latest.StartUnixSeconds - (60 * index), TargetMinute("Internet.Cloudflare", index <= 3 ? 5 : 0)));

        IEnumerable<WorkerRecord> records =
            [.. DocumentedMeasurements.Records.SkipLast(1), .. earlierMinutes, latest];

        MeasurementState measurements = records.Aggregate(
            new MeasurementState().Configure([DocumentedMeasurements.Target]),
            (state, record) => state.Apply(record).State);

        string metrics = Metrics.Render(measurements, DocumentedMeasurements.ActiveAlerts);
        Assert.AreEqual(Assert.ContainsSingle(Documentation.ReadBlocks("api.md", "## GET /metrics", "")), metrics);
    }

    [TestMethod]
    public void Unknown_numbers_do_not_have_samples()
    {
        Target[] targets = [Target("Lost"), Target("New")];

        MeasurementState measurements = new MeasurementState()
            .Configure(targets)
            .Apply(TargetsRecord(MinuteStart(0), targets)).State
            .Apply(Minute(0, TargetMinute("Lost", 100) with { Sent = 40, Lost = 40, NotSent = 20 })).State;

        string metrics = Metrics.Render(measurements, ActiveAlert("New", "down"));

        Assert.AreSequenceEqual(
            [
                """deriba_packet_loss_ratio{target="Lost"} 1.0""",
                """deriba_pings_total{target="Lost"} 60""",
                """deriba_pings_lost_total{target="Lost"} 60""",
                $"deriba_measured_until_timestamp_seconds {MinuteStart(1)}",
                """deriba_alert_active{target="New",alert="down"} 1""",
            ],
            metrics.Split('\n', StringSplitOptions.RemoveEmptyEntries).Where(line => !line.StartsWith('#')));
    }

    [TestMethod]
    public void Small_numbers_are_written_without_an_exponent()
    {
        Target[] targets = [Target("A")];

        MeasurementState measurements = new MeasurementState()
            .Configure(targets)
            .Apply(TargetsRecord(MinuteStart(0), targets)).State
            .Apply(Minute(0, TargetMinute("A", 0) with { MedianMilliseconds = 0.05, JitterMilliseconds = 0.001 })).State;

        string metrics = Metrics.Render(measurements, ActiveAlert("A", "down"));
        Assert.Contains("""deriba_median_round_trip_time_seconds{target="A"} 0.00005""" + "\n", metrics);
        Assert.Contains("""deriba_jitter_seconds{target="A"} 0.000001""" + "\n", metrics);
    }

    [TestMethod]
    public void The_characters_that_have_a_meaning_in_the_format_are_escaped()
    {
        const string TargetIdentifier = "a\\b\"c\nd";
        MeasurementState measurements = new MeasurementState().Configure([Target(TargetIdentifier)]);
        string metrics = Metrics.Render(measurements, ActiveAlert(TargetIdentifier, "down"));
        Assert.Contains("""deriba_alert_active{target="a\\b\"c\nd",alert="down"} 1""", metrics);
    }

    private static Dictionary<string, IReadOnlyList<ActiveAlert>> ActiveAlert(string targetIdentifier, string alertName)
    {
        return new Dictionary<string, IReadOnlyList<ActiveAlert>>
        {
            [targetIdentifier] = [new ActiveAlert(alertName, RaisedAtUnixSeconds: 1)],
        };
    }
}
