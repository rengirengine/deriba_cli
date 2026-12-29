package icmp

import (
	"net"
	"syscall"
)

// datagramSocketsDeliverRouterReplies is false because Linux reports the "time exceeded" messages of routers
// through the error queue of a datagram socket, which this package does not read.
const datagramSocketsDeliverRouterReplies = false

// Datagram sockets on Linux do not require additional options.
func prepareDatagramSocket(_ int, _ int) {
}

// BindToInterface makes the socket send over the interface even if the routing table selects a VPN.
func BindToInterface(fileDescriptor uintptr, _ int, networkInterface *net.Interface) error {
	return syscall.SetsockoptString(int(fileDescriptor), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, networkInterface.Name)
}
