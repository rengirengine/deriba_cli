using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Events;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Alerts;

[TestClass]
public sealed class TrackedAlertsTests
{
    private const long Now = 1_797_990_000;

    private static readonly AlertOfTarget DownOnA = new("A", "down");

    private static readonly AlertOfTarget DownOnB = new("B", "down");

    private static readonly Recipient OnCall = EmailRecipient("oncall@example.org");

    private static readonly Target TargetA = Target("A") with
    {
        AlertNames = ["down"],
        AdditionalRecipients = [OnCall],
    };

    [TestMethod]
    public void A_minute_needs_an_evaluation_for_each_alert_of_its_targets()
    {
        MinuteRecord minute = Minute(0, TargetMinute("C", 0), TargetMinute("B", 5), TargetMinute("A", 100));
        TrackedAlerts tracked = Track(ConfigurationWith()).PutMinute(minute);

        IReadOnlyList<(AlertOfTarget Alert, RequestedEvaluation Evaluation)> evaluations =
            tracked.EvaluationsFor(minute);

        // The evaluations have the order of the targets in the configuration. C has no alert.
        Assert.AreSequenceEqual([DownOnA, DownOnB], evaluations.Select(evaluation => evaluation.Alert));

        RequestedEvaluation evaluationOfA = evaluations[0].Evaluation;
        Assert.AreEqual("down", evaluationOfA.AlertName);
        Assert.IsTrue(evaluationOfA.CompleteSinceStart);

        var expectedMinute = new HistoryMinute
        {
            StartUnixSeconds = MinuteStart(0),
            MeasuredSeconds = 60,
            Sent = 60,
            Lost = 60,
            NotSent = 0,
            LossPercent = 100,
            MedianMilliseconds = null,
        };

        Assert.AreSequenceEqual([expectedMinute], evaluationOfA.Minutes);
        Assert.AreSequenceEqual([MinuteStart(0)], StartsOf(evaluations[1].Evaluation));
        Assert.AreSequenceEqual(["A", "B"], tracked.Histories.Keys.Order());
    }

    [TestMethod]
    public void A_minute_without_a_target_does_not_need_an_evaluation_for_it()
    {
        MinuteRecord withoutA = Minute(1, TargetMinute("B", 0));

        TrackedAlerts tracked = Track(ConfigurationWith())
            .PutMinute(Minute(0, TargetMinute("A", 0), TargetMinute("B", 0)))
            .PutMinute(withoutA);

        Assert.AreEqual(DownOnB, Assert.ContainsSingle(tracked.EvaluationsFor(withoutA)).Alert);
    }

    // The computer was asleep for most of minute 1. The worker detects the gap, so the alert remains unchanged.
    [TestMethod]
    public void A_minute_that_was_hardly_measured_is_a_gap()
    {
        TrackedAlerts tracked = Track(ConfigurationWith()).PutMinute(Minute(0, TargetMinute("A", 100)));

        MinuteRecord hardlyMeasured = Minute(
            1, TargetMinute("A", 100) with { Sent = 29, Lost = 29, MeasuredSeconds = 29.9 });

        Assert.AreEqual(tracked, tracked.PutMinute(hardlyMeasured));
        Assert.IsEmpty(tracked.EvaluationsFor(hardlyMeasured));

        MinuteRecord halfMeasured = Minute(
            2, TargetMinute("A", 100) with { Sent = 30, Lost = 30, MeasuredSeconds = 30 });

        RequestedEvaluation evaluation =
            Assert.ContainsSingle(tracked.PutMinute(halfMeasured).EvaluationsFor(halfMeasured)).Evaluation;

        Assert.AreSequenceEqual([MinuteStart(0), MinuteStart(2)], StartsOf(evaluation));
    }

