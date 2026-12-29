using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Measuring;

/// <summary>The latest sleep of the computer.</summary>
internal sealed record LastWake(long WokeAtUnixSeconds, long SleptSeconds);

/// <summary>
/// The state that the daemon derives from the records of the worker: the status of each target, the connection of the
/// computer and its latest sleep. <see cref="Services.StatusService"/> stores it.
/// </summary>
internal sealed record MeasurementState
{
    // Shorter periods of sleep are not reported.
    private const int ShortestReportedSleepSeconds = 15;

    /// <summary>The targets in the order of the configuration.</summary>
    public IReadOnlyList<TargetStatus> TargetStatuses { get; private init; } = [];

    /// <summary>Describes how the worker measures the targets.</summary>
    public Recording Recording { get; private init; } = new();

    public Connection Connection { get; private init; } = new();

    /// <summary>
    /// The end of the latest minute with results for the current configuration, or null.
    /// </summary>
    public long? MeasuredUntilUnixSeconds { get; private init; }

    public LastWake? LastWake { get; private init; }

    /// <summary>True while the worker cannot write its results to the disk.</summary>
    public bool StorageFails { get; private init; }

    /// <summary>
    /// The result of a record: the new state, the events of the record and the minute for the evaluation of the alerts.
    /// The minute contains only targets of the current configuration. If the computer was without a network, it
    /// excludes targets with pings that could not be sent, because the target did not cause this problem and the user
    /// usually notices it. The minute is null for other records and if no targets remain.
    /// </summary>
    public sealed record Change(
        MeasurementState State, IReadOnlyList<RecorderEvent> Events, MinuteRecord? MinuteForAlerts = null);

    /// <summary>
    /// Sets the targets of a loaded configuration. A target keeps its latest minute and its counters only if its
    /// measurement method is unchanged.
    /// </summary>
    public MeasurementState Configure(IReadOnlyList<Target> targets)
    {
        Dictionary<string, TargetStatus> known =
            TargetStatuses.ToDictionary(status => status.Target.TargetIdentifier);

        return this with
        {
            TargetStatuses =
            [
                .. targets.Select(target =>
                    known.TryGetValue(target.TargetIdentifier, out TargetStatus? status)
                    && status.Target.Method == target.Method
                        ? status with { Target = target }
                        : new TargetStatus(target)),
            ],
        };
    }

    /// <summary>Applies a record.</summary>
    public Change Apply(WorkerRecord record)
    {
        switch (record)
        {
            case TargetsRecord targets:
                return new Change(this with { Recording = Recording.PutTargets(targets) }, []);

            case ClockSetBackRecord clockSetBack:
                MeasurementState corrected = this with
                {
                    Recording = Recording.SetClockBack(clockSetBack.ToUnixSeconds),
                    Connection = Connection.SetClockBack(clockSetBack),
                };

                return new Change(corrected, []);

            case NetworkRecord network:
                (Connection connection, IReadOnlyList<RecorderEvent> events) = Connection.PutNetwork(network);
                return new Change(this with { Connection = connection }, events);

            case PauseRecord pause:
                return ApplyPause(pause);

            case MinuteRecord minute:
                MinuteRecord kept = KeepResultsOfConfiguration(minute);
                return kept.Targets.Count == 0 ? new Change(this, []) : ApplyMinute(kept);

            default:
                return new Change(this, []);
        }
    }

    /// <summary>
    /// Stores whether the worker can write its results to the disk. <paramref name="problem"/> is the error message of
    /// the worker, or null. An event is returned only for the first of several consecutive problems.
    /// </summary>
    public (MeasurementState State, RecorderEvent? Event) PutProblem(string? problem)
    {
        MeasurementState state = this with { StorageFails = problem is not null };

        if (problem is null || StorageFails)
        {
            return (state, null);
        }

        return (state, new RecorderEvent(
            "storage_failed",
            $"Deriba cannot save all measurements at the moment, because {problem}. " +
            "The recorder continues to measure and tries to save the measurements later.",
            new JsonObject { ["error_message"] = problem }));
    }

    private Change ApplyPause(PauseRecord pause)
    {
        long sleptSeconds = (long)Math.Round(
            pause.EndedUnixSeconds - pause.StartedUnixSeconds, MidpointRounding.AwayFromZero);

        if (pause.Cause != "sleep" || sleptSeconds < ShortestReportedSleepSeconds)
        {
            return new Change(this, []);
        }

        var lastWake = new LastWake((long)pause.EndedUnixSeconds, sleptSeconds);

        var computerWoke = new RecorderEvent(
            "computer_woke",
            $"The computer was asleep for about {Clock.DescribeDuration(sleptSeconds)}, " +
            "unless its clock was set forward. The recorder could not measure the connection during this time.",
            new JsonObject { ["slept_seconds"] = sleptSeconds })
        {
            OccurredAtUnixSeconds = lastWake.WokeAtUnixSeconds,
        };

        return new Change(this with { LastWake = lastWake }, [computerWoke]);
    }

    private Change ApplyMinute(MinuteRecord minute)
    {
        Dictionary<string, TargetMinute> results = minute.Targets.ToDictionary(target => target.TargetIdentifier);
        (Connection connection, IReadOnlyList<RecorderEvent> connectionEvents) = Connection.PutMinute(minute);
        List<TargetStatus> statuses = [];
        List<RecorderEvent> events = [.. connectionEvents];

        foreach (TargetStatus status in TargetStatuses)
        {
            TargetStatus changed = results.TryGetValue(status.Target.TargetIdentifier, out TargetMinute? result)
                ? status.PutMinute(result)
                : status;

            if (changed.IsBlocked && !status.IsBlocked)
            {
                events.Add(MeasuringFailed(changed, minute.EndUnixSeconds));
            }

            statuses.Add(changed);
        }

        MeasurementState state = this with
        {
            TargetStatuses = statuses,
            Connection = connection,
            MeasuredUntilUnixSeconds = minute.EndUnixSeconds,
        };

        return new Change(state, events, MinuteForAlerts(connection, minute));
    }

    private MinuteRecord KeepResultsOfConfiguration(MinuteRecord minute)
    {
        HashSet<string> measuredTargets =
        [
            .. TargetStatuses
                .Where(status => Recording.Contains(status.Target, minute))
                .Select(status => status.Target.TargetIdentifier),
        ];

        return minute with { Targets = [.. minute.Targets.Where(t => measuredTargets.Contains(t.TargetIdentifier))] };
    }

    private static MinuteRecord? MinuteForAlerts(Connection connection, MinuteRecord minute)
    {
        if (!connection.WasWithoutNetworkIn(minute))
        {
            return minute;
        }

        TargetMinute[] sentTargets = [.. minute.Targets.Where(target => target.NotSent == 0)];
        return sentTargets.Length == 0 ? null : minute with { Targets = sentTargets };
    }

    private static RecorderEvent MeasuringFailed(TargetStatus status, long endUnixSeconds)
    {
        string targetIdentifier = status.Target.TargetIdentifier;
        string? errorMessage = status.LastMinute!.Message;

        return new RecorderEvent(
            "measuring_failed",
            $"The recorder cannot send pings to {targetIdentifier}, because this computer blocks them: " +
            $"{errorMessage}. Deriba does not count the blocked pings as lost.",
            new JsonObject { ["target_identifier"] = targetIdentifier, ["error_message"] = errorMessage })
        {
            OccurredAtUnixSeconds = endUnixSeconds,
        };
    }
}
