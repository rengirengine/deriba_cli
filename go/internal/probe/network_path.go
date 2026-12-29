package probe

// This file describes how packets to the internet leave the computer: the network interface, the source
// address and the gateway. This path changes when a laptop connects to another Wi-Fi network or when a VPN
// starts. A sampling reports each change, because round-trip times before and after it are not comparable.

import (
	"fmt"
	"net"
	"net/netip"
	"strings"

	"deriba/internal/sampler"
)

// outgoingPath describes how packets to an address leave the computer.
type outgoingPath struct {
	sourceAddress netip.Addr
	// interfaceName is the interface with sourceAddress, such as en0. It is empty if the interface is unknown.
	interfaceName string
	// isPointToPoint is true for point-to-point links, such as the tunnels of VPNs.
	isPointToPoint bool
}

func systemInternetPath(ipVersion int) outgoingPath {
	return pathTo(routeCheckAddresses[ipVersion])
}

// pathTo returns the path that the system selects for packets to the address, or a zero value if there is no
// route. It does not send a packet (see sourceAddressTo).
func pathTo(address netip.Addr) outgoingPath {
	source, hasRoute := sourceAddressTo(address)
	if !hasRoute || !source.IsValid() {
		return outgoingPath{}
	}
	path := outgoingPath{sourceAddress: source.WithZone("")}
	path.interfaceName, path.isPointToPoint = interfaceWithAddress(path.sourceAddress)
	return path
}

// interfaceWithAddress returns the name of the interface that has the address and true if it is a
// point-to-point link. The name is empty if no interface has the address or if the interfaces cannot be read.
func interfaceWithAddress(address netip.Addr) (string, bool) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", false
	}
	for _, networkInterface := range interfaces {
		interfaceAddresses, err := networkInterface.Addrs()
		if err != nil {
			continue
		}
		for _, interfaceAddress := range interfaceAddresses {
			network, isNetwork := interfaceAddress.(*net.IPNet)
			if !isNetwork {
				continue
			}
			candidate, isValid := netip.AddrFromSlice(network.IP)
			if isValid && candidate.Unmap() == address {
				return networkInterface.Name, networkInterface.Flags&net.FlagPointToPoint != 0
			}
		}
	}
	return "", false
}

// describeConnection returns the same description as DescribeNetwork, but without the NAT64 prefix. Tests
// replace it. It does not use newNetworkFacts, because the tests that replace that function count the route
// checks of their measurements.
var describeConnection = func() NetworkDescription {
	return systemNetworkFacts().describeRoutes()
}

func (network *networkFacts) describeRoutes() NetworkDescription {
	network.findRoutes()
	description := NetworkDescription{
		IPv4: network.describeIPVersion(4, network.hasIPv4Route || network.hasCLAT),
		IPv6: network.describeIPVersion(6, network.hasIPv6Route),
	}
	description.IPv4.ThroughCLAT = network.hasCLAT
	return description
}

// Summary describes the internet connection in one line, such as "IPv4 through en0 from 192.168.1.23 with the
// gateway 192.168.1.1; IPv6 through en0 with the gateway fe80::1%en0". A sampling compares these lines to
// detect a change of the connection.
//
// The line contains the IPv4 source address, because many networks have the same gateway address 192.168.1.1.
// It does not contain the IPv6 source address, because operating systems replace temporary IPv6 addresses
// regularly on the same connection.
func (description NetworkDescription) Summary() string {
	var parts []string
	if description.IPv4.ReachesInternet {
		parts = append(parts, description.IPv4.summary(4))
	}
	if description.IPv6.ReachesInternet {
		parts = append(parts, description.IPv6.summary(6))
	}
	if len(parts) == 0 {
		return sampler.DescriptionWithoutRoute
	}
	return strings.Join(parts, "; ")
}

func (description IPVersionDescription) summary(ipVersion int) string {
	if description.ThroughCLAT {
		return fmt.Sprintf("IPv%d through the CLAT of macOS", ipVersion)
	}
	text := fmt.Sprintf("IPv%d", ipVersion)
	switch {
	case description.InterfaceName != "" && description.IsPointToPoint:
		text += " through the point-to-point interface " + description.InterfaceName
	case description.InterfaceName != "":
		text += " through " + description.InterfaceName
	}
	if ipVersion == 4 && description.SourceAddress.IsValid() {
		text += " from " + description.SourceAddress.String()
	}
	switch {
	case description.Gateway.IP == nil:
	case description.IsPointToPoint:
		// The gateway is the router of the local network. Packets to the internet are sent through the tunnel
		// instead.
		text += fmt.Sprintf(" (the local gateway is %s)", description.Gateway.String())
	default:
		text += " with the gateway " + description.Gateway.String()
	}
	return text
}

// PointToPointInterfaces returns the names of the point-to-point interfaces through which packets to the
// internet leave the computer, such as the tunnel of a VPN, without duplicates.
func (description NetworkDescription) PointToPointInterfaces() []string {
	var names []string
	for _, ipVersion := range []IPVersionDescription{description.IPv4, description.IPv6} {
		if !ipVersion.ReachesInternet || !ipVersion.IsPointToPoint || ipVersion.InterfaceName == "" {
			continue
		}
		if len(names) == 0 || names[0] != ipVersion.InterfaceName {
			names = append(names, ipVersion.InterfaceName)
		}
	}
	return names
}
