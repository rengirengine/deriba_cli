package probe

// Targets with the host _gateway measure the default gateway, which is usually the Wi-Fi router. Lost pings
// to both the gateway and targets on the internet indicate a problem in the local network rather than at the
// internet provider.
//
// The routing table must be read without starting other programs, which the macOS App Sandbox prevents.

import (
	"errors"
	"fmt"
	"net"
)

// GatewayHost is the host name of the default gateway. systemd uses the same name. The address is looked up
// again after each change of the network.
const GatewayHost = "_gateway"

// DefaultGateway returns the default gateway of one IP version. It reads the routing table from
// /proc/net/route and over rtnetlink on Linux, and with the route sysctl on macOS. The IPv6 gateway usually
// has a link-local address, so the result contains the zone of its interface.
//
// VPNs often add a default route without a gateway address, which precedes the default route of the local
// network. Such routes are skipped on both systems, so that _gateway remains the router of the local network.
func DefaultGateway(ipVersion int) (net.IPAddr, error) {
	gateway, err := routingTableGateway(ipVersion)
	if errors.Is(err, ErrGatewayOfCLAT) {
		return net.IPAddr{}, fmt.Errorf("the host %s does not have an IPv4 address, because %w. Measure the host over IPv6, for example with ipversion = auto", GatewayHost, err)
	}
	if err != nil {
		return net.IPAddr{}, fmt.Errorf("cannot read the address of %s from the routing table: %w", GatewayHost, err)
	}
	if gateway.IP == nil {
		return net.IPAddr{}, fmt.Errorf("the computer does not have an IPv%d default gateway, for example because it is not connected to a network with IPv%d", ipVersion, ipVersion)
	}
	return gateway, nil
}

// routingTableGateway is a variable so that tests can replace it.
var routingTableGateway = gatewayFromRoutingTable

var errUnsupportedIPVersion = errors.New("the IP version is neither 4 nor 6")

// ErrGatewayOfCLAT is returned on macOS when the IPv4 default route leads to the CLAT (see clatPrefix).
// Packets to the gateway of the CLAT never leave the computer, so the probes cannot measure it. The IPv6
// gateway is then the router of the network.
var ErrGatewayOfCLAT = errors.New("the IPv4 default route leads to the address translation of macOS (CLAT), whose gateway 192.0.0.1 the probes cannot reach")

// zoneOfLinkLocalGateway returns the name of the interface, or its index if the name is unknown. The result
// is empty for global addresses, which do not need a zone, and if interfaceIndex is 0, because the route does
// not have an interface.
func zoneOfLinkLocalGateway(gateway net.IP, interfaceIndex int) string {
	if interfaceIndex == 0 || !gateway.IsLinkLocalUnicast() {
		return ""
	}
	networkInterface, err := net.InterfaceByIndex(interfaceIndex)
	if err != nil {
		return fmt.Sprintf("%d", interfaceIndex)
	}
	return networkInterface.Name
}
