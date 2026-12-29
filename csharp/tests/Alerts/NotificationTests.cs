using Deribad.Alerts;
using Deribad.Tests.Support;

namespace Deribad.Tests.Alerts;

[TestClass]
public sealed class NotificationTests
{
    private const string WifiProblem = "The problem is in your Wi-Fi connection.";

    // The alert was active for 1 h 12 min.
    private const long ActiveSince = 1_700_000_100 - 4320;

    // The start and the end of the latest minute. The texts depend on the time zone of the test computer.
    private static readonly string Start = Clock.LocalTimeOfDay(1_700_000_040, 1_700_000_040);
    private static readonly string End = Clock.LocalTimeOfDay(1_700_000_100, 1_700_000_100);
    private static readonly string ActiveSinceTime = Clock.LocalTimeOfDay(ActiveSince, 1_700_000_100);

    private static readonly string PacketLoss =
        $"15% of the pings to 1.1.1.1 were lost between {Start} and {End}, compared with the threshold of 0%.";

    // A record compares lists by reference. The tests derive all notifications from this one, so that notifications
    // with the same values are equal.
    private static readonly Notification Raised = TestData.Notification();

    [TestMethod]
    public void Programs_get_the_arguments_of_SmokePing_with_1_or_0_for_edge_triggered_alerts()
    {
        Assert.AreSequenceEqual(
            ["packetloss", "Internet.Cloudflare", "loss: 0%, 5%, U, 15%", "rtt: 12ms, 14ms, U, 0ms", "1.1.1.1", "1"],
            Raised.ProgramArguments);

        Assert.AreEqual("0", (Raised with { Transition = AlertTransition.Cleared }).ProgramArguments[^1]);

        Notification matched = Raised with { EdgeTriggered = false, Transition = AlertTransition.Matched };
        Assert.HasCount(5, matched.ProgramArguments);
    }

    [TestMethod]
    public void A_later_notification_replaces_an_earlier_one_about_the_same_alert_and_target_in_a_group()
    {
        Notification raisedOnA = RaisedOn("A");
        Notification raisedOnB = RaisedOn("B");
        Notification clearedOnA = raisedOnA with { Transition = AlertTransition.Cleared };

        Notification group = Notification.Combine(raisedOnA, raisedOnB);
        AssertMembers([raisedOnA, raisedOnB], group);
        AssertMembers([raisedOnB, clearedOnA], Notification.Combine(group, clearedOnA));
        AssertMembers([clearedOnA], Notification.Combine(raisedOnA, clearedOnA));
    }

    [TestMethod]
    public void The_short_text_states_the_result_of_the_latest_minute()
    {
        Assert.AreEqual(PacketLoss, Raised.ShortText);

        Notification cleared = Raised with { Transition = AlertTransition.Cleared, LossPercentHistory = [15.0, 2.5] };
        Assert.AreEqual($"2.5% of the pings to 1.1.1.1 were lost between {Start} and {End}.", cleared.ShortText);

        Notification clearedWithoutLoss = cleared with { LossPercentHistory = [15.0, 0.0] };
        Assert.AreEqual($"Between {Start} and {End}, 1.1.1.1 responded to all pings.", clearedWithoutLoss.ShortText);

        Notification unknownLoss = Raised with { LossPercentHistory = [null] };

        Assert.AreEqual(
            $"Deriba could not measure the packet loss to 1.1.1.1 between {Start} and {End}.", unknownLoss.ShortText);

        Notification slow = Raised with { AlertType = "rtt", Pattern = ">100", MedianMillisecondsHistory = [153.2] };

        Assert.AreEqual(
            $"The median round-trip time to 1.1.1.1 was 153.2 ms between {Start} and {End}, " +
            "compared with the threshold of 100 ms.",
            slow.ShortText);

        Notification unknownTime = slow with { MedianMillisecondsHistory = [null] };

        Assert.AreEqual(
            $"Deriba could not measure the round-trip time to 1.1.1.1 between {Start} and {End}.",
            unknownTime.ShortText);

        Notification withoutReplies = unknownTime with { LossPercentHistory = [100.0] };
        Assert.AreEqual($"All pings to 1.1.1.1 were lost between {Start} and {End}.", withoutReplies.ShortText);
    }

    [TestMethod]
    [DataRow("loss", ">20%", ", compared with the threshold of 20%.")]
    [DataRow("loss", "<10%, >=10%,*1*,>=10%", ", compared with the threshold of 10%.")]
    [DataRow("loss", ">0%,*12*,>12.5%,*6*,>50%", ", compared with the thresholds of 0%, 12.5% and 50%.")]
    [DataRow("loss", "==U,==U", ".")]
    [DataRow("rtt", "==S,<10,>100", ", compared with the thresholds of 10 ms and 100 ms.")]
    public void The_short_text_states_the_different_thresholds_of_the_pattern(
        string alertType, string pattern, string textEnd)
    {
        Notification raised = Raised with { AlertType = alertType, Pattern = pattern };
        Assert.EndsWith($"between {Start} and {End}{textEnd}", raised.ShortText);
    }

