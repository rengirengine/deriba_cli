package probe

import (
	"net"
	"strings"
	"testing"
)

func TestDefaultRouteFromTheRoutingTableOfLinux(t *testing.T) {
	// The addresses are in little-endian byte order, which all platforms of Deriba use.
	table := strings.Join([]string{
		"Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT",
		"tun0\t00000000\t00000000\t0001\t0\t0\t50\t00000000\t0\t0\t0",
		"wlan0\t00000000\t0102A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0",
		"eth0\t00000000\t010010AC\t0003\t0\t0\t100\t00000000\t0\t0\t0",
		"eth0\t000010AC\t00000000\t0001\t0\t0\t100\t0000FFFF\t0\t0\t0",
		"",
	}, "\n")
	if device, got := DefaultRouteFromProcNetRoute(table); device != "eth0" || !got.Equal(net.IPv4(172, 16, 0, 1)) {
		t.Fatalf("got %q and %v, want eth0 and 172.16.0.1, the default route with the lowest metric", device, got)
	}
	if device, got := DefaultRouteFromProcNetRoute(strings.Join(strings.Split(table, "\n")[:2], "\n")); device != "" || got != nil {
		t.Fatalf("got %q and %v from a table whose only default route has no gateway", device, got)
	}
	for name, malformed := range map[string]string{
		"an empty table":                "",
		"a table without a route":       strings.Split(table, "\n")[0],
		"a truncated line":              "eth0\t00000000\t010010AC\t0003",
		"a gateway that is not hex":     "eth0\t00000000\tXYZ\t0003\t0\t0\t100\t00000000\t0\t0\t0",
		"a metric that is not a number": "eth0\t00000000\t010010AC\t0003\t0\t0\tx\t00000000\t0\t0\t0",
	} {
		if device, got := DefaultRouteFromProcNetRoute(malformed); device != "" || got != nil {
			t.Fatalf("%s: got %q and %v, want no route", name, device, got)
		}
	}
}
