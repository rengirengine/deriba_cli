using System.Collections.Immutable;
using Deribad.Protocol;

namespace Deribad.Measuring;

/// <summary>
/// The method with which the worker measures a target. Minutes that start at or after
/// <see cref="SinceUnixSeconds"/> contain only results of this method.
/// </summary>
internal sealed record RecordedTarget(MeasurementMethod Method, double SinceUnixSeconds);

/// <summary>
/// Tracks the method with which the worker measures each target, and since when, according to the records of the kind
/// <c>targets</c>.
///
/// The results of a minute do not always correspond to the current configuration. For example, the worker still
/// completes the current minute after a reload, and this minute can contain pings to the previous host of a target.
/// Therefore, the daemon uses the results of a target only if <see cref="Contains"/> returns true.
/// </summary>
internal sealed record Recording
{
    /// <summary>True until a record has contained the measured targets.</summary>
    public bool IsEmpty => ChangedAtUnixSeconds == 0;

    /// <summary>The targets of the latest record by identifier.</summary>
    public ImmutableDictionary<string, RecordedTarget> Targets { get; private init; } =
        ImmutableDictionary<string, RecordedTarget>.Empty;

    /// <summary>
    /// The targets that the worker stopped measuring during the same minute, which still contains their results.
    /// </summary>
    public ImmutableDictionary<string, RecordedTarget> RemovedTargets { get; private init; } =
        ImmutableDictionary<string, RecordedTarget>.Empty;

    /// <summary>The time of the latest record.</summary>
    public double ChangedAtUnixSeconds { get; private init; }

    /// <summary>Replaces the measured targets with those of the record.</summary>
    public Recording PutTargets(TargetsRecord record)
    {
        ImmutableDictionary<string, RecordedTarget> previousTargets = TargetsOfMinute(record.UnixSeconds);

        ImmutableDictionary<string, RecordedTarget> targets = record.Targets.ToImmutableDictionary(
            target => target.TargetIdentifier,
            target => new RecordedTarget(
                target.Method,
                MeasuredSince(
                    previousTargets.GetValueOrDefault(target.TargetIdentifier), target.Method, record.UnixSeconds)));

        return new Recording
        {
            Targets = targets,
            RemovedTargets = previousTargets.RemoveRange(targets.Keys),
            ChangedAtUnixSeconds = record.UnixSeconds,
        };
    }

    /// <summary>
    /// Applies a correction that set the clock back. All minutes from the new time on are assigned to the current
    /// targets.
    /// </summary>
    public Recording SetClockBack(double toUnixSeconds)
    {
        long startOfMinute = Clock.StartOfMinute(toUnixSeconds);

        return this with
        {
            Targets = Targets.ToImmutableDictionary(
                target => target.Key,
                target => target.Value with
                {
                    SinceUnixSeconds = Math.Min(target.Value.SinceUnixSeconds, startOfMinute),
                }),
            RemovedTargets = ImmutableDictionary<string, RecordedTarget>.Empty,
        };
    }

    /// <summary>
    /// Returns true if the worker measured the target during the whole minute with the method in the configuration.
    /// </summary>
    public bool Contains(Target target, MinuteRecord minute)
    {
        return Targets.TryGetValue(target.TargetIdentifier, out RecordedTarget? recorded)
            && recorded.Method == target.Method
            && minute.StartUnixSeconds >= recorded.SinceUnixSeconds;
    }

    // Returns the targets that can have results in the minute that contains the given time.
    private ImmutableDictionary<string, RecordedTarget> TargetsOfMinute(double unixSeconds)
    {
        return Clock.StartOfMinute(ChangedAtUnixSeconds) == Clock.StartOfMinute(unixSeconds)
            ? RemovedTargets.SetItems(Targets)
            : Targets;
    }

    private static double MeasuredSince(RecordedTarget? previous, MeasurementMethod method, double changedAtUnixSeconds)
    {
        if (previous is null)
        {
            // The target was not measured earlier in this minute, so all its results in the minute use this method.
            return Clock.StartOfMinute(changedAtUnixSeconds);
        }

        // The minute of a change contains results of both methods.
        return previous.Method == method ? previous.SinceUnixSeconds : changedAtUnixSeconds;
    }
}
