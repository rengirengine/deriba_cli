package probe

import (
	"context"
	"errors"
	"math"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"deriba/internal/link"
)

// errUnreadableCounters is the error for the interface wired0.
var errUnreadableCounters = errors.New("the counters cannot be read")

// replaceLinkReaders simulates a computer until the test ends. The interfaces en0 and en7 are on the network
// 192.168.1.0/24, and en0 is connected over Wi-Fi. Packets to the router leave through en0. The counters of
// an interface grow by bytesPerReading with each reading.
func replaceLinkReaders(t *testing.T, bytesPerReading uint64, wifi *link.WiFi, wifiError error) {
	t.Helper()
	previousInterfaces := interfacesOnNetworkOf
	previousInterfaceTowards := interfaceTowards
	previousCounters := readLinkCounters
	previousWiFi := readWiFi
	t.Cleanup(func() {
		interfacesOnNetworkOf = previousInterfaces
		interfaceTowards = previousInterfaceTowards
		readLinkCounters = previousCounters
		readWiFi = previousWiFi
	})
	interfacesOnNetworkOf = func(address net.IP) []string {
		if address.To4() != nil && strings.HasPrefix(address.String(), "192.168.1.") {
			return []string{"en0", "en7"}
		}
		return nil
	}
	interfaceTowards = func(netip.Addr) string { return "en0" }
	readings := map[string]uint64{}
	readLinkCounters = func(interfaceName string) (link.Counters, error) {
		if interfaceName == "wired0" {
			return link.Counters{}, errUnreadableCounters
		}
		readings[interfaceName]++
		counters := link.Counters{
			ReceivedBytes: readings[interfaceName] * bytesPerReading,
			SentBytes:     readings[interfaceName] * bytesPerReading / 2,
		}
		return counters, nil
	}
	readWiFi = func(_ context.Context, interfaceName string, _ string) (*link.WiFi, error) {
		if interfaceName != "en0" {
			return nil, nil
		}
		return wifi, wifiError
	}
}

