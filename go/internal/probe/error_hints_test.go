package probe

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"unicode"
	"unicode/utf8"

	"deriba/internal/icmp"
)

// useRoutes simulates a computer that has a route to every address, or to none.
func useRoutes(t *testing.T, hasRoute bool) {
	t.Helper()
	original := hasRouteTo
	t.Cleanup(func() { hasRouteTo = original })
	hasRouteTo = func(netip.Addr) bool { return hasRoute }
}

// useTunnel simulates a computer whose packets to the internet leave through the tunnel of a VPN, or a
// computer without a tunnel.
func useTunnel(t *testing.T, hasTunnel bool) {
	t.Helper()
	original := hasTunnelToInternet
	t.Cleanup(func() { hasTunnelToInternet = original })
	hasTunnelToInternet = func() bool { return hasTunnel }
}

func TestSendHint(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	gateway := &net.UDPAddr{IP: net.ParseIP("192.168.1.1")}
	public := &net.UDPAddr{IP: net.ParseIP("1.1.1.1")}
	for _, testCase := range []struct {
		name            string
		operatingSystem string
		hasRoute        bool
		err             error
		want            string
	}{
		{"a packet that the filter of Linux refuses", "linux", true, sendError(public, syscall.EPERM), firewallHint},
		{"a packet that a route of Linux prohibits", "linux", true, sendError(public, syscall.EACCES), firewallHint},
		{"Linux without a network", "linux", false, sendError(public, syscall.ENETUNREACH), disconnectedHint},
		{"a Mac without a network", "darwin", false, sendError(public, syscall.EHOSTUNREACH), disconnectedHint},
		{"an interface that is down", "linux", false, sendError(public, syscall.ENETDOWN), disconnectedHint},
		{"a packet that macOS refuses", "darwin", true, sendError(public, syscall.EHOSTUNREACH), blockedOnMacOSHint},
		{"a neighbor that is not responding on Linux", "linux", true, sendError(gateway, syscall.EHOSTUNREACH), ""},
		{"an interface that reconnects", "darwin", true, sendError(gateway, syscall.ENOBUFS), busyInterfaceHint},
		{"the gateway on macOS without the permission", "darwin", true, sendError(gateway, syscall.EHOSTUNREACH), localNetworkHint},
		{"the gateway on Linux without a network", "linux", false, sendError(gateway, syscall.EHOSTUNREACH), disconnectedHint},
		{"an error without an address", "darwin", false, syscall.EHOSTUNREACH, ""},
		{"an error of another kind", "darwin", true, errors.New("message too long"), ""},
		{"no error", "darwin", true, nil, ""},
	} {
		useRoutes(t, testCase.hasRoute)
		if got := sendHint(testCase.operatingSystem, testCase.err); got != testCase.want {
			t.Errorf("%s: sendHint = %q, want %q", testCase.name, got, testCase.want)
		}
	}
	useRoutes(t, true)
	message := "cannot send an echo request: " + sendError(public, syscall.EPERM).Error()
	if got := withSendHint("linux", message, sendError(public, syscall.EPERM)); got != message+". "+firewallHint {
		t.Fatalf("got %q, want the hint as a second sentence", got)
	}
}

func TestConnectionHint(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	connectionError := func(address string, errno syscall.Errno) error {
		return &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP(address), Port: 80},
			Err: os.NewSyscallError("connect", errno)}
	}
	for _, testCase := range []struct {
		name            string
		operatingSystem string
		hasRoute        bool
		err             error
		want            string
	}{
		{"a connection that a packet filter refuses", "linux", true, connectionError("1.1.1.1", syscall.EPERM), firewallHint},
		{"a computer without a network", "darwin", false, connectionError("1.1.1.1", syscall.ENETUNREACH), disconnectedHint},
		{"a host that a router reports as unreachable", "darwin", true, connectionError("1.1.1.1", syscall.EHOSTUNREACH), ""},
		{"a network that a router reports as unreachable", "linux", true, connectionError("1.1.1.1", syscall.ENETUNREACH), ""},
		{"the local network on macOS without the permission", "darwin", true, connectionError("192.168.1.9", syscall.EHOSTUNREACH), localNetworkHint},
		{"an HTTP error on a computer without a network", "linux", false,
			&url.Error{Op: "Get", URL: "http://1.1.1.1/", Err: connectionError("1.1.1.1", syscall.ENETUNREACH)}, disconnectedHint},
		{"a refused connection", "darwin", true, connectionError("1.1.1.1", syscall.ECONNREFUSED), ""},
		{"a full queue of the interface", "darwin", true, connectionError("1.1.1.1", syscall.ENOBUFS), ""},
		{"no error", "linux", false, nil, ""},
	} {
		useRoutes(t, testCase.hasRoute)
		if got := connectionHint(testCase.operatingSystem, testCase.err); got != testCase.want {
			t.Errorf("%s: connectionHint = %q, want %q", testCase.name, got, testCase.want)
		}
	}
	useRoutes(t, false)
	lastError := connectionError("1.1.1.1", syscall.ENETUNREACH)
	message := "3 of 3 pings failed (last error: " + lastError.Error() + ")"
	if got := withConnectionHint("linux", message, lastError); got != message+". "+disconnectedHint {
		t.Fatalf("got %q, want the hint as a second sentence", got)
	}
}

// The certificate of a hotspot can contain any name.
func TestAServerCannotControlTheTerminalWithItsMessage(t *testing.T) {
	serverError := errors.New("x509: \"\x1b[2K\rFAKE LINE\x1b[0m" + strings.Repeat("a", 1000) + "\" certificate is not standards compliant")
	message := withConnectionHint("darwin", "the ping failed: "+serverError.Error(), serverError)
	if strings.ContainsFunc(message, unicode.IsControl) {
		t.Errorf("the message contains control characters: %q", message)
	}
	if got := utf8.RuneCountInString(message); got != longestConnectionMessage {
		t.Errorf("the message has %d characters, want %d", got, longestConnectionMessage)
	}
	if !strings.HasPrefix(message, "the ping failed: x509: \" [2K FAKE LINE") {
		t.Errorf("the message lost its beginning: %q", message)
	}
}

