using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Measuring;

[TestClass]
public sealed class ConnectionTests
{
    private static readonly Network Home = Network("IPv4 through en0 from 192.0.2.23 with the gateway 192.0.2.1");

    private static readonly Network Office =
        Network("IPv4 through en0 from 198.51.100.7 with the gateway 198.51.100.1");

    // The first record of each hourly file repeats the network.
    [TestMethod]
    public void A_repeated_network_keeps_the_time_since_which_the_computer_uses_it()
    {
        (Connection connection, List<RecorderEvent> events) =
            Put(new Connection(), NetworkRecord(100.7, Home), NetworkRecord(3700.2, Home));

        Assert.IsEmpty(events);
        Assert.AreEqual(Home, connection.Network);
        Assert.AreEqual(100, connection.NetworkSinceUnixSeconds);
    }

    [TestMethod]
    public void A_network_that_returns_after_a_moment_without_a_route_does_not_have_an_event()
    {
        Network disconnected = Network("without a route to the internet") with { IsConnected = false };

        (Connection connection, List<RecorderEvent> events) =
            Put(new Connection(), NetworkRecord(100, Home), NetworkRecord(200.9, disconnected));

        Assert.IsEmpty(events);
        Assert.AreEqual(disconnected, connection.Network);
        Assert.AreEqual(200, connection.NetworkSinceUnixSeconds);

        (Connection returned, events) = Put(connection, NetworkRecord(210, Home));
        Assert.IsEmpty(events);
        Assert.AreEqual(Home, returned.Network);
        Assert.AreEqual(210, returned.NetworkSinceUnixSeconds);

        (_, events) = Put(connection, NetworkRecord(210.5, Office));
        RecorderEvent changed = Assert.ContainsSingle(events);
        Assert.AreEqual("network_changed", changed.Kind);
        Assert.AreEqual(210, changed.OccurredAtUnixSeconds);
    }

    [TestMethod]
    public void A_change_of_the_link_has_an_event_at_the_end_of_the_minute()
    {
        MinuteRecord last = MinuteOnChannel(4, 36);

        (Connection connection, List<RecorderEvent> events) = Put(
            new Connection(),
            MinuteOnChannel(0, 36),
            MinuteOnChannel(1, 44),
            MinuteOnChannel(2, 44),
            Minute(3, TargetMinute("A", 0)),
            last);

        RecorderEvent changed = Assert.ContainsSingle(events);
        Assert.AreEqual("wifi_channel_changed", changed.Kind);
        Assert.AreEqual(MinuteStart(2), changed.OccurredAtUnixSeconds);
        Assert.AreEqual(last, connection.LatestMinute);
    }

    // The change of the network already explains the different channel.
    [TestMethod]
    public void A_change_of_the_network_hides_the_change_of_the_link_in_the_same_minutes()
    {
        (Connection connection, _) = Put(new Connection(), NetworkRecord(MinuteStart(0), Home));

        foreach (long changedAt in new[] { MinuteStart(1) + 5, MinuteStart(2) + 5 })
        {
            (_, List<RecorderEvent> events) = Put(
                connection, MinuteOnChannel(1, 36), NetworkRecord(changedAt, Office), MinuteOnChannel(2, 44));

            RecorderEvent changed = Assert.ContainsSingle(events);
            Assert.AreEqual("network_changed", changed.Kind);
            Assert.AreEqual(changedAt, changed.OccurredAtUnixSeconds);
        }

        (_, List<RecorderEvent> separateEvents) = Put(
            connection,
            NetworkRecord(MinuteStart(1) - 5, Office),
            MinuteOnChannel(1, 36),
            MinuteOnChannel(2, 44));

        Assert.AreSequenceEqual(["network_changed", "wifi_channel_changed"], KindsOf(separateEvents));
    }

