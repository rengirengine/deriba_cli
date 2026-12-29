using Deribad.Alerts;
using Deribad.Protocol;

namespace Deribad.Tests.Support;

/// <summary>
/// Creates objects of the protocol with typical values. A test changes individual values with a <c>with</c>
/// expression, for example <c>Target("A") with { AlertNames = ["down"] }</c>.
/// </summary>
internal static class TestData
{
    private const long FirstMinuteUnixSeconds = 1_797_919_260;

    public static Recipient DesktopRecipient { get; } = new()
    {
        RecipientKind = RecipientKind.DesktopNotification,
        EmailAddress = "",
        ProgramPath = "",
    };

    public static MailSettings Mail { get; } = new() { Sender = "deriba@test", SendmailProgram = "" };

    public static long MinuteStart(int index)
    {
        return FirstMinuteUnixSeconds + (index * Clock.MinuteSeconds);
    }

    public static Target Target(string targetIdentifier)
    {
        return new Target
        {
            TargetIdentifier = targetIdentifier,
            Host = targetIdentifier.ToLowerInvariant() + ".example",
            ProbeType = "ICMP",
            IpVersion = null,
            Settings = null,
            ProbeName = "ICMP",
            IntervalSeconds = 1,
            RouteIntervalSeconds = null,
            AlertNames = [],
            AdditionalRecipients = [],
        };
    }

    public static Recipient EmailRecipient(string emailAddress)
    {
        return new Recipient { RecipientKind = RecipientKind.Email, EmailAddress = emailAddress, ProgramPath = "" };
    }

    public static Recipient ProgramRecipient(string programPath)
    {
        return new Recipient { RecipientKind = RecipientKind.Program, EmailAddress = "", ProgramPath = programPath };
    }

    public static Alert Alert(string alertName)
    {
        return new Alert
        {
            AlertName = alertName,
            AlertType = "loss",
            Pattern = ">0%",
            PatternExplanation = "The pattern matches if the packet loss is higher than 0% in the latest minute.",
            HistoryMinutesNeeded = 3,
            RecipientList = [DesktopRecipient],
            EdgeTriggered = true,
            Comment = "",
        };
    }

    public static LoadedConfiguration Configuration(IReadOnlyList<Target> targets, params IReadOnlyList<Alert> alerts)
    {
        return new LoadedConfiguration
        {
            ConfigurationPath = "/test/config",
            Files = null,
            Warnings = [],
            Targets = targets,
            Alerts = alerts,
            Mail = Mail,
        };
    }

    /// <summary>Returns a response of the worker with these records.</summary>
    public static NextRecords NextRecords(params IReadOnlyList<WorkerRecord> records)
    {
        return new NextRecords { Records = records, RecordsAreMissing = false, Problem = null };
    }

    /// <summary>Returns the record with which the worker starts to measure the targets.</summary>
    public static TargetsRecord TargetsRecord(double unixSeconds, params IReadOnlyList<MeasuredTarget> targets)
    {
        return new TargetsRecord { RecordNumber = NumberOf(unixSeconds), UnixSeconds = unixSeconds, Targets = targets };
    }

    public static NetworkRecord NetworkRecord(double unixSeconds, Network network)
    {
        return new NetworkRecord { RecordNumber = NumberOf(unixSeconds), UnixSeconds = unixSeconds, Network = network };
    }

    public static Network Network(string description)
    {
        return new Network { IsConnected = true, TunnelInterfaceNames = [], Description = description };
    }

    /// <summary>Returns the record of the minute that starts at <see cref="MinuteStart"/>.</summary>
    public static MinuteRecord Minute(int index, params IReadOnlyList<TargetMinute> targets)
    {
        return MinuteAt(MinuteStart(index), targets);
    }

    public static MinuteRecord MinuteAt(long startUnixSeconds, params IReadOnlyList<TargetMinute> targets)
    {
        return new MinuteRecord
        {
            RecordNumber = NumberOf(startUnixSeconds + Clock.MinuteSeconds),
            StartUnixSeconds = startUnixSeconds,
            Link = null,
            Targets = targets,
        };
    }

    /// <summary>
    /// Returns the results of a target for a minute with 60 pings, of which <paramref name="lossPercent"/> were lost.
    /// </summary>
    public static TargetMinute TargetMinute(string targetIdentifier, double lossPercent)
    {
        int lost = (int)Math.Round(60 * lossPercent / 100, MidpointRounding.AwayFromZero);
        bool isAnswered = lost < 60;

        return new TargetMinute
        {
            TargetIdentifier = targetIdentifier,
            Address = "192.0.2.1",
            Sent = 60,
            Lost = lost,
            NotSent = 0,
            MeasuredSeconds = Clock.MinuteSeconds,
            LossPercent = lossPercent,
            Reason = lost > 0 ? "no_answer" : null,
            MedianMilliseconds = isAnswered ? 12.5 : null,
            JitterMilliseconds = isAnswered ? 0.5 : null,
            FastestMilliseconds = isAnswered ? 11.0 : null,
            SlowestMilliseconds = isAnswered ? 14.0 : null,
            Message = null,
        };
    }

    /// <summary>Returns the results of a target if the computer does not permit pings to it.</summary>
    public static TargetMinute BlockedTargetMinute(string targetIdentifier, string? message)
    {
        return TargetMinute(targetIdentifier, 0) with
        {
            Sent = 0,
            MeasuredSeconds = 0,
            LossPercent = null,
            Reason = "blocked",
            MedianMilliseconds = null,
            JitterMilliseconds = null,
            FastestMilliseconds = null,
            SlowestMilliseconds = null,
            Message = message,
        };
    }

    public static Link Link()
    {
        return new Link
        {
            InterfaceName = "en0",
            TunnelInterfaceNames = [],
            ReceivedBitsPerSecond = null,
            SentBitsPerSecond = null,
            Wifi = null,
        };
    }

    public static Wifi Wifi()
    {
        return new Wifi
        {
            NetworkName = null,
            AccessPoint = null,
            Channel = 36,
            BandGigahertz = 5,
            ChannelWidthMegahertz = 80,
            SignalDbm = -52,
            NoiseDbm = -94,
            TransmitRateMegabitsPerSecond = 866,
            PhyMode = "802.11ac",
        };
    }

    public static Notification Notification()
    {
        return new Notification
        {
            AlertName = "packetloss",
            AlertType = "loss",
            Transition = AlertTransition.Raised,
            TargetIdentifier = "Internet.Cloudflare",
            Host = "1.1.1.1",
            Pattern = ">0%,*12*,>0%",
            PatternExplanation =
                "The pattern matches if the latest minutes are, in chronological order, a minute with a packet loss " +
                "higher than 0%, up to 12 minutes with any value and a minute with a packet loss higher than 0%.",
            Comment = "loss twice within some minutes",
            LossPercentHistory = [0.0, 5.0, null, 15.0],
            MedianMillisecondsHistory = [12.04, 13.5, null, 0.25],
            OccurredAtUnixSeconds = 1_700_000_100,
            EdgeTriggered = true,
        };
    }

    private static long NumberOf(double unixSeconds)
    {
        return (long)Math.Round(unixSeconds * 1000);
    }
}