    [TestMethod]
    public void The_title_and_the_event_description_name_the_alert_and_the_target()
    {
        Assert.AreEqual("Alert packetloss started for Internet.Cloudflare", Raised.Title);

        Assert.AreEqual(
            $"The alert packetloss started for Internet.Cloudflare. {PacketLoss}", Raised.EventDescription);

        Notification matched = Raised with
        {
            Transition = AlertTransition.Matched,
            EdgeTriggered = false,
            ActiveSinceUnixSeconds = ActiveSince,
        };

        Assert.AreEqual("Alert packetloss is active for Internet.Cloudflare", matched.Title);

        Assert.AreEqual(
            $"The alert packetloss is active for Internet.Cloudflare. {PacketLoss} " +
            $"The alert has been active since {ActiveSinceTime}.",
            matched.EventDescription);
    }

    [TestMethod]
    public void The_long_text_explains_the_pattern_and_lists_the_latest_minutes_with_units()
    {
        string text = Raised.LongText;
        Assert.StartsWith($"{Raised.EventDescription}\n\nDate and time: {Clock.LocalTime(1_700_000_100)}\n", text);
        Assert.Contains($"\nPattern for the packet loss: >0%,*12*,>0%\n{Raised.PatternExplanation}\n", text);
        Assert.Contains("Comment: loss twice within some minutes", text);

        Assert.EndsWith(
            "\n\nResults of the latest 4 measured minutes, beginning with the oldest minute\n" +
            "Packet loss: 0%, 5%, unknown, 15%\n" +
            "Median round-trip time: 12.0 ms, 13.5 ms, unknown, 0.250 ms",
            text);

        Assert.DoesNotContain("Comment:", (Raised with { Comment = "" }).LongText);

        Notification firstMinute = Raised with
        {
            AlertType = "rtt",
            LossPercentHistory = [100.0],
            MedianMillisecondsHistory = [null],
        };

        Assert.Contains("\nPattern for the median round-trip time: >0%,*12*,>0%\n", firstMinute.LongText);

        Assert.EndsWith(
            "\n\nResults of the latest measured minute\nPacket loss: 100%\nMedian round-trip time: unknown",
            firstMinute.LongText);
    }

    [TestMethod]
    public void The_text_begins_with_the_place_of_the_problem()
    {
        Notification first = Raised with { Place = WifiProblem };
        string text = $"{WifiProblem} {PacketLoss}";
        Assert.AreEqual(text, first.ShortText);
        Assert.Contains(text, first.LongText);

        Notification group = Notification.Combine(first, RaisedOn("Internet.Google"));

        Assert.AreEqual(
            $"{WifiProblem} 15% of the pings to Internet.Cloudflare and Internet.Google were lost " +
            $"between {Start} and {End}, compared with the threshold of 0%.",
            group.ShortText);

        Notification another = Raised with
        {
            AlertName = "slow",
            Place = "The problem is in the network of your internet provider (ISP).",
        };

        Assert.AreEqual(
            "The problem is in the network of your internet provider (ISP).\n" +
            "Alert packetloss started for Internet.Cloudflare\n" +
            "Alert slow started for Internet.Cloudflare",
            Notification.Combine(first, another).ShortText);
    }

    [TestMethod]
    public void The_text_names_the_router_and_its_address_instead_of_the_host_gateway()
    {
        Notification gateway = Raised with
        {
            TargetIdentifier = "Local.Gateway",
            Host = "_gateway",
            Address = "192.168.1.1",
        };

        Assert.StartsWith("15% of the pings to your router (192.168.1.1) were lost between ", gateway.ShortText);
        Assert.Contains("15% of the pings to your router (192.168.1.1) were lost between ", gateway.LongText);

        // The address is unknown before the first minute of the target.
        Assert.StartsWith(
            "15% of the pings to your router were lost between ", (gateway with { Address = null }).ShortText);

        // The address is omitted for other hosts, because it rarely provides additional information.
        Assert.AreEqual(PacketLoss, (Raised with { Address = "192.0.2.1" }).ShortText);
    }

