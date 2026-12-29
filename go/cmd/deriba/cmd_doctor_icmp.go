package main

// This file contains the checks of `deriba doctor` for the sockets of the
// probes that send ICMP echo requests themselves.

import (
	"fmt"

	"deriba/internal/config"
	"deriba/internal/icmp"
	"deriba/internal/probe"
)

// checkICMPSockets checks the ICMP sockets and whether the first ping of a new socket is delayed (see
// checkFirstPingDelay). The argument configuration is nil if it could not be loaded.
func checkICMPSockets(invocation *invocation, configuration *config.Configuration) doctorSection {
	_, isSandboxed := appSandboxContainer(invocation)
	section := icmpSocketSection(configuration, isSandboxed)
	firstPingItems, firstPingNotes := checkFirstPingDelay()
	section.items = append(section.items, firstPingItems...)
	section.notes = append(section.notes, firstPingNotes...)
	return section
}

// icmpSocketSection checks the ICMP sockets. It does not open raw sockets inside the App Sandbox of the App
// Store version, because the sandbox denies them and records each attempt as a violation.
func icmpSocketSection(configuration *config.Configuration, isSandboxed bool) doctorSection {
	section := doctorSection{
		kind:  doctorSectionICMP,
		title: "ICMP sockets (for the probes ICMP, ICMPv6, Traceroute and Traceroute6)",
		items: []doctorItem{checkICMPSocketKind(icmp.SocketKindUnprivilegedDatagram)},
	}
	if isSandboxed {
		appStoreSocket := doctorItem{
			status: doctorAbsent,
			text:   "The App Store version of Deriba uses only unprivileged datagram sockets, because the App Sandbox of macOS denies raw sockets.",
		}
		section.items = append(section.items, appStoreSocket)
	} else {
		section.items = append(section.items, checkICMPSocketKind(icmp.SocketKindRaw))
	}
	_, err := icmp.WorkingSocketKind(socketKindToOpen(icmp.SocketKindAutomatic, isSandboxed))
	if err != nil {
		noSocket := doctorItem{
			status: doctorProblem,
			text:   "Deriba cannot measure with the probes ICMP, ICMPv6, Traceroute and Traceroute6, because it cannot open any ICMP socket. " + icmp.PermissionHint() + ".",
		}
		section.items = append(section.items, noSocket)
	}
	section.items = append(section.items, checkRouterReplySockets(configuration, isSandboxed)...)
	return section
}

// socketKindToOpen returns the kind of socket that the doctor opens to check the requested kind. Inside the
// App Sandbox, it replaces the automatic choice with the unprivileged datagram socket. Otherwise, the
// automatic choice would try a raw socket if the sandbox denied the datagram socket.
func socketKindToOpen(requestedKind icmp.SocketKind, isSandboxed bool) icmp.SocketKind {
	if isSandboxed && requestedKind == icmp.SocketKindAutomatic {
		return icmp.SocketKindUnprivilegedDatagram
	}
	return requestedKind
}

// checkRouterReplySockets checks whether this process can open the sockets that receive the replies of
// routers. It checks the socket setting of each probe that measures hops and has targets. Probes with
// ipversion = auto need the sockets of both IP versions. If the configuration does not contain such a probe,
// a socket that cannot be opened is not a problem.
func checkRouterReplySockets(configuration *config.Configuration, isSandboxed bool) []doctorItem {
	probeNames := hopProbeNames(configuration)
	if len(probeNames) == 0 {
		var items []doctorItem
		for _, ipVersion := range []int{4, 6} {
			socketKind, err := openRouterReplySocket(socketKindToOpen(icmp.SocketKindAutomatic, isSandboxed), ipVersion)
			if err != nil {
				items = append(items, doctorItem{
					status: doctorAbsent,
					text:   fmt.Sprintf("%s cannot receive the replies of IPv%d routers, which the other probes do not require: %v.", routerReplyProbes(ipVersion), ipVersion, err),
				})
				continue
			}
			items = append(items, doctorItem{
				status: doctorOK,
				text:   fmt.Sprintf("%s can receive the replies of IPv%d routers through %s.", routerReplyProbes(ipVersion), ipVersion, describeSockets(socketKind)),
			})
		}
		return items
	}
	var items []doctorItem
	for _, probeName := range probeNames {
		// The configuration check has already accepted the settings. The default of socket is the automatic choice,
		// which is also the zero value.
		instance := configuration.Probes[probeName]
		requestedKind, _ := icmp.ParseSocketKind(instance.Settings["socket"].Value)
		description, _ := probe.DescribeType(instance.Type)
		if !followsNetwork(instance, description) {
			items = append(items, routerReplyItem(probeName, "routers", requestedKind, description.IPVersion, isSandboxed))
			continue
		}
		for _, ipVersion := range []int{4, 6} {
			routers := fmt.Sprintf("IPv%d routers", ipVersion)
			items = append(items, routerReplyItem(probeName, routers, requestedKind, ipVersion, isSandboxed))
		}
	}
	return items
}

