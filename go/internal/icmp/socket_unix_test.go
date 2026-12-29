//go:build unix

package icmp

import (
	"syscall"
	"testing"
)

// The test reads the socket options back. Replies cannot show whether a sender applied them, because the
// loopback interface does not decrement the time to live.
func TestSendersHaveTheTimeToLiveAndTheTypeOfService(t *testing.T) {
	options := map[int]struct{ level, timeToLive, typeOfService int }{
		4: {level: syscall.IPPROTO_IP, timeToLive: syscall.IP_TTL, typeOfService: syscall.IP_TOS},
		6: {level: syscall.IPPROTO_IPV6, timeToLive: syscall.IPV6_UNICAST_HOPS, typeOfService: syscall.IPV6_TCLASS},
	}
	for _, ipVersion := range []int{4, 6} {
		socket := listenOrSkip(t, ListenOptions{IPVersion: ipVersion, NeedsRouterReplies: true, TypeOfService: 0x10})
		defer socket.Close()
		option := options[ipVersion]
		for _, timeToLive := range []int{1, 2, 255} {
			sender, err := socket.OpenSender(timeToLive)
			if err != nil {
				t.Fatalf("IPv%d, time to live %d: %v", ipVersion, timeToLive, err)
			}
			defer sender.Close()
			if got := integerSocketOption(t, sender, option.level, option.timeToLive); got != timeToLive {
				t.Fatalf("IPv%d: the sender has the time to live %d, want %d", ipVersion, got, timeToLive)
			}
			if got := integerSocketOption(t, sender, option.level, option.typeOfService); got != 0x10 {
				t.Fatalf("IPv%d: the sender has the type of service %#x, want 0x10", ipVersion, got)
			}
		}
	}
}

func integerSocketOption(t *testing.T, socket *Socket, level int, option int) int {
	t.Helper()
	syscallConnection, isSyscallConnection := socket.connection.(syscall.Conn)
	if !isSyscallConnection {
		t.Fatalf("the connection %T does not offer its file descriptor", socket.connection)
	}
	rawConnection, err := syscallConnection.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var value int
	var optionError error
	err = rawConnection.Control(func(fileDescriptor uintptr) {
		value, optionError = syscall.GetsockoptInt(int(fileDescriptor), level, option)
	})
	if err != nil || optionError != nil {
		t.Fatalf("reading the socket option %d of the level %d: %v, %v", option, level, err, optionError)
	}
	return value
}
