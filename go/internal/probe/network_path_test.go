package probe

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"deriba/internal/sampler"
)

// The result depends on the network of this computer, so the test checks only that it is consistent.
func TestDescribeConnectionOfThisComputer(t *testing.T) {
	description := describeConnection()
	summary := description.Summary()
	t.Logf("the connection of this computer: %s", summary)
	if summary == "" {
		t.Fatal("the summary is empty")
	}
	for ipVersion, versionDescription := range map[int]IPVersionDescription{4: description.IPv4, 6: description.IPv6} {
		if !versionDescription.ReachesInternet {
			if versionDescription.InterfaceName != "" || versionDescription.SourceAddress.IsValid() {
				t.Errorf("IPv%d does not reach the internet, but it has the path %+v", ipVersion, versionDescription)
			}
			continue
		}
		if versionDescription.ThroughCLAT {
			continue
		}
		if !versionDescription.SourceAddress.IsValid() || versionDescription.InterfaceName == "" {
			t.Errorf("IPv%d reaches the internet, but its interface or its source address is unknown: %+v", ipVersion, versionDescription)
		}
	}
	if again := describeConnection().Summary(); again != summary {
		t.Errorf("two descriptions of the same connection differ:\n%s\n%s", summary, again)
	}
}

func TestInterfaceWithAddressFindsTheLoopbackInterface(t *testing.T) {
	name, isPointToPoint := interfaceWithAddress(netip.MustParseAddr("127.0.0.1"))
	if name == "" || isPointToPoint {
		t.Fatalf("interfaceWithAddress(127.0.0.1) = %q, point-to-point %v; want the loopback interface", name, isPointToPoint)
	}
	if name, _ := interfaceWithAddress(netip.MustParseAddr("192.0.2.77")); name != "" {
		t.Fatalf("interfaceWithAddress found %q for an address that the computer does not have", name)
	}
}

func TestNetworkSummary(t *testing.T) {
	wifi := IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("192.168.1.1")},
		InterfaceName:   "en0",
		SourceAddress:   netip.MustParseAddr("192.168.1.23"),
	}
	wifiIPv6 := IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("fe80::1"), Zone: "en0"},
		InterfaceName:   "en0",
		SourceAddress:   netip.MustParseAddr("2001:db8::1234"),
	}
	tunnel := IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("192.168.1.1")},
		InterfaceName:   "utun4",
		IsPointToPoint:  true,
		SourceAddress:   netip.MustParseAddr("10.2.0.2"),
	}
	cases := []struct {
		name        string
		description NetworkDescription
		want        string
	}{
		{"without a network", NetworkDescription{}, sampler.DescriptionWithoutRoute},
		{"Wi-Fi with IPv4", NetworkDescription{IPv4: wifi}, "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"},
		{"Wi-Fi with both versions", NetworkDescription{IPv4: wifi, IPv6: wifiIPv6},
			"IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1; IPv6 through en0 with the gateway fe80::1%en0"},
		{"VPN", NetworkDescription{IPv4: tunnel},
			"IPv4 through the point-to-point interface utun4 from 10.2.0.2 (the local gateway is 192.168.1.1)"},
		{"IPv6 alone with the CLAT", NetworkDescription{IPv4: IPVersionDescription{ReachesInternet: true, ThroughCLAT: true}, IPv6: wifiIPv6},
			"IPv4 through the CLAT of macOS; IPv6 through en0 with the gateway fe80::1%en0"},
		{"unknown interface and gateway", NetworkDescription{IPv4: IPVersionDescription{ReachesInternet: true}}, "IPv4"},
	}
	for _, testCase := range cases {
		if got := testCase.description.Summary(); got != testCase.want {
			t.Errorf("%s: Summary = %q, want %q", testCase.name, got, testCase.want)
		}
	}
	// A new temporary IPv6 address must not count as a change of the connection.
	rotated := wifiIPv6
	rotated.SourceAddress = netip.MustParseAddr("2001:db8::9999")
	if (NetworkDescription{IPv6: wifiIPv6}).Summary() != (NetworkDescription{IPv6: rotated}).Summary() {
		t.Error("the summary changes with the temporary IPv6 address")
	}
}