    [TestMethod]
    public void An_outcome_raises_an_alert_at_the_end_of_the_minute_and_a_later_one_clears_it()
    {
        long raisedAt = MinuteStart(1);

        TrackedAlerts.Change raised = Track(ConfigurationWith())
            .PutMinute(Minute(0, TargetMinute("A", 100) with { Address = "192.0.2.7" }))
            .ApplyOutcomes([(DownOnA, PatternOutcome.Matches)], raisedAt);

        RecorderEvent raisedEvent = Assert.ContainsSingle(raised.Events);
        Assert.AreEqual("alert_raised", raisedEvent.Kind);

        Assert.AreEqual(
            "The alert down started for A. 100% of the pings to a.example were lost " +
            $"between {TimeOfDay(MinuteStart(0))} and {TimeOfDay(raisedAt)}, compared with the threshold of 0%.",
            raisedEvent.Description);

        Assert.AreEqual(raisedAt, raisedEvent.OccurredAtUnixSeconds);

        const string DetailsWithoutReason =
            """
            {"target_identifier":"A","alert_name":"down",
            "recipients":["notification","oncall@example.org"],"recipient_count":2}
            """;

        AssertDetails(DetailsWithoutReason, raisedEvent);

        AlertDelivery delivery = Assert.ContainsSingle(raised.Deliveries);
        Assert.AreSequenceEqual([DesktopRecipient, OnCall], delivery.Recipients);
        Assert.AreEqual(AlertTransition.Raised, delivery.Notification.Transition);
        Assert.AreEqual("192.0.2.7", delivery.Notification.Address);
        Assert.IsNull(delivery.Notification.ActiveSinceUnixSeconds);
        Assert.AreSequenceEqual([100.0], delivery.Notification.LossPercentHistory);
        Assert.AreSequenceEqual([null], delivery.Notification.MedianMillisecondsHistory);
        AssertDownIsActiveOnA(raisedAt, raised.State);

        // The alert remains active and keeps the time at which it was raised.
        foreach (PatternOutcome outcome in new[] { PatternOutcome.Matches, PatternOutcome.Undecided })
        {
            TrackedAlerts.Change unchanged = raised.State.ApplyOutcomes([(DownOnA, outcome)], MinuteStart(2));
            Assert.AreEqual(raised.State, unchanged.State);
            Assert.IsEmpty(unchanged.Events);
            Assert.IsEmpty(unchanged.Deliveries);
        }

        TrackedAlerts.Change cleared =
            raised.State.ApplyOutcomes([(DownOnA, PatternOutcome.DoesNotMatch)], MinuteStart(3));

        RecorderEvent clearedEvent = Assert.ContainsSingle(cleared.Events);
        Assert.AreEqual("alert_cleared", clearedEvent.Kind);
        Assert.AreEqual(MinuteStart(3), clearedEvent.OccurredAtUnixSeconds);
        AssertDetails(DetailsWithoutReason, clearedEvent);

        Notification notification = Assert.ContainsSingle(cleared.Deliveries).Notification;
        Assert.AreEqual(AlertTransition.Cleared, notification.Transition);
        Assert.AreEqual(raisedAt, notification.ActiveSinceUnixSeconds);
        Assert.IsEmpty(cleared.State.ActiveAlertsByTarget());
    }

    [TestMethod]
    public void An_alert_that_is_not_edge_triggered_notifies_after_each_matching_minute()
    {
        TrackedAlerts tracked = Track(ConfigurationWith(down: Alert("down") with { EdgeTriggered = false }))
            .PutMinute(Minute(0, TargetMinute("A", 100)));

        foreach (int minuteIndex in new[] { 1, 2 })
        {
            TrackedAlerts.Change matched =
                tracked.ApplyOutcomes([(DownOnA, PatternOutcome.Matches)], MinuteStart(minuteIndex));

            Assert.AreEqual("alert_matched", Assert.ContainsSingle(matched.Events).Kind);
            Assert.ContainsSingle(matched.Deliveries);
            tracked = matched.State;
        }

        AssertDownIsActiveOnA(MinuteStart(1), tracked);
    }

    [TestMethod]
    public void A_recipient_of_both_lists_is_notified_once()
    {
        Target both = TargetA with { AdditionalRecipients = [DesktopRecipient, OnCall] };

        TrackedAlerts.Change raised = Track(ConfigurationWith(both))
            .PutMinute(Minute(0, TargetMinute("A", 100)))
            .ApplyOutcomes([(DownOnA, PatternOutcome.Matches)], MinuteStart(1));

        Assert.AreEqual(2, Assert.ContainsSingle(raised.Events).Details!["recipient_count"]!.GetValue<int>());
        Assert.AreSequenceEqual([DesktopRecipient, OnCall], Assert.ContainsSingle(raised.Deliveries).Recipients);
    }

