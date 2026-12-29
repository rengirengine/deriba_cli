using System.Collections.Immutable;
using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>
/// The latest minutes of a target with alerts, the oldest first. The worker compares them with the alert patterns. All
/// minutes were measured with the same method.
///
/// Minutes are missing if the computer was asleep or without a network, or if the daemon was stopped. The worker
/// detects these gaps from the start times of the minutes.
/// </summary>
internal sealed record History(MeasurementMethod Method, int Capacity)
{
    public ImmutableList<HistoryMinute> Minutes { get; init; } = [];

    /// <summary>
    /// True while the history contains all minutes since the start of the measurement (<c>==S</c> in SmokePing).
    /// </summary>
    public bool CompleteSinceStart { get; init; } = true;

    /// <summary>The IP address of the latest ping, or null if it is unknown.</summary>
    public string? Address { get; init; }

    /// <summary>
    /// Returns the largest number of minutes that an alert of the target requires.
    /// </summary>
    public static int CapacityFor(Target target, IReadOnlyList<Alert> alerts)
    {
        return alerts
            .Where(alert => target.AlertNames.Contains(alert.AlertName))
            .Max(alert => alert.HistoryMinutesNeeded);
    }

    /// <summary>Adds the latest minute and removes the oldest one if the history is full.</summary>
    public History PutMinute(long startUnixSeconds, TargetMinute results)
    {
        var minute = new HistoryMinute
        {
            StartUnixSeconds = startUnixSeconds,
            MeasuredSeconds = results.MeasuredSeconds,
            Sent = results.Sent,
            Lost = results.Lost,
            NotSent = results.NotSent,
            LossPercent = results.LossPercent,
            MedianMilliseconds = results.MedianMilliseconds,
        };

        return (this with { Minutes = Minutes.Add(minute), Address = results.Address }).WithCapacity(Capacity);
    }

    /// <summary>
    /// Changes the capacity. If minutes must be removed for this, the oldest ones are removed, and the history is no
    /// longer complete since the start of the measurement.
    /// </summary>
    public History WithCapacity(int capacity)
    {
        int removedMinutes = Math.Max(Minutes.Count - capacity, 0);

        return this with
        {
            Capacity = capacity,
            Minutes = Minutes.RemoveRange(0, removedMinutes),
            CompleteSinceStart = CompleteSinceStart && removedMinutes == 0,
        };
    }
}