// macOS returns the same error for a missing permission and for a VPN that blocks the local network.
// Therefore, the hint must name both causes while a tunnel is in use.
func TestLocalNetworkHintBehindATunnel(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useRoutes(t, true)
	useTunnel(t, true)
	gateway := sendError(&net.UDPAddr{IP: net.ParseIP("192.168.1.1")}, syscall.EHOSTUNREACH)
	public := sendError(&net.UDPAddr{IP: net.ParseIP("1.1.1.1")}, syscall.EHOSTUNREACH)
	if got := sendHint("darwin", gateway); got != localNetworkBehindTunnelHint || !strings.HasSuffix(got, "A VPN that blocks the local network causes the same error") {
		t.Fatalf("the gateway behind a tunnel: %q", got)
	}
	if got := sendHint("darwin", public); got != blockedOnMacOSHint {
		t.Fatalf("a public address behind a tunnel: %q", got)
	}
	if got := sendHint("linux", gateway); got != "" {
		t.Fatalf("the gateway on Linux behind a tunnel: %q", got)
	}
	useTunnel(t, false)
	if got := sendHint("darwin", gateway); got != localNetworkHint {
		t.Fatalf("the gateway without a tunnel: %q", got)
	}
}

// The route check needs the zone of a link-local destination.
func TestDestinationOf(t *testing.T) {
	routerIP := net.ParseIP("fe80::1")
	for _, address := range []net.Addr{
		&net.IPAddr{IP: routerIP, Zone: "en0"},
		&net.UDPAddr{IP: routerIP, Zone: "en0"},
		&net.TCPAddr{IP: routerIP, Port: 443, Zone: "en0"},
	} {
		destination, hasDestination := destinationOf(sendError(address, syscall.EHOSTUNREACH))
		if !hasDestination || destination != netip.MustParseAddr("fe80::1%en0") {
			t.Fatalf("destinationOf of a %T = %v, %v", address, destination, hasDestination)
		}
	}
	destination, hasDestination := destinationOf(sendError(&net.UDPAddr{IP: net.ParseIP("192.0.2.7")}, syscall.EPERM))
	if !hasDestination || destination != netip.MustParseAddr("192.0.2.7") {
		t.Fatalf("destinationOf = %v, %v", destination, hasDestination)
	}
	for _, err := range []error{nil, syscall.EHOSTUNREACH, sendError(nil, syscall.EPERM)} {
		if _, hasDestination := destinationOf(err); hasDestination {
			t.Fatalf("the error %v has a destination", err)
		}
	}
}

func bindError(address string, errno syscall.Errno) error {
	return &net.OpError{
		Op:   "listen",
		Net:  "ip4:icmp",
		Addr: &net.IPAddr{IP: net.ParseIP(address)},
		Err:  os.NewSyscallError("bind", errno),
	}
}

func TestSourceAddressHint(t *testing.T) {
	original := hasInterfaceWithAddress
	t.Cleanup(func() { hasInterfaceWithAddress = original })
	hasInterfaceWithAddress = func(address netip.Addr) bool { return address == netip.MustParseAddr("192.168.1.23") }
	hint := "The source address 10.0.0.5 does not belong to a network interface of this computer at the moment, " +
		"for example because the computer is connected to another network"
	for _, testCase := range []struct {
		name          string
		sourceAddress string
		err           error
		want          string
	}{
		{"an address from another network", "10.0.0.5", bindError("10.0.0.5", syscall.EADDRNOTAVAIL), hint},
		{"an address of this computer", "192.168.1.23", bindError("192.168.1.23", syscall.EADDRNOTAVAIL), ""},
		{"another error", "10.0.0.5", bindError("10.0.0.5", syscall.EPERM), ""},
		{"a probe without a source address", "", bindError("0.0.0.0", syscall.EADDRNOTAVAIL), ""},
	} {
		message := "icmp: " + testCase.err.Error()
		want := message
		if testCase.want != "" {
			want = message + ". " + testCase.want
		}
		if got := withSourceAddressHint(message, testCase.sourceAddress, testCase.err); got != want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, want)
		}
	}
}

// Both the pings and the note of the measurement must contain the hint.
func TestAMeasurementExplainsASourceAddressFromAnotherNetwork(t *testing.T) {
	original := hasInterfaceWithAddress
	t.Cleanup(func() { hasInterfaceWithAddress = original })
	hasInterfaceWithAddress = func(netip.Addr) bool { return false }
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.openError = func(options icmp.ListenOptions) error {
			return bindError(options.SourceAddress, syscall.EADDRNOTAVAIL)
		}
		request := requestTo("ICMP", 2, firstAddress)
		request.ProbeSettings = Settings{"sourceaddress": "10.0.0.5"}
		measurement := computer.measureRequest(context.Background(), t, request)
		wantedEnd := syscall.EADDRNOTAVAIL.Error() + ". The source address 10.0.0.5 does not belong to a network interface of this computer " +
			"at the moment, for example because the computer is connected to another network"
		notes := measurement.Notes
		if len(notes) != 1 || !strings.HasSuffix(notes[0], wantedEnd+".") || !strings.HasPrefix(notes[0], "Deriba could not open an ICMPv4 socket: ") {
			t.Fatalf("notes %q", notes)
		}
		requireMessage(t, measurement.Targets[0], wantedEnd)
	})
}
