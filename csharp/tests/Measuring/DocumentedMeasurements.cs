using Deribad.Alerts;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Measuring;

/// <summary>
/// The records and alerts that correspond to the examples for GET /v1/status and GET /metrics in wiki/api.md.
/// </summary>
internal static class DocumentedMeasurements
{
    private const long MeasuredUntilUnixSeconds = 1_700_002_380;

    public static Target Target { get; } =
        Target("Internet.Cloudflare") with { Host = "1.1.1.1", AlertNames = ["packetloss"] };

    public static MinuteRecord LatestMinute { get; } =
        MinuteAt(
            MeasuredUntilUnixSeconds - 60,
            TargetMinute("Internet.Cloudflare", 5) with
            {
                Address = "1.1.1.1",
                MedianMilliseconds = 12.34,
                JitterMilliseconds = 0.8,
                FastestMilliseconds = 11.9,
                SlowestMilliseconds = 31.2,
            }) with
        {
            Link = Link() with
            {
                ReceivedBitsPerSecond = 1_250_000,
                SentBitsPerSecond = 310_000,
                Wifi = Wifi() with { NetworkName = "Home", AccessPoint = "aa:bb:cc:dd:ee:ff" },
            },
        };

    public static IReadOnlyList<WorkerRecord> Records { get; } =
    [
        TargetsRecord(1_700_000_000.5, Target),
        new PauseRecord
        {
            RecordNumber = 0,
            StartedUnixSeconds = 1_700_000_600.1,
            EndedUnixSeconds = 1_700_001_020.3,
            Cause = "sleep",
        },
        NetworkRecord(1_700_001_050.7, Network("IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1")),
        LatestMinute,
    ];

    public static IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> ActiveAlerts { get; } =
        new Dictionary<string, IReadOnlyList<ActiveAlert>>
        {
            ["Internet.Cloudflare"] = [new ActiveAlert("packetloss", MeasuredUntilUnixSeconds)],
        };
}
