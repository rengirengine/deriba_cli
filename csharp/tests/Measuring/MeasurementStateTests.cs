using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Measuring;

[TestClass]
public sealed class MeasurementStateTests
{
    [TestMethod]
    public void A_minute_becomes_the_latest_one_of_its_targets_and_adds_its_pings_to_their_counts()
    {
        MinuteRecord first = Minute(0, TargetMinute("A", 5), TargetMinute("B", 0));
        MeasurementState.Change change = ApplyWithoutEvents(Measuring(Target("A"), Target("B")), first);
        AssertSameMinute(first, change.MinuteForAlerts);
        Assert.AreEqual(MinuteStart(1), change.State.MeasuredUntilUnixSeconds);

        TargetMinute lost = TargetMinute("A", 100) with { Sent = 40, Lost = 40, NotSent = 20 };
        MeasurementState state = ApplyWithoutEvents(change.State, Minute(1, lost)).State;
        TargetStatus statusOfA = StatusOf(state, "A");
        Assert.AreEqual(lost, statusOfA.LastMinute);
        Assert.AreEqual(120, statusOfA.PingCount);
        Assert.AreEqual(63, statusOfA.LostPingCount);

        // The second minute has no results for this target.
        TargetStatus statusOfB = StatusOf(state, "B");
        Assert.AreEqual(TargetMinute("B", 0), statusOfB.LastMinute);
        Assert.AreEqual(60, statusOfB.PingCount);
        Assert.AreEqual(MinuteStart(2), state.MeasuredUntilUnixSeconds);
    }

