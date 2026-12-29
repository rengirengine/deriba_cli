package probe

import (
	"context"
	"net"
	"strings"
	"testing"
)

// GatewayHost resolves to the IPv4 gateway if both IP versions are allowed, and to the IPv6 gateway if the
// computer does not have an IPv4 gateway. The test reads the routing table of this computer.
func TestGatewayOfEitherVersion(t *testing.T) {
	want, wantError := DefaultGateway(4)
	if wantError != nil {
		want, wantError = DefaultGateway(6)
	}
	network := fakeNetwork(true, true, "", nil)
	got, err := network.lookupEitherVersion(context.Background(), GatewayHost)
	if (err == nil) != (wantError == nil) || got.String() != want.String() {
		t.Fatalf("got %v, %v, want %v, %v", got.String(), err, want.String(), wantError)
	}
}

// useGateways replaces the default gateways of the routing table for one test.
func useGateways(t *testing.T, gateways func(ipVersion int) (net.IPAddr, error)) {
	t.Helper()
	original := routingTableGateway
	t.Cleanup(func() { routingTableGateway = original })
	routingTableGateway = gateways
}

func TestGatewayHostIsValidOnProbesOfBothIPVersions(t *testing.T) {
	gatewayTarget := []Target{{Identifier: "Local.Gateway", Host: GatewayHost}}
	for _, probeType := range []string{"ICMP", "ICMPv6", "Traceroute", "Traceroute6"} {
		if err := ValidateSettings(probeType, Settings{}, gatewayTarget); err != nil {
			t.Fatalf("%s with host %s: %v", probeType, GatewayHost, err)
		}
	}
}

func TestGatewayHostOnThisComputer(t *testing.T) {
	address, err := resolveHost(context.Background(), GatewayHost, 4, lookupHostAddresses)
	if err != nil && strings.Contains(err.Error(), "does not have an IPv4 default gateway") {
		t.Skipf("this computer is not connected to an IPv4 network: %v", err)
	}
	if err != nil || address.IP.To4() == nil {
		t.Fatalf("%s is %v, %v", GatewayHost, address.String(), err)
	}
}

func TestGatewayHostOnThisComputerOverIPv6(t *testing.T) {
	address, err := resolveHost(context.Background(), GatewayHost, 6, lookupHostAddresses)
	if err != nil && strings.Contains(err.Error(), "does not have an IPv6 default gateway") {
		t.Skipf("this computer is not connected to an IPv6 network: %v", err)
	}
	if err != nil || address.IP == nil || address.IP.To4() != nil {
		t.Fatalf("%s is %v, %v", GatewayHost, address.String(), err)
	}
	if address.IP.IsLinkLocalUnicast() && address.Zone == "" {
		t.Fatalf("%s is the link-local address %v without a zone", GatewayHost, address.String())
	}
}
