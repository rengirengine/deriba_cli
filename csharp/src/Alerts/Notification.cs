using System.Collections.Immutable;
using System.Globalization;

namespace Deribad.Alerts;

/// <summary>
/// The change of the configuration that cleared an active alert. Either the target no longer uses the alert, or the
/// measurement method of the target changed.
/// </summary>
internal enum ClearingReason
{
    RemovedFromConfiguration,
    TargetChanged,
}

/// <summary>An alert notification and its texts for the different kinds of recipients.</summary>
internal sealed record Notification
{
    // The maximum number of targets or alerts that a desktop notification lists. The text states the number of the
    // others.
    private const int NamedInGroup = 3;

    public required string AlertName { get; init; }

    public required string AlertType { get; init; }

    public required AlertTransition Transition { get; init; }

    public required string TargetIdentifier { get; init; }

    public required string Host { get; init; }

    public required string Pattern { get; init; }

    public required string PatternExplanation { get; init; }

    /// <summary>The packet loss in the latest minutes of the target, the oldest first.</summary>
    public required IReadOnlyList<double?> LossPercentHistory { get; init; }

    /// <summary>The median round-trip time in the latest minutes of the target, the oldest first.</summary>
    public required IReadOnlyList<double?> MedianMillisecondsHistory { get; init; }

    public required long OccurredAtUnixSeconds { get; init; }

    public required bool EdgeTriggered { get; init; }

    public string Comment { get; init; } = "";

    /// <summary>
    /// The IP address of the latest ping, or null if it is unknown. The texts contain it for the host
    /// <c>_gateway</c>, because the address of the router depends on the network.
    /// </summary>
    public string? Address { get; init; }

    /// <summary>
    /// The time at which the alert was raised, or null for a new alert and for a test.
    /// </summary>
    public long? ActiveSinceUnixSeconds { get; init; }

    /// <summary>
    /// The change of the configuration that cleared the alert, or null in all other cases.
    /// </summary>
    public ClearingReason? ClearingReason { get; init; }

    /// <summary>
    /// A sentence about the cause of the problem, such as "The problem is in your Wi-Fi connection.", or null if the
    /// cause is unknown.
    /// </summary>
    public string? Place { get; init; }

    /// <summary>True for notifications of POST /v1/alerts/test.</summary>
    public bool IsTest { get; init; }

    /// <summary>
    /// The other notifications if one desktop notification represents several (see <see cref="Combine"/>). The title
    /// and the short text then describe the whole group. Emails and alert programs never receive groups.
    /// </summary>
    public ImmutableList<Notification> GroupedWith { get; init; } = [];

    /// <summary>
    /// The title, for example "Alert packetloss started for Internet.Cloudflare". The title of a group is "Alert
    /// packetloss started for 3 targets" if the alert and the transition are the same for all members. Otherwise, it is
    /// "3 alerts started" or "3 alert notifications".
    /// </summary>
    public string Title
    {
        get
        {
            if (GroupedWith.Count > 0)
            {
                return !SameTransition ? $"{Members.Count} alert notifications"
                    : SameAlert ? $"Alert {AlertName} {Describe(Transition)} for {Members.Count} targets"
                    : $"{Members.Count} alerts {Describe(Transition, isPlural: true)}";
            }

            return IsTest
                ? $"Test of the alert {AlertName} for {TargetIdentifier}"
                : $"Alert {AlertName} {Describe(Transition)} for {TargetIdentifier}";
        }
    }

    /// <summary>
    /// The text of a desktop notification. It has one line, unless a group contains different alerts or transitions.
    /// The title of each member is then on a separate line. The text begins with the cause of the problem if it is
    /// known. For a group, the latest known cause is used.
    /// </summary>
    public string ShortText
    {
        get
        {
            string? place = Members.Select(member => member.Place).LastOrDefault(known => known is not null);
            string text = TextWithoutPlace;
            char separator = text.Contains('\n', StringComparison.Ordinal) ? '\n' : ' ';
            return place is null ? text : $"{place}{separator}{text}";
        }
    }