    [TestMethod]
    public void A_cleared_notification_states_when_the_alert_started_and_how_long_it_was_active()
    {
        Notification cleared = Raised with
        {
            Transition = AlertTransition.Cleared,
            ActiveSinceUnixSeconds = ActiveSince,
        };

        string text = $"15% of the pings to 1.1.1.1 were lost between {Start} and {End}. " +
            $"The alert started at {ActiveSinceTime} and was active for 1 h 12 min.";

        Assert.AreEqual("Alert packetloss ended for Internet.Cloudflare", cleared.Title);
        Assert.AreEqual(text, cleared.ShortText);
        Assert.Contains(text, cleared.LongText);
        Assert.AreEqual($"The alert packetloss ended for Internet.Cloudflare. {text}", cleared.EventDescription);
    }

    [TestMethod]
    public void The_texts_state_that_a_reload_cleared_the_alert()
    {
        Notification removed = Raised with
        {
            Transition = AlertTransition.Cleared,
            ClearingReason = ClearingReason.RemovedFromConfiguration,
        };

        const string Removed = "The configuration no longer contains this alert for Internet.Cloudflare.";
        Assert.AreEqual(Removed, removed.ShortText);
        Assert.Contains(Removed, removed.LongText);

        Notification changed = removed with
        {
            ClearingReason = ClearingReason.TargetChanged,
            ActiveSinceUnixSeconds = ActiveSince,
        };

        Assert.AreEqual(
            "The host or the measuring method of Internet.Cloudflare has changed in the configuration. " +
            $"The alert started at {ActiveSinceTime} and was active for 1 h 12 min.",
            changed.ShortText);
    }

    [TestMethod]
    public void The_texts_state_that_the_notification_is_a_test()
    {
        Notification test = Raised with { IsTest = true, LossPercentHistory = [], MedianMillisecondsHistory = [] };
        Assert.AreEqual("Test of the alert packetloss for Internet.Cloudflare", test.Title);

        Assert.AreEqual(
            "Deriba sent this message to test the delivery of alerts for 1.1.1.1. " +
            "The test did not change the state of the alerts.",
            test.ShortText);

        Assert.StartsWith($"{test.ShortText}\n\nDate and time: ", test.LongText);
        Assert.EndsWith("\n\nDeriba does not have results of the latest minutes yet.", test.LongText);

        Assert.Contains(
            "Subject: [deriba] Test of the alert packetloss for Internet.Cloudflare\r\n",
            test.ToEmail("deriba@laptop", "ops@example.org"));
    }

    [TestMethod]
    [DataRow("Internet.Cloudflare Internet.Google", "2 targets", "Internet.Cloudflare and Internet.Google")]
    [DataRow("A B C D", "4 targets", "A, B, C and D")]
    [DataRow("A B C D E F", "6 targets", "A, B, C and 3 more targets")]
    public void A_group_with_one_alert_names_its_targets_and_the_number_of_the_targets_after_the_third(
        string targetIdentifiers, string titleEnd, string names)
    {
        string text = $"15% of the pings to {names} were lost between {Start} and {End}";
        Notification[] members = [.. targetIdentifiers.Split(' ').Select(RaisedOn)];
        Notification group = members[0] with { GroupedWith = [.. members[1..]] };
        Assert.AreEqual($"Alert packetloss started for {titleEnd}", group.Title);
        Assert.AreEqual($"{text}, compared with the threshold of 0%.", group.ShortText);

        Notification[] clearedMembers =
            [.. members.Select(member => member with { Transition = AlertTransition.Cleared })];

        Notification clearedGroup = clearedMembers[0] with { GroupedWith = [.. clearedMembers[1..]] };
        Assert.AreEqual($"Alert packetloss ended for {titleEnd}", clearedGroup.Title);
        Assert.AreEqual($"{text}.", clearedGroup.ShortText);
    }

    [TestMethod]
    public void A_group_with_one_alert_states_the_smallest_and_the_largest_result()
    {
        Notification lossy = Notification.Combine(
            RaisedOn("A") with { LossPercentHistory = [100.0] }, RaisedOn("B") with { LossPercentHistory = [62.5] });

        Assert.AreEqual(
            $"62.5% to 100% of the pings to A and B were lost between {Start} and {End}, " +
            "compared with the threshold of 0%.",
            lossy.ShortText);

        Notification slowOnA = RaisedOn("A") with
        {
            AlertType = "rtt",
            Pattern = ">100",
            MedianMillisecondsHistory = [120.5],
        };

        Notification slowOnB = slowOnA with { TargetIdentifier = "B", MedianMillisecondsHistory = [153.2] };

        Assert.AreEqual(
            $"The median round-trip times to A and B were 120.5 ms to 153.2 ms between {Start} and {End}, " +
            "compared with the threshold of 100 ms.",
            Notification.Combine(slowOnA, slowOnB).ShortText);
    }