    // The worker records a change a few seconds later. If a log file begins during this time, the first record of the
    // file already contains the network, and the record with the time of the change follows.
    [TestMethod]
    public void A_file_that_begins_before_the_record_of_a_change_does_not_delay_the_change()
    {
        (Connection connection, _) = Put(new Connection(), NetworkRecord(MinuteStart(0), Home));

        (connection, List<RecorderEvent> events) = Put(
            connection, NetworkRecord(MinuteStart(10), Office), NetworkRecord(MinuteStart(10) - 2, Office));

        Assert.AreSequenceEqual(["network_changed"], KindsOf(events));
        Assert.AreEqual(MinuteStart(10) - 2, connection.NetworkSinceUnixSeconds);

        // The first record of the next file repeats the unchanged network.
        (connection, events) = Put(connection, NetworkRecord(MinuteStart(70), Office));
        Assert.IsEmpty(events);
        Assert.AreEqual(MinuteStart(10) - 2, connection.NetworkSinceUnixSeconds);
    }

    // The clock was fast when the computer changed to the network of the office.
    [TestMethod]
    public void A_clock_that_was_set_back_does_not_hide_the_later_changes_of_the_link()
    {
        (Connection connection, List<RecorderEvent> events) = Put(
            new Connection(), NetworkRecord(MinuteStart(0), Home), NetworkRecord(MinuteStart(120), Office));

        Assert.AreSequenceEqual(["network_changed"], KindsOf(events));
        connection = connection.SetClockBack(ClockSetBack(MinuteStart(10) + 0.5));
        Assert.AreEqual(MinuteStart(10), connection.NetworkSinceUnixSeconds);

        (_, events) = Put(connection, MinuteOnChannel(11, 36), MinuteOnChannel(12, 44));
        Assert.AreSequenceEqual(["wifi_channel_changed"], KindsOf(events));
    }

    // The minute before the correction still contains the link to the network at home.
    [TestMethod]
    public void A_clock_that_was_set_back_does_not_invent_a_change_of_the_link()
    {
        (Connection connection, List<RecorderEvent> events) = Put(
            new Connection(),
            NetworkRecord(MinuteStart(0), Home),
            MinuteOnChannel(119, 36),
            NetworkRecord(MinuteStart(120) + 30, Office),
            MinuteOnChannel(120, 36));

        Assert.AreSequenceEqual(["network_changed"], KindsOf(events));
        connection = connection.SetClockBack(ClockSetBack(MinuteStart(10) + 0.5));

        (connection, events) = Put(connection, MinuteOnChannel(10, 44), MinuteOnChannel(11, 44));
        Assert.IsEmpty(events);

        (_, events) = Put(connection, MinuteOnChannel(12, 48));
        Assert.AreSequenceEqual(["wifi_channel_changed"], KindsOf(events));
    }

    [TestMethod]
    public void A_clock_that_was_set_back_does_not_invent_a_change_of_the_network()
    {
        Connection connection = new Connection().SetClockBack(ClockSetBack(MinuteStart(10)));
        Assert.IsNull(connection.Network);
        Assert.IsNull(connection.NetworkSinceUnixSeconds);
        Assert.IsNull(connection.LatestMinute);
        Assert.IsFalse(connection.WasWithoutNetworkIn(Minute(10)));

        (_, List<RecorderEvent> events) = Put(connection, NetworkRecord(MinuteStart(10) + 1, Office));
        Assert.IsEmpty(events);
    }

    /// <summary>Applies the records and returns the connection and all events.</summary>
    private static (Connection Connection, List<RecorderEvent> Events) Put(
        Connection connection, params WorkerRecord[] records)
    {
        List<RecorderEvent> events = [];

        foreach (WorkerRecord record in records)
        {
            (connection, IReadOnlyList<RecorderEvent> newEvents) = record is NetworkRecord network
                ? connection.PutNetwork(network)
                : connection.PutMinute((MinuteRecord)record);

            events.AddRange(newEvents);
        }

        return (connection, events);
    }

    private static IEnumerable<string> KindsOf(IEnumerable<RecorderEvent> events)
    {
        return events.Select(recorderEvent => recorderEvent.Kind);
    }

    private static MinuteRecord MinuteOnChannel(int index, int channel)
    {
        Link link = Link() with { Wifi = Wifi() with { Channel = channel } };
        return Minute(index, TargetMinute("A", 0)) with { Link = link };
    }

    private static ClockSetBackRecord ClockSetBack(double toUnixSeconds)
    {
        return new ClockSetBackRecord { RecordNumber = 0, ToUnixSeconds = toUnixSeconds };
    }
}
