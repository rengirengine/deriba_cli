package probe

// The sampler counts a failed ping as lost, as not sent or not at all, depending on the reason. For example,
// a missing response can be caused by the network, but a packet that a firewall on this computer blocks says
// nothing about the network. This file determines the reason from the error of a ping, a check or a socket.
// The messages contain the hints of error_hints.go.

import (
	"errors"
	"net"
	"syscall"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

// destinationKind is a group of destinations that macOS treats alike. macOS can reject the packets to one
// group and deliver those to the others. For example, the permission for the local network affects only one
// place, and a VPN with an IPv4-only tunnel can block IPv6.
type destinationKind struct {
	place     destinationPlace
	ipVersion int
}

type destinationPlace int

const (
	destinationOnThisComputer destinationPlace = iota
	destinationOnLocalNetwork
	destinationBeyondLocalNetwork
)

func destinationKindOf(address net.IPAddr) destinationKind {
	place := destinationBeyondLocalNetwork
	switch {
	case address.IP.IsLoopback():
		place = destinationOnThisComputer
	case isOnLocalNetwork(address.IP):
		place = destinationOnLocalNetwork
	}
	return destinationKind{place: place, ipVersion: ipVersionOf(address)}
}

// kindOf returns the kind of the destination in the current network. It caches the result, because reading
// the interfaces of the computer takes longer than sending a ping.
func (run *samplingRun) kindOf(address string) destinationKind {
	kind, isKnown := run.destinationKinds[address]
	if !isKnown {
		kind = destinationKindOf(addressFromText(address))
		run.destinationKinds[address] = kind
	}
	return kind
}

// hasNewWay returns true if an IP version reaches the internet through a different connection than before.
// Earlier responses then no longer prove that macOS permits the packets, because a VPN may block them. They
// remain valid if an IP version only loses its connection, for example when the IPv6 route expires while the
// router is down.
func hasNewWay(earlier NetworkDescription, present NetworkDescription) bool {
	return takesNewWay(4, earlier.IPv4, present.IPv4) || takesNewWay(6, earlier.IPv6, present.IPv6)
}

func takesNewWay(ipVersion int, earlier IPVersionDescription, present IPVersionDescription) bool {
	tookSameWay := earlier.ReachesInternet && earlier.summary(ipVersion) == present.summary(ipVersion)
	return present.ReachesInternet && !tookSameWay
}

// sendFailure returns the failure of an echo request that could not be sent. hasAnswered is true if a
// destination of the same kind has responded in the current network (see reasonOfUnreachableHost).
func sendFailure(operatingSystem string, err error, hasAnswered bool) sampler.Failure {
	reason, isKnown := reasonOfSystemError(operatingSystem, err, hasAnswered)
	if !isKnown {
		reason = sampler.ReasonSendFailed
	}
	return sampler.Failure{
		Reason:  reason,
		Message: withSendHint(operatingSystem, "cannot send an echo request: "+err.Error(), causeOnThisComputer(reason, err)),
	}
}

// causeOnThisComputer returns the error for which a message can contain a hint. It returns nil if the
// destination did not respond, because the hints explain why this computer did not send a packet.
func causeOnThisComputer(reason sampler.Reason, err error) error {
	if reason == sampler.ReasonNoAnswer {
		return nil
	}
	return err
}

// socketFailure returns the failure for a socket that could not be opened. A configured source address is
// missing when a laptop has moved to another network. All other errors, such as a missing permission, have
// their cause on this computer.
func socketFailure(options icmp.ListenOptions, err error) sampler.Failure {
	reason := sampler.ReasonBlocked
	if errors.Is(err, syscall.EADDRNOTAVAIL) {
		reason = sampler.ReasonNoRoute
	}
	return sampler.Failure{
		Reason:  reason,
		Message: withSourceAddressHint(err.Error(), options.SourceAddress, err),
	}
}

// checkFailure returns the failure of a check. For hasAnswered, see sendFailure.
func checkFailure(operatingSystem string, err error, hasAnswered bool) sampler.Failure {
	reason := reasonOfCheckError(operatingSystem, err, hasAnswered)
	return sampler.Failure{
		Reason:  reason,
		Message: withConnectionHint(operatingSystem, err.Error(), causeOnThisComputer(reason, err)),
	}
}

func reasonOfCheckError(operatingSystem string, err error, hasAnswered bool) sampler.Reason {
	var wrongAnswer *wrongAnswerError
	var lookupError *net.DNSError
	var networkError net.Error
	systemReason, isSystemError := reasonOfSystemError(operatingSystem, err, hasAnswered)
	switch {
	case errors.As(err, &wrongAnswer):
		return sampler.ReasonWrongAnswer
	case errors.As(err, &lookupError):
		return sampler.ReasonNoAddress
	case isSystemError:
		return systemReason
	case errors.Is(err, syscall.ECONNREFUSED):
		return sampler.ReasonRefused
	case errors.As(err, &networkError) && networkError.Timeout():
		return sampler.ReasonNoAnswer
	}
	return sampler.ReasonFailed
}

// reasonOfSystemError returns the reason for errors that mean that a packet did not leave the computer or
// that the next hop did not respond. The second result is false for all other errors.
func reasonOfSystemError(operatingSystem string, err error, hasAnswered bool) (sampler.Reason, bool) {
	switch {
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return sampler.ReasonBlocked, true
	case errors.Is(err, syscall.ENETDOWN), errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EADDRNOTAVAIL):
		return sampler.ReasonNoRoute, true
	case errors.Is(err, syscall.EHOSTUNREACH):
		return reasonOfUnreachableHost(operatingSystem, err, hasAnswered), true
	case errors.Is(err, syscall.EHOSTDOWN):
		return sampler.ReasonNoAnswer, true
	}
	return "", false
}

// reasonOfUnreachableHost returns the reason for EHOSTUNREACH. Operating systems return this error if there
// is no route, and also if the next hop does not respond, for example a router without power.
//
// macOS returns the same error for packets that it rejects itself (see blockedOnMacOSHint and
// localNetworkHint), which says nothing about the network. The error counts as such a rejection until a
// destination of the same kind has responded, because a response proves that macOS permits the packets.
func reasonOfUnreachableHost(operatingSystem string, err error, hasAnswered bool) sampler.Reason {
	destination, hasDestination := destinationOf(err)
	switch {
	case !hasDestination || !hasRouteTo(destination):
		return sampler.ReasonNoRoute
	case operatingSystem == "darwin" && !hasAnswered:
		return sampler.ReasonBlocked
	}
	return sampler.ReasonNoAnswer
}
