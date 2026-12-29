package probe

import (
	"errors"
	"net"
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

// routeEntry returns a route message. The addresses are the destination, the gateway and the netmask, in the
// order of RouteMessage.Addrs.
func routeEntry(flags int, interfaceIndex int, addresses ...route.Addr) *route.RouteMessage {
	return &route.RouteMessage{Flags: flags, Index: interfaceIndex, Addrs: addresses}
}

func inet4(a, b, c, d byte) *route.Inet4Addr {
	return &route.Inet4Addr{IP: [4]byte{a, b, c, d}}
}

// inet6 returns an IPv6 address as the route package decodes it. zoneID is the interface index that the
// kernel embeds in link-local addresses.
func inet6(address string, zoneID int) *route.Inet6Addr {
	var fixed [16]byte
	copy(fixed[:], net.ParseIP(address).To16())
	return &route.Inet6Addr{IP: fixed, ZoneID: zoneID}
}

const (
	routeUp           = syscall.RTF_UP
	routeUpAndGateway = syscall.RTF_UP | syscall.RTF_GATEWAY
	routeScoped       = routeFlagInterfaceScope
)

const (
	interfaceWiFi     = 14
	interfaceEthernet = 20
	interfaceUtun0    = 18
	interfaceUtun1    = 19
	interfaceVPN      = 23
)

// useTestTunnels simulates a computer on which only the tunnels above are point-to-point interfaces.
func useTestTunnels(t *testing.T) {
	t.Helper()
	original := isTunnelInterface
	t.Cleanup(func() { isTunnelInterface = original })
	isTunnelInterface = func(interfaceIndex int) bool {
		return interfaceIndex == interfaceUtun0 || interfaceIndex == interfaceUtun1 || interfaceIndex == interfaceVPN
	}
}

// A VPN has added a default route into its tunnel, which precedes the default route of the Wi-Fi network. The
// gateway of the VPN route is the tunnel interface instead of an address.
func TestGatewayOfARoutingTableWithAVPN(t *testing.T) {
	messages := []route.Message{
		routeEntry(routeUp, interfaceVPN, inet4(0, 0, 0, 0), &route.LinkAddr{Index: interfaceVPN}, inet4(0, 0, 0, 0)),
		routeEntry(routeUpAndGateway|routeScoped, interfaceWiFi, inet4(0, 0, 0, 0), inet4(192, 168, 1, 1), inet4(0, 0, 0, 0)),
		routeEntry(routeUpAndGateway, interfaceVPN, inet4(10, 2, 0, 1), &route.LinkAddr{Index: interfaceVPN}, inet4(255, 255, 255, 255)),
		routeEntry(routeUp, 1, inet4(127, 0, 0, 0), inet4(127, 0, 0, 1), inet4(255, 0, 0, 0)),
	}
	got := selectGateway(messages, 4)
	if !got.IP.Equal(net.IPv4(192, 168, 1, 1)) || got.Zone != "" {
		t.Fatalf("got %v, want 192.168.1.1, the router of the Wi-Fi behind the VPN", got)
	}
	if got := selectGateway(messages, 6); got.IP != nil {
		t.Fatalf("got %v, want no IPv6 gateway from an IPv4 table", got)
	}
}

// The kernel lists the default route that it uses first. The second route is the scoped route of the Ethernet
// interface.
func TestGatewayIsTheFirstIPv4DefaultRoute(t *testing.T) {
	messages := []route.Message{
		routeEntry(routeUpAndGateway, interfaceWiFi, inet4(0, 0, 0, 0), inet4(192, 168, 1, 1), inet4(0, 0, 0, 0)),
		routeEntry(routeUpAndGateway|routeScoped, interfaceEthernet, inet4(0, 0, 0, 0), inet4(10, 0, 0, 1), inet4(0, 0, 0, 0)),
	}
	if got := selectGateway(messages, 4); !got.IP.Equal(net.IPv4(192, 168, 1, 1)) {
		t.Fatalf("got %v, want the gateway of the first default route", got)
	}
}

// On a network with only IPv6, the CLAT of macOS 13 and later adds an IPv4 default route through 192.0.0.1,
// which precedes the scoped default routes of the other interfaces. The probes cannot reach 192.0.0.1.
func TestGatewayOfAMacWithTheCLAT(t *testing.T) {
	ipv4Messages := []route.Message{
		routeEntry(routeUpAndGateway, interfaceWiFi, inet4(0, 0, 0, 0), inet4(192, 0, 0, 1), inet4(0, 0, 0, 0)),
		routeEntry(routeUpAndGateway|routeScoped, interfaceEthernet, inet4(0, 0, 0, 0), inet4(10, 0, 0, 1), inet4(0, 0, 0, 0)),
	}
	if got, err := usableGateway(ipv4Messages, 4); !errors.Is(err, ErrGatewayOfCLAT) || got.IP != nil {
		t.Fatalf("got %v, %v, want the error of the CLAT", got, err)
	}
	zero := inet6("::", 0)
	ipv6Messages := []route.Message{routeEntry(routeUpAndGateway, interfaceWiFi, zero, inet6("fe80::1", interfaceWiFi), zero)}
	if got, err := usableGateway(ipv6Messages, 6); err != nil || !got.IP.Equal(net.ParseIP("fe80::1")) {
		t.Fatalf("IPv6: got %v, %v, want fe80::1", got, err)
	}
}

func TestGatewaySkipsRoutesThatAreNotTheDefaultRoute(t *testing.T) {
	zero := inet4(0, 0, 0, 0)
	gateway := inet4(10, 0, 2, 2)
	cases := map[string]*route.RouteMessage{
		"a route that is down":         routeEntry(syscall.RTF_GATEWAY, 1, zero, gateway, zero),
		"a netmask of 255.0.0.0":       routeEntry(routeUpAndGateway, 1, zero, gateway, inet4(255, 0, 0, 0)),
		"a destination of 10.0.2.0":    routeEntry(routeUpAndGateway, 1, inet4(10, 0, 2, 0), gateway, zero),
		"a route without a gateway":    routeEntry(routeUp, 1, zero, nil, zero),
		"a message without addresses":  routeEntry(routeUpAndGateway, 1),
		"an IPv6 destination for IPv4": routeEntry(routeUpAndGateway, 1, inet6("::", 0), gateway, zero),
	}
	for name, message := range cases {
		if got := selectGateway([]route.Message{message}, 4); got.IP != nil {
			t.Fatalf("%s: got %v, want no gateway", name, got)
		}
	}
	if got := selectGateway(nil, 4); got.IP != nil {
		t.Fatalf("empty table: got %v, want no gateway", got)
	}
	withoutNetmask := routeEntry(routeUpAndGateway, 1, zero, gateway)
	if got := selectGateway([]route.Message{withoutNetmask}, 4); !got.IP.Equal(net.IPv4(10, 0, 2, 2)) {
		t.Fatalf("missing netmask: got %v, want 10.0.2.2", got)
	}
	// The route package decodes an empty netmask as nil.
	emptyNetmask := routeEntry(routeUpAndGateway, 1, zero, gateway, nil)
	if got := selectGateway([]route.Message{emptyNetmask}, 4); !got.IP.Equal(net.IPv4(10, 0, 2, 2)) {
		t.Fatalf("empty netmask: got %v, want 10.0.2.2", got)
	}
}

// utunRoute returns the IPv6 default route of a utun tunnel, for example of iCloud Private Relay. Its gateway
// is fe80::.
func utunRoute(interfaceIndex int) *route.RouteMessage {
	zero := inet6("::", 0)
	return routeEntry(routeUpAndGateway|routeScoped, interfaceIndex, zero, inet6("fe80::", interfaceIndex), zero)
}

// On a network without IPv6, the only IPv6 default routes of a Mac are the scoped routes of the utun tunnels.
func TestGatewayIgnoresTheTunnelsOfMacOSOnANetworkWithoutIPv6(t *testing.T) {
	useTestTunnels(t)
	messages := []route.Message{utunRoute(interfaceUtun0), utunRoute(interfaceUtun1)}
	if got := selectGateway(messages, 6); got.IP != nil {
		t.Fatalf("got %v, want no IPv6 gateway", got)
	}
	// The kernel uses scoped routes only for sockets that are bound to the interface. Therefore, a router is not
	// the gateway if every default route is scoped.
	zero := inet6("::", 0)
	scopedRouter := routeEntry(routeUpAndGateway|routeScoped, interfaceWiFi, zero, inet6("fe80::1", interfaceWiFi), zero)
	messages = append(messages, scopedRouter)
	if got := selectGateway(messages, 6); got.IP != nil {
		t.Fatalf("got %v, want no IPv6 gateway when every default route is scoped", got)
	}
}

func TestGatewayOfANetworkWithIPv6(t *testing.T) {
	useTestTunnels(t)
	zero := inet6("::", 0)
	loopback, err := net.InterfaceByIndex(1)
	if err != nil {
		t.Skipf("this computer does not have the network interface 1: %v", err)
	}
	messages := []route.Message{
		utunRoute(interfaceUtun0),
		routeEntry(routeUpAndGateway, 1, zero, inet6("fe80::1", 1), zero),
		utunRoute(interfaceUtun1),
	}
	got := selectGateway(messages, 6)
	if !got.IP.Equal(net.ParseIP("fe80::1")) || got.Zone != loopback.Name {
		t.Fatalf("got %v, want fe80::1%%%s", got, loopback.Name)
	}
	// The address does not contain the interface index, so the zone is the interface of the route.
	messages = []route.Message{routeEntry(routeUpAndGateway, 1, zero, inet6("fe80::1", 0), zero)}
	if got := selectGateway(messages, 6); got.Zone != loopback.Name {
		t.Fatalf("got %v, want the zone %s of the route's interface", got, loopback.Name)
	}
	const missingInterface = 65000
	messages = []route.Message{routeEntry(routeUpAndGateway, missingInterface, zero, inet6("fe80::1", missingInterface), zero)}
	if got := selectGateway(messages, 6); got.Zone != "65000" {
		t.Fatalf("got %v, want the zone 65000 of an interface without a name", got)
	}
	messages = []route.Message{routeEntry(routeUpAndGateway, interfaceWiFi, zero, inet6("2001:db8::1", 0), zero)}
	if got := selectGateway(messages, 6); !got.IP.Equal(net.ParseIP("2001:db8::1")) || got.Zone != "" {
		t.Fatalf("got %v, want 2001:db8::1 without a zone", got)
	}
}

// A VPN that routes IPv6 into its tunnel adds an unscoped default route, and the route of the Wi-Fi network
// becomes scoped. The gateway must remain the router of the Wi-Fi network, as with IPv4.
func TestGatewayOverIPv6IsTheLocalRouterBehindAVPN(t *testing.T) {
	useTestTunnels(t)
	zero := inet6("::", 0)
	wiFiRoute := routeEntry(routeUpAndGateway|routeScoped, interfaceWiFi, zero, inet6("fe80::1", interfaceWiFi), zero)
	cases := map[string]*route.RouteMessage{
		"the tunnel as the gateway":    routeEntry(routeUp, interfaceVPN, zero, &route.LinkAddr{Index: interfaceVPN}, zero),
		"fe80:: of the tunnel":         routeEntry(routeUpAndGateway, interfaceVPN, zero, inet6("fe80::", interfaceVPN), zero),
		"an address inside the tunnel": routeEntry(routeUpAndGateway, interfaceVPN, zero, inet6("fd00::1", 0), zero),
		"a router address in the VPN":  routeEntry(routeUpAndGateway, interfaceVPN, zero, inet6("fe80::99", interfaceVPN), zero),
		"a global address of the VPN":  routeEntry(routeUpAndGateway, interfaceVPN, zero, inet6("2001:db8:ffff::1", 0), zero),
	}
	for name, vpnRoute := range cases {
		for _, messages := range [][]route.Message{{vpnRoute, wiFiRoute}, {wiFiRoute, vpnRoute}} {
			got := selectGateway(messages, 6)
			if !got.IP.Equal(net.ParseIP("fe80::1")) {
				t.Fatalf("%s: got %v, want fe80::1, the router of the Wi-Fi", name, got)
			}
		}
	}
}

func TestIsUnspecifiedLinkLocal(t *testing.T) {
	for address, want := range map[string]bool{
		"fe80::":      true,
		"fe80::1":     false,
		"fe80::1:0:0": false,
		"::":          false,
		"2001:db8::":  false,
		"169.254.0.0": false,
		"169.254.0.1": false,
	} {
		if got := isUnspecifiedLinkLocal(net.ParseIP(address)); got != want {
			t.Fatalf("isUnspecifiedLinkLocal(%s) = %v, want %v", address, got, want)
		}
	}
}

func TestGatewayFromTheRoutingTableOfThisComputer(t *testing.T) {
	for _, ipVersion := range []int{4, 6} {
		gateway, err := gatewayFromRoutingTable(ipVersion)
		if err != nil {
			t.Fatalf("reading the IPv%d routing table: %v", ipVersion, err)
		}
		if gateway.IP == nil {
			t.Logf("this computer does not have an IPv%d default gateway", ipVersion)
			continue
		}
		if (gateway.IP.To4() != nil) != (ipVersion == 4) {
			t.Fatalf("the IPv%d gateway %v has the other IP version", ipVersion, gateway.String())
		}
		t.Logf("the IPv%d gateway is %v", ipVersion, gateway.String())
	}
	if _, err := gatewayFromRoutingTable(5); err == nil {
		t.Fatal("IP version 5 was accepted")
	}
}
