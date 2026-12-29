package probe

// The operating system describes failed pings with messages such as "no route to host", "can't assign
// requested address" and "no buffer space available". This file appends a hint about the cause, such as a
// missing permission, a firewall or a source address from another network. A hint must state only what the
// error and the state of the system show.

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"deriba/internal/textfmt"
)

const (
	// firewallHint explains EPERM and EACCES. Linux returns EPERM when a packet filter rejects the packet, and
	// EACCES for a route of the type "prohibit". The kill switch of a VPN uses such a filter or route to block
	// traffic outside the tunnel, including traffic to the local network.
	firewallHint = "The firewall of this computer or the kill switch of a VPN may block this traffic"
	// blockedOnMacOSHint explains EHOSTUNREACH on macOS when the system has a route to the destination. macOS
	// also returns this error for packets that its network policies or its packet filter reject (see rip_output
	// in bsd/netinet/raw_ip.c and pf_inet_hook in bsd/net/pf_ioctl.c of XNU).
	blockedOnMacOSHint = "macOS has a route to this address, but the firewall of this Mac or the kill switch of a VPN may block the traffic"
	disconnectedHint   = "The computer does not have a route to this address at the moment, for example because it is not connected to a network"
	// busyInterfaceHint explains ENOBUFS. The queue of the interface is full, which happens with a weak Wi-Fi
	// signal and while the interface changes networks.
	busyInterfaceHint = "The network interface did not accept the packet, for example because the Wi-Fi signal is weak or the interface is reconnecting"
)

// withSendHint appends the hint of sendHint to the message of a failed echo request.
func withSendHint(operatingSystem string, message string, err error) string {
	return appendHint(message, sendHint(operatingSystem, err))
}

// longestConnectionMessage is the maximum length of a message in characters, without its hint.
const longestConnectionMessage = 300

// withConnectionHint appends the hint of connectionHint to the message of a failed connection.
//
// The server can put its own text into the message, for example through the names in its certificate, and the
// server of a hotspot may be malicious. Therefore, the message is shortened and contains only printable
// characters.
func withConnectionHint(operatingSystem string, message string, err error) string {
	printableMessage := textfmt.Shorten(textfmt.Printable(message), longestConnectionMessage)
	return appendHint(printableMessage, connectionHint(operatingSystem, err))
}

// appendHint appends the hint as a second sentence. Like the messages, hints do not end with a period.
func appendHint(message string, hint string) string {
	if hint == "" {
		return message
	}
	return message + ". " + hint
}

// connectionHint returns the hint for a failed connection, or an empty string if the error does not need an
// explanation.
//
// The permission for the local network is checked first, because macOS reports a missing permission with the
// error of a missing route. Routers can also cause the errors of a missing route. Therefore, disconnectedHint
// requires that the system itself does not have a route to the destination.
func connectionHint(operatingSystem string, err error) string {
	switch {
	case err == nil:
		return ""
	case mayLackLocalNetworkPermission(operatingSystem, err) && hasTunnelToInternet():
		return localNetworkBehindTunnelHint
	case mayLackLocalNetworkPermission(operatingSystem, err):
		return localNetworkHint
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return firewallHint
	}
	destination, hasDestination := destinationOf(err)
	if isMissingRouteError(err) && hasDestination && !hasRouteTo(destination) {
		return disconnectedHint
	}
	return ""
}

// sendHint returns the hint for a failed echo request, or an empty string if the error does not need an
// explanation. The sockets of the echo requests are not connected, so their errors come from this computer
// and never from a router. If macOS returns EHOSTUNREACH although it has a route, the system itself rejected
// the packet.
func sendHint(operatingSystem string, err error) string {
	hint := connectionHint(operatingSystem, err)
	if hint != "" {
		return hint
	}
	_, hasDestination := destinationOf(err)
	switch {
	case operatingSystem == "darwin" && hasDestination && errors.Is(err, syscall.EHOSTUNREACH):
		return blockedOnMacOSHint
	case errors.Is(err, syscall.ENOBUFS):
		return busyInterfaceHint
	}
	return ""
}

func isMissingRouteError(err error) bool {
	return errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)
}

// destinationOf returns the address to which the failed operation sent or connected. The second result is
// false if the error does not contain an IP address.
func destinationOf(err error) (netip.Addr, bool) {
	var operationError *net.OpError
	if !errors.As(err, &operationError) {
		return netip.Addr{}, false
	}
	address := ipAddressOf(operationError.Addr)
	destination, isValid := netip.AddrFromSlice(address.IP)
	if !isValid {
		return netip.Addr{}, false
	}
	return destination.Unmap().WithZone(address.Zone), true
}

// hasRouteTo is a variable so that tests can replace it.
var hasRouteTo = func(destination netip.Addr) bool {
	_, hasRoute := sourceAddressTo(destination)
	return hasRoute
}

// hasTunnelToInternet returns true if packets to the internet leave through a point-to-point interface, such
// as the tunnel of a VPN. Tests replace it.
var hasTunnelToInternet = func() bool {
	return systemInternetPath(4).isPointToPoint || systemInternetPath(6).isPointToPoint
}

// withSourceAddressHint appends a hint to the error EADDRNOTAVAIL ("can't assign requested address") if the
// source address of the probe does not belong to this computer. This occurs when a laptop with a configured
// source address connects to another network.
func withSourceAddressHint(message string, sourceAddress string, err error) string {
	source, parseError := netip.ParseAddr(sourceAddress)
	if parseError != nil || !errors.Is(err, syscall.EADDRNOTAVAIL) {
		return message
	}
	if hasInterfaceWithAddress(source.Unmap()) {
		return message
	}
	hint := fmt.Sprintf("The source address %s does not belong to a network interface of this computer at the moment, "+
		"for example because the computer is connected to another network", source)
	return appendHint(message, hint)
}

// hasInterfaceWithAddress is a variable so that tests can replace it.
var hasInterfaceWithAddress = func(address netip.Addr) bool {
	interfaceName, _ := interfaceWithAddress(address)
	return interfaceName != ""
}
