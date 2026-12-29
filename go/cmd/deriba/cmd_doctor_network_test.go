package main

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"deriba/internal/config"
	"deriba/internal/probe"
)

// networkTestConfiguration contains an ICMP probe with ipversion = auto, an ICMP probe with ipversion = 4, an
// ICMPv6 probe and a TCPPing probe, which measures over either IP version.
const networkTestConfiguration = `*** Probes ***
+ ICMP
++ FollowingICMP
ipversion = auto

++ FixedICMP
ipversion = 4

+ ICMPv6

+ TCPPing

*** Targets ***
+ A
probe = FollowingICMP
host = 192.0.2.1

+ B
probe = FixedICMP
host = 192.0.2.2

+ C
probe = ICMPv6
host = 2001:db8::1

+ D
probe = TCPPing
host = 192.0.2.4
`

func parseNetworkTestConfiguration(t *testing.T) *config.Configuration {
	t.Helper()
	configuration, err := config.Parse("test.conf", []byte(networkTestConfiguration), config.LoadOptions{DefaultDataDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return configuration
}

func requireItems(t *testing.T, section doctorSection, want ...doctorItem) {
	t.Helper()
	if len(section.items) != len(want) {
		t.Fatalf("items:\n%s\nwant:\n%s", formatItems(section.items), formatItems(want))
	}
	for index := range want {
		if section.items[index] != want[index] {
			t.Fatalf("items:\n%s\nwant:\n%s", formatItems(section.items), formatItems(want))
		}
	}
	if section.hasProblem() {
		t.Fatalf("the network section reports a problem:\n%s", formatItems(section.items))
	}
}

func formatItems(items []doctorItem) string {
	var lines []string
	for _, item := range items {
		lines = append(lines, "  ["+item.status.mark()+"] "+item.text)
	}
	return strings.Join(lines, "\n")
}

func TestDoctorNetworkWithIPv4Alone(t *testing.T) {
	network := probe.NetworkDescription{
		IPv4: probe.IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}},
	}
	requireItems(t, networkSection(network, parseNetworkTestConfiguration(t)),
		doctorItem{doctorOK, "The computer is connected to the internet over IPv4. In the configuration file, the host _gateway stands for the router 192.168.1.1."},
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv6."},
		doctorItem{doctorAbsent, "The probe ICMPv6 cannot reach servers on the internet, because it measures over IPv6, which is not available in this network."},
	)
}

func TestDoctorNetworkWithIPv6AloneAndNAT64(t *testing.T) {
	network := probe.NetworkDescription{
		IPv6:        probe.IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("fe80::1"), Zone: "en0"}},
		NAT64Prefix: netip.MustParsePrefix("64:ff9b::/96"),
	}
	requireItems(t, networkSection(network, parseNetworkTestConfiguration(t)),
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv4."},
		doctorItem{doctorOK, "The computer is connected to the internet over IPv6. In the configuration file, the host _gateway stands for the router fe80::1%en0."},
		doctorItem{doctorOK, "The probes can reach IPv4 addresses, because Deriba translates them to IPv6 with the NAT64 prefix 64:ff9b::/96 of the network."},
		doctorItem{doctorAbsent, "The probe FixedICMP cannot reach servers on the internet, because it measures over IPv4, which is not available in this network. " +
			"Set ipversion = auto to measure over IPv6 in networks without IPv4."},
	)
}

func TestDoctorNetworkWithIPv6AloneWithoutNAT64(t *testing.T) {
	network := probe.NetworkDescription{
		IPv6:       probe.IPVersionDescription{ReachesInternet: true},
		NAT64Error: errors.New("the network does not translate IPv4 addresses"),
	}
	section := networkSection(network, nil)
	requireItems(t, section,
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv4."},
		doctorItem{doctorOK, "The computer is connected to the internet over IPv6. " +
			"The host _gateway, which stands for the router, is not available, because the default routes do not contain the address of a router."},
		doctorItem{doctorAbsent, "the network does not translate IPv4 addresses. Therefore, the probes cannot reach the targets whose host is an IPv4 address."},
	)
}