    /// <summary>
    /// The description of the event for this notification, for example "The alert packetloss started for
    /// Internet.Cloudflare. 15% of the pings to 1.1.1.1 were lost between 14:32 and 14:33, compared with the threshold
    /// of 10%."
    /// </summary>
    public string EventDescription =>
        $"The alert {AlertName} {Describe(Transition)} for {TargetIdentifier}. {ShortText}";

    /// <summary>The body of the email.</summary>
    public string LongText
    {
        get
        {
            List<string> lines =
            [
                IsTest ? ShortText : EventDescription,
                "",
                $"Date and time: {Clock.LocalTime(OccurredAtUnixSeconds)}",
                $"Pattern for the {(IsAboutLoss ? "packet loss" : "median round-trip time")}: {Pattern}",
                PatternExplanation,
            ];

            if (Comment != "")
            {
                lines.Add($"Comment: {Comment}");
            }

            lines.Add("");
            int minuteCount = Math.Max(LossPercentHistory.Count, MedianMillisecondsHistory.Count);

            if (minuteCount == 0)
            {
                lines.Add("Deriba does not have results of the latest minutes yet.");
            }
            else
            {
                lines.Add(minuteCount == 1
                    ? "Results of the latest measured minute"
                    : $"Results of the latest {minuteCount} measured minutes, beginning with the oldest minute");

                lines.Add($"Packet loss: {Join(LossPercentHistory, DescribePercent, "unknown")}");
                lines.Add(
                    $"Median round-trip time: {Join(MedianMillisecondsHistory, DescribeMilliseconds, "unknown")}");
            }

            return string.Join('\n', lines);
        }
    }

    /// <summary>
    /// The arguments for alert programs, which are compatible with SmokePing: the alert name, the target, the packet
    /// loss history, the round-trip time history and the host. Edge-triggered alerts have a sixth argument, which is 1
    /// when the alert was raised and 0 when it was cleared.
    /// </summary>
    public IReadOnlyList<string> ProgramArguments
    {
        get
        {
            List<string> arguments =
            [
                AlertName,
                TargetIdentifier,
                "loss: " + Join(LossPercentHistory, value => $"{RoundToWhole(value)}%", "U"),
                "rtt: " + Join(MedianMillisecondsHistory, value => $"{RoundToWhole(value)}ms", "U"),
                Host,
            ];

            if (EdgeTriggered)
            {
                arguments.Add(Transition == AlertTransition.Raised ? "1" : "0");
            }

            return arguments;
        }
    }

    private IReadOnlyList<Notification> Members => [this with { GroupedWith = [] }, .. GroupedWith];

    private bool SameAlert => GroupedWith.All(other => other.AlertName == AlertName);

    private bool SameTransition => GroupedWith.All(other => other.Transition == Transition);

    private bool IsAboutLoss => AlertType == "loss";

    private string TextWithoutPlace
    {
        get
        {
            if (IsTest)
            {
                return $"Deriba sent this message to test the delivery of alerts for {DescribedHost}. " +
                    "The test did not change the state of the alerts.";
            }

            if (!SameAlert || !SameTransition)
            {
                return string.Join('\n', NameFirst([.. Members.Select(member => member.Title)], "notifications"));
            }

            string targets = Text.JoinWithAnd(
                NameFirst([.. Members.Select(member => member.TargetIdentifier)], "targets"));

            // The members of a group can belong to different minutes if a delivery took more than a minute.
            bool sameOccasion = GroupedWith.All(other =>
                other.OccurredAtUnixSeconds == OccurredAtUnixSeconds && other.ClearingReason == ClearingReason);

            string? text = !sameOccasion ? null
                : ClearingReason is { } reason ? DescribeClearingReason(reason, targets)
                : DescribeLatestMinute(GroupedWith.Count == 0 ? DescribedHost : targets);

            return text is null ? $"The targets are {targets}." : text + DescribeActiveTime();
        }
    }

