package probe

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
)

// The function looks up IPv4 first. If both lookups fail, the error is that of the IPv4 lookup, except on an
// IPv6-only network.
func TestLookupEitherVersionOrder(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		network   *networkFacts
		wantError int
	}{
		{"only over IPv6", fakeNetwork(false, true, "", nil), 6},
		{"dual stack", fakeNetwork(true, true, "", nil), 4},
	} {
		var versions []int
		useGateways(t, func(ipVersion int) (net.IPAddr, error) {
			versions = append(versions, ipVersion)
			return net.IPAddr{}, fmt.Errorf("lookup of IPv%d failed", ipVersion)
		})
		_, err := testCase.network.lookupEitherVersion(context.Background(), GatewayHost)
		if len(versions) != 2 || versions[0] != 4 || versions[1] != 6 {
			t.Fatalf("%s: looked up the IP versions %v, want [4 6]", testCase.name, versions)
		}
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("IPv%d failed", testCase.wantError)) {
			t.Fatalf("%s: error %v, want the error of the IPv%d lookup", testCase.name, err, testCase.wantError)
		}
	}
}

// On an IPv6-only network, the IPv4 address of a host is used only if it has its own route, such as 127.0.0.1
// for localhost. Otherwise, the DNS64 address is used.
func TestLookupEitherVersionOnANetworkWithIPv6Alone(t *testing.T) {
	addresses := map[string][]net.IPAddr{
		"localhost":    {{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("::1")}},
		"printer.lan":  {{IP: net.ParseIP("192.168.1.20")}},
		"www.example":  {{IP: net.ParseIP("192.0.2.80")}, {IP: net.ParseIP("64:ff9b::c000:250")}},
		"ipv4.example": {{IP: net.ParseIP("192.0.2.81")}},
	}
	lookupAddresses := func(_ context.Context, host string) ([]net.IPAddr, error) {
		return addresses[host], nil
	}
	network := fakeNetwork(false, true, "", nil)
	network.lookupAddresses = lookupAddresses
	for host, want := range map[string]string{
		"localhost":   "127.0.0.1",
		"printer.lan": "192.168.1.20",
		"www.example": "64:ff9b::c000:250",
	} {
		address, err := network.lookupEitherVersion(context.Background(), host)
		if err != nil || address.String() != want {
			t.Errorf("%s: got %v, %v, want %s", host, address.String(), err, want)
		}
	}
	_, err := network.lookupEitherVersion(context.Background(), "ipv4.example")
	if err == nil || !strings.Contains(err.Error(), "does not have an IPv6 address") {
		t.Errorf("ipv4.example: got %v, want the error of the IPv6 lookup", err)
	}
	if notes := network.notes(); len(notes) != 0 {
		t.Errorf("notes %q", notes)
	}
	// The CLAT of macOS reaches the IPv4 address of a host without a DNS64 address.
	network = fakeNetworkWithCLAT("")
	network.lookupAddresses = lookupAddresses
	address, err := network.lookupEitherVersion(context.Background(), "ipv4.example")
	if err != nil || address.String() != "192.0.2.81" {
		t.Errorf("ipv4.example with the CLAT: got %v, %v, want 192.0.2.81", address.String(), err)
	}
	if notes := strings.Join(network.notes(), " "); !strings.Contains(notes, "through the CLAT of macOS") {
		t.Errorf("notes %q do not mention the CLAT", notes)
	}
}

func TestLookupEitherVersionTranslatesIPv4Addresses(t *testing.T) {
	ipv6Alone := fakeNetwork(false, true, "64:ff9b::/96", nil)
	dualStack := fakeNetwork(true, true, "64:ff9b::/96", nil)
	for _, testCase := range []struct {
		name    string
		network *networkFacts
		host    string
		want    string
	}{
		{"only over IPv6", ipv6Alone, "1.1.1.1", "64:ff9b::101:101"},
		{"only over IPv6", ipv6Alone, "192.168.1.20", "192.168.1.20"},
		{"only over IPv6", ipv6Alone, "2001:db8::1", "2001:db8::1"},
		{"dual stack", dualStack, "1.1.1.1", "1.1.1.1"},
		{"dual stack", dualStack, "fe80::1%en0", "fe80::1%en0"},
	} {
		address, err := testCase.network.lookupEitherVersion(context.Background(), testCase.host)
		if err != nil || address.String() != testCase.want {
			t.Errorf("%s, %s: got %v, %v, want %s", testCase.name, testCase.host, address.String(), err, testCase.want)
		}
	}
}