// On a network without IPv4, the CLAT of macOS provides IPv4. Probes with ipversion = 4 reach the internet
// through the CLAT, but not its IPv4 gateway.
func TestDoctorNetworkWithTheCLATOfMacOS(t *testing.T) {
	network := probe.NetworkDescription{
		IPv4:        probe.IPVersionDescription{ReachesInternet: true, ThroughCLAT: true, GatewayError: probe.ErrGatewayOfCLAT},
		IPv6:        probe.IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("fe80::1"), Zone: "en0"}},
		NAT64Prefix: netip.MustParsePrefix("64:ff9b::/96"),
	}
	ipv4Item := doctorItem{doctorOK, "The computer is connected to the internet over IPv4 only through the CLAT, with which macOS translates IPv4 to IPv6. " +
		"The host _gateway, which stands for the router, is not available over IPv4, because the probes cannot reach the gateway 192.0.0.1 of the CLAT."}
	ipv6Item := doctorItem{doctorOK, "The computer is connected to the internet over IPv6. In the configuration file, the host _gateway stands for the router fe80::1%en0."}
	requireItems(t, networkSection(network, parseNetworkTestConfiguration(t)),
		ipv4Item,
		ipv6Item,
		doctorItem{doctorOK, "The probes can reach IPv4 addresses, because Deriba translates them to IPv6 with the NAT64 prefix 64:ff9b::/96 of the network."},
	)
	network.NAT64Prefix = netip.Prefix{}
	network.NAT64Error = errors.New("the network does not translate IPv4 addresses")
	requireItems(t, networkSection(network, nil),
		ipv4Item,
		ipv6Item,
		doctorItem{doctorAbsent, "the network does not translate IPv4 addresses. " +
			"Therefore, the probes reach IPv4 addresses through the CLAT of macOS, with the exception of ICMPv6 and Traceroute6."},
	)
}

// Without a network, the section does not list each probe. If the routing table cannot be read, the item
// contains the reason.
func TestDoctorNetworkWithoutANetwork(t *testing.T) {
	network := probe.NetworkDescription{
		IPv4: probe.IPVersionDescription{GatewayError: errors.New("cannot read the routing table: permission denied")},
	}
	requireItems(t, networkSection(network, parseNetworkTestConfiguration(t)),
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv4. " +
			"The host _gateway, which stands for the router, is not available: cannot read the routing table: permission denied."},
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv6."},
	)
}

// With a VPN, the section names the tunnel interface and explains it in a note. The gateway is still the
// router of the local network.
func TestDoctorNetworkThroughATunnel(t *testing.T) {
	wifi := probe.IPVersionDescription{
		ReachesInternet: true,
		Gateway:         net.IPAddr{IP: net.ParseIP("192.168.1.1")},
		InterfaceName:   "en0",
		SourceAddress:   netip.MustParseAddr("192.168.1.23"),
	}
	section := networkSection(probe.NetworkDescription{IPv4: wifi}, nil)
	requireItems(t, section,
		doctorItem{doctorOK, "The computer is connected to the internet over IPv4 through en0. In the configuration file, the host _gateway stands for the router 192.168.1.1."},
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv6."},
	)
	if len(section.notes) != 0 {
		t.Fatalf("a Wi-Fi connection has the notes %q", section.notes)
	}
	tunnel := wifi
	tunnel.InterfaceName = "utun4"
	tunnel.IsPointToPoint = true
	tunnel.SourceAddress = netip.MustParseAddr("10.2.0.2")
	section = networkSection(probe.NetworkDescription{IPv4: tunnel}, nil)
	requireItems(t, section,
		doctorItem{doctorOK, "The computer is connected to the internet over IPv4 through the point-to-point interface utun4. " +
			"In the configuration file, the host _gateway stands for the router 192.168.1.1."},
		doctorItem{doctorAbsent, "The computer is not connected to the internet over IPv6."},
	)
	want := "The computer sends its internet traffic through the point-to-point interface utun4, which usually belongs to a VPN. " +
		"Therefore, the round-trip times include the path to the VPN server, except for the host _gateway, which is the router of the local network. " +
		"Whenever the VPN selects another server, the round-trip times change."
	if len(section.notes) != 1 || section.notes[0] != want {
		t.Fatalf("notes %q, want %q", section.notes, want)
	}
}

