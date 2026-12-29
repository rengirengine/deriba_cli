package probe

// The kernel lists the default route that it uses before the other default routes, in the same order as
// netstat -r.

import (
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/net/route"
)

// routeFlagInterfaceScope is RTF_IFSCOPE of macOS. Only sockets that are bound to the interface use such a
// route.
const routeFlagInterfaceScope = 0x1000000

// gatewayFromRoutingTable returns a zero net.IPAddr if the computer does not have a default gateway.
func gatewayFromRoutingTable(ipVersion int) (net.IPAddr, error) {
	addressFamily := syscall.AF_INET
	if ipVersion == 6 {
		addressFamily = syscall.AF_INET6
	} else if ipVersion != 4 {
		return net.IPAddr{}, errUnsupportedIPVersion
	}
	table, err := route.FetchRIB(addressFamily, route.RIBTypeRoute, 0)
	if err != nil {
		return net.IPAddr{}, err
	}
	messages, err := route.ParseRIB(route.RIBTypeRoute, table)
	if err != nil {
		return net.IPAddr{}, err
	}
	return usableGateway(messages, ipVersion)
}

// usableGateway returns the gateway from selectGateway, or ErrGatewayOfCLAT for the IPv4 gateway of the CLAT
// (see clatPrefix). It does not try the later default routes, because the system uses them only for sockets
// that are bound to an interface.
func usableGateway(messages []route.Message, ipVersion int) (net.IPAddr, error) {
	gateway := selectGateway(messages, ipVersion)
	if ipVersion != 4 || gateway.IP == nil {
		return gateway, nil
	}
	address, isValid := netip.AddrFromSlice(gateway.IP)
	if isValid && clatPrefix.Contains(address.Unmap()) {
		return net.IPAddr{}, ErrGatewayOfCLAT
	}
	return gateway, nil
}

// isTunnelInterface is a variable so that tests can replace it.
var isTunnelInterface = isPointToPointInterface

func isPointToPointInterface(interfaceIndex int) bool {
	networkInterface, err := net.InterfaceByIndex(interfaceIndex)
	return err == nil && networkInterface.Flags&net.FlagPointToPoint != 0
}

type defaultRoute struct {
	// gateway is nil if the gateway of the route is an interface instead of an address, as in most routes into
	// VPN tunnels.
	gateway        net.IP
	gatewayZoneID  int
	interfaceIndex int
	isScoped       bool
}

// selectGateway returns the gateway of the default route, or a zero net.IPAddr if there is none.
//
// For IPv4, it selects the first default route whose gateway is an address. This excludes routes into a VPN
// tunnel, whose gateway is an interface.
//
// For IPv6, macOS adds a default route with the gateway fe80:: for each utun tunnel, for example for iCloud
// Private Relay, even on networks without IPv6. These routes are scoped to their interfaces, and fe80:: is
// not the address of a router. Therefore, routeOutsideTunnels selects the route.
func selectGateway(messages []route.Message, ipVersion int) net.IPAddr {
	defaultRoutes := findDefaultRoutes(messages, ipVersion)
	selected := firstRouteWithGateway(defaultRoutes)
	if ipVersion == 6 {
		selected = routeOutsideTunnels(defaultRoutes)
	}
	if selected == nil {
		return net.IPAddr{}
	}
	if ipVersion == 4 {
		return net.IPAddr{IP: selected.gateway}
	}
	// The kernel embeds the interface index in bytes 2 and 3 of a link-local address, and the route package
	// moves it to the zone. If the address does not contain an index, the interface of the route determines the
	// zone.
	zoneIndex := selected.gatewayZoneID
	if zoneIndex == 0 {
		zoneIndex = selected.interfaceIndex
	}
	return net.IPAddr{IP: selected.gateway, Zone: zoneOfLinkLocalGateway(selected.gateway, zoneIndex)}
}

func firstRouteWithGateway(defaultRoutes []defaultRoute) *defaultRoute {
	for index := range defaultRoutes {
		if defaultRoutes[index].gateway != nil {
			return &defaultRoutes[index]
		}
	}
	return nil
}

