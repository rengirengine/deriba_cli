package main

// This file creates the Network section of `deriba doctor`. It reports the IP versions that reach the
// internet, their interfaces and default gateways, and the NAT64 prefix of networks without IPv4. The notes
// explain connections that affect the measurements, such as a VPN or the hotspot of a phone.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/probe"
)

// networkCheckTimeout limits the discovery of the NAT64 prefix.
const networkCheckTimeout = 10 * time.Second

// checkNetwork examines the network in the same way as the probes. configuration may be nil. A wrapper such
// as torsocks is reported as a problem, because Deriba does not measure through Tor or a proxy.
func checkNetwork(invocation *invocation, configuration *config.Configuration) doctorSection {
	ctx, cancel := context.WithTimeout(context.Background(), networkCheckTimeout)
	defer cancel()
	section := networkSection(probe.DescribeNetwork(ctx), configuration)
	wrapper, hasWrapper := findProxyWrapper(invocation.environment)
	if hasWrapper {
		section.items = append(section.items, doctorItem{status: doctorProblem, text: wrapper.describe()})
	}
	proxyNote := proxyVariableNote(invocation.environment)
	if proxyNote != "" {
		section.notes = append(section.notes, proxyNote)
	}
	return section
}

// networkSection never reports a problem, because the network is not part of the installation. IP versions
// and probes that do not reach the internet are marked as absent.
func networkSection(network probe.NetworkDescription, configuration *config.Configuration) doctorSection {
	section := doctorSection{
		kind:  doctorSectionNetwork,
		title: "Network",
		items: []doctorItem{
			ipVersionItem(4, network.IPv4),
			ipVersionItem(6, network.IPv6),
		},
	}
	if network.HasIPv6Alone() {
		section.items = append(section.items, nat64Item(network))
	}
	if network.IPv4.ReachesInternet || network.IPv6.ReachesInternet {
		section.items = append(section.items, unreachableProbeItems(network, configuration)...)
	}
	section.notes = connectionNotes(network)
	return section
}

// connectionNotes returns notes about connections that affect the measurements: a VPN, whose tunnel is a
// point-to-point interface, and the hotspot of a phone, which is recognized by its gateway address.
func connectionNotes(network probe.NetworkDescription) []string {
	var notes []string
	interfaceNames := network.PointToPointInterfaces()
	if len(interfaceNames) > 0 {
		notes = append(notes, fmt.Sprintf("The computer sends its internet traffic through %s. "+
			"Therefore, the round-trip times include the path to the VPN server, except for the host %s, which is the router of the local network. "+
			"Whenever the VPN selects another server, the round-trip times change.",
			describePointToPointInterfaces(interfaceNames), probe.GatewayHost))
	}
	phone := hotspotPhone(network.IPv4)
	if phone != "" {
		notes = append(notes, fmt.Sprintf("The computer is probably connected to the hotspot of %s, because the router has the address %s. "+
			"In this case, the pings of the recorder consume mobile data. Mobile networks delay the first packets after a pause and may limit the number of pings.",
			phone, network.IPv4.Gateway.String()))
	}
	return notes
}

func describePointToPointInterfaces(interfaceNames []string) string {
	if len(interfaceNames) == 1 {
		return "the point-to-point interface " + interfaceNames[0] + ", which usually belongs to a VPN"
	}
	return "the point-to-point interfaces " + strings.Join(interfaceNames, " and ") + ", which usually belong to a VPN"
}

// hotspotGateways are the gateway addresses of phone hotspots. iPhones always use 172.20.10.1, and older
// versions of Android use 192.168.43.1. Newer versions of Android select a random address, so they are not
// recognized.
var hotspotGateways = map[netip.Addr]string{
	netip.MustParseAddr("172.20.10.1"):  "an iPhone",
	netip.MustParseAddr("192.168.43.1"): "an Android phone",
}

// hotspotPhone returns the type of phone for the IPv4 gateway, or an empty string if it is not a known
// hotspot. A VPN does not affect the result, because the gateway remains that of the hotspot.
func hotspotPhone(ipv4 probe.IPVersionDescription) string {
	gateway, isValid := netip.AddrFromSlice(ipv4.Gateway.IP)
	if !isValid {
		return ""
	}
	return hotspotGateways[gateway.Unmap()]
}

