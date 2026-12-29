package probe

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

// useNetwork simulates a network with an IPv6 route, the NAT64 prefix and optionally an IPv4 route for the
// measurements of a test. An empty prefix means that the network does not support NAT64. The result counts
// the route checks.
func useNetwork(t *testing.T, hasIPv4Route bool, prefix string) *atomic.Int64 {
	t.Helper()
	var routeChecks atomic.Int64
	original := newNetworkFacts
	t.Cleanup(func() { newNetworkFacts = original })
	newNetworkFacts = func() *networkFacts {
		return fakeNetwork(hasIPv4Route, true, prefix, &routeChecks)
	}
	return &routeChecks
}

// fakeNetwork returns a network with the given routes and NAT64 prefix. It always has routes to the loopback
// addresses and to the local network 192.168.1.0/24. It counts its route checks in routeChecks unless this is
// nil.
func fakeNetwork(hasIPv4Route bool, hasIPv6Route bool, prefix string, routeChecks *atomic.Int64) *networkFacts {
	localNetwork := netip.MustParsePrefix("192.168.1.0/24")
	return &networkFacts{
		routeTo: func(address netip.Addr) routeKind {
			if routeChecks != nil {
				routeChecks.Add(1)
			}
			switch {
			case localNetwork.Contains(address) || address.IsLoopback():
				return routeOwn
			case address.Is4() && hasIPv4Route, address.Is6() && hasIPv6Route:
				return routeOwn
			}
			return routeMissing
		},
		findNAT64Prefix: func(ctx context.Context) (netip.Prefix, error) {
			if prefix == "" {
				return netip.Prefix{}, errWithoutNAT64
			}
			return netip.MustParsePrefix(prefix), nil
		},
		lookupAddresses: lookupHostAddresses,
		internetPath:    func(int) outgoingPath { return outgoingPath{} },
	}
}

// fakeNetworkWithCLAT returns an IPv6-only network on which IPv4 addresses without their own route are
// reached through the CLAT of macOS.
func fakeNetworkWithCLAT(prefix string) *networkFacts {
	network := fakeNetwork(false, true, prefix, nil)
	routeToWithoutCLAT := network.routeTo
	network.routeTo = func(address netip.Addr) routeKind {
		route := routeToWithoutCLAT(address)
		if route == routeMissing && address.Is4() {
			return routeThroughCLAT
		}
		return route
	}
	return network
}

// loopbackPrefix is a NAT64 prefix that translates 0.0.0.1 to ::1, the IPv6 loopback address. Tests can
// therefore measure a translated address without sending packets to the internet.
const loopbackPrefix = "::/96"

func TestNetworkFactsTranslatesIPv4AddressesOnNetworksWithIPv6Alone(t *testing.T) {
	ctx := context.Background()
	network := fakeNetwork(false, true, "64:ff9b::/96", nil)
	address, err := network.resolveHost(ctx, "1.1.1.1", 6)
	if err != nil || address.String() != "64:ff9b::101:101" {
		t.Fatalf("got %v, %v, want 64:ff9b::101:101", address.String(), err)
	}
	if notes := strings.Join(network.notes(), " "); !strings.Contains(notes, "NAT64 prefix 64:ff9b::/96") {
		t.Fatalf("notes do not name the prefix: %q", notes)
	}
	// IPv6 addresses and requests for IPv4 must not be translated.
	if address, err := network.resolveHost(ctx, "2001:db8::1", 6); err != nil || address.String() != "2001:db8::1" {
		t.Fatalf("IPv6 address: got %v, %v", address.String(), err)
	}
	if address, err := network.resolveHost(ctx, "1.1.1.1", 4); err != nil || address.String() != "1.1.1.1" {
		t.Fatalf("IPv4 request: got %v, %v", address.String(), err)
	}
	_, err = network.resolveHost(ctx, "10.0.0.1", 6)
	if err == nil || !strings.Contains(err.Error(), "cannot translate") {
		t.Fatalf("private address with the well-known prefix: %v", err)
	}
}

// IPv4 addresses with their own route must not be translated, for example a printer on a network with IPv4
// but without a default route.
func TestNetworkFactsKeepsIPv4AddressesWithARoute(t *testing.T) {
	ctx := context.Background()
	network := fakeNetwork(false, true, "2001:db8:64::/96", nil)
	_, err := network.resolveHost(ctx, "192.168.1.20", 6)
	if err == nil || !strings.Contains(err.Error(), "is not an IPv6 address") {
		t.Fatalf("got %v, want an error without a translation", err)
	}
	address, err := network.lookupEitherVersion(ctx, "192.168.1.20")
	if err != nil || address.String() != "192.168.1.20" {
		t.Fatalf("TCPPing, DNS and Curl: got %v, %v, want 192.168.1.20", address.String(), err)
	}
	if notes := network.notes(); len(notes) != 0 {
		t.Fatalf("notes without a translation: %q", notes)
	}
	// Other addresses are still translated. A prefix that belongs to the network also permits private addresses.
	address, err = network.resolveHost(ctx, "10.0.0.1", 6)
	if err != nil || address.String() != "2001:db8:64::a00:1" {
		t.Fatalf("got %v, %v, want 2001:db8:64::a00:1", address.String(), err)
	}
}

func TestNetworkFactsWithoutNAT64ExplainsTheError(t *testing.T) {
	network := fakeNetwork(false, true, "", nil)
	_, err := network.resolveHost(context.Background(), "1.1.1.1", 6)
	if !errors.Is(err, errWithoutNAT64) || !strings.Contains(err.Error(), "only over IPv6") {
		t.Fatalf("got %v, want an error that explains the missing NAT64", err)
	}
	if notes := network.notes(); len(notes) != 0 {
		t.Fatalf("notes without a translation: %q", notes)
	}
}