    [TestMethod]
    public void A_group_of_ended_alerts_states_their_start_if_it_is_the_same_for_all_targets()
    {
        Notification endedForA = RaisedOn("A") with
        {
            Transition = AlertTransition.Cleared,
            LossPercentHistory = [0.0],
            ActiveSinceUnixSeconds = ActiveSince,
        };

        Notification endedForB = endedForA with { TargetIdentifier = "B" };
        string text = $"Between {Start} and {End}, A and B responded to all pings.";

        Assert.AreEqual(
            $"{text} The alert started at {ActiveSinceTime} and was active for 1 h 12 min.",
            Notification.Combine(endedForA, endedForB).ShortText);

        Notification startedLater = endedForB with { ActiveSinceUnixSeconds = ActiveSince + 60 };
        Assert.AreEqual(text, Notification.Combine(endedForA, startedLater).ShortText);
    }

    [TestMethod]
    public void A_group_names_only_the_targets_if_their_results_belong_to_different_minutes_or_are_unknown()
    {
        Notification later = RaisedOn("B") with { OccurredAtUnixSeconds = 1_700_000_160 };
        Assert.AreEqual("The targets are A and B.", Notification.Combine(RaisedOn("A"), later).ShortText);

        Notification unknown = RaisedOn("B") with { LossPercentHistory = [null] };
        Assert.AreEqual("The targets are A and B.", Notification.Combine(RaisedOn("A"), unknown).ShortText);
    }

    [TestMethod]
    public void A_group_with_several_alerts_has_one_line_for_each_notification()
    {
        Notification packetLoss = RaisedOn("A");
        Notification latency = Raised with { AlertName = "latency", AlertType = "rtt" };

        Notification raised = packetLoss with { GroupedWith = [latency with { TargetIdentifier = "A" }] };
        Assert.AreEqual("2 alerts started", raised.Title);
        Assert.AreEqual("Alert packetloss started for A\nAlert latency started for A", raised.ShortText);

        string[] targetsWithLatency = ["B", "C", "D", "E"];

        Notification mixed = packetLoss with
        {
            Transition = AlertTransition.Cleared,
            GroupedWith = [.. targetsWithLatency.Select(target => latency with { TargetIdentifier = target })],
        };

        Assert.AreEqual("5 alert notifications", mixed.Title);

        Assert.AreEqual(
            "Alert packetloss ended for A\nAlert latency started for B\nAlert latency started for C\n" +
            "2 more notifications",
            mixed.ShortText);
    }

    [TestMethod]
    public void An_email_has_headers_and_CRLF_line_ends()
    {
        string message = Raised.ToEmail("deriba@laptop", "ops@example.org");

        Assert.StartsWith(
            "From: Deriba <deriba@laptop>\r\n" +
            "To: ops@example.org\r\n" +
            "Subject: [deriba] Alert packetloss started for Internet.Cloudflare\r\n",
            message);

        Assert.Contains("Date: Tue, 14 Nov 2023 22:15:00 +0000\r\n", message);

        Assert.Contains(
            $"\r\n\r\nThe alert packetloss started for Internet.Cloudflare. {PacketLoss}\r\n\r\n", message);

        Assert.EndsWith("\r\n", message);
        Assert.DoesNotContain("\n", message.Replace("\r\n", "", StringComparison.Ordinal));
    }

    [TestMethod]
    public void A_sender_with_a_display_name_is_written_into_the_From_header_as_it_is()
    {
        Assert.StartsWith(
            "From: Network Alerts <alerts@example.org>\r\nTo: ops@example.org\r\n",
            Raised.ToEmail("Network Alerts <alerts@example.org>", "ops@example.org"));
    }

    [TestMethod]
    [DataRow(0.0523, "0.052 ms")]
    [DataRow(1.234, "1.23 ms")]
    [DataRow(123.0, "123.0 ms")]
    public void Milliseconds_are_rounded_for_display(double milliseconds, string text)
    {
        Assert.AreEqual(text, Notification.DescribeMilliseconds(milliseconds));
    }

    [TestMethod]
    [DataRow(5.0, "5%")]
    [DataRow(33.3333, "33.3%")]
    [DataRow(100.0, "100%")]
    [DataRow(0.0, "0%")]
    public void Percentages_are_rounded_for_display(double percent, string text)
    {
        Assert.AreEqual(text, Notification.DescribePercent(percent));
    }

    private static Notification RaisedOn(string targetIdentifier)
    {
        return Raised with { TargetIdentifier = targetIdentifier };
    }

    private static void AssertMembers(Notification[] expected, Notification group)
    {
        Assert.AreSequenceEqual(expected, [group with { GroupedWith = [] }, .. group.GroupedWith]);
    }
}
