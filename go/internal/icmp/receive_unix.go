//go:build unix

package icmp

// This file reads packets together with the time at which the kernel received them (SO_TIMESTAMP). The
// process reads a packet later than it arrives: usually by a few microseconds, but by milliseconds on a busy
// computer or if macOS runs the process at a low priority. Round-trip times must not include this delay.

import (
	"bytes"
	"encoding/binary"
	"net"
	"syscall"
	"time"
)

// controlBufferBytes is sufficient for the timestamp message of a packet, which occupies 32 bytes on 64-bit
// systems.
const controlBufferBytes = 128

// enableReceiveTimestamps sets SO_TIMESTAMP. If it returns false, readPacket uses the time at which the
// process reads the packet.
func enableReceiveTimestamps(connection net.PacketConn) bool {
	err := setIntegerSocketOption(connection, syscall.SOL_SOCKET, syscall.SO_TIMESTAMP, 1)
	return err == nil
}

// readPacket returns the length of the next packet, the address of its sender and its time of arrival (see
// Reply.ReceivedAt). Packets from raw IPv4 sockets start with their IPv4 header.
func (socket *Socket) readPacket(buffer []byte) (int, net.IP, time.Time, error) {
	if !socket.hasReceiveTimestamps {
		byteCount, sender, err := socket.connection.ReadFrom(buffer)
		return byteCount, ipAddressOf(sender), time.Now(), err
	}
	byteCount, controlByteCount, sender, err := socket.readMessage(buffer)
	if err != nil {
		return 0, nil, time.Time{}, err
	}
	receivedAt, hasKernelTime := kernelReceiveTime(socket.controlBuffer[:controlByteCount])
	if !hasKernelTime {
		receivedAt = time.Now()
	}
	return byteCount, sender, receivedAt, nil
}

// readMessage reads the next packet into buffer and its control messages into socket.controlBuffer. It
// returns both lengths and the address of the sender. ReadMsgIP does not remove the IPv4 header.
func (socket *Socket) readMessage(buffer []byte) (int, int, net.IP, error) {
	switch connection := socket.connection.(type) {
	case *net.UDPConn:
		byteCount, controlByteCount, _, sender, err := connection.ReadMsgUDP(buffer, socket.controlBuffer)
		if sender == nil {
			return byteCount, controlByteCount, nil, err
		}
		return byteCount, controlByteCount, sender.IP, err
	case *net.IPConn:
		byteCount, controlByteCount, _, sender, err := connection.ReadMsgIP(buffer, socket.controlBuffer)
		if sender == nil {
			return byteCount, controlByteCount, nil, err
		}
		return byteCount, controlByteCount, sender.IP, err
	}
	byteCount, sender, err := socket.connection.ReadFrom(buffer)
	return byteCount, 0, ipAddressOf(sender), err
}

// kernelReceiveTime returns the receive time from the control messages of a packet. The kernel sends it as a
// struct timeval in an SCM_TIMESTAMP message.
func kernelReceiveTime(control []byte) (time.Time, bool) {
	messages, err := syscall.ParseSocketControlMessage(control)
	if err != nil {
		return time.Time{}, false
	}
	for _, message := range messages {
		if message.Header.Level != syscall.SOL_SOCKET || message.Header.Type != syscall.SCM_TIMESTAMP {
			continue
		}
		var timeval syscall.Timeval
		err := binary.Read(bytes.NewReader(message.Data), binary.NativeEndian, &timeval)
		if err != nil {
			continue
		}
		return time.Unix(timeval.Unix()), true
	}
	return time.Time{}, false
}
