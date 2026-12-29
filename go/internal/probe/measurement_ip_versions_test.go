package probe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/icmp"
)

// The loopback prefix of the test translates the IPv4 address 0.0.0.1 to ::1.
func TestICMPWithAutomaticIPVersionOnANetworkWithIPv6Alone(t *testing.T) {
	skipWithoutICMPv6Socket(t)
	useNetwork(t, false, loopbackPrefix)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     2,
		ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
		Targets: []Target{
			{Identifier: "Six", Host: "::1"},
			{Identifier: "Translated", Host: "0.0.0.1"},
		},
	})
	for _, target := range measurement.Targets {
		requireAllAnswered(t, target, 500*time.Millisecond)
		requireAddress(t, target, "::1")
	}
	notes := strings.Join(measurement.Notes, " ")
	for _, want := range []string{"ICMPv6 echo requests", overIPv6Note, "NAT64 prefix ::/96"} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes %q do not contain %q", notes, want)
		}
	}
}

// The default ipversion = 4 uses IPv4 on every network, and auto uses IPv4 on a network with IPv4. The routes
// of the network must not be checked for ipversion = 4.
func TestICMPKeepsIPv4WhenTheNetworkHasIPv4(t *testing.T) {
	skipWithoutICMP(t)
	for _, testCase := range []struct {
		settings        Settings
		hasIPv4Route    bool
		wantRouteChecks bool
	}{
		{Settings{}, false, false},
		{Settings{"ipversion": "auto"}, true, true},
	} {
		routeChecks := useNetwork(t, testCase.hasIPv4Route, loopbackPrefix)
		request := requestTo("ICMP", 1, "127.0.0.1")
		request.ProbeSettings = testCase.settings
		measurement := run(t, request)
		requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
		notes := strings.Join(measurement.Notes, " ")
		if !strings.Contains(notes, "ICMPv4 echo requests") || strings.Contains(notes, overIPv6Note) {
			t.Fatalf("settings %v: notes %q", testCase.settings, notes)
		}
		if (routeChecks.Load() > 0) != testCase.wantRouteChecks {
			t.Fatalf("settings %v: %d route checks", testCase.settings, routeChecks.Load())
		}
	}
}

func TestTracerouteWithAutomaticIPVersionOnANetworkWithIPv6Alone(t *testing.T) {
	skipWithoutSocketForRouterReplies(t, 6)
	skipWithoutIPv6Loopback(t)
	useNetwork(t, false, loopbackPrefix)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Traceroute",
		PingCount:     2,
		ProbeSettings: Settings{"ipversion": "auto", "timeout": "0.5"},
		Targets:       []Target{{Identifier: "Translated", Host: "0.0.0.1"}},
	})
	translated := measurement.Targets[0]
	requireAllAnswered(t, translated, 500*time.Millisecond)
	requireAddress(t, translated, "::1")
	requireRouteWithoutRouters(t, translated)
	notes := strings.Join(measurement.Notes, " ")
	if !strings.Contains(notes, "ICMPv6 echo requests") || !strings.Contains(notes, "NAT64 prefix ::/96") {
		t.Fatalf("notes %q", notes)
	}
}

func TestTCPPingOnANetworkWithIPv6Alone(t *testing.T) {
	skipWithoutIPv6Loopback(t)
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("cannot listen on ::1: %v", err)
	}
	defer listener.Close()
	go acceptConnections(listener)
	port := portOf(listener.Addr())
	useNetwork(t, false, loopbackPrefix)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "TCPPing",
		PingCount:     2,
		ProbeSettings: Settings{"port": port},
		Targets:       []Target{{Identifier: "Translated", Host: "0.0.0.1"}},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	requireAddress(t, measurement.Targets[0], "::1")
	if notes := strings.Join(measurement.Notes, " "); !strings.Contains(notes, "NAT64 prefix ::/96") {
		t.Fatalf("notes %q", notes)
	}
}

// The URL keeps the IPv4 address, but Curl connects to its translation.
func TestCurlOnANetworkWithIPv6Alone(t *testing.T) {
	skipWithoutIPv6Loopback(t)
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("cannot listen on ::1: %v", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("host " + r.Host))
	}))
	server.Listener = listener
	server.Start()
	defer server.Close()
	port := portOf(listener.Addr())
	useNetwork(t, false, loopbackPrefix)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Curl",
		PingCount:     1,
		ProbeSettings: Settings{"urlformat": "http://%host%:" + port + "/", "expect": "host 0.0.0.1:" + port},
		Targets:       []Target{{Identifier: "Translated", Host: "0.0.0.1"}},
	})
	requireAllAnswered(t, measurement.Targets[0], 900*time.Millisecond)
	requireAddress(t, measurement.Targets[0], "::1")
	if notes := strings.Join(measurement.Notes, " "); !strings.Contains(notes, "NAT64 prefix ::/96") {
		t.Fatalf("notes %q", notes)
	}
}