func TestDoctorNetworkOnThePhoneHotspot(t *testing.T) {
	cases := map[string]string{
		"172.20.10.1":  "an iPhone",
		"192.168.43.1": "an Android phone",
		"192.168.1.1":  "",
	}
	for gateway, phone := range cases {
		network := probe.NetworkDescription{IPv4: probe.IPVersionDescription{
			ReachesInternet: true,
			Gateway:         net.IPAddr{IP: net.ParseIP(gateway)},
			InterfaceName:   "en0",
		}}
		notes := networkSection(network, nil).notes
		if phone == "" {
			if len(notes) != 0 {
				t.Errorf("gateway %s: notes %q, want none", gateway, notes)
			}
			continue
		}
		want := "The computer is probably connected to the hotspot of " + phone + ", because the router has the address " + gateway + ". " +
			"In this case, the pings of the recorder consume mobile data. Mobile networks delay the first packets after a pause and may limit the number of pings."
		if len(notes) != 1 || notes[0] != want {
			t.Errorf("gateway %s: notes %q, want %q", gateway, notes, want)
		}
	}
}

// Deriba does not measure through Tor or a proxy, so a wrapper that loads its library into Deriba is a
// problem.
func TestDoctorReportsAProxyWrapper(t *testing.T) {
	cases := []struct {
		environment map[string]string
		wantName    string
		wantText    string
	}{
		{environment: map[string]string{"LD_PRELOAD": "/usr/lib/x86_64-linux-gnu/torsocks/libtorsocks.so"}, wantName: "torsocks",
			wantText: "The environment variable LD_PRELOAD shows that Deriba was started through torsocks. "},
		{environment: map[string]string{"DYLD_INSERT_LIBRARIES": "/opt/homebrew/lib/libproxychains4.dylib"}, wantName: "proxychains",
			wantText: "The environment variable DYLD_INSERT_LIBRARIES shows that Deriba was started through proxychains. "},
		{environment: map[string]string{"LD_PRELOAD": "/usr/lib/libjemalloc.so.2"}},
		{environment: map[string]string{}},
	}
	for _, testCase := range cases {
		environment := func(name string) string { return testCase.environment[name] }
		section := checkNetwork(&invocation{environment: environment}, nil)
		lastItem := section.items[len(section.items)-1]
		if testCase.wantName == "" {
			if section.hasProblem() {
				t.Errorf("environment %v: the section reports a problem:\n%s", testCase.environment, formatItems(section.items))
			}
			continue
		}
		if lastItem.status != doctorProblem || !strings.HasPrefix(lastItem.text, testCase.wantText) ||
			!strings.HasSuffix(lastItem.text, "Start Deriba without "+testCase.wantName+".") {
			t.Errorf("environment %v: the last item is [%s] %s", testCase.environment, lastItem.status, lastItem.text)
		}
	}
}

// This test examines the actual network of the computer.
func TestDoctorReportsTheNetwork(t *testing.T) {
	section := checkNetwork(&invocation{environment: func(string) string { return "" }}, nil)
	if section.title != "Network" || len(section.items) < 2 || section.hasProblem() {
		t.Fatalf("section %+v", section)
	}
	for _, ipVersion := range []string{"over IPv4", "over IPv6"} {
		found := false
		for _, item := range section.items {
			found = found || strings.HasPrefix(item.text, "The computer ") && strings.Contains(item.text, ipVersion)
		}
		if !found {
			t.Fatalf("the section does not report the connection %s:\n%s", ipVersion, formatItems(section.items))
		}
	}
}
