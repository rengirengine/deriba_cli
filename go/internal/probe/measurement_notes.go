package probe

import (
	"fmt"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// The notes for ipversion = auto (see lookupEitherVersion).
const (
	overIPv6Note      = "Deriba measured the targets over IPv6 according to ipversion = auto, because the computer can reach the internet only over IPv6."
	ownRouteNote      = "Targets with IPv4 addresses were measured over IPv4, because the computer has IPv4 routes to these addresses."
	hostsOverIPv6Note = "Deriba measured the hosts without a usable IPv4 address over IPv6 according to ipversion = auto."
)

// noteSockets wraps openSocket and records which sockets were opened or failed.
func (collector *measurementCollector) noteSockets(openSocket openSocketFunction) openSocketFunction {
	return func(options icmp.ListenOptions) (echoSocket, error) {
		socket, err := openSocket(options)
		if err != nil {
			collector.hasSocketError = true
			message := socketFailure(options, err).Message
			collector.addSocketNote(fmt.Sprintf("Deriba could not open an ICMPv%d socket: %s.", options.IPVersion, message))
			return nil, err
		}
		collector.openedSockets = append(collector.openedSockets, options)
		collector.addSocketNote(fmt.Sprintf("Deriba sent the ICMPv%d echo requests to %s through the %s.", options.IPVersion, receiversOf(options), socket))
		return socket, nil
	}
}

// addSocketNote ignores a note that already exists, because a failed socket is opened again for each ping.
func (collector *measurementCollector) addSocketNote(note string) {
	if !slices.Contains(collector.socketNotes, note) {
		collector.socketNotes = append(collector.socketNotes, note)
	}
}

func receiversOf(options icmp.ListenOptions) string {
	if options.NeedsRouterReplies {
		return "the routers"
	}
	return "the targets"
}

// methodNotes returns the notes about the probe method, the IP versions and the network.
func (collector *measurementCollector) methodNotes(sampling *Sampling, network *networkFacts) []string {
	var notes []string
	method := probeTypesByName[collector.probeType].method
	if method != "" {
		notes = append(notes, method)
	}
	if collector.followsNetwork(sampling) {
		notes = append(notes, ipVersionNotes(collector.pingedAddresses(), network)...)
	}
	return append(notes, network.notes()...)
}

// followsNetwork returns true for a measurement with ipversion = auto.
func (collector *measurementCollector) followsNetwork(sampling *Sampling) bool {
	return slices.ContainsFunc(collector.targets, func(target *collectedTarget) bool {
		echo := sampling.targets[target.identifier].echo
		return echo != nil && echo.followsNetwork
	})
}

// pingedAddresses returns the addresses of the targets to which at least one ping was sent.
func (collector *measurementCollector) pingedAddresses() []netip.Addr {
	var addresses []netip.Addr
	for _, target := range collector.targets {
		hasSentPings := slices.ContainsFunc(target.pings, func(ping sampler.Ping) bool {
			return ping.Outcome == sampler.OutcomeAnswered || ping.Outcome == sampler.OutcomeLost
		})
		if hasSentPings {
			addresses = append(addresses, netip.MustParseAddr(target.address))
		}
	}
	return addresses
}

// ipVersionNotes returns the notes about the IP versions for ipversion = auto. Some targets can be measured
// over IPv4 and others over IPv6. networkFacts.notes covers the targets that were reached through the CLAT of
// macOS.
func ipVersionNotes(addresses []netip.Addr, network *networkFacts) []string {
	usesIPv6 := slices.ContainsFunc(addresses, netip.Addr.Is6)
	hasOwnRoute := slices.ContainsFunc(addresses, func(address netip.Addr) bool {
		return address.Is4() && network.routeTo(address) == routeOwn
	})
	var notes []string
	switch {
	case usesIPv6 && network.hasIPv6Alone():
		notes = append(notes, overIPv6Note)
	case usesIPv6:
		notes = append(notes, hostsOverIPv6Note)
	}
	if hasOwnRoute && network.hasIPv6Alone() {
		notes = append(notes, ownRouteNote)
	}
	return notes
}

// interruptionNotes returns the note about the time during which the computer slept or the process was
// stopped.
func interruptionNotes(interruptedFor time.Duration) []string {
	if interruptedFor == 0 {
		return nil
	}
	seconds := int64(interruptedFor.Round(time.Second) / time.Second)
	note := fmt.Sprintf("Deriba does not count the pings of about %s, because the computer was asleep, its clock was set back or the command was suspended. %s",
		textfmt.Duration(seconds), keepAwakeHint(runtime.GOOS))
	return []string{note}
}

func keepAwakeHint(operatingSystem string) string {
	if operatingSystem == "darwin" {
		return "If you want to keep the Mac awake during the measurement, leave its lid open and run `caffeinate -i deriba ping ...`."
	}
	return "If you want to keep the computer awake during the measurement, run `systemd-inhibit deriba ping ...`."
}

// connectionNotes returns the notes about a change of the internet connection and about a VPN. The result is
// empty if only this computer was measured, because these packets do not leave it.
func (collector *measurementCollector) connectionNotes(atStart NetworkDescription, atEnd NetworkDescription) []string {
	if !slices.ContainsFunc(collector.pingedAddresses(), isOnAnotherComputer) {
		return nil
	}
	var notes []string
	if atStart.Summary() != atEnd.Summary() {
		notes = append(notes, fmt.Sprintf("The results belong to two internet connections, which were %s at the start and %s at the end of the measurement.",
			atStart.Summary(), atEnd.Summary()))
	}
	interfaceNames := atEnd.PointToPointInterfaces()
	if len(interfaceNames) > 0 {
		notes = append(notes, pointToPointNote(interfaceNames))
	}
	return notes
}

func isOnAnotherComputer(address netip.Addr) bool {
	return !address.IsLoopback()
}

func pointToPointNote(interfaceNames []string) string {
	interfaces := "the point-to-point interface " + interfaceNames[0] + ", which usually belongs to a VPN"
	if len(interfaceNames) > 1 {
		interfaces = "the point-to-point interfaces " + strings.Join(interfaceNames, " and ") + ", which usually belong to a VPN"
	}
	return fmt.Sprintf("The computer sends its internet traffic through %s. Therefore, the round-trip times include the path to the VPN server, except for the host %s, which is the router of the local network.",
		interfaces, GatewayHost)
}
