using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Measuring;

/// <summary>
/// Compares two networks, or the Wi-Fi links of two consecutive minutes, and returns an event about the difference.
/// <list type="bullet">
/// <item><c>vpn_connected</c> and <c>vpn_disconnected</c>: the traffic to the internet starts or stops using a
/// point-to-point interface, as with a VPN.</item>
/// <item><c>network_changed</c>: any other change of the route to the internet.</item>
/// <item><c>wifi_roamed</c>: the Wi-Fi connection moved to another access point of the same network.</item>
/// <item><c>wifi_channel_changed</c>: the Wi-Fi channel changed, and the access point is the same or unknown.</item>
/// </list>
/// The charts mark these events, because round-trip times before and after them are not comparable.
/// </summary>
internal static class ConnectionEvents
{
    private const string NotComparable = "The round-trip times before and after the change are not comparable.";

    /// <summary>
    /// Returns the event of the change between two networks, or null if they do not differ. The previous network is
    /// null for the first network, which does not cause an event.
    /// </summary>
    public static RecorderEvent? OfNetworks(Network? previous, Network network)
    {
        if (previous is null)
        {
            return null;
        }

        return (previous.TunnelInterfaceNames.Count > 0, network.TunnelInterfaceNames.Count > 0) switch
        {
            (false, true) => VpnConnected(previous, network),
            (true, false) => VpnDisconnected(previous, network),
            _ => previous.Description == network.Description ? null : NetworkChanged(previous, network),
        };
    }

    /// <summary>
    /// Returns the event of the change between the links of two minutes, or null if they do not differ. A link is null
    /// if it was not read during the minute. Only Wi-Fi links of the same interface are compared.
    /// </summary>
    public static RecorderEvent? OfLinks(Link? previousLink, Link? link)
    {
        if (previousLink?.Wifi is not { } previous || link?.Wifi is not { } wifi
            || previousLink.InterfaceName != link.InterfaceName)
        {
            return null;
        }

        bool areAccessPointsKnown = previous.AccessPoint is not null && wifi.AccessPoint is not null;
        bool areChannelsKnown = previous.Channel is not null && wifi.Channel is not null;

        if (areAccessPointsKnown && previous.AccessPoint != wifi.AccessPoint)
        {
            return WifiRoamed(link.InterfaceName, previous, wifi);
        }

        return areChannelsKnown && previous.Channel != wifi.Channel
            ? WifiChannelChanged(link.InterfaceName, previous, wifi, areAccessPointsKnown)
            : null;
    }

    private static RecorderEvent VpnConnected(Network previous, Network network)
    {
        return new RecorderEvent(
            "vpn_connected",
            $"The computer now sends its internet traffic through {DescribeInterfaces(network)}. {NotComparable}",
            TunnelDetails(network.TunnelInterfaceNames, previous, network));
    }

    private static RecorderEvent VpnDisconnected(Network previous, Network network)
    {
        return new RecorderEvent(
            "vpn_disconnected",
            $"The computer no longer sends its internet traffic through {DescribeInterfaces(previous)}. " +
            NotComparable,
            TunnelDetails(previous.TunnelInterfaceNames, previous, network));
    }

    private static string DescribeInterfaces(Network network)
    {
        IReadOnlyList<string> names = network.TunnelInterfaceNames;

        return names.Count == 1
            ? $"the point-to-point interface {names[0]}, which usually belongs to a VPN"
            : $"the point-to-point interfaces {Text.JoinWithAnd(names)}, which usually belong to a VPN";
    }

    private static JsonObject TunnelDetails(IReadOnlyList<string> interfaceNames, Network previous, Network network)
    {
        return new JsonObject
        {
            ["tunnel_interface_names"] = Json.ToArray(interfaceNames),
            ["previous_network"] = previous.Description == network.Description ? null : previous.Description,
            ["network"] = network.Description,
        };
    }

    private static RecorderEvent NetworkChanged(Network previous, Network network)
    {
        return new RecorderEvent(
            "network_changed",
            $"The computer was previously connected to the internet over {previous.Description} and is now connected " +
            $"over {network.Description}. {NotComparable}",
            new JsonObject { ["previous_network"] = previous.Description, ["network"] = network.Description });
    }

    private static RecorderEvent WifiRoamed(string? interfaceName, Wifi previous, Wifi wifi)
    {
        return new RecorderEvent(
            "wifi_roamed",
            $"The Wi-Fi connection of {interfaceName} changed from the access point {previous.AccessPoint}" +
            $"{DescribeChannel(previous)} to the access point {wifi.AccessPoint}{DescribeChannel(wifi)}.",
            WifiDetails(interfaceName, previous, wifi));
    }

    private static RecorderEvent WifiChannelChanged(
        string? interfaceName, Wifi previous, Wifi wifi, bool areAccessPointsKnown)
    {
        string description = areAccessPointsKnown
            ? $"The access point {wifi.AccessPoint} changed the channel of the Wi-Fi connection of {interfaceName} " +
              $"from {previous.Channel} to {wifi.Channel}."
            : $"The channel of the Wi-Fi connection of {interfaceName} changed from {previous.Channel} to " +
              $"{wifi.Channel}, because the computer connected to another access point or its access point selected " +
              "another channel. The operating system does not tell the recorder which access point the computer uses.";

        return new RecorderEvent(
            "wifi_channel_changed", description, WifiDetails(interfaceName, previous, wifi));
    }

    private static string DescribeChannel(Wifi wifi)
    {
        return wifi.Channel is null ? "" : $" on channel {wifi.Channel}";
    }

    private static JsonObject WifiDetails(string? interfaceName, Wifi previous, Wifi wifi)
    {
        return new JsonObject
        {
            ["interface_name"] = interfaceName,
            ["network_name"] = wifi.NetworkName,
            ["previous_access_point"] = previous.AccessPoint,
            ["access_point"] = wifi.AccessPoint,
            ["previous_channel"] = previous.Channel,
            ["channel"] = wifi.Channel,
            ["signal_dbm"] = wifi.SignalDbm,
        };
    }
}