    // The host _gateway is the router of the network to which the computer is connected.
    private string DescribedHost => Host != "_gateway" ? Host
        : Address is null ? "your router"
        : $"your router ({Address})";

    /// <summary>
    /// Combines two notifications or groups into one. A later notification replaces an earlier one with the same alert
    /// and target.
    /// </summary>
    public static Notification Combine(Notification earlier, Notification later)
    {
        IReadOnlyList<Notification> laterMembers = later.Members;

        List<Notification> members =
        [
            .. earlier.Members.Where(member => !laterMembers.Any(other =>
                other.AlertName == member.AlertName && other.TargetIdentifier == member.TargetIdentifier)),
            .. laterMembers,
        ];

        return members[0] with { GroupedWith = [.. members.Skip(1)] };
    }

    /// <summary>
    /// Returns a sentence about the change of the configuration that cleared an alert. <paramref name="targets"/> names
    /// the targets.
    /// </summary>
    public static string DescribeClearingReason(ClearingReason reason, string targets)
    {
        return reason == Alerts.ClearingReason.RemovedFromConfiguration
            ? $"The configuration no longer contains this alert for {targets}."
            : $"The host or the measuring method of {targets} has changed in the configuration.";
    }

    /// <summary>
    /// Returns the complete email with headers and CRLF line endings.
    /// </summary>
    public string ToEmail(string sender, string recipient)
    {
        string date = DateTimeOffset.FromUnixTimeSeconds(OccurredAtUnixSeconds)
            .ToString("ddd, dd MMM yyyy HH:mm:ss +0000", CultureInfo.InvariantCulture);

        IEnumerable<string> lines =
        [
            // As in SmokePing, the `from` setting can also have the form `Name <address>`, which must remain unchanged.
            $"From: {(sender.Contains('<', StringComparison.Ordinal) ? sender : $"Deriba <{sender}>")}",
            $"To: {recipient}",
            $"Subject: [deriba] {Title}",
            $"Date: {date}",
            "MIME-Version: 1.0",
            "Content-Type: text/plain; charset=utf-8",
            "",
            .. LongText.Split('\n'),
        ];

        return string.Join("\r\n", lines) + "\r\n";
    }

    /// <summary>
    /// Formats a round-trip time in milliseconds. Larger values have fewer decimals, for example "0.052 ms" and
    /// "12.3 ms".
    /// </summary>
    public static string DescribeMilliseconds(double value)
    {
        string format = value switch
        {
            < 1 => "F3",
            < 10 => "F2",
            _ => "F1",
        };

        return value.ToString(format, CultureInfo.InvariantCulture) + " ms";
    }

    /// <summary>
    /// Formats a percentage, with one decimal if the value is not a whole number, as in "12.5%" and "20%".
    /// </summary>
    public static string DescribePercent(double value)
    {
        return value.ToString("0.#", CultureInfo.InvariantCulture) + "%";
    }

    private static string Describe(AlertTransition transition, bool isPlural = false)
    {
        return transition switch
        {
            AlertTransition.Raised => "started",
            AlertTransition.Cleared => "ended",
            _ => isPlural ? "are active" : "is active",
        };
    }

    // Returns the first names and the number of the others, for example ["A", "B", "C", "2 more targets"]. A single
    // remaining name is written out, so the noun is always plural.
    private static string[] NameFirst(string[] names, string pluralNoun)
    {
        return names.Length <= NamedInGroup + 1
            ? names
            : [.. names[..NamedInGroup], $"{names.Length - NamedInGroup} more {pluralNoun}"];
    }

    // Returns a sentence with a leading space, or an empty string if the start of the alert is unknown or differs
    // between the members of a group.
    private string DescribeActiveTime()
    {
        if (ActiveSinceUnixSeconds is not { } since || GroupedWith.Any(other => other.ActiveSinceUnixSeconds != since))
        {
            return "";
        }

        string start = Clock.LocalTimeOfDay(since, OccurredAtUnixSeconds);

        return Transition == AlertTransition.Cleared
            ? $" The alert started at {start} and was active for " +
              $"{Clock.DescribeDuration(Math.Max(OccurredAtUnixSeconds - since, 0))}."
            : $" The alert has been active since {start}.";
    }