func TestPointToPointInterfaces(t *testing.T) {
	tunnel := IPVersionDescription{ReachesInternet: true, InterfaceName: "utun4", IsPointToPoint: true}
	otherTunnel := IPVersionDescription{ReachesInternet: true, InterfaceName: "utun6", IsPointToPoint: true}
	wifi := IPVersionDescription{ReachesInternet: true, InterfaceName: "en0"}
	withoutRoute := IPVersionDescription{InterfaceName: "utun9", IsPointToPoint: true}
	cases := []struct {
		description NetworkDescription
		want        string
	}{
		{NetworkDescription{IPv4: wifi, IPv6: wifi}, ""},
		{NetworkDescription{IPv4: tunnel, IPv6: wifi}, "utun4"},
		{NetworkDescription{IPv4: tunnel, IPv6: tunnel}, "utun4"},
		{NetworkDescription{IPv4: tunnel, IPv6: otherTunnel}, "utun4 utun6"},
		{NetworkDescription{IPv4: wifi, IPv6: withoutRoute}, ""},
	}
	for _, testCase := range cases {
		if got := strings.Join(testCase.description.PointToPointInterfaces(), " "); got != testCase.want {
			t.Errorf("PointToPointInterfaces of %q = %q, want %q", testCase.description.Summary(), got, testCase.want)
		}
	}
}

func TestTheNotesAboutTheConnection(t *testing.T) {
	wifi := NetworkDescription{IPv4: IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("192.168.1.1")},
		InterfaceName:   "en0",
		SourceAddress:   netip.MustParseAddr("192.168.1.23"),
	}}
	tunnel := NetworkDescription{IPv4: IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("192.168.1.1")},
		InterfaceName:   "utun4",
		IsPointToPoint:  true,
		SourceAddress:   netip.MustParseAddr("10.2.0.2"),
	}}
	const tunnelNote = "The computer sends its internet traffic through the point-to-point interface utun4, which usually belongs to a VPN. " +
		"Therefore, the round-trip times include the path to the VPN server, except for the host _gateway, which is the router of the local network."
	changeNote := func(atStart string, atEnd string) string {
		return "The results belong to two internet connections, which were " + atStart + " at the start and " + atEnd + " at the end of the measurement."
	}
	for _, testCase := range []struct {
		name    string
		address string
		atStart NetworkDescription
		atEnd   NetworkDescription
		want    []string
	}{
		{"an unchanged connection", firstAddress, wifi, wifi, nil},
		{"a tunnel", firstAddress, tunnel, tunnel, []string{tunnelNote}},
		{"a tunnel that starts", firstAddress, wifi, tunnel, []string{changeNote(wifi.Summary(), tunnel.Summary()), tunnelNote}},
		{"a connection that ends", firstAddress, wifi, NetworkDescription{}, []string{changeNote(wifi.Summary(), sampler.DescriptionWithoutRoute)}},
		{"this computer alone", "127.0.0.1", wifi, tunnel, nil},
		{"a host without an address", "", wifi, tunnel, nil},
	} {
		collector := newMeasurementCollector(requestTo("ICMP", 1, "a"))
		outcome := sampler.OutcomeAnswered
		if testCase.address == "" {
			outcome = sampler.OutcomeNotSent
		}
		collector.targets[0].add(sampler.Ping{TargetIdentifier: "a", Address: testCase.address, Outcome: outcome})
		if notes := collector.connectionNotes(testCase.atStart, testCase.atEnd); !slices.Equal(notes, testCase.want) {
			t.Errorf("%s: notes %q, want %q", testCase.name, notes, testCase.want)
		}
	}
}
