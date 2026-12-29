package probe

// /proc/net/route lists the IPv4 routes of the main routing table, which the kernel uses for programs that do
// not select another table. The IPv6 routes are read over rtnetlink, which returns the table of each route.

import (
	"encoding/binary"
	"net"
	"os"
	"syscall"
)

// gatewayFromRoutingTable returns a zero net.IPAddr if the computer does not have a default gateway.
func gatewayFromRoutingTable(ipVersion int) (net.IPAddr, error) {
	switch ipVersion {
	case 4:
		table, err := os.ReadFile("/proc/net/route")
		if err != nil {
			return net.IPAddr{}, err
		}
		_, gateway := DefaultRouteFromProcNetRoute(string(table))
		return net.IPAddr{IP: gateway}, nil
	case 6:
		// The kernel returns the routes of all address families if IPv6 is disabled. The decoder skips them.
		messages, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_INET6)
		if err != nil {
			return net.IPAddr{}, os.NewSyscallError("netlinkrib", err)
		}
		gateway, interfaceIndex := gatewayFromNetlinkRoutes(messages, binary.NativeEndian)
		if gateway == nil {
			return net.IPAddr{}, nil
		}
		return net.IPAddr{IP: gateway, Zone: zoneOfLinkLocalGateway(gateway, interfaceIndex)}, nil
	}
	return net.IPAddr{}, errUnsupportedIPVersion
}
