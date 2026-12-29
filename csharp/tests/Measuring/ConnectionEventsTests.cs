using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Measuring;

[TestClass]
public sealed class ConnectionEventsTests
{
    private const string Home = "IPv4 through en0 from 192.0.2.23 with the gateway 192.0.2.1";
    private const string Office = "IPv4 through en0 from 198.51.100.7 with the gateway 198.51.100.1";

    private const string Tunnel =
        "IPv4 through the point-to-point interface utun4 from 10.2.0.2 (the local gateway is 192.0.2.1)";

    [TestMethod]
    public void The_first_network_does_not_have_an_event()
    {
        Assert.IsNull(ConnectionEvents.OfNetworks(null, TunneledNetwork(Tunnel, "utun4")));
    }

    [TestMethod]
    public void The_same_connection_does_not_have_an_event()
    {
        Assert.IsNull(ConnectionEvents.OfNetworks(Network(Home), Network(Home)));
        Link link = WifiLink("aa:aa:aa:aa:aa:aa", 36);
        Assert.IsNull(ConnectionEvents.OfLinks(link, link));
        Assert.IsNull(ConnectionEvents.OfLinks(Link(), Link()));
    }

    [TestMethod]
    public void Packets_that_start_to_leave_through_a_tunnel_are_a_vpn_connected_event_in_place_of_network_changed()
    {
        RecorderEvent? connected = ConnectionEvents.OfNetworks(Network(Home), TunneledNetwork(Tunnel, "utun4"));
        Assert.IsNotNull(connected);
        Assert.AreEqual("vpn_connected", connected.Kind);

        Assert.AreEqual(
            "The computer now sends its internet traffic through the point-to-point interface utun4, which usually " +
            "belongs to a VPN. The round-trip times before and after the change are not comparable.",
            connected.Description);

        JsonAssert.AreEqual(
            new JsonObject
            {
                ["tunnel_interface_names"] = new JsonArray("utun4"),
                ["previous_network"] = Home,
                ["network"] = Tunnel,
            },
            connected.Details);
    }

    [TestMethod]
    public void Packets_that_stop_leaving_through_a_tunnel_are_a_vpn_disconnected_event()
    {
        RecorderEvent? disconnected =
            ConnectionEvents.OfNetworks(TunneledNetwork(Tunnel, "utun4", "utun5"), Network(Home));

        Assert.IsNotNull(disconnected);
        Assert.AreEqual("vpn_disconnected", disconnected.Kind);

        Assert.AreEqual(
            "The computer no longer sends its internet traffic through the point-to-point interfaces utun4 and " +
            "utun5, which usually belong to a VPN. The round-trip times before and after the change are not " +
            "comparable.",
            disconnected.Description);

        JsonAssert.AreEqual(
            new JsonObject
            {
                ["tunnel_interface_names"] = new JsonArray("utun4", "utun5"),
                ["previous_network"] = Tunnel,
                ["network"] = Home,
            },
            disconnected.Details);
    }

    // The description remains the same if only the other IP version used the tunnel.
    [TestMethod]
    public void A_vpn_event_does_not_contain_the_previous_network_if_its_description_is_the_same()
    {
        RecorderEvent? disconnected =
            ConnectionEvents.OfNetworks(TunneledNetwork(Home, "utun4"), Network(Home));

        Assert.IsNotNull(disconnected);
        Assert.AreEqual("vpn_disconnected", disconnected.Kind);

        JsonAssert.AreEqual(
            new JsonObject
            {
                ["tunnel_interface_names"] = new JsonArray("utun4"),
                ["previous_network"] = null,
                ["network"] = Home,
            },
            disconnected.Details);
    }

    [TestMethod]
    public void Another_change_of_the_way_to_the_internet_is_a_network_changed_event()
    {
        RecorderEvent? changed = ConnectionEvents.OfNetworks(Network(Home), Network(Office));
        Assert.IsNotNull(changed);
        Assert.AreEqual("network_changed", changed.Kind);

        Assert.AreEqual(
            $"The computer was previously connected to the internet over {Home} and is now connected over {Office}. " +
            "The round-trip times before and after the change are not comparable.",
            changed.Description);

        JsonAssert.AreEqual(
            new JsonObject { ["previous_network"] = Home, ["network"] = Office }, changed.Details);
    }