    // Describes the results of the latest minute. destination is the host or the targets of the group. For a group, the
    // sentence contains the smallest and the largest value, and the method returns null if a value is unknown.
    private string? DescribeLatestMinute(string destination)
    {
        double?[] losses = [.. Members.Select(member => Latest(member.LossPercentHistory))];
        double?[] medians = [.. Members.Select(member => Latest(member.MedianMillisecondsHistory))];
        string start = LocalMinute(OccurredAtUnixSeconds - Clock.MinuteSeconds);
        string end = LocalMinute(OccurredAtUnixSeconds);
        string threshold = Transition == AlertTransition.Cleared ? "" : DescribeThresholds();

        if (Transition == AlertTransition.Cleared && IsAboutLoss && losses.All(loss => loss == 0))
        {
            return $"Between {start} and {end}, {destination} responded to all pings.";
        }

        if (IsAboutLoss && DescribeRange(losses, DescribePercent) is { } percent)
        {
            return $"{percent} of the pings to {destination} were lost between {start} and {end}{threshold}.";
        }

        if (!IsAboutLoss && DescribeRange(medians, DescribeMilliseconds) is { } time)
        {
            string subject = medians.Length == 1 ? "The median round-trip time" : "The median round-trip times";
            string verb = medians.Length == 1 ? "was" : "were";
            return $"{subject} to {destination} {verb} {time} between {start} and {end}{threshold}.";
        }

        if (losses.All(loss => loss == 100))
        {
            return $"All pings to {destination} were lost between {start} and {end}.";
        }

        string quantity = IsAboutLoss ? "packet loss" : "round-trip time";

        return GroupedWith.Count == 0
            ? $"Deriba could not measure the {quantity} to {destination} between {start} and {end}."
            : null;

        double? Latest(IReadOnlyList<double?> history) => history is [.., var latest] ? latest : null;
        string LocalMinute(long unixSeconds) => Clock.LocalTimeOfDay(unixSeconds, unixSeconds);
    }

    // Returns the thresholds in the pattern as the end of a sentence, or an empty string. For example, the pattern
    // ">=10%,*1*,>=10%" has the threshold 10%. Elements such as *1*, ==S and ==U have none.
    private string DescribeThresholds()
    {
        string[] thresholds =
        [
            .. Pattern.Split(',')
                .Select(element => element.Trim(' ', '\t', '<', '>', '=', '!', '%'))
                .Where(threshold => threshold != "" && char.IsAsciiDigit(threshold[^1]))
                .Distinct()
                .Select(threshold => threshold + (IsAboutLoss ? "%" : " ms")),
        ];

        return thresholds.Length switch
        {
            0 => "",
            1 => $", compared with the threshold of {thresholds[0]}",
            _ => $", compared with the thresholds of {Text.JoinWithAnd(thresholds)}",
        };
    }

    // Returns the value, or the smallest and the largest one as in "60% to 100%". Returns null if a value is unknown.
    private static string? DescribeRange(double?[] values, Func<double, string> format)
    {
        if (values.Any(value => value is null))
        {
            return null;
        }

        string smallest = format(values.Min()!.Value);
        string largest = format(values.Max()!.Value);
        return smallest == largest ? smallest : $"{smallest} to {largest}";
    }

    private static string RoundToWhole(double value)
    {
        return Math.Round(value, MidpointRounding.AwayFromZero).ToString("F0", CultureInfo.InvariantCulture);
    }

    private static string Join(IEnumerable<double?> values, Func<double, string> format, string unknownText)
    {
        return string.Join(", ", values.Select(value => value is { } known ? format(known) : unknownText));
    }
}