// routeOutsideTunnels returns the IPv6 default route whose gateway is a router, or nil if there is none. At
// least one default route must be unscoped, because the kernel uses scoped routes only for sockets that are
// bound to an interface. The function ignores the gateway fe80:: of the tunnels. It prefers interfaces that
// are not point-to-point links, and then unscoped routes. When a VPN routes IPv6 into its tunnel, the result
// therefore remains the router of the local network, as for IPv4.
func routeOutsideTunnels(defaultRoutes []defaultRoute) *defaultRoute {
	hasUnscopedRoute := false
	for _, candidate := range defaultRoutes {
		hasUnscopedRoute = hasUnscopedRoute || !candidate.isScoped
	}
	if !hasUnscopedRoute {
		return nil
	}
	var selected *defaultRoute
	selectedRank := 0
	for index := range defaultRoutes {
		candidate := &defaultRoutes[index]
		if candidate.gateway == nil || isUnspecifiedLinkLocal(candidate.gateway) {
			continue
		}
		rank := 0
		if isTunnelInterface(candidate.interfaceIndex) {
			rank += 2
		}
		if candidate.isScoped {
			rank++
		}
		if selected == nil || rank < selectedRank {
			selected, selectedRank = candidate, rank
		}
	}
	return selected
}

// findDefaultRoutes returns the default routes in the order of the messages.
func findDefaultRoutes(messages []route.Message, ipVersion int) []defaultRoute {
	var defaultRoutes []defaultRoute
	for _, message := range messages {
		routeMessage, isRoute := message.(*route.RouteMessage)
		if !isRoute || routeMessage.Flags&syscall.RTF_UP == 0 || len(routeMessage.Addrs) <= syscall.RTAX_GATEWAY {
			continue
		}
		if !isDefaultDestination(routeMessage.Addrs[syscall.RTAX_DST], ipVersion) || !hasZeroNetmask(routeMessage.Addrs) {
			continue
		}
		candidate := defaultRoute{
			interfaceIndex: routeMessage.Index,
			isScoped:       routeMessage.Flags&routeFlagInterfaceScope != 0,
		}
		switch gateway := routeMessage.Addrs[syscall.RTAX_GATEWAY].(type) {
		case *route.Inet4Addr:
			if ipVersion == 4 {
				candidate.gateway = net.IP(gateway.IP[:])
			}
		case *route.Inet6Addr:
			if ipVersion == 6 {
				candidate.gateway = net.IP(gateway.IP[:])
				candidate.gatewayZoneID = gateway.ZoneID
			}
		}
		defaultRoutes = append(defaultRoutes, candidate)
	}
	return defaultRoutes
}

// isUnspecifiedLinkLocal returns true for fe80::, which macOS uses as the gateway of its utun tunnels.
// Routers do not have this address.
func isUnspecifiedLinkLocal(address net.IP) bool {
	if address.To4() != nil || !address.IsLinkLocalUnicast() {
		return false
	}
	for _, addressByte := range address.To16()[8:] {
		if addressByte != 0 {
			return false
		}
	}
	return true
}

// isDefaultDestination returns true for the unspecified address of the IP version. The default route also
// requires a zero netmask (see hasZeroNetmask).
func isDefaultDestination(destination route.Addr, ipVersion int) bool {
	switch typedDestination := destination.(type) {
	case *route.Inet4Addr:
		return ipVersion == 4 && typedDestination.IP == [4]byte{}
	case *route.Inet6Addr:
		return ipVersion == 6 && typedDestination.IP == [16]byte{}
	}
	return false
}

// hasZeroNetmask returns true if the netmask is zero or missing. The kernel sends the netmask of the default
// route in a short form, which the route package decodes as a zero address or as nil. Routes such as
// 0.0.0.0/8 have the same destination but are not the default route.
func hasZeroNetmask(addresses []route.Addr) bool {
	if len(addresses) <= syscall.RTAX_NETMASK || addresses[syscall.RTAX_NETMASK] == nil {
		return true
	}
	switch netmask := addresses[syscall.RTAX_NETMASK].(type) {
	case *route.Inet4Addr:
		return netmask.IP == [4]byte{}
	case *route.Inet6Addr:
		return netmask.IP == [16]byte{}
	}
	// The route package decodes netmasks only as the two types above.
	return true
}