// routerReplyItem reports whether the probe can open the socket that receives the replies of routers over the
// IP version. The argument routers describes these routers in the text of the item. The App Store version
// does not support raw sockets. Therefore, the setting socket = raw is a problem inside the App Sandbox, and
// the function does not open the socket.
func routerReplyItem(probeName string, routers string, requestedKind icmp.SocketKind, ipVersion int, isSandboxed bool) doctorItem {
	if isSandboxed && requestedKind == icmp.SocketKindRaw {
		return doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("The probe %s cannot receive the replies of %s, because the App Store version does not support the setting socket = raw.", probeName, routers),
		}
	}
	socketKind, err := openRouterReplySocket(socketKindToOpen(requestedKind, isSandboxed), ipVersion)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("The probe %s cannot receive the replies of %s: %v.", probeName, routers, err),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("The probe %s can receive the replies of %s through %s.", probeName, routers, describeSockets(socketKind)),
	}
}

// routerReplyProbes returns the probes that need the replies of routers over the IP version. Traceroute
// probes with ipversion = auto measure over either version (see followsNetwork).
func routerReplyProbes(ipVersion int) string {
	if ipVersion == 6 {
		return "Traceroute6 probes and Traceroute probes with ipversion = auto"
	}
	return "Traceroute probes"
}

func hopProbeTypeName(ipVersion int) string {
	if ipVersion == 6 {
		return "Traceroute6"
	}
	return "Traceroute"
}

// openRouterReplySocket opens a socket that receives the replies of routers and closes it again. It returns
// the kind of the opened socket.
func openRouterReplySocket(requestedKind icmp.SocketKind, ipVersion int) (icmp.SocketKind, error) {
	listenOptions := icmp.ListenOptions{
		IPVersion:          ipVersion,
		SocketKind:         requestedKind,
		NeedsRouterReplies: true,
	}
	socket, err := icmp.Listen(listenOptions)
	if err != nil {
		return requestedKind, err
	}
	// An error of Close is irrelevant, because the socket was opened only as a test.
	_ = socket.Close()
	return socket.Kind(), nil
}

// hopProbeNames returns the names of the probes that measure hops and have targets.
func hopProbeNames(configuration *config.Configuration) []string {
	if configuration == nil {
		return nil
	}
	var names []string
	for _, probeName := range configuration.ProbeNames() {
		instance := configuration.Probes[probeName]
		if probeTypeMeasuresHops(instance.Type) && len(configuration.TargetsOfProbe(probeName)) > 0 {
			names = append(names, probeName)
		}
	}
	return names
}

// checkICMPSocketKind checks whether this process can open unprivileged datagram sockets or raw sockets.
func checkICMPSocketKind(socketKind icmp.SocketKind) doctorItem {
	_, err := icmp.WorkingSocketKind(socketKind)
	if err == nil {
		return doctorItem{status: doctorOK, text: fmt.Sprintf("Deriba can open %s.", describeSockets(socketKind))}
	}
	purpose := ""
	if socketKind == icmp.SocketKindRaw {
		purpose = ", which it uses if unprivileged datagram sockets are not available"
	}
	return doctorItem{status: doctorAbsent, text: fmt.Sprintf("Deriba cannot open %s%s: %v.", describeSockets(socketKind), purpose, err)}
}

func describeSockets(socketKind icmp.SocketKind) string {
	if socketKind == icmp.SocketKindRaw {
		return "raw sockets"
	}
	return "unprivileged datagram sockets"
}
