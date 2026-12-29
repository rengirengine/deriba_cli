package icmp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"slices"
)

const typeTimeExceededIPv4 uint8 = 11

const typeTimeExceededIPv6 uint8 = 3

// codeTimeToLiveExceededInTransit applies to ICMP and ICMPv6. Code 1 reports that the fragments of a packet
// were not reassembled in time.
const codeTimeToLiveExceededInTransit uint8 = 0

// timeExceededHeaderBytes is the size of the type, the code, the checksum and four unused bytes before the
// quoted packet.
const timeExceededHeaderBytes = 8

// protocolNumberICMP is the value of the protocol field of an IPv4 header.
const protocolNumberICMP = 1

// protocolNumberICMPv6 is a value of the next-header field of an IPv6 header.
const protocolNumberICMPv6 = 58

// ipv6HeaderBytes is the fixed size of an IPv6 header.
const ipv6HeaderBytes = 40

// protocolNumberIPv6Fragment is the value of the next-header field if a fragment header follows.
const protocolNumberIPv6Fragment = 44

const ipv6FragmentHeaderBytes = 8

// quotedEchoRequest identifies the echo request that a router quotes in a "time exceeded" message. RFC 792
// requires routers to quote the IPv4 header and the first 8 bytes of the expired packet. RFC 4443 requires
// them to quote as much of the IPv6 packet as fits into the message. Not all routers quote the payload.
type quotedEchoRequest struct {
	destination    net.IP
	identifier     uint16
	sequenceNumber uint16
}

var errNotTimeExceeded = errors.New("icmp: not a time exceeded message")

// parseTimeExceededMessage decodes a "time exceeded" message that quotes an echo request. data starts with
// the ICMP or ICMPv6 header.
//
// Do not verify the checksum here. The kernel has already verified it. macOS then converts the length field
// of the quoted IPv4 header to host byte order, so the checksum of the delivered bytes is wrong on
// little-endian machines.
func parseTimeExceededMessage(data []byte, ipVersion int) (quotedEchoRequest, error) {
	if len(data) < timeExceededHeaderBytes {
		return quotedEchoRequest{}, fmt.Errorf("icmp: %d-byte message is shorter than the 8-byte header", len(data))
	}
	timeExceededType := typeTimeExceededIPv4
	if ipVersion == 6 {
		timeExceededType = typeTimeExceededIPv6
	}
	isTimeExceeded := data[0] == timeExceededType && data[1] == codeTimeToLiveExceededInTransit
	if !isTimeExceeded {
		return quotedEchoRequest{}, errNotTimeExceeded
	}
	if ipVersion == 6 {
		return parseQuotedEchoRequestIPv6(data[timeExceededHeaderBytes:])
	}
	return parseQuotedEchoRequest(data[timeExceededHeaderBytes:])
}

// parseQuotedEchoRequest decodes the packet that an ICMPv4 error message quotes. The packet must contain an
// IPv4 header and at least the 8-byte header of an echo request.
func parseQuotedEchoRequest(quoted []byte) (quotedEchoRequest, error) {
	if len(quoted) < minimumIPv4HeaderBytes {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the %d quoted bytes are shorter than an IPv4 header", len(quoted))
	}
	ipVersion := quoted[0] >> 4
	if ipVersion != 4 {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the quoted packet has the IP version %d", ipVersion)
	}
	// The low nibble is the header length in 32-bit words.
	headerBytes := int(quoted[0]&0x0f) * 4
	if headerBytes < minimumIPv4HeaderBytes || len(quoted) < headerBytes+echoHeaderBytes {
		return quotedEchoRequest{}, errors.New("icmp: the quoted packet ends before the end of its echo header")
	}
	protocolNumber := quoted[9]
	if protocolNumber != protocolNumberICMP {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the quoted packet has the protocol number %d, which is not ICMP", protocolNumber)
	}
	return parseQuotedEchoHeader(quoted[headerBytes:], typeEchoRequestIPv4, quoted[16:20])
}

// parseQuotedEchoRequestIPv6 decodes the packet that an ICMPv6 error message quotes. The kernel fragments
// echo requests that exceed the path MTU. A quoted first fragment then has a fragment header before the echo
// header. The other fragments do not contain the echo header.
func parseQuotedEchoRequestIPv6(quoted []byte) (quotedEchoRequest, error) {
	if len(quoted) < ipv6HeaderBytes+echoHeaderBytes {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the %d quoted bytes end before the end of an echo header behind an IPv6 header", len(quoted))
	}
	ipVersion := quoted[0] >> 4
	if ipVersion != 6 {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the quoted packet has the IP version %d", ipVersion)
	}
	nextHeader := quoted[6]
	echoHeader := quoted[ipv6HeaderBytes:]
	if nextHeader == protocolNumberIPv6Fragment {
		if len(echoHeader) < ipv6FragmentHeaderBytes+echoHeaderBytes {
			return quotedEchoRequest{}, fmt.Errorf("icmp: the %d quoted bytes end before the end of an echo header behind a fragment header", len(quoted))
		}
		// The upper 13 bits of bytes 2 and 3 are the fragment offset in units of 8 bytes.
		fragmentOffset := binary.BigEndian.Uint16(echoHeader[2:]) >> 3
		if fragmentOffset != 0 {
			return quotedEchoRequest{}, fmt.Errorf("icmp: the quoted fragment has the offset %d instead of 0", fragmentOffset)
		}
		nextHeader = echoHeader[0]
		echoHeader = echoHeader[ipv6FragmentHeaderBytes:]
	}
	if nextHeader != protocolNumberICMPv6 {
		return quotedEchoRequest{}, fmt.Errorf("icmp: the quoted packet has the next header %d, which is not ICMPv6", nextHeader)
	}
	return parseQuotedEchoHeader(echoHeader, typeEchoRequestIPv6, quoted[24:40])
}

// parseQuotedEchoHeader copies the destination into the result, because the caller reuses its buffer for the
// next packet.
func parseQuotedEchoHeader(echoHeader []byte, echoRequestType uint8, destination net.IP) (quotedEchoRequest, error) {
	isEchoRequest := echoHeader[0] == echoRequestType && echoHeader[1] == 0
	if !isEchoRequest {
		return quotedEchoRequest{}, errors.New("icmp: the quoted packet is not an echo request")
	}
	request := quotedEchoRequest{
		destination:    slices.Clone(destination),
		identifier:     binary.BigEndian.Uint16(echoHeader[4:]),
		sequenceNumber: binary.BigEndian.Uint16(echoHeader[6:]),
	}
	return request, nil
}
