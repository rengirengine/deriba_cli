package probe

// macOS 15 and later block the traffic of an app to the local network until the user allows it. This also
// applies to the programs of a launchd agent, such as the daemon that `deriba service install` registers.
// Blocked sends fail with EHOSTUNREACH ("no route to host"), the error of a missing route.

import (
	"errors"
	"net"
	"syscall"
)

const localNetworkHint = "macOS 15 and later also report this error if you have not allowed the program to access the local network. " +
	"Open System Settings, select Privacy & Security and then Local Network, and allow the program"

// localNetworkBehindTunnelHint is used while packets to the internet leave through a tunnel. A VPN can also
// block traffic to the local network. macOS then returns the same error, which the permission does not
// resolve.
const localNetworkBehindTunnelHint = localNetworkHint + ". A VPN that blocks the local network causes the same error"

// mayLackLocalNetworkPermission returns true for EHOSTUNREACH errors on macOS whose destination is in the
// local network. macOS returns them if the program does not have the permission for the local network.
func mayLackLocalNetworkPermission(operatingSystem string, err error) bool {
	if operatingSystem != "darwin" || !errors.Is(err, syscall.EHOSTUNREACH) {
		return false
	}
	var operationError *net.OpError
	if !errors.As(err, &operationError) {
		return false
	}
	destination := ipAddressOf(operationError.Addr).IP
	return destination != nil && isOnLocalNetwork(destination)
}

// isOnLocalNetwork uses the definition of the local network in Apple's TN3179. It consists of the IP networks
// of the interfaces that can broadcast, such as Wi-Fi and Ethernet, but not of VPN tunnels or cellular
// interfaces. Link-local, multicast and broadcast addresses also belong to it.
//
// Whether an address is private or public is irrelevant. A private address behind a VPN is not in the local
// network, but a public address on the Wi-Fi network is.
func isOnLocalNetwork(destination net.IP) bool {
	if destination.IsLinkLocalUnicast() || destination.IsMulticast() || destination.Equal(net.IPv4bcast) {
		return true
	}
	for _, network := range localNetworks() {
		if network.Contains(destination) {
			return true
		}
	}
	return false
}

// localNetworks returns the IP networks of the interfaces that are up and can broadcast. It ignores the
// loopback interface and point-to-point links. Tests replace it.
var localNetworks = func() []*net.IPNet {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var networks []*net.IPNet
	for _, networkInterface := range interfaces {
		flags := networkInterface.Flags
		if flags&net.FlagUp == 0 || flags&net.FlagBroadcast == 0 || flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addresses, err := networkInterface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if network, isNetwork := address.(*net.IPNet); isNetwork {
				networks = append(networks, network)
			}
		}
	}
	return networks
}

// ipAddressOf returns the IP address and the zone of a *net.IPAddr, *net.UDPAddr or *net.TCPAddr. The result
// for other addresses does not contain an IP address.
func ipAddressOf(address net.Addr) net.IPAddr {
	switch typedAddress := address.(type) {
	case *net.IPAddr:
		return *typedAddress
	case *net.UDPAddr:
		return net.IPAddr{IP: typedAddress.IP, Zone: typedAddress.Zone}
	case *net.TCPAddr:
		return net.IPAddr{IP: typedAddress.IP, Zone: typedAddress.Zone}
	}
	return net.IPAddr{}
}
