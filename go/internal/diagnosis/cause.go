package diagnosis

import "slices"

// Cause is the reason of a problem. It is more specific than Location, because two problems with the same
// location can need different repairs. The sentences and the repairs depend on it.
type Cause string

const (
	CauseNone Cause = "none"
	// CauseNotMeasured means that the window does not contain enough measurements.
	CauseNotMeasured Cause = "not_measured"
	// CausePingsBlocked means that this computer does not permit the pings to the internet or to any target.
	CausePingsBlocked Cause = "pings_blocked"
	CauseNoNetwork    Cause = "no_network"
	// CauseWiFiSignal means that the signal is weak or close to the noise level.
	CauseWiFiSignal Cause = "wifi_signal"
	// CauseWiFi is a problem of the first hop over Wi-Fi although the signal is sufficient or unknown.
	CauseWiFi Cause = "wifi"
	// CauseCable is a problem of the first hop over an interface other than Wi-Fi.
	CauseCable Cause = "cable"
	// CauseFirstHop is a problem of the first hop over an unknown interface.
	CauseFirstHop Cause = "first_hop"
	// CauseRouter means that the router fails while other devices in the local network respond.
	CauseRouter Cause = "router"
	// CauseNameServer means that the DNS server does not return addresses.
	CauseNameServer Cause = "name_server"
	CauseIPv4       Cause = "ipv4"
	CauseIPv6       Cause = "ipv6"
	// CauseTarget is a problem of individual targets on a working connection.
	CauseTarget Cause = "target"
	// CauseTraffic means that the traffic of this computer uses most of the capacity.
	CauseTraffic Cause = "traffic"
	// CauseSlowVPN means that the round-trip times increased when the VPN connected.
	CauseSlowVPN Cause = "slow_vpn"
	// CauseVPNOrProvider is a problem behind the router while a VPN is in use.
	CauseVPNOrProvider Cause = "vpn_or_provider"
	// CauseProvider is a problem behind the router without a VPN.
	CauseProvider Cause = "provider"
	// CauseLocalDevice means that a device in the local network, such as a modem, failed together with the
	// internet.
	CauseLocalDevice Cause = "local_device"

	// Deriba cannot locate the problem for any of the following causes.

	// CauseRouterHiddenByVPN is a problem on the internet while a VPN blocks the pings to the router.
	CauseRouterHiddenByVPN Cause = "router_hidden_by_vpn"
	// CauseRouterSilent is a problem on the internet while the router does not respond to pings.
	CauseRouterSilent Cause = "router_silent"
	// CauseRouterUncertain is a problem on the internet while the router also loses pings.
	CauseRouterUncertain Cause = "router_uncertain"
	// CauseRouterNotMeasured is a problem on the internet without measurements of the router.
	CauseRouterNotMeasured Cause = "router_not_measured"
	// CauseOnlyTarget is a problem of the only measured target on the internet.
	CauseOnlyTarget Cause = "only_target"
	// CauseNoInternetTarget means that the router does not respond and no target on the internet was measured.
	CauseNoInternetTarget Cause = "no_internet_target"
	// CauseScatteredLoss means that the targets lost pings at different times.
	CauseScatteredLoss Cause = "scattered_loss"
	// CauseNetworkChange is a problem that began when the computer changed to another network.
	CauseNetworkChange Cause = "network_change"
	// CauseRouterRestart is a problem that began when the router may have restarted.
	CauseRouterRestart Cause = "router_restart"
	// CauseDeviceRestart is a problem that began when a modem or another device in the local network restarted.
	CauseDeviceRestart Cause = "device_restart"
)

// Causes contains every cause. The documentation and the repairs have an entry for each.
var Causes = []Cause{
	CauseNone, CauseNotMeasured, CausePingsBlocked, CauseNoNetwork, CauseWiFiSignal, CauseWiFi, CauseCable, CauseFirstHop,
	CauseRouter, CauseNameServer, CauseIPv4, CauseIPv6, CauseTarget, CauseTraffic, CauseSlowVPN, CauseVPNOrProvider,
	CauseProvider, CauseLocalDevice, CauseRouterHiddenByVPN, CauseRouterSilent, CauseRouterUncertain,
	CauseRouterNotMeasured, CauseOnlyTarget, CauseNoInternetTarget, CauseScatteredLoss, CauseNetworkChange,
	CauseRouterRestart, CauseDeviceRestart,
}

// hidesRouter returns true if a VPN probably blocks the pings to a router target. Many VPNs block all packets
// to the local network.
func (link Link) hidesRouter(readings []Reading) bool {
	return link.describeTunnel() != "" && slices.ContainsFunc(readings, func(reading Reading) bool {
		return reading.Layer == LayerRouter && (!reading.isMeasured() || reading.WasSilentBefore)
	})
}
