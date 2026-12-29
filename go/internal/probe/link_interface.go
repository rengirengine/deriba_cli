package probe

// The link is the connection between the computer and its router. The daemon stores its traffic and its Wi-Fi
// connection next to the measurements, so that users can compare them with slow minutes.

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"time"

	"deriba/internal/link"
)

// Tests replace these functions.
var (
	readLinkCounters = link.ReadCounters
	readWiFi         = link.ReadWiFi
)

// interfacesOnNetworkOf returns the names of the interfaces whose IP network contains the address, in the
// order of the system. It ignores interfaces that are down, the loopback interface and point-to-point links.
// Tests replace it.
var interfacesOnNetworkOf = func(address net.IP) []string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var names []string
	for _, networkInterface := range interfaces {
		flags := networkInterface.Flags
		if flags&net.FlagUp == 0 || flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		if isOnNetworkOf(networkInterface, address) {
			names = append(names, networkInterface.Name)
		}
	}
	return names
}

func isOnNetworkOf(networkInterface net.Interface, address net.IP) bool {
	interfaceAddresses, err := networkInterface.Addrs()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(interfaceAddresses, func(interfaceAddress net.Addr) bool {
		network, isNetwork := interfaceAddress.(*net.IPNet)
		return isNetwork && network.Contains(address)
	})
}

// interfaceTowards returns the name of the interface through which the system sends packets to the address,
// or an empty string if it is unknown. Tests replace it.
var interfaceTowards = func(address netip.Addr) string {
	return pathTo(address).interfaceName
}

// LinkInterfaceName returns the name of the interface that connects the computer to its router, or an empty
// string if it is unknown. With a VPN, this interface differs from the interface of the route to the
// internet, which is the tunnel.
//
// The network of the interface contains the IPv4 gateway. If several interfaces are on this network, for
// example a cable and Wi-Fi, the result is the one through which the system sends packets to the gateway. If
// these packets also use the tunnel of a VPN, the result is the first interface on the network.
//
// Without such an interface, the zone of a link-local IPv6 gateway names the interface. Without a gateway,
// the result is the interface of the route to the internet, unless that is a point-to-point link.
func (description NetworkDescription) LinkInterfaceName() string {
	if description.IPv4.Gateway.IP != nil {
		interfaceNames := interfacesOnNetworkOf(description.IPv4.Gateway.IP)
		usedInterfaceName := interfaceTowards(netipAddress(description.IPv4.Gateway))
		switch {
		case slices.Contains(interfaceNames, usedInterfaceName):
			return usedInterfaceName
		case len(interfaceNames) > 0:
			return interfaceNames[0]
		}
	}
	if description.IPv6.Gateway.Zone != "" {
		return description.IPv6.Gateway.Zone
	}
	for _, ipVersion := range []IPVersionDescription{description.IPv4, description.IPv6} {
		if ipVersion.ReachesInternet && !ipVersion.IsPointToPoint && ipVersion.InterfaceName != "" {
			return ipVersion.InterfaceName
		}
	}
	return ""
}

// LinkReport is the result of ReadLink for `deriba link`. The errors are nil if the values were read.
type LinkReport struct {
	// Network describes the connection to the internet at the time of the reading.
	Network       NetworkDescription
	Sample        link.Sample
	CountersError error
	// WiFiError is also nil for an interface that is not connected over Wi-Fi.
	WiFiError error
}

// ReadLink reads the link between the computer and its router. It measures the throughput for sampleDuration,
// or until ctx ends. If sampleDuration is 0, it does not read the counters and the throughput is unknown.
// wifiProgram is the helper program that reads the Wi-Fi connection on macOS.
func ReadLink(ctx context.Context, sampleDuration time.Duration, wifiProgram string) LinkReport {
	network := describeConnection()
	report := LinkReport{
		Network: network,
		Sample: link.Sample{
			InterfaceName:        network.LinkInterfaceName(),
			TunnelInterfaceNames: network.PointToPointInterfaces(),
			Throughput:           link.UnknownThroughput(),
		},
	}
	if report.Sample.InterfaceName == "" {
		return report
	}
	report.Sample.WiFi, report.WiFiError = readWiFi(ctx, report.Sample.InterfaceName, wifiProgram)
	if sampleDuration <= 0 {
		return report
	}
	earlierCounters, err := readLinkCounters(report.Sample.InterfaceName)
	if err != nil {
		report.CountersError = err
		return report
	}
	startedAt := time.Now()
	select {
	case <-ctx.Done():
	case <-time.After(sampleDuration):
	}
	laterCounters, err := readLinkCounters(report.Sample.InterfaceName)
	if err != nil {
		report.CountersError = err
		return report
	}
	report.Sample.Throughput = link.ThroughputBetween(earlierCounters, laterCounters, time.Since(startedAt))
	return report
}