    [TestMethod]
    public void A_configuration_keeps_the_history_and_the_active_alert_of_a_target_that_is_measured_in_the_same_way()
    {
        TrackedAlerts tracked = TrackWithDownRaisedOnA(ConfigurationWith());

        TrackedAlerts configured = ConfigureWithoutChange(tracked, ConfigurationWith(
            TargetA with { ProbeName = "Other", IntervalSeconds = 2 },
            Alert("down") with { HistoryMinutesNeeded = 5 }));

        AssertDownIsActiveOnA(MinuteStart(1), configured);
        History history = configured.Histories["A"];
        Assert.AreEqual(5, history.Capacity);
        Assert.IsTrue(history.CompleteSinceStart);
        Assert.HasCount(1, history.Minutes);
    }

    [TestMethod]
    public void A_configuration_clears_the_active_alert_that_it_removes_and_notifies_the_previous_recipients()
    {
        LoadedConfiguration[] configurations =
        [
            ConfigurationWith(TargetA with { AlertNames = [], AdditionalRecipients = [] }),
            Configuration([Target("B")]),
        ];

        foreach (LoadedConfiguration configuration in configurations)
        {
            TrackedAlerts.Change change =
                TrackWithDownRaisedOnA(ConfigurationWith()).Configure(configuration, Now);

            RecorderEvent cleared = Assert.ContainsSingle(change.Events);
            Assert.AreEqual("alert_cleared", cleared.Kind);
            Assert.AreEqual(Now, cleared.OccurredAtUnixSeconds);

            Assert.StartsWith(
                "The alert down ended for A. The configuration no longer contains this alert for A. " +
                $"The alert started at {Clock.LocalTimeOfDay(MinuteStart(1), Now)} and was active for ",
                cleared.Description);

            AssertDetails(
                """
                {"target_identifier":"A","alert_name":"down",
                "recipients":["notification","oncall@example.org"],"recipient_count":2,
                "reason":"removed_from_configuration"}
                """,
                cleared);

            AlertDelivery delivery = Assert.ContainsSingle(change.Deliveries);
            Assert.AreEqual(AlertTransition.Cleared, delivery.Notification.Transition);
            Assert.AreEqual(ClearingReason.RemovedFromConfiguration, delivery.Notification.ClearingReason);
            Assert.AreEqual(MinuteStart(1), delivery.Notification.ActiveSinceUnixSeconds);
            Assert.AreSequenceEqual([DesktopRecipient, OnCall], delivery.Recipients);
            Assert.IsEmpty(change.State.ActiveAlerts);
            Assert.IsFalse(change.State.Histories.ContainsKey("A"));
        }
    }

    [TestMethod]
    public void A_configuration_starts_a_target_over_that_is_measured_in_another_way()
    {
        Target[] changedTargets =
        [
            TargetA with { Host = "other.example" },
            TargetA with { ProbeType = "TCPPing" },
            TargetA with { IpVersion = 6 },
            TargetA with { Settings = new Dictionary<string, string> { ["port"] = "443" } },
        ];

        foreach (Target changed in changedTargets)
        {
            TrackedAlerts.Change change =
                TrackWithDownRaisedOnA(ConfigurationWith()).Configure(ConfigurationWith(changed), Now);

            RecorderEvent cleared = Assert.ContainsSingle(change.Events);
            Assert.AreEqual("alert_cleared", cleared.Kind);
            Assert.AreEqual("target_changed", cleared.Details!["reason"]!.GetValue<string>());

            Assert.StartsWith(
                "The alert down ended for A. The host or the measuring method of A has changed in the configuration.",
                cleared.Description);

            Notification notification = Assert.ContainsSingle(change.Deliveries).Notification;
            Assert.AreEqual("a.example", notification.Host);
            Assert.AreEqual(AlertTransition.Cleared, notification.Transition);
            Assert.IsEmpty(change.State.ActiveAlerts);
            Assert.AreEqual(new History(changed.Method, Capacity: 3), change.State.Histories["A"]);
        }
    }

    [TestMethod]
    public void A_configuration_does_not_notify_the_recipients_of_an_alert_that_is_not_edge_triggered()
    {
        LoadedConfiguration configuration = ConfigurationWith(down: Alert("down") with { EdgeTriggered = false });

        TrackedAlerts.Change change =
            TrackWithDownRaisedOnA(configuration).Configure(Configuration([Target("A")]), Now);

        RecorderEvent cleared = Assert.ContainsSingle(change.Events);
        Assert.AreEqual("alert_cleared", cleared.Kind);
        Assert.AreEqual(2, cleared.Details!["recipient_count"]!.GetValue<int>());
        Assert.IsEmpty(change.Deliveries);
    }

