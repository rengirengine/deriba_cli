package icmp

import (
	"net"
	"syscall"
)

// ipStripHeader is IP_STRIPHDR from <netinet/in.h>. With this option, macOS delivers ICMP datagrams without
// the IPv4 header.
const ipStripHeader = 0x17

// datagramSocketsDeliverRouterReplies is true because macOS delivers the "time exceeded" messages of routers
// to the datagram socket that sent the echo request, for ICMP and ICMPv6. The IPv4 messages retain their IPv4
// header even with IP_STRIPHDR.
const datagramSocketsDeliverRouterReplies = true

func prepareDatagramSocket(fileDescriptor int, ipVersion int) {
	if ipVersion == 4 {
		// The error is ignored, because stripIPv4HeaderIfPresent removes the header if the option has no effect.
		_ = syscall.SetsockoptInt(fileDescriptor, syscall.IPPROTO_IP, ipStripHeader, 1)
	}
}

// IP_BOUND_IF from <netinet/in.h> and IPV6_BOUND_IF from <netinet6/in6.h>
const (
	ipBoundInterface   = 25
	ipv6BoundInterface = 125
)

// BindToInterface makes the socket send over the interface even if the routing table selects a VPN.
func BindToInterface(fileDescriptor uintptr, ipVersion int, networkInterface *net.Interface) error {
	if ipVersion == 6 {
		return syscall.SetsockoptInt(int(fileDescriptor), syscall.IPPROTO_IPV6, ipv6BoundInterface, networkInterface.Index)
	}
	return syscall.SetsockoptInt(int(fileDescriptor), syscall.IPPROTO_IP, ipBoundInterface, networkInterface.Index)
}