    [TestMethod]
    public void A_change_of_the_network_is_not_a_vpn_event_if_the_tunnel_remains_in_use()
    {
        RecorderEvent? changed =
            ConnectionEvents.OfNetworks(TunneledNetwork(Home, "utun4"), TunneledNetwork(Office, "utun4"));

        Assert.AreEqual("network_changed", changed?.Kind);
    }

    [TestMethod]
    public void A_wifi_connection_that_moves_to_another_access_point_is_a_wifi_roamed_event()
    {
        Link before = WifiLink("aa:aa:aa:aa:aa:aa", 36);
        Link after = Link() with
        {
            Wifi = Wifi() with { AccessPoint = "bb:bb:bb:bb:bb:bb", Channel = 149, SignalDbm = -61 },
        };

        RecorderEvent? roamed = ConnectionEvents.OfLinks(before, after);
        Assert.IsNotNull(roamed);
        Assert.AreEqual("wifi_roamed", roamed.Kind);

        Assert.Contains(
            "from the access point aa:aa:aa:aa:aa:aa on channel 36 " +
            "to the access point bb:bb:bb:bb:bb:bb on channel 149",
            roamed.Description);

        JsonAssert.AreEqual(
            new JsonObject
            {
                ["interface_name"] = "en0",
                ["network_name"] = null,
                ["previous_access_point"] = "aa:aa:aa:aa:aa:aa",
                ["access_point"] = "bb:bb:bb:bb:bb:bb",
                ["previous_channel"] = 36,
                ["channel"] = 149,
                ["signal_dbm"] = -61,
            },
            roamed.Details);
    }

    [TestMethod]
    [DataRow(
        "aa:aa:aa:aa:aa:aa",
        "The access point aa:aa:aa:aa:aa:aa changed the channel of the Wi-Fi connection of en0 from 36 to 44.")]
    [DataRow(
        null,
        "The channel of the Wi-Fi connection of en0 changed from 36 to 44, because the computer connected to another " +
        "access point or its access point selected another channel. The operating system does not tell the recorder " +
        "which access point the computer uses.")]
    public void A_changed_channel_is_a_wifi_channel_changed_event_when_the_access_point_is_the_same_or_unknown(
        string? accessPoint, string description)
    {
        RecorderEvent? changed = ConnectionEvents.OfLinks(WifiLink(accessPoint, 36), WifiLink(accessPoint, 44));
        Assert.IsNotNull(changed);
        Assert.AreEqual("wifi_channel_changed", changed.Kind);
        Assert.AreEqual(description, changed.Description);

        JsonAssert.AreEqual(
            new JsonObject
            {
                ["interface_name"] = "en0",
                ["network_name"] = null,
                ["previous_access_point"] = accessPoint,
                ["access_point"] = accessPoint,
                ["previous_channel"] = 36,
                ["channel"] = 44,
                ["signal_dbm"] = -52,
            },
            changed.Details);
    }

    [TestMethod]
    public void Wifi_events_need_two_readings_of_the_same_interface()
    {
        Link onFirstChannel = WifiLink(null, 36);
        Link onSecondChannel = WifiLink(null, 44);

        Assert.IsNull(ConnectionEvents.OfLinks(Link(), onSecondChannel));
        Assert.IsNull(ConnectionEvents.OfLinks(onFirstChannel, Link()));
        Assert.IsNull(ConnectionEvents.OfLinks(null, onSecondChannel));
        Assert.IsNull(ConnectionEvents.OfLinks(onFirstChannel, null));
        Assert.IsNull(ConnectionEvents.OfLinks(onFirstChannel, WifiLink(null, channel: null)));
        Assert.IsNull(ConnectionEvents.OfLinks(onFirstChannel, onSecondChannel with { InterfaceName = "en1" }));
    }

    private static Network TunneledNetwork(string description, params string[] interfaceNames)
    {
        return Network(description) with { TunnelInterfaceNames = interfaceNames };
    }

    private static Link WifiLink(string? accessPoint, int? channel)
    {
        return Link() with { Wifi = Wifi() with { AccessPoint = accessPoint, Channel = channel } };
    }
}