    // The daemon restores the active alerts of its previous run from a file, but not the configuration of that run.
    [TestMethod]
    public void A_configuration_clears_an_alert_of_the_previous_run_without_recipients()
    {
        TrackedAlerts previousRun = TrackWithDownRaisedOnA(ConfigurationWith());

        var saved = new TrackedAlerts
        {
            Histories = previousRun.Histories,
            ActiveAlerts = previousRun.ActiveAlerts,
        };

        TrackedAlerts restored = ConfigureWithoutChange(saved, ConfigurationWith());
        Assert.AreEquivalent(previousRun.Histories, restored.Histories);
        Assert.AreEquivalent(previousRun.ActiveAlerts, restored.ActiveAlerts);

        TrackedAlerts.Change changed =
            saved.Configure(ConfigurationWith(TargetA with { Host = "other.example" }), Now);

        RecorderEvent changedEvent = Assert.ContainsSingle(changed.Events);
        Assert.AreEqual("alert_cleared", changedEvent.Kind);
        Assert.IsNull(changedEvent.OccurredAtUnixSeconds);

        Assert.AreEqual(
            "The alert down ended for A. The host or the measuring method of A has changed in the configuration.",
            changedEvent.Description);

        AssertDetails(
            """
            {"target_identifier":"A","alert_name":"down","recipients":[],"recipient_count":0,"reason":"target_changed"}
            """,
            changedEvent);

        Assert.IsEmpty(changed.Deliveries);

        TrackedAlerts.Change removed = saved.Configure(Configuration([]), Now);
        RecorderEvent removedEvent = Assert.ContainsSingle(removed.Events);
        Assert.AreEqual("alert_cleared", removedEvent.Kind);

        Assert.AreEqual(
            "The alert down ended for A. The configuration no longer contains this alert for A.",
            removedEvent.Description);

        Assert.IsEmpty(removed.Deliveries);
    }

    private static string TimeOfDay(long unixSeconds)
    {
        return Clock.LocalTimeOfDay(unixSeconds, unixSeconds);
    }

    /// <summary>Returns a configuration in which A and B use the alert "down".</summary>
    private static LoadedConfiguration ConfigurationWith(Target? targetA = null, Alert? down = null)
    {
        return Configuration(
            [targetA ?? TargetA, Target("B") with { AlertNames = ["down"] }, Target("C")], down ?? Alert("down"));
    }

    private static TrackedAlerts Track(LoadedConfiguration configuration)
    {
        return ConfigureWithoutChange(new TrackedAlerts(), configuration);
    }

    /// <summary>Returns the state after minute 0, in which the alert of the target A was raised.</summary>
    private static TrackedAlerts TrackWithDownRaisedOnA(LoadedConfiguration configuration)
    {
        return Track(configuration)
            .PutMinute(Minute(0, TargetMinute("A", 100)))
            .ApplyOutcomes([(DownOnA, PatternOutcome.Matches)], MinuteStart(1)).State;
    }

    /// <summary>Applies a configuration that must not clear an alert.</summary>
    private static TrackedAlerts ConfigureWithoutChange(TrackedAlerts tracked, LoadedConfiguration configuration)
    {
        TrackedAlerts.Change change = tracked.Configure(configuration, Now);
        Assert.IsEmpty(change.Events);
        Assert.IsEmpty(change.Deliveries);
        return change.State;
    }

    private static IEnumerable<long> StartsOf(RequestedEvaluation evaluation)
    {
        return evaluation.Minutes.Select(minute => minute.StartUnixSeconds);
    }

    private static void AssertDownIsActiveOnA(long raisedAtUnixSeconds, TrackedAlerts tracked)
    {
        (string targetIdentifier, IReadOnlyList<ActiveAlert> activeAlerts) =
            Assert.ContainsSingle(tracked.ActiveAlertsByTarget());

        Assert.AreEqual("A", targetIdentifier);
        Assert.AreSequenceEqual([new ActiveAlert("down", raisedAtUnixSeconds)], activeAlerts);
    }

    private static void AssertDetails(string expectedJson, RecorderEvent recorderEvent)
    {
        string details = recorderEvent.Details!.ToJsonString();
        Assert.IsTrue(JsonNode.DeepEquals(JsonNode.Parse(expectedJson), recorderEvent.Details), details);
    }
}