// ipVersionItem reports whether the IP version reaches the internet, the interface and the address of
// _gateway. On a network without IPv4, macOS can provide IPv4 through its CLAT, whose gateway the probes
// cannot reach.
func ipVersionItem(ipVersion int, description probe.IPVersionDescription) doctorItem {
	item := doctorItem{status: doctorOK, text: fmt.Sprintf("The computer is connected to the internet over IPv%d", ipVersion)}
	switch {
	case description.ThroughCLAT:
		item.text += " only through the CLAT, with which macOS translates IPv4 to IPv6"
	case !description.ReachesInternet:
		item = doctorItem{status: doctorAbsent, text: fmt.Sprintf("The computer is not connected to the internet over IPv%d", ipVersion)}
	case description.InterfaceName != "" && description.IsPointToPoint:
		item.text += " through the point-to-point interface " + description.InterfaceName
	case description.InterfaceName != "":
		item.text += " through " + description.InterfaceName
	}
	item.text += "."
	switch {
	case errors.Is(description.GatewayError, probe.ErrGatewayOfCLAT):
		item.text += fmt.Sprintf(" The host %s, which stands for the router, is not available over IPv%d, because the probes cannot reach the gateway 192.0.0.1 of the CLAT.",
			probe.GatewayHost, ipVersion)
	case description.GatewayError != nil:
		item.text += fmt.Sprintf(" The host %s, which stands for the router, is not available: %v.", probe.GatewayHost, description.GatewayError)
	case description.Gateway.IP != nil:
		item.text += fmt.Sprintf(" In the configuration file, the host %s stands for the router %s.", probe.GatewayHost, description.Gateway.String())
	case description.ReachesInternet:
		item.text += fmt.Sprintf(" The host %s, which stands for the router, is not available, because the default routes do not contain the address of a router.", probe.GatewayHost)
	}
	return item
}

// nat64Item reports the NAT64 prefix of a network without IPv4. The CLAT of macOS does not need the prefix,
// but the probes that measure only over IPv6 do.
func nat64Item(network probe.NetworkDescription) doctorItem {
	if network.NAT64Error != nil && network.IPv4.ThroughCLAT {
		return doctorItem{
			status: doctorAbsent,
			text: network.NAT64Error.Error() + ". Therefore, the probes reach IPv4 addresses through the CLAT of macOS, " +
				"with the exception of ICMPv6 and Traceroute6.",
		}
	}
	if network.NAT64Error != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   network.NAT64Error.Error() + ". Therefore, the probes cannot reach the targets whose host is an IPv4 address.",
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("The probes can reach IPv4 addresses, because Deriba translates them to IPv6 with the NAT64 prefix %s of the network.", network.NAT64Prefix),
	}
}

// unreachableProbeItems reports the probes with targets whose IP version does not reach the internet. It
// returns nil if configuration is nil.
func unreachableProbeItems(network probe.NetworkDescription, configuration *config.Configuration) []doctorItem {
	if configuration == nil {
		return nil
	}
	var items []doctorItem
	for _, probeName := range configuration.ProbeNames() {
		instance := configuration.Probes[probeName]
		description, err := probe.DescribeType(instance.Type)
		if err != nil || description.IPVersion == 0 || len(configuration.TargetsOfProbe(probeName)) == 0 {
			continue
		}
		ipVersion := description.IPVersion
		if followsNetwork(instance, description) && network.HasIPv6Alone() {
			ipVersion = 6
		}
		reachesInternet := network.IPv4.ReachesInternet
		if ipVersion == 6 {
			reachesInternet = network.IPv6.ReachesInternet
		}
		if reachesInternet {
			continue
		}
		text := fmt.Sprintf("The probe %s cannot reach servers on the internet, because it measures over IPv%d, which is not available in this network.", probeName, ipVersion)
		if hasIPVersionSetting(description) {
			text += " Set ipversion = auto to measure over IPv6 in networks without IPv4."
		}
		items = append(items, doctorItem{status: doctorAbsent, text: text})
	}
	return items
}

func hasIPVersionSetting(description probe.TypeDescription) bool {
	return slices.ContainsFunc(description.Settings, func(setting probe.SettingDescription) bool {
		return setting.Name == "ipversion"
	})
}

// followsNetwork returns true for probes with ipversion = auto. They measure over IPv6 if the network does
// not provide IPv4, and otherwise only the hosts without an IPv4 address.
func followsNetwork(instance *config.ProbeInstance, description probe.TypeDescription) bool {
	return hasIPVersionSetting(description) && strings.EqualFold(instance.Settings["ipversion"].Value, "auto")
}
