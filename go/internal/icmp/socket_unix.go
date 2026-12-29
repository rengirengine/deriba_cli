//go:build unix

package icmp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
)

// listenUnprivilegedDatagram opens a "ping socket" (SOCK_DGRAM with IPPROTO_ICMP or IPPROTO_ICMPV6).
func listenUnprivilegedDatagram(ipVersion int, source net.IP) (*Socket, error) {
	family := syscall.AF_INET
	protocol := syscall.IPPROTO_ICMP
	if ipVersion == 6 {
		family = syscall.AF_INET6
		protocol = syscall.IPPROTO_ICMPV6
	}
	fileDescriptor, err := syscall.Socket(family, syscall.SOCK_DGRAM, protocol)
	if err != nil {
		return nil, fmt.Errorf("unprivileged ICMP datagram socket: %w", err)
	}
	syscall.CloseOnExec(fileDescriptor)
	// Linux assigns the echo identifier during the bind. Therefore, the socket is bound even without a source
	// address.
	err = syscall.Bind(fileDescriptor, bindAddress(ipVersion, source))
	if err != nil {
		_ = syscall.Close(fileDescriptor)
		requestedAddress := "the unspecified address"
		if source != nil {
			requestedAddress = source.String()
		}
		return nil, fmt.Errorf("cannot bind the ICMP datagram socket to %s: %w", requestedAddress, err)
	}
	prepareDatagramSocket(fileDescriptor, ipVersion)
	file := os.NewFile(uintptr(fileDescriptor), "icmp-datagram")
	connection, err := net.FilePacketConn(file)
	// FilePacketConn duplicated the descriptor, so this copy must be closed.
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("unprivileged ICMP datagram socket: %w", err)
	}
	socket := &Socket{
		connection:     connection,
		kind:           SocketKindUnprivilegedDatagram,
		ipVersion:      ipVersion,
		echoIdentifier: randomEchoIdentifier(),
	}
	if runtime.GOOS == "linux" {
		// Linux overwrites the echo identifier with the "port" of the socket and delivers only the replies with
		// that identifier.
		localAddress, isUDPAddress := connection.LocalAddr().(*net.UDPAddr)
		if isUDPAddress {
			socket.echoIdentifier = uint16(localAddress.Port)
		}
	}
	return socket, nil
}

// bindAddress returns the unspecified address of the IP version if source is nil.
func bindAddress(ipVersion int, source net.IP) syscall.Sockaddr {
	if ipVersion == 4 {
		address := &syscall.SockaddrInet4{}
		if source != nil {
			copy(address.Addr[:], source.To4())
		}
		return address
	}
	address := &syscall.SockaddrInet6{}
	if source != nil {
		copy(address.Addr[:], source.To16())
	}
	return address
}

// setTypeOfService sets the IPv4 type-of-service byte or the IPv6 traffic class.
func setTypeOfService(connection net.PacketConn, ipVersion int, typeOfService int) error {
	if ipVersion == 4 {
		return setIntegerSocketOption(connection, syscall.IPPROTO_IP, syscall.IP_TOS, typeOfService)
	}
	return setIntegerSocketOption(connection, syscall.IPPROTO_IPV6, syscall.IPV6_TCLASS, typeOfService)
}

// setTimeToLive sets the IPv4 time to live or the IPv6 hop limit.
func setTimeToLive(connection net.PacketConn, ipVersion int, timeToLive int) error {
	if ipVersion == 4 {
		return setIntegerSocketOption(connection, syscall.IPPROTO_IP, syscall.IP_TTL, timeToLive)
	}
	return setIntegerSocketOption(connection, syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS, timeToLive)
}

// socketBufferBytes is the requested size of the receive and send buffers. The default on macOS is 8 KiB
// (net.inet.raw.recvspace and net.inet.raw.maxdgram). With this default, the kernel refuses to send payloads
// of more than about 8150 bytes and discards larger replies and bursts of replies without an error. 256 KiB
// holds at least two ICMP messages of the largest size, 65535 bytes. Linux silently limits the size to
// net.core.rmem_max or net.core.wmem_max.
const socketBufferBytes = 256 * 1024

func setBufferSizes(connection net.PacketConn, receiveBufferBytes int, sendBufferBytes int) {
	// The errors are ignored, because the default buffers suffice for small messages.
	_ = setIntegerSocketOption(connection, syscall.SOL_SOCKET, syscall.SO_RCVBUF, receiveBufferBytes)
	_ = setIntegerSocketOption(connection, syscall.SOL_SOCKET, syscall.SO_SNDBUF, sendBufferBytes)
}

// datagramSocketsAreUnavailable returns true if the system does not permit (EACCES, EPERM) or support
// (EPROTONOSUPPORT, EPROTOTYPE, EAFNOSUPPORT) unprivileged datagram sockets. A raw socket may still be
// available. Linux returns EACCES to users outside net.ipv4.ping_group_range, for example.
func datagramSocketsAreUnavailable(err error) bool {
	unavailableErrors := []syscall.Errno{syscall.EACCES, syscall.EPERM, syscall.EPROTONOSUPPORT, syscall.EPROTOTYPE, syscall.EAFNOSUPPORT}
	for _, unavailableError := range unavailableErrors {
		if errors.Is(err, unavailableError) {
			return true
		}
	}
	return false
}

func isPermissionError(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

func setIntegerSocketOption(connection net.PacketConn, level int, option int, value int) error {
	syscallConnection, hasFileDescriptor := connection.(syscall.Conn)
	if !hasFileDescriptor {
		return errors.New("socket does not provide a file descriptor")
	}
	rawConnection, err := syscallConnection.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	err = rawConnection.Control(func(fileDescriptor uintptr) {
		optionErr = syscall.SetsockoptInt(int(fileDescriptor), level, option, value)
	})
	if err != nil {
		return err
	}
	return optionErr
}
