using Deribad.Protocol;

namespace Deribad.Measuring;

/// <summary>The latest minute of a target and its ping counters since the start of the daemon.</summary>
internal sealed record TargetStatus(Target Target)
{
    /// <summary>The results of the latest minute, or null before the first one.</summary>
    public TargetMinute? LastMinute { get; private init; }

    /// <summary>The number of pings, including those that could not be sent.</summary>
    public long PingCount { get; private init; }

    /// <summary>The number of lost pings. Pings that could not be sent count as lost.</summary>
    public long LostPingCount { get; private init; }

    /// <summary>True while the computer does not permit Deriba to send pings.</summary>
    public bool IsBlocked { get; private init; }

    /// <summary>Adds the results of a minute.</summary>
    public TargetStatus PutMinute(TargetMinute minute)
    {
        return this with
        {
            LastMinute = minute,
            PingCount = PingCount + minute.Sent + minute.NotSent,
            LostPingCount = LostPingCount + minute.Lost + minute.NotSent,
            // A minute during which the computer was asleep does not show whether pings are permitted again. The
            // previous state is kept.
            IsBlocked = minute.Reason == "blocked" || (IsBlocked && minute.MeasuredSeconds == 0),
        };
    }
}