func TestNetworkFactsWithIPv4DoesNotTranslate(t *testing.T) {
	var routeChecks atomic.Int64
	for name, network := range map[string]*networkFacts{
		"dual stack": fakeNetwork(true, true, "64:ff9b::/96", &routeChecks),
		"IPv4 alone": fakeNetwork(true, false, "64:ff9b::/96", &routeChecks),
	} {
		_, err := network.resolveHost(context.Background(), "1.1.1.1", 6)
		if err == nil || !strings.Contains(err.Error(), "is not an IPv6 address") {
			t.Fatalf("%s: got %v, want an error without a translation", name, err)
		}
	}
	routeChecks.Store(0)
	network := fakeNetwork(false, true, "", &routeChecks)
	if _, err := network.resolveHost(context.Background(), "1.1.1.1", 4); err != nil || routeChecks.Load() != 0 {
		t.Fatalf("IPv4 request: error %v, %d route checks", err, routeChecks.Load())
	}
}

func TestRouteToTheLoopbackAddress(t *testing.T) {
	if route := routeTo(netip.MustParseAddr("127.0.0.1")); route != routeOwn {
		t.Fatalf("route to 127.0.0.1: %d, want a route of its own", route)
	}
}

func TestClassifyRoute(t *testing.T) {
	address := netip.MustParseAddr
	for _, testCase := range []struct {
		operatingSystem string
		destination     string
		source          string
		hasRoute        bool
		want            routeKind
	}{
		{"linux", "198.41.0.4", "", false, routeMissing},
		{"linux", "198.41.0.4", "192.168.1.5", true, routeOwn},
		{"linux", "198.41.0.4", "169.254.7.8", true, routeMissing},
		{"linux", "169.254.1.1", "169.254.7.8", true, routeOwn},
		{"linux", "2001:503:ba3e::2:30", "fe80::1%eth0", true, routeMissing},
		{"linux", "fe80::2%eth0", "fe80::1%eth0", true, routeOwn},
		{"linux", "2001:503:ba3e::2:30", "2001:db8::5", true, routeOwn},
		{"darwin", "198.41.0.4", "192.0.0.2", true, routeThroughCLAT},
		{"darwin", "198.41.0.4", "192.168.1.5", true, routeOwn},
		{"darwin", "198.41.0.4", "169.254.7.8", true, routeMissing},
		{"linux", "198.41.0.4", "192.0.0.2", true, routeOwn},
	} {
		var source netip.Addr
		if testCase.source != "" {
			source = address(testCase.source)
		}
		got := classifyRoute(testCase.operatingSystem, address(testCase.destination), source, testCase.hasRoute)
		if got != testCase.want {
			t.Errorf("%s, %s from %q: got %d, want %d", testCase.operatingSystem, testCase.destination, testCase.source, got, testCase.want)
		}
	}
}

// The probes must treat a network with the CLAT of macOS as an IPv6-only network.
func TestNetworkFactsWithTheCLATOfMacOS(t *testing.T) {
	ctx := context.Background()
	network := fakeNetworkWithCLAT("64:ff9b::/96")
	if !network.hasIPv6Alone() {
		t.Fatal("the network with the CLAT does not have IPv6 alone")
	}
	address, err := network.resolveHost(ctx, "1.1.1.1", 6)
	if err != nil || address.String() != "64:ff9b::101:101" {
		t.Fatalf("got %v, %v, want 64:ff9b::101:101", address.String(), err)
	}
	address, err = network.lookupEitherVersion(ctx, "192.168.1.20")
	if err != nil || address.String() != "192.168.1.20" {
		t.Fatalf("an address with a route of its own: got %v, %v", address.String(), err)
	}
	// Without a NAT64 prefix, probes that accept IPv4 reach the address through the CLAT. The other probes
	// report the missing prefix.
	network = fakeNetworkWithCLAT("")
	address, err = network.lookupEitherVersion(ctx, "1.1.1.1")
	if err != nil || address.String() != "1.1.1.1" {
		t.Fatalf("TCPPing without a prefix: got %v, %v, want 1.1.1.1", address.String(), err)
	}
	_, err = network.resolveHost(ctx, "1.1.1.1", 6)
	if !errors.Is(err, errWithoutNAT64) || !strings.Contains(err.Error(), "only over IPv6") {
		t.Fatalf("IPv6 without a prefix: got %v, want the error of the missing NAT64", err)
	}
	if notes := strings.Join(network.notes(), " "); !strings.Contains(notes, "through the CLAT of macOS") {
		t.Fatalf("notes %q do not mention the CLAT", notes)
	}
}

func TestDescribeNetworkWithTheCLATOfMacOS(t *testing.T) {
	original := newNetworkFacts
	t.Cleanup(func() { newNetworkFacts = original })
	newNetworkFacts = func() *networkFacts { return fakeNetworkWithCLAT("64:ff9b::/96") }
	description := DescribeNetwork(context.Background())
	if !description.IPv4.ReachesInternet || !description.IPv4.ThroughCLAT || !description.IPv6.ReachesInternet {
		t.Fatalf("IPv4 %+v, IPv6 %+v", description.IPv4, description.IPv6)
	}
	if !description.HasIPv6Alone() || description.NAT64Prefix != netip.MustParsePrefix("64:ff9b::/96") {
		t.Fatalf("IPv6 alone %v, prefix %v, error %v", description.HasIPv6Alone(), description.NAT64Prefix, description.NAT64Error)
	}
	if description.IPv6.ThroughCLAT {
		t.Fatal("IPv6 goes through the CLAT")
	}
}
