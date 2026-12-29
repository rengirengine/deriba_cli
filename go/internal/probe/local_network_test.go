package probe

import (
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// sendError returns the error of the net package for a failed send to the address.
func sendError(address net.Addr, errno syscall.Errno) error {
	return &net.OpError{
		Op:   "write",
		Net:  "udp",
		Addr: address,
		Err:  os.NewSyscallError("sendto", errno),
	}
}

// useLocalNetworks simulates a computer whose Wi-Fi interface is on the given networks.
func useLocalNetworks(t *testing.T, networks ...string) {
	t.Helper()
	var parsed []*net.IPNet
	for _, network := range networks {
		_, parsedNetwork, err := net.ParseCIDR(network)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, parsedNetwork)
	}
	original := localNetworks
	t.Cleanup(func() { localNetworks = original })
	localNetworks = func() []*net.IPNet { return parsed }
}

func TestLocalNetworkHint(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24", "10.0.0.0/24", "203.0.113.0/24", "2001:db8:1::/64")
	useRoutes(t, true)
	useTunnel(t, false)
	gateway := &net.UDPAddr{IP: net.ParseIP("192.168.1.1")}
	linkLocal := &net.IPAddr{IP: net.ParseIP("fe80::1"), Zone: "en0"}
	public := &net.UDPAddr{IP: net.ParseIP("1.1.1.1")}
	connection := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.2"), Port: 80},
		Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}
	for _, testCase := range []struct {
		name            string
		operatingSystem string
		err             error
		wantsHint       bool
	}{
		{"the gateway on macOS", "darwin", sendError(gateway, syscall.EHOSTUNREACH), true},
		{"a link-local router on macOS", "darwin", sendError(linkLocal, syscall.EHOSTUNREACH), true},
		{"a connection inside an HTTP error", "darwin", &url.Error{Op: "Get", URL: "http://10.0.0.2/", Err: connection}, true},
		{"a public address on the Wi-Fi", "darwin", sendError(&net.UDPAddr{IP: net.ParseIP("203.0.113.7")}, syscall.EHOSTUNREACH), true},
		{"a global IPv6 address on the Wi-Fi", "darwin", sendError(&net.IPAddr{IP: net.ParseIP("2001:db8:1::5")}, syscall.EHOSTUNREACH), true},
		{"a multicast address", "darwin", sendError(&net.UDPAddr{IP: net.ParseIP("224.0.0.251")}, syscall.EHOSTUNREACH), true},
		{"a private address behind a router", "darwin", sendError(&net.UDPAddr{IP: net.ParseIP("10.20.30.40")}, syscall.EHOSTUNREACH), false},
		{"a public address", "darwin", sendError(public, syscall.EHOSTUNREACH), false},
		{"another error", "darwin", sendError(gateway, syscall.ENETUNREACH), false},
		{"an error without an address", "darwin", syscall.EHOSTUNREACH, false},
		{"Linux", "linux", sendError(gateway, syscall.EHOSTUNREACH), false},
		{"no error", "darwin", nil, false},
	} {
		message := "cannot send an echo request"
		if testCase.err != nil {
			message += ": " + testCase.err.Error()
		}
		got := withSendHint(testCase.operatingSystem, message, testCase.err)
		if hasHint := strings.Contains(got, "Local Network"); hasHint != testCase.wantsHint {
			t.Fatalf("%s: %q", testCase.name, got)
		}
		if testCase.wantsHint && got != message+". "+localNetworkHint {
			t.Fatalf("%s: %q, want the hint as a second sentence", testCase.name, got)
		}
	}
	// The message already ends with a parenthetical, so the hint is a second sentence.
	message := "3 of 3 pings failed (last error: " + connection.Error() + ")"
	if got := withSendHint("darwin", message, connection); got != message+". "+localNetworkHint {
		t.Fatalf("got %q", got)
	}
}