func acceptConnections(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		connection.Close()
	}
}

// With ipversion = auto, an IPv4 address that has its own route is measured over IPv4 on an IPv6-only
// network. The other address is translated to ::1.
func TestAutomaticIPVersionKeepsIPv4AddressesWithARoute(t *testing.T) {
	skipWithoutICMP(t)
	skipWithoutICMPv6Socket(t)
	useNetwork(t, false, loopbackPrefix)
	targets := []Target{
		{Identifier: "Loopback", Host: "127.0.0.1"},
		{Identifier: "Translated", Host: "0.0.0.1"},
	}
	for _, probeType := range []string{"ICMP", "Traceroute"} {
		if probeType == "Traceroute" {
			skipWithoutSocketForRouterReplies(t, 4)
			skipWithoutSocketForRouterReplies(t, 6)
		}
		measurement := run(t, MeasurementRequest{
			ProbeType:     probeType,
			PingCount:     2,
			ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
			Targets:       targets,
		})
		for targetIndex, want := range []string{"127.0.0.1", "::1"} {
			requireAllAnswered(t, measurement.Targets[targetIndex], 500*time.Millisecond)
			requireAddress(t, measurement.Targets[targetIndex], want)
		}
		notes := strings.Join(measurement.Notes, " ")
		for _, want := range []string{"ICMPv4 echo requests", "ICMPv6 echo requests", overIPv6Note, ownRouteNote, "NAT64 prefix ::/96"} {
			if !strings.Contains(notes, want) {
				t.Fatalf("%s: notes %q do not contain %q", probeType, notes, want)
			}
		}
	}
	// If all targets are measured over IPv4, the notes must not mention IPv6.
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     1,
		ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
		Targets:       targets[:1],
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	if notes := strings.Join(measurement.Notes, " "); strings.Contains(notes, overIPv6Note) || !strings.Contains(notes, ownRouteNote) {
		t.Fatalf("notes %q", notes)
	}
}

// On an IPv6-only network, TCPPing must still connect to 127.0.0.1 for localhost, because a service can
// listen only on this address.
func TestTCPPingToLocalhostOnANetworkWithIPv6Alone(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen on 127.0.0.1: %v", err)
	}
	defer listener.Close()
	go acceptConnections(listener)
	addresses, err := net.DefaultResolver.LookupIPAddr(context.Background(), "localhost")
	if err != nil || len(addresses) == 0 {
		t.Skipf("localhost does not resolve on this machine: %v", err)
	}
	if _, hasIPv4 := firstAddressOfVersion(addresses, 4); !hasIPv4 {
		t.Skip("localhost does not have an IPv4 address on this machine")
	}
	port := portOf(listener.Addr())
	useNetwork(t, false, loopbackPrefix)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "TCPPing",
		PingCount:     2,
		ProbeSettings: Settings{"port": port},
		Targets:       []Target{{Identifier: "Local", Host: "localhost"}},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	requireAddress(t, measurement.Targets[0], "127.0.0.1")
}

// skipWithoutICMPv6Socket skips the test if the computer cannot open an unprivileged ICMPv6 socket.
func skipWithoutICMPv6Socket(t *testing.T) {
	t.Helper()
	skipWithoutIPv6Loopback(t)
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: 6})
	if err != nil {
		t.Skipf("no ICMPv6 socket on this machine: %v", err)
	}
	socket.Close()
}