    [TestMethod]
    public void A_minute_contains_only_the_results_of_targets_that_the_configuration_measures_in_the_same_way()
    {
        Target[] recordedTargets =
        [
            Target("A") with { Host = "other.example" },
            Target("B") with { ProbeType = "TCPPing" },
            Target("C") with { IpVersion = 6 },
            Target("D") with { Settings = new Dictionary<string, string> { ["port"] = "443" } },
            Target("E"),
        ];

        MeasurementState state = ApplyAll(
            new MeasurementState().Configure([Target("A"), Target("B"), Target("C"), Target("D"), Target("E")]),
            TargetsRecord(MinuteStart(0), recordedTargets));

        string[] identifiers = ["A", "B", "C", "D", "E", "Unknown"];
        TargetMinute[] results = [.. identifiers.Select(identifier => TargetMinute(identifier, 0))];
        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(0, results));
        Assert.AreSequenceEqual(["E"], IdentifiersIn(change.MinuteForAlerts));
        Assert.IsNull(StatusOf(change.State, "A").LastMinute);
        Assert.IsNotNull(StatusOf(change.State, "E").LastMinute);
    }

    [TestMethod]
    public void A_minute_without_results_of_the_configuration_is_ignored()
    {
        AssertIgnored(Measuring(Target("A")), Minute(0, TargetMinute("Unknown", 0)) with { Link = Link() });
    }

    [TestMethod]
    public void A_minute_before_the_first_record_of_the_targets_is_ignored()
    {
        AssertIgnored(new MeasurementState().Configure([Target("A")]), Minute(0, TargetMinute("A", 0)));
    }

    [TestMethod]
    public void A_changed_configuration_keeps_the_results_of_a_target_that_is_measured_in_the_same_way()
    {
        Target renamedProbe = Target("A") with { ProbeName = "Other", IntervalSeconds = 5 };

        MeasurementState state = ApplyAll(Measuring(Target("A"), Target("B")), Minute(0, TargetMinute("A", 0)))
            .Configure([Target("New"), renamedProbe]);

        Assert.AreSequenceEqual(
            ["New", "A"], state.TargetStatuses.Select(status => status.Target.TargetIdentifier));

        Assert.IsNull(StatusOf(state, "New").LastMinute);
        TargetStatus kept = StatusOf(state, "A");
        Assert.AreEqual(renamedProbe, kept.Target);
        Assert.AreEqual(60, kept.PingCount);
        Assert.IsNotNull(kept.LastMinute);
    }

    [TestMethod]
    public void A_changed_configuration_starts_a_target_over_that_is_measured_in_another_way()
    {
        MeasurementState state = ApplyAll(Measuring(Target("A")), Minute(0, TargetMinute("A", 5)))
            .Configure([Moved("A")]);

        TargetStatus status = Assert.ContainsSingle(state.TargetStatuses);
        Assert.IsNull(status.LastMinute);
        Assert.AreEqual(0, status.PingCount);
        Assert.AreEqual(0, status.LostPingCount);
    }

    // The worker completes the minute in which the configuration changed. This minute contains results of both hosts.
    [TestMethod]
    public void The_minute_of_a_change_does_not_count_for_a_target_that_is_measured_in_another_way()
    {
        Target[] changedTargets = [Moved("A"), Target("New")];
        MeasurementState state = Measuring(Target("A")).Configure(changedTargets);

        // The daemon has applied the configuration, but the record of the change has not arrived yet.
        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(0, TargetMinute("A", 0)));
        Assert.IsNull(change.MinuteForAlerts);

        state = ApplyAll(change.State, TargetsRecord(MinuteStart(1) + 20.5, changedTargets));
        TargetMinute[] results = [TargetMinute("A", 0), TargetMinute("New", 0)];
        change = ApplyWithoutEvents(state, Minute(1, results));
        Assert.AreSequenceEqual(["New"], IdentifiersIn(change.MinuteForAlerts));

        change = ApplyWithoutEvents(change.State, Minute(2, results));
        Assert.AreSequenceEqual(["A", "New"], IdentifiersIn(change.MinuteForAlerts));
    }

    // If a target is removed and added with another host during the same minute, the minute contains results of both
    // hosts.
    [TestMethod]
    public void The_minute_in_which_a_target_returned_with_another_method_does_not_count()
    {
        MeasurementState state = MeasureRemovedAndAdded(Moved("A"), MinuteStart(1) + 30);
        AssertIgnored(state, Minute(1, TargetMinute("A", 70)));

        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(2, TargetMinute("A", 0)));
        Assert.AreSequenceEqual(["A"], IdentifiersIn(change.MinuteForAlerts));
    }

    [TestMethod]
    [DataRow(false, 1)]
    [DataRow(true, 2)]
    public void The_minute_in_which_a_target_returned_counts_if_it_contains_results_of_only_one_host(
        bool isMoved, int indexOfReturn)
    {
        Target added = isMoved ? Moved("A") : Target("A");
        MeasurementState state = MeasureRemovedAndAdded(added, MinuteStart(indexOfReturn) + 30);
        MinuteRecord minute = Minute(indexOfReturn, TargetMinute("A", 0));
        AssertSameMinute(minute, ApplyWithoutEvents(state, minute).MinuteForAlerts);
    }

    [TestMethod]
    public void All_minutes_count_after_a_repeated_record_of_the_same_targets()
    {
        MeasurementState state =
            ApplyAll(Measuring(Target("A")), TargetsRecord(MinuteStart(3) + 30, Target("A")));

        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(2, TargetMinute("A", 0)));
        Assert.AreSequenceEqual(["A"], IdentifiersIn(change.MinuteForAlerts));
    }

    [TestMethod]
    public void A_clock_that_was_set_back_does_not_hide_the_next_minutes()
    {
        MeasurementState state = ApplyAll(
            Measuring(Target("A")).Configure([Moved("A")]), TargetsRecord(MinuteStart(60) + 1, Moved("A")));

        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(1, TargetMinute("A", 0)));
        Assert.IsNull(change.MinuteForAlerts);

        state = ApplyAll(change.State, ClockSetBack(MinuteStart(1) + 10));
        change = ApplyWithoutEvents(state, Minute(1, TargetMinute("A", 0)));
        Assert.AreSequenceEqual(["A"], IdentifiersIn(change.MinuteForAlerts));
    }

    [TestMethod]
    public void A_minute_that_is_repeated_after_the_clock_was_set_back_has_no_results_of_a_removed_target()
    {
        MeasurementState state = ApplyAll(
            Measuring(Target("A")).Configure([Moved("A")]),
            TargetsRecord(MinuteStart(2) + 50),
            ClockSetBack(MinuteStart(1) + 10),
            TargetsRecord(MinuteStart(2) + 20, Moved("A")));

        MeasurementState.Change change = ApplyWithoutEvents(state, Minute(2, TargetMinute("A", 0)));
        Assert.AreSequenceEqual(["A"], IdentifiersIn(change.MinuteForAlerts));
    }

    [TestMethod]
    public void A_sleep_of_the_computer_is_an_event()
    {
        MeasurementState.Change change =
            Measuring(Target("A")).Apply(Pause("sleep", 1_797_919_512.48, 1_797_923_100.21));

        Assert.IsNull(change.MinuteForAlerts);
        RecorderEvent woke = Assert.ContainsSingle(change.Events);
        Assert.AreEqual("computer_woke", woke.Kind);

        Assert.AreEqual(
            "The computer was asleep for about 59 min 48 s, unless its clock was set forward. " +
            "The recorder could not measure the connection during this time.",
            woke.Description);

        JsonAssert.AreEqual(new JsonObject { ["slept_seconds"] = 3588 }, woke.Details);
        Assert.AreEqual(1_797_923_100, woke.OccurredAtUnixSeconds);
        Assert.AreEqual(new LastWake(1_797_923_100, 3588), change.State.LastWake);
    }

    [TestMethod]
    public void A_sleep_is_reported_from_15_seconds_on()
    {
        const double EndedUnixSeconds = 1_797_923_100.21;
        MeasurementState state = ApplyAll(Measuring(Target("A")), Pause("sleep", 1_797_919_512.48, EndedUnixSeconds));
        AssertIgnored(state, Pause("sleep", EndedUnixSeconds - 14.4, EndedUnixSeconds));

        MeasurementState.Change change = state.Apply(Pause("sleep", EndedUnixSeconds - 15, EndedUnixSeconds));
        RecorderEvent woke = Assert.ContainsSingle(change.Events);
        Assert.AreEqual("computer_woke", woke.Kind);
        JsonAssert.AreEqual(new JsonObject { ["slept_seconds"] = 15 }, woke.Details);
        Assert.IsNull(change.MinuteForAlerts);
    }

    [TestMethod]
    public void A_pause_is_not_an_event_when_the_recorder_was_stopped()
    {
        AssertIgnored(Measuring(Target("A")), Pause("stop", 1_797_919_512.48, 1_797_923_100.21));
    }

    [TestMethod]
    public void A_target_whose_pings_the_computer_does_not_permit_has_one_event_until_it_is_measured_again()
    {
        TargetMinute[] blocked = [BlockedTargetMinute("A", "the firewall refuses it"), TargetMinute("B", 0)];
        MeasurementState.Change change = Measuring(Target("A"), Target("B")).Apply(Minute(0, blocked));
        RecorderEvent failed = Assert.ContainsSingle(change.Events);
        Assert.AreEqual("measuring_failed", failed.Kind);

        Assert.AreEqual(
            "The recorder cannot send pings to A, because this computer blocks them: the firewall refuses it. " +
            "Deriba does not count the blocked pings as lost.",
            failed.Description);

        JsonAssert.AreEqual(
            new JsonObject { ["target_identifier"] = "A", ["error_message"] = "the firewall refuses it" },
            failed.Details);

        Assert.AreEqual(MinuteStart(1), failed.OccurredAtUnixSeconds);

        // The computer was asleep during this whole minute.
        TargetMinute asleep = TargetMinute("A", 0) with
        {
            Sent = 0,
            MeasuredSeconds = 0,
            LossPercent = null,
            MedianMilliseconds = null,
        };

        change = ApplyWithoutEvents(change.State, Minute(1, blocked));
        change = ApplyWithoutEvents(change.State, Minute(2, asleep));
        change = ApplyWithoutEvents(change.State, Minute(3, blocked));
        change = ApplyWithoutEvents(change.State, Minute(4, TargetMinute("A", 0)));
        change = change.State.Apply(Minute(5, blocked));
        Assert.AreEqual("measuring_failed", Assert.ContainsSingle(change.Events).Kind);
    }

    [TestMethod]
    public void A_problem_of_the_disk_has_one_event_until_it_is_solved()
    {
        const string DiskIsFull = "the recorder cannot store the pings: no space left on device";
        (MeasurementState state, RecorderEvent? failed) = new MeasurementState().PutProblem(null);
        Assert.IsNull(failed);
        Assert.IsFalse(state.StorageFails);

        (state, failed) = state.PutProblem(DiskIsFull);
        Assert.IsTrue(state.StorageFails);
        Assert.IsNotNull(failed);
        Assert.AreEqual("storage_failed", failed.Kind);

        Assert.AreEqual(
            $"Deriba cannot save all measurements at the moment, because {DiskIsFull}. " +
            "The recorder continues to measure and tries to save the measurements later.",
            failed.Description);

        JsonAssert.AreEqual(new JsonObject { ["error_message"] = DiskIsFull }, failed.Details);
        Assert.IsNull(failed.OccurredAtUnixSeconds);

        (state, failed) = state.PutProblem("writing the history: no space left on device");
        Assert.IsNull(failed);
        Assert.IsTrue(state.StorageFails);

        (state, failed) = state.PutProblem(null);
        Assert.IsNull(failed);
        Assert.IsFalse(state.StorageFails);

        (state, failed) = state.PutProblem("another problem");
        Assert.AreEqual("storage_failed", failed?.Kind);
        Assert.IsTrue(state.StorageFails);
    }

    [TestMethod]
    public void The_alerts_leave_out_a_target_whose_pings_could_not_leave_a_computer_without_a_network()
    {
        TargetMinute unsent = TargetMinute("A", 50) with { Sent = 30, Lost = 0, NotSent = 30 };
        MeasurementState state = WithoutNetwork(Target("A"), Target("B"));

        // The records of the network changes arrive before those of the minutes.
        string[][] expectedTargets = [["A", "B"], ["B"], ["B"], ["A", "B"]];

        foreach ((int index, string[] expected) in expectedTargets.Index())
        {
            MeasurementState.Change change = state.Apply(Minute(index, unsent, TargetMinute("B", 50)));
            Assert.AreSequenceEqual(expected, IdentifiersIn(change.MinuteForAlerts), $"minute {index}");
            state = change.State;
        }

        // The period without a network is no longer stored.
        Assert.IsFalse(state.Connection.WasWithoutNetworkIn(Minute(1)));

        // The status includes the lost pings.
        Assert.AreEqual(unsent, StatusOf(state, "A").LastMinute);
        Assert.AreEqual(120, StatusOf(state, "A").LostPingCount);
    }

    // The worker detects the loss of the network up to 5 seconds later.
    [TestMethod]
    [DataRow(2.0)]
    [DataRow(4.9)]
    public void The_alerts_leave_out_the_minute_in_which_the_network_was_lost_if_it_was_noticed_in_the_next_one(
        double secondsUntilNoticed)
    {
        MeasurementState state =
            ApplyAll(Measuring(Target("A")), NetworkRecord(MinuteStart(1) + secondsUntilNoticed, Disconnected("none")));

        TargetMinute lostAtTheEnd = TargetMinute("A", 5) with { Sent = 57, Lost = 0, NotSent = 3 };
        Assert.IsNull(ApplyWithoutEvents(state, Minute(0, lostAtTheEnd)).MinuteForAlerts);
    }

    [TestMethod]
    public void The_alerts_do_not_have_a_minute_in_which_no_target_could_be_pinged()
    {
        MeasurementState state = ApplyAll(Measuring(Target("A")), NetworkRecord(5, Disconnected("none")));
        TargetMinute unsent = TargetMinute("A", 100) with { Sent = 0, Lost = 0, NotSent = 60 };
        Assert.IsNull(ApplyWithoutEvents(state, Minute(0, unsent)).MinuteForAlerts);
    }

    [TestMethod]
    public void The_alerts_evaluate_pings_that_could_not_be_sent_with_a_network()
    {
        MeasurementState state = ApplyAll(Measuring(Target("A")), NetworkRecord(MinuteStart(0), Network("home")));

        MinuteRecord unsent = Minute(
            1, TargetMinute("A", 100) with { Sent = 0, Lost = 0, NotSent = 60, Reason = "no_address" });

        AssertSameMinute(unsent, ApplyWithoutEvents(state, unsent).MinuteForAlerts);
    }

    [TestMethod]
    public void The_alerts_evaluate_the_minutes_that_a_clock_repeats_after_it_was_set_back()
    {
        MeasurementState state = ApplyAll(WithoutNetwork(Target("A")), ClockSetBack(MinuteStart(1) + 5));
        MinuteRecord unsent = Minute(1, TargetMinute("A", 50) with { Sent = 30, Lost = 0, NotSent = 30 });
        AssertSameMinute(unsent, ApplyWithoutEvents(state, unsent).MinuteForAlerts);
    }

    // The record of a network change usually arrives before the record of the preceding minute.
    [TestMethod]
    public void The_network_and_the_link_of_the_records_are_the_connection_of_the_computer()
    {
        Network home = Network("IPv4 through en0 with the gateway 192.0.2.1");
        Network office = Network("IPv4 through en0 with the gateway 198.51.100.1");
        Link link = Link() with { Wifi = Wifi() with { Channel = 36 } };

        MeasurementState.Change change =
            ApplyWithoutEvents(Measuring(Target("A")), NetworkRecord(MinuteStart(0) + 2.5, home));

        Assert.IsNull(change.MinuteForAlerts);
        change = ApplyWithoutEvents(change.State, Minute(0, TargetMinute("A", 0)) with { Link = link });
        change = change.State.Apply(NetworkRecord(MinuteStart(1) + 7.9, office));
        Assert.IsNull(change.MinuteForAlerts);
        RecorderEvent changed = Assert.ContainsSingle(change.Events);
        Assert.AreEqual("network_changed", changed.Kind);
        Assert.AreEqual(MinuteStart(1) + 7, changed.OccurredAtUnixSeconds);
        Assert.AreEqual(office, change.State.Connection.Network);
        Assert.AreEqual(link, change.State.Connection.LatestMinute?.Link);
    }

    /// <summary>
    /// Returns the measurements of a daemon whose worker has measured the targets since the start of minute 0.
    /// </summary>
    private static MeasurementState Measuring(params Target[] targets)
    {
        return ApplyAll(new MeasurementState().Configure(targets), TargetsRecord(MinuteStart(0) + 0.5, targets));
    }

    /// <summary>
    /// Returns the measurements of a daemon whose worker stopped measuring target A in minute 1 and later measured the
    /// added target.
    /// </summary>
    private static MeasurementState MeasureRemovedAndAdded(Target added, double addedAtUnixSeconds)
    {
        return ApplyAll(
            Measuring(Target("A")).Configure([added]),
            TargetsRecord(MinuteStart(1) + 10),
            TargetsRecord(MinuteStart(1) + 20, Target("B")),
            TargetsRecord(addedAtUnixSeconds, added));
    }

    /// <summary>
    /// Returns the measurements of a computer without a network from second 12 of minute 1 until second 27 of minute 2.
    /// </summary>
    private static MeasurementState WithoutNetwork(params Target[] targets)
    {
        return ApplyAll(
            Measuring(targets),
            NetworkRecord(MinuteStart(0) + 0.5, Network("home")),
            NetworkRecord(MinuteStart(1) + 12, Disconnected("without")),
            NetworkRecord(MinuteStart(2) + 27, Network("home")));
    }

    private static MeasurementState ApplyAll(MeasurementState state, params WorkerRecord[] records)
    {
        return records.Aggregate(state, (current, record) => current.Apply(record).State);
    }

    /// <summary>Applies a record and fails if it has an event.</summary>
    private static MeasurementState.Change ApplyWithoutEvents(MeasurementState state, WorkerRecord record)
    {
        MeasurementState.Change change = state.Apply(record);
        Assert.IsEmpty(change.Events);
        return change;
    }

    private static void AssertIgnored(MeasurementState state, WorkerRecord record)
    {
        MeasurementState.Change change = ApplyWithoutEvents(state, record);
        Assert.AreEqual(state, change.State);
        Assert.IsNull(change.MinuteForAlerts);
    }

    // A record compares its lists by reference, so the targets are compared separately.
    private static void AssertSameMinute(MinuteRecord expected, MinuteRecord? actual)
    {
        Assert.IsNotNull(actual);
        Assert.AreSequenceEqual(expected.Targets, actual.Targets);
        Assert.AreEqual(expected, actual with { Targets = expected.Targets });
    }

    private static TargetStatus StatusOf(MeasurementState state, string targetIdentifier)
    {
        return state.TargetStatuses.Single(status => status.Target.TargetIdentifier == targetIdentifier);
    }

    private static IEnumerable<string> IdentifiersIn(MinuteRecord? minute)
    {
        return minute?.Targets.Select(target => target.TargetIdentifier) ?? [];
    }

    /// <summary>Returns the target with another host, which is another way to measure it.</summary>
    private static Target Moved(string targetIdentifier)
    {
        return Target(targetIdentifier) with { Host = "other.example" };
    }

    private static Network Disconnected(string description)
    {
        return Network(description) with { IsConnected = false };
    }

    private static PauseRecord Pause(string cause, double startedUnixSeconds, double endedUnixSeconds)
    {
        return new PauseRecord
        {
            RecordNumber = 0,
            StartedUnixSeconds = startedUnixSeconds,
            EndedUnixSeconds = endedUnixSeconds,
            Cause = cause,
        };
    }

    private static ClockSetBackRecord ClockSetBack(double toUnixSeconds)
    {
        return new ClockSetBackRecord { RecordNumber = 0, ToUnixSeconds = toUnixSeconds };
    }
}