func TestLinkInterfaceName(t *testing.T) {
	replaceLinkReaders(t, 0, nil, nil)
	wifi := IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}, InterfaceName: "en0"}
	cable := IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}, InterfaceName: "en7"}
	tunnel := IPVersionDescription{
		ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}, InterfaceName: "utun4", IsPointToPoint: true,
	}
	tunnelWithoutGateway := IPVersionDescription{ReachesInternet: true, InterfaceName: "utun4", IsPointToPoint: true}
	wifiIPv6 := IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("fe80::1"), Zone: "en1"}, InterfaceName: "en1"}
	otherNetwork := IPVersionDescription{ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("10.9.9.1")}, InterfaceName: "en7"}
	withoutGateway := IPVersionDescription{ReachesInternet: true, InterfaceName: "ppp0"}
	for _, testCase := range []struct {
		name        string
		description NetworkDescription
		// interfaceTowardsGateway is the interface through which the system sends packets to the gateway.
		interfaceTowardsGateway string
		want                    string
	}{
		{"without a network", NetworkDescription{}, "", ""},
		{"Wi-Fi", NetworkDescription{IPv4: wifi}, "en0", "en0"},
		{"a cable and Wi-Fi on the same network", NetworkDescription{IPv4: cable}, "en7", "en7"},
		// Packets inside the VPN tunnel also leave through the interface that is connected to the router.
		{"VPN over Wi-Fi", NetworkDescription{IPv4: tunnel}, "en0", "en0"},
		{"VPN over a cable beside Wi-Fi", NetworkDescription{IPv4: tunnel}, "en7", "en7"},
		{"VPN that also takes the packets to the gateway", NetworkDescription{IPv4: tunnel}, "utun4", "en0"},
		{"IPv6 alone", NetworkDescription{IPv6: wifiIPv6}, "", "en1"},
		{"a gateway on a network of no interface", NetworkDescription{IPv4: otherNetwork}, "en7", "en7"},
		{"a route without a gateway", NetworkDescription{IPv4: withoutGateway}, "", "ppp0"},
		{"a tunnel without a local gateway", NetworkDescription{IPv4: tunnelWithoutGateway}, "", ""},
		{"a tunnel for IPv4 and Wi-Fi for IPv6", NetworkDescription{IPv4: tunnelWithoutGateway, IPv6: wifiIPv6}, "", "en1"},
	} {
		interfaceTowards = func(netip.Addr) string { return testCase.interfaceTowardsGateway }
		if got := testCase.description.LinkInterfaceName(); got != testCase.want {
			t.Errorf("%s: LinkInterfaceName = %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

func TestInterfacesOnNetworkOfFindsNoInterfaceForADocumentationAddress(t *testing.T) {
	// 192.0.2.77 is on a network that is reserved for documentation, so no interface has an address on it.
	for _, address := range []string{"127.0.0.1", "192.0.2.77"} {
		if got := interfacesOnNetworkOf(net.ParseIP(address)); len(got) > 0 {
			t.Errorf("interfacesOnNetworkOf(%s) = %q, want no interface", address, got)
		}
	}
}

// replaceConnection makes describeConnection return the description until the test ends.
func replaceConnection(t *testing.T, description NetworkDescription) {
	t.Helper()
	previous := describeConnection
	describeConnection = func() NetworkDescription { return description }
	t.Cleanup(func() { describeConnection = previous })
}

func TestReadLink(t *testing.T) {
	connection := &link.WiFi{Channel: 6, SignalDBm: -74, NoiseDBm: -90}
	replaceLinkReaders(t, 2_500, connection, nil)
	wifi := NetworkDescription{IPv4: IPVersionDescription{
		ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}, InterfaceName: "en0",
	}}
	replaceConnection(t, wifi)

	report := ReadLink(context.Background(), 20*time.Millisecond, "")
	if report.CountersError != nil || report.WiFiError != nil || report.Sample.InterfaceName != "en0" || report.Sample.WiFi != connection {
		t.Fatalf("report = %+v, sample %+v", report, report.Sample)
	}
	// 2,500 bytes in at least 20 ms are at most 1 Mbit/s.
	received := report.Sample.Throughput.ReceivedBitsPerSecond
	if math.IsNaN(received) || received <= 0 || received > 1_000_000 {
		t.Errorf("received = %v bit/s, want a rate up to 1 Mbit/s", received)
	}
	if report.Network.Summary() != wifi.Summary() {
		t.Errorf("network = %q", report.Network.Summary())
	}

	// With a duration of 0, ReadLink does not read the counters.
	report = ReadLink(context.Background(), 0, "")
	if report.CountersError != nil || !math.IsNaN(report.Sample.Throughput.ReceivedBitsPerSecond) || report.Sample.WiFi != connection {
		t.Errorf("report without a measurement = %+v, sample %+v", report, report.Sample)
	}

	// ReadLink must not wait for the whole duration if the context has ended.
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	startedAt := time.Now()
	report = ReadLink(ended, time.Minute, "")
	if time.Since(startedAt) > 10*time.Second || report.CountersError != nil {
		t.Errorf("ReadLink with an ended context took %v (%v)", time.Since(startedAt), report.CountersError)
	}
}

func TestReadLinkReportsWhatItCannotRead(t *testing.T) {
	wifiError := errors.New("the Wi-Fi program failed")
	replaceLinkReaders(t, 1_000, nil, wifiError)

	replaceConnection(t, NetworkDescription{IPv4: IPVersionDescription{ReachesInternet: true, InterfaceName: "wired0"}})
	report := ReadLink(context.Background(), time.Millisecond, "")
	if !errors.Is(report.CountersError, errUnreadableCounters) || report.WiFiError != nil || report.Sample.InterfaceName != "wired0" {
		t.Errorf("report without counters = %+v", report)
	}

	replaceConnection(t, NetworkDescription{IPv4: IPVersionDescription{
		ReachesInternet: true, Gateway: net.IPAddr{IP: net.ParseIP("192.168.1.1")}, InterfaceName: "en0",
	}})
	report = ReadLink(context.Background(), time.Millisecond, "")
	if !errors.Is(report.WiFiError, wifiError) || report.CountersError != nil || report.Sample.WiFi != nil {
		t.Errorf("report with a failing Wi-Fi program = %+v", report)
	}

	replaceConnection(t, NetworkDescription{})
	report = ReadLink(context.Background(), time.Minute, "")
	if report.Sample.InterfaceName != "" || report.CountersError != nil || report.WiFiError != nil {
		t.Errorf("report without a network = %+v", report)
	}
}
