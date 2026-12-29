using System.Collections.Immutable;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Measuring;

/// <summary>
/// A period without a route to the internet. The start is the earliest possible time of the loss. The end is null while
/// the period lasts.
/// </summary>
internal sealed record TimeWithoutNetwork(double StartedAt, double? EndedAt);

/// <summary>
/// The network and the Wi-Fi link of the computer according to the latest records. The methods apply a further record
/// and return the resulting events with the time of the record (see <see cref="ConnectionEvents"/>). All properties are
/// null or empty until a record contains the value.
/// </summary>
internal sealed record Connection
{
    // The worker checks the network every 5 seconds and stores the time of the check. The network can have been lost up
    // to this many seconds earlier.
    private const int LongestNoticeSeconds = 6;

    public Network? Network { get; private init; }

    public long? NetworkSinceUnixSeconds { get; private init; }

    /// <summary>The latest minute, which contains the link.</summary>
    public MinuteRecord? LatestMinute { get; private init; }

    // The latest network with a route to the internet, and the time at which it replaced another one.
    private Network? ConnectedNetwork { get; init; }

    private double? NetworkChangedAtUnixSeconds { get; init; }

    // The latest period is the first one. A minute can arrive after later changes of the network, so each period
    // remains in the list until a minute arrives that starts after it.
    private ImmutableList<TimeWithoutNetwork> TimesWithoutNetwork { get; init; } = [];

    /// <summary>
    /// Applies the network of a record. Only networks with a route to the internet are compared, because computers
    /// often lose the network briefly and return to the same one. The first network does not cause an event.
    ///
    /// The first record of a file repeats the network with the time of the file. It can precede the record of the change,
    /// which contains the earlier and exact time. This time then replaces the time of the file.
    /// </summary>
    public (Connection Connection, IReadOnlyList<RecorderEvent> Events) PutNetwork(NetworkRecord record)
    {
        if (record.Network == Network)
        {
            Connection unchanged = this with
            {
                NetworkSinceUnixSeconds = Math.Min(NetworkSinceUnixSeconds!.Value, (long)record.UnixSeconds),
                NetworkChangedAtUnixSeconds = Earlier(NetworkChangedAtUnixSeconds, record.UnixSeconds),
            };

            return (unchanged, []);
        }

        Connection changed = this with
        {
            Network = record.Network,
            NetworkSinceUnixSeconds = (long)record.UnixSeconds,
            TimesWithoutNetwork = ChangeTimes(record),
        };

        if (!record.Network.IsConnected)
        {
            return (changed, []);
        }

        RecorderEvent? networkEvent = ConnectionEvents.OfNetworks(ConnectedNetwork, record.Network);

        changed = changed with
        {
            ConnectedNetwork = record.Network,
            NetworkChangedAtUnixSeconds =
                networkEvent is null ? NetworkChangedAtUnixSeconds : record.UnixSeconds,
        };

        return (changed, At(networkEvent, (long)record.UnixSeconds));
    }

    /// <summary>
    /// Applies the link of a minute. A change of the access point is expected after a change of the network. Therefore,
    /// the link does not cause an event if the network has changed since the start of the previous minute.
    /// </summary>
    public (Connection Connection, IReadOnlyList<RecorderEvent> Events) PutMinute(MinuteRecord minute)
    {
        // The comparison is false if the network has not changed.
        bool isLinkCompared =
            LatestMinute is not null && !(NetworkChangedAtUnixSeconds >= LatestMinute.StartUnixSeconds);

        RecorderEvent? linkEvent = isLinkCompared ? ConnectionEvents.OfLinks(LatestMinute!.Link, minute.Link) : null;

        Connection changed = this with
        {
            LatestMinute = minute,
            TimesWithoutNetwork = [.. TimesAfter(minute.StartUnixSeconds)],
        };

        return (changed, At(linkEvent, minute.EndUnixSeconds));
    }

    /// <summary>
    /// Applies a correction that set the clock back. The following minutes repeat a period that was already measured.
    /// Therefore, the stored periods without a network are cut off at the new time, and the new time replaces each
    /// later time of the network and of the latest minute.
    /// </summary>
    public Connection SetClockBack(ClockSetBackRecord record)
    {
        double to = record.ToUnixSeconds;

        return this with
        {
            LatestMinute = LatestMinute is null
                ? null
                : LatestMinute with { StartUnixSeconds = Math.Min(LatestMinute.StartUnixSeconds, (long)to) },
            NetworkSinceUnixSeconds =
                NetworkSinceUnixSeconds is { } since ? Math.Min(since, (long)to) : null,
            NetworkChangedAtUnixSeconds = Earlier(NetworkChangedAtUnixSeconds, to),
            TimesWithoutNetwork =
            [
                .. TimesWithoutNetwork
                    .Where(time => time.EndedAt is null || time.StartedAt < to)
                    .Select(time => new TimeWithoutNetwork(Math.Min(time.StartedAt, to), Earlier(time.EndedAt, to))),
            ],
        };
    }

    /// <summary>Returns true if the computer was without a network during any part of the minute.</summary>
    public bool WasWithoutNetworkIn(MinuteRecord minute)
    {
        return TimesAfter(minute.StartUnixSeconds).Any(time => time.StartedAt < minute.EndUnixSeconds);
    }

    private ImmutableList<TimeWithoutNetwork> ChangeTimes(NetworkRecord record)
    {
        bool isWithoutNetwork = TimesWithoutNetwork is [{ EndedAt: null }, ..];

        if (isWithoutNetwork && record.Network.IsConnected)
        {
            return TimesWithoutNetwork.SetItem(0, TimesWithoutNetwork[0] with { EndedAt = record.UnixSeconds });
        }

        return isWithoutNetwork || record.Network.IsConnected
            ? TimesWithoutNetwork
            : TimesWithoutNetwork.Insert(
                0, new TimeWithoutNetwork(record.UnixSeconds - LongestNoticeSeconds, EndedAt: null));
    }

    // Returns the periods without a network that ended after the given time or have not ended.
    private IEnumerable<TimeWithoutNetwork> TimesAfter(double unixSeconds)
    {
        return TimesWithoutNetwork.Where(time => time.EndedAt is null || time.EndedAt > unixSeconds);
    }

    private static double? Earlier(double? time, double other)
    {
        return time is { } known ? Math.Min(known, other) : null;
    }

    private static IReadOnlyList<RecorderEvent> At(RecorderEvent? recorderEvent, long unixSeconds)
    {
        return recorderEvent is null ? [] : [recorderEvent with { OccurredAtUnixSeconds = unixSeconds }];
    }
}
