// Package icmp sends and receives ICMP echo messages ("pings") without an
// external program, on macOS and Linux.
//
// Sockets are either unprivileged datagram sockets or raw sockets:
//
//   - All users can open unprivileged datagram sockets (SOCK_DGRAM with
//     IPPROTO_ICMP) on macOS. Linux allows them only for the groups in
//     net.ipv4.ping_group_range. Linux replaces the echo identifier with the
//     identifier of the socket and delivers only the replies with that
//     identifier. macOS leaves the echo identifier unchanged and prepends the
//     IPv4 header to each received packet unless IP_STRIPHDR is set.
//   - Only root and processes with CAP_NET_RAW can open raw sockets
//     (SOCK_RAW). Raw sockets receive all ICMP packets on the host, so this
//     package filters replies by their identifier.
//
// To measure the hops of a route, the package sends echo requests with a
// limited time to live or hop limit and receives the "time exceeded" messages
// of the routers. Raw sockets receive these messages on macOS and Linux,
// datagram sockets only on macOS.
package icmp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"slices"
)

const (
	typeEchoReplyIPv4   uint8 = 0
	typeEchoRequestIPv4 uint8 = 8
	typeEchoRequestIPv6 uint8 = 128
	typeEchoReplyIPv6   uint8 = 129
)

// echoHeaderBytes is the size of the type, code, checksum, identifier and sequence number.
const echoHeaderBytes = 8

// minimumIPv4HeaderBytes is the size of an IPv4 header without options.
const minimumIPv4HeaderBytes = 20

type echoMessage struct {
	messageType    uint8
	code           uint8
	identifier     uint16
	sequenceNumber uint16
	payload        []byte
}

func isIPv6EchoType(messageType uint8) bool {
	return messageType == typeEchoRequestIPv6 || messageType == typeEchoReplyIPv6
}

// marshal encodes the message. The checksum of ICMPv6 messages stays zero, because the kernel computes it
// over a pseudo header that only the kernel can build.
func (message echoMessage) marshal() []byte {
	encoded := make([]byte, echoHeaderBytes+len(message.payload))
	encoded[0] = message.messageType
	encoded[1] = message.code
	binary.BigEndian.PutUint16(encoded[4:], message.identifier)
	binary.BigEndian.PutUint16(encoded[6:], message.sequenceNumber)
	copy(encoded[echoHeaderBytes:], message.payload)
	if !isIPv6EchoType(message.messageType) {
		binary.BigEndian.PutUint16(encoded[2:], internetChecksum(encoded))
	}
	return encoded
}

var errNotEcho = errors.New("icmp: not an echo request or reply")

// parseEchoMessage decodes an ICMP echo request or reply. It verifies ICMPv4 checksums. The kernel has
// already verified ICMPv6 checksums. The payload of the result is a slice of data, not a copy.
func parseEchoMessage(data []byte, ipVersion int) (echoMessage, error) {
	if ipVersion != 4 && ipVersion != 6 {
		return echoMessage{}, fmt.Errorf("icmp: IP version %d is neither 4 nor 6", ipVersion)
	}
	if len(data) < echoHeaderBytes {
		return echoMessage{}, fmt.Errorf("icmp: %d-byte message is shorter than the 8-byte header", len(data))
	}
	message := echoMessage{
		messageType:    data[0],
		code:           data[1],
		identifier:     binary.BigEndian.Uint16(data[4:]),
		sequenceNumber: binary.BigEndian.Uint16(data[6:]),
		payload:        data[echoHeaderBytes:],
	}
	switch ipVersion {
	case 4:
		isIPv4Echo := message.messageType == typeEchoReplyIPv4 || message.messageType == typeEchoRequestIPv4
		if !isIPv4Echo {
			return echoMessage{}, errNotEcho
		}
		if internetChecksum(data) != 0 {
			return echoMessage{}, errors.New("icmp: checksum mismatch")
		}
	case 6:
		if !isIPv6EchoType(message.messageType) {
			return echoMessage{}, errNotEcho
		}
	}
	return message, nil
}

// stripIPv4HeaderIfPresent removes a leading IPv4 header. Packets from macOS datagram sockets without
// IP_STRIPHDR and from some raw sockets start with one. A first byte from 0x40 to 0x4f identifies an IPv4
// header, because the ICMP types 64 to 79 are unassigned.
func stripIPv4HeaderIfPresent(packet []byte) []byte {
	if len(packet) < minimumIPv4HeaderBytes {
		return packet
	}
	ipVersion := packet[0] >> 4
	if ipVersion != 4 {
		return packet
	}
	// The low nibble is the header length in 32-bit words.
	headerBytes := int(packet[0]&0x0f) * 4
	if headerBytes < minimumIPv4HeaderBytes || headerBytes > len(packet) {
		return packet
	}
	return packet[headerBytes:]
}

// internetChecksum returns the RFC 1071 checksum of data: the one's complement of the one's complement sum of
// its big-endian 16-bit words. A final odd byte is padded with a zero byte.
func internetChecksum(data []byte) uint16 {
	// The sum of little-endian 64-bit words with end-around carry equals the byte-swapped sum of the 16-bit
	// words, because 65536 is congruent to 1 modulo 65535. The bytes are swapped back at the end. See "byte
	// order independence" in RFC 1071.
	var sum uint64
	var carry uint64
	remaining := data
	for len(remaining) >= 8 {
		sum, carry = bits.Add64(sum, binary.LittleEndian.Uint64(remaining), carry)
		remaining = remaining[8:]
	}
	if len(remaining) > 0 {
		// Read the remaining one to seven bytes as a little-endian word padded with zeros.
		var lastWord uint64
		for _, remainingByte := range slices.Backward(remaining) {
			lastWord = lastWord<<8 | uint64(remainingByte)
		}
		sum, carry = bits.Add64(sum, lastWord, carry)
	}
	sum, carry = bits.Add64(sum, 0, carry)
	// Adding the carry cannot overflow, because the addition above produces a carry only when it leaves sum at
	// 0.
	sum += carry
	// Fold the sum to 16 bits, with end-around carries.
	sum = sum&0xffffffff + sum>>32
	sum = sum&0xffffffff + sum>>32
	sum = sum&0xffff + sum>>16
	sum = sum&0xffff + sum>>16
	folded := uint16(sum)
	byteSwapped := folded<<8 | folded>>8
	return ^byteSwapped
}