// On a network with the CLAT of macOS, an IPv4 VPN adds an IPv4 route, so a probe with ipversion = auto
// measures over IPv4. However, the IPv4 default route of the network still leads to the CLAT. Therefore,
// _gateway must be measured over IPv6.
func TestAutomaticIPVersionMeasuresTheGatewayOverIPv6BehindTheCLAT(t *testing.T) {
	skipWithoutICMPv6Socket(t)
	useNetwork(t, true, "")
	useGateways(t, func(ipVersion int) (net.IPAddr, error) {
		if ipVersion == 4 {
			return net.IPAddr{}, ErrGatewayOfCLAT
		}
		return net.IPAddr{IP: net.ParseIP("::1")}, nil
	})
	targets := []Target{{Identifier: "Gateway", Host: GatewayHost}, {Identifier: "Loopback", Host: "127.0.0.1"}}
	for _, probeType := range []string{"ICMP", "Traceroute"} {
		if probeType == "Traceroute" {
			skipWithoutSocketForRouterReplies(t, 4)
			skipWithoutSocketForRouterReplies(t, 6)
		}
		measurement := run(t, MeasurementRequest{
			ProbeType:     probeType,
			PingCount:     2,
			ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
			Targets:       targets,
		})
		for targetIndex, want := range []string{"::1", "127.0.0.1"} {
			requireAllAnswered(t, measurement.Targets[targetIndex], 500*time.Millisecond)
			requireAddress(t, measurement.Targets[targetIndex], want)
		}
		if notes := strings.Join(measurement.Notes, " "); !strings.Contains(notes, hostsOverIPv6Note) || strings.Contains(notes, overIPv6Note) {
			t.Fatalf("%s: notes %q", probeType, notes)
		}
	}
	// A probe with ipversion = 4 never uses IPv6.
	measurement := run(t, MeasurementRequest{ProbeType: "ICMP", PingCount: 1, Targets: targets[:1]})
	requireMessage(t, measurement.Targets[0], ErrGatewayOfCLAT.Error())
}

func TestAutomaticIPVersionMeasuresHostsWithoutAnIPv4AddressOverIPv6(t *testing.T) {
	skipWithoutICMP(t)
	skipWithoutICMPv6Socket(t)
	useNetwork(t, true, "")
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     2,
		ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
		Targets:       []Target{{Identifier: "Six", Host: "::1"}, {Identifier: "Four", Host: "127.0.0.1"}},
	})
	for targetIndex, want := range []string{"::1", "127.0.0.1"} {
		requireAllAnswered(t, measurement.Targets[targetIndex], 500*time.Millisecond)
		requireAddress(t, measurement.Targets[targetIndex], want)
	}
	notes := strings.Join(measurement.Notes, " ")
	for _, want := range []string{"ICMPv4 echo requests", "ICMPv6 echo requests", hostsOverIPv6Note} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes %q do not contain %q", notes, want)
		}
	}
}

// The notes must name the CLAT and not claim that the address has its own IPv4 route.
func TestTheNotesOfAMeasurementThroughTheCLATOfMacOS(t *testing.T) {
	original := newNetworkFacts
	t.Cleanup(func() { newNetworkFacts = original })
	newNetworkFacts = func() *networkFacts {
		network := fakeNetworkWithCLAT("")
		routeToOfNetwork := network.routeTo
		network.routeTo = func(address netip.Addr) routeKind {
			if address == netip.MustParseAddr("127.0.0.1") {
				return routeThroughCLAT
			}
			return routeToOfNetwork(address)
		}
		return network
	}
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     1,
		ProbeSettings: Settings{"ipversion": "auto", "timeout": "1"},
		Targets:       []Target{{Identifier: "ThroughCLAT", Host: "127.0.0.1"}},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	notes := strings.Join(measurement.Notes, " ")
	if !strings.Contains(notes, "through the CLAT of macOS") || strings.Contains(notes, ownRouteNote) || strings.Contains(notes, overIPv6Note) {
		t.Fatalf("notes %q", notes)
	}
}

// Without an ICMPv6 socket, the measurement continues with the IPv4 targets.
func TestTheNotesOfAMeasurementWithoutItsICMPv6Socket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.openError = func(options icmp.ListenOptions) error {
			if options.IPVersion == 6 {
				return errors.New("icmp: denied for the test")
			}
			return nil
		}
		request := requestTo("ICMP", 1, routerAddress, "0.0.0.1")
		request.ProbeSettings = Settings{"ipversion": "auto"}
		sampling := computer.samplingOf(t, request)
		sampling.newNetwork = func() *networkFacts { return fakeNetwork(false, true, loopbackPrefix, nil) }
		measurement := measureWith(context.Background(), sampling, request)
		requirePings(t, "the router", measurement.Targets[0].Pings, "20")
		requireMessage(t, measurement.Targets[1], "icmp: denied for the test")
		notes := strings.Join(measurement.Notes, " ")
		if strings.Contains(notes, overIPv6Note) || !strings.Contains(notes, ownRouteNote) ||
			!strings.Contains(notes, "Deriba could not open an ICMPv6 socket: icmp: denied for the test.") {
			t.Fatalf("notes %q", notes)
		}
	})
}