// The order of the addresses from the resolver must be respected.
func TestFirstAddressOfVersion(t *testing.T) {
	addresses := []net.IPAddr{{IP: net.ParseIP("2001:db8::1")}, {IP: net.ParseIP("192.0.2.1")}, {IP: net.ParseIP("192.0.2.2")}}
	for ipVersion, want := range map[int]string{4: "192.0.2.1", 6: "2001:db8::1"} {
		address, isFound := firstAddressOfVersion(addresses, ipVersion)
		if !isFound || address.String() != want {
			t.Errorf("IP version %d: got %v, %v, want %s", ipVersion, address.String(), isFound, want)
		}
	}
	if address, isFound := firstAddressOfVersion(addresses[1:], 6); isFound {
		t.Errorf("found the IPv6 address %v among IPv4 addresses", address.String())
	}
}

// The error must explain why the network cannot translate the IPv4 address. The function must not return the
// IPv4 address, because the computer does not have a route to it.
func TestLookupEitherVersionKeepsTheErrorOfATranslation(t *testing.T) {
	for _, testCase := range []struct {
		prefix string
		host   string
		want   string
	}{
		{"", "1.1.1.1", "does not translate IPv4 addresses"},
		{"64:ff9b::/96", "10.0.0.1", "cannot translate this address"},
	} {
		network := fakeNetwork(false, true, testCase.prefix, nil)
		_, err := network.lookupEitherVersion(context.Background(), testCase.host)
		if err == nil || !strings.Contains(err.Error(), "only over IPv6") || !strings.Contains(err.Error(), testCase.want) {
			t.Fatalf("%s with the prefix %q: got %v, want the error of the translation", testCase.host, testCase.prefix, err)
		}
	}
}

// The host is resolved for IPv4 and then for IPv6. The first lookup must be reused, because two lookups could
// take twice hostResolutionTimeout.
func TestLookupEitherVersionAsksTheResolverOnce(t *testing.T) {
	network := fakeNetwork(false, true, loopbackPrefix, nil)
	lookups := map[string]int{}
	network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		lookups[host]++
		if host == "slow.example" {
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.10")}, {IP: net.ParseIP("2001:db8::10")}}, nil
	}
	address, err := network.lookupEitherVersion(context.Background(), "dual.example")
	if err != nil || address.String() != "2001:db8::10" {
		t.Fatalf("dual.example resolved to %v, %v, want 2001:db8::10", address, err)
	}
	_, err = network.lookupEitherVersion(context.Background(), "slow.example")
	if err == nil || !strings.Contains(err.Error(), "i/o timeout") {
		t.Fatalf("slow.example: got %v, want the error of the resolver", err)
	}
	if lookups["dual.example"] != 1 || lookups["slow.example"] != 1 {
		t.Fatalf("lookups %v, want one per name", lookups)
	}
}

// Probes with ipversion = auto accept hosts that have only IPv6 addresses on every network, and prefer IPv4
// on a network with IPv4. Probes with ipversion = 4 reject hosts without an IPv4 address.
func TestTargetLookupOnANetworkWithIPv4(t *testing.T) {
	network := fakeNetwork(true, true, "", nil)
	network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		addresses := []net.IPAddr{{IP: net.ParseIP("2001:db8::10")}}
		if host == "dual.example" {
			addresses = append(addresses, net.IPAddr{IP: net.ParseIP("192.0.2.10")})
		}
		return addresses, nil
	}
	for _, testCase := range []struct {
		host           string
		followsNetwork bool
		want           string // empty for a host that the probe rejects
	}{
		{"2001:db8::1", true, "2001:db8::1"},
		{"ipv6.example", true, "2001:db8::10"},
		{"dual.example", true, "192.0.2.10"},
		{"2001:db8::1", false, ""},
		{"ipv6.example", false, ""},
		{"dual.example", false, "192.0.2.10"},
	} {
		target := &samplingTarget{
			lookupHost: testCase.host,
			echo:       &echoSettings{ipVersion: 4, followsNetwork: testCase.followsNetwork},
		}
		address, err := target.lookUp(context.Background(), network)
		isRefused := err != nil
		if isRefused != (testCase.want == "") || address.String() != testCase.want {
			t.Errorf("%s, ipversion = auto %v: got %q, %v, want %q", testCase.host, testCase.followsNetwork, address.String(), err, testCase.want)
		}
	}
}
