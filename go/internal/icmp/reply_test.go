package icmp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
)

// ---------------------------------------------------------------- time exceeded

// timeExceededMessage returns the "time exceeded" message of a router for an echo request to destination. The
// quoted IPv4 header has headerWords 32-bit words.
func timeExceededMessage(headerWords int, destination net.IP, identifier uint16, sequence uint16, quotedPayloadBytes int) []byte {
	quotedHeader := make([]byte, headerWords*4)
	quotedHeader[0] = 0x40 | byte(headerWords)
	binary.BigEndian.PutUint16(quotedHeader[2:], uint16(headerWords*4+echoHeaderBytes+56))
	quotedHeader[8] = 1 // the remaining time to live when the request arrived at the router
	quotedHeader[9] = protocolNumberICMP
	copy(quotedHeader[12:16], net.IPv4(192, 168, 1, 20).To4())
	copy(quotedHeader[16:20], destination.To4())
	echoRequest := echoMessage{
		messageType:    typeEchoRequestIPv4,
		identifier:     identifier,
		sequenceNumber: sequence,
		payload:        bytes.Repeat([]byte{0x5a}, quotedPayloadBytes),
	}.marshal()
	message := make([]byte, timeExceededHeaderBytes)
	message[0] = typeTimeExceededIPv4
	message = append(message, quotedHeader...)
	message = append(message, echoRequest...)
	binary.BigEndian.PutUint16(message[2:], internetChecksum(message))
	return message
}

// timeExceededMessageIPv6 is the ICMPv6 equivalent of timeExceededMessage. The checksum stays zero, because
// the parser does not verify it.
func timeExceededMessageIPv6(destination net.IP, identifier uint16, sequence uint16, quotedPayloadBytes int) []byte {
	quotedHeader := make([]byte, ipv6HeaderBytes)
	quotedHeader[0] = 0x60
	binary.BigEndian.PutUint16(quotedHeader[4:], uint16(echoHeaderBytes+quotedPayloadBytes))
	quotedHeader[6] = protocolNumberICMPv6
	quotedHeader[7] = 1 // the remaining hop limit when the request arrived at the router
	copy(quotedHeader[8:24], net.ParseIP("2001:db8::20"))
	copy(quotedHeader[24:40], destination.To16())
	echoRequest := echoMessage{
		messageType:    typeEchoRequestIPv6,
		identifier:     identifier,
		sequenceNumber: sequence,
		payload:        bytes.Repeat([]byte{0x5a}, quotedPayloadBytes),
	}.marshal()
	message := make([]byte, timeExceededHeaderBytes)
	message[0] = typeTimeExceededIPv6
	message = append(message, quotedHeader...)
	return append(message, echoRequest...)
}

// timeExceededMessageIPv6ForFragment returns the "time exceeded" message of a router for one fragment of an
// echo request. The kernel fragments echo requests that exceed the path MTU. fragmentOffset is in units of 8
// bytes. The quote contains the fragment header and the 8 bytes that follow it, which are the echo header in
// the first fragment.
func timeExceededMessageIPv6ForFragment(destination net.IP, identifier uint16, sequence uint16, fragmentOffset uint16) []byte {
	message := timeExceededMessageIPv6(destination, identifier, sequence, 0)
	echoHeaderPosition := timeExceededHeaderBytes + ipv6HeaderBytes
	message[timeExceededHeaderBytes+6] = protocolNumberIPv6Fragment
	fragmentHeader := make([]byte, ipv6FragmentHeaderBytes)
	fragmentHeader[0] = protocolNumberICMPv6
	// The lowest bit indicates that more fragments follow.
	binary.BigEndian.PutUint16(fragmentHeader[2:], fragmentOffset<<3|1)
	binary.BigEndian.PutUint32(fragmentHeader[4:], 0x5eed)
	fragment := append([]byte{}, message[:echoHeaderPosition]...)
	fragment = append(fragment, fragmentHeader...)
	return append(fragment, message[echoHeaderPosition:]...)
}

// withOuterIPv4Header prepends an IPv4 header, as raw sockets deliver ICMP messages.
func withOuterIPv4Header(message []byte, sender net.IP) []byte {
	header := make([]byte, minimumIPv4HeaderBytes)
	header[0] = 0x45
	header[9] = protocolNumberICMP
	copy(header[12:16], sender.To4())
	return append(header, message...)
}

func TestParseTimeExceededMessage(t *testing.T) {
	destination := net.IPv4(1, 1, 1, 1)
	for _, headerWords := range []int{5, 6, 15} {
		for _, quotedPayloadBytes := range []int{0, 56} {
			message := timeExceededMessage(headerWords, destination, 0xbeef, 4711, quotedPayloadBytes)
			quoted, err := parseTimeExceededMessage(message, 4)
			if err != nil {
				t.Fatalf("IHL %d, %d payload bytes: %v", headerWords, quotedPayloadBytes, err)
			}
			if !quoted.destination.Equal(destination) || quoted.identifier != 0xbeef || quoted.sequenceNumber != 4711 {
				t.Fatalf("IHL %d, %d payload bytes: %+v", headerWords, quotedPayloadBytes, quoted)
			}
		}
	}
}

func TestParseTimeExceededMessageIPv6(t *testing.T) {
	destination := net.ParseIP("2606:4700:4700::1111")
	for _, quotedPayloadBytes := range []int{0, 56} {
		message := timeExceededMessageIPv6(destination, 0xbeef, 4711, quotedPayloadBytes)
		quoted, err := parseTimeExceededMessage(message, 6)
		if err != nil {
			t.Fatalf("%d payload bytes: %v", quotedPayloadBytes, err)
		}
		if !quoted.destination.Equal(destination) || quoted.identifier != 0xbeef || quoted.sequenceNumber != 4711 {
			t.Fatalf("%d payload bytes: %+v", quotedPayloadBytes, quoted)
		}
	}
}

// In a quoted first fragment, the fragment header precedes the echo header. The other fragments do not
// contain the echo header, so they do not identify an echo request.
func TestParseTimeExceededMessageIPv6QuotingAFragment(t *testing.T) {
	destination := net.ParseIP("2606:4700:4700::1111")
	firstFragment := timeExceededMessageIPv6ForFragment(destination, 0xbeef, 4711, 0)
	quoted, err := parseTimeExceededMessage(firstFragment, 6)
	if err != nil {
		t.Fatalf("first fragment: %v", err)
	}
	if !quoted.destination.Equal(destination) || quoted.identifier != 0xbeef || quoted.sequenceNumber != 4711 {
		t.Fatalf("first fragment: %+v", quoted)
	}
	for length := range firstFragment {
		if _, err := parseTimeExceededMessage(firstFragment[:length], 6); err == nil {
			t.Fatalf("the first %d of %d bytes were accepted", length, len(firstFragment))
		}
	}
	laterFragment := timeExceededMessageIPv6ForFragment(destination, 0xbeef, 4711, 185)
	if _, err := parseTimeExceededMessage(laterFragment, 6); err == nil {
		t.Fatal("a fragment at the offset 1480 was accepted")
	}
	fragmentOfAUDPPacket := timeExceededMessageIPv6ForFragment(destination, 0xbeef, 4711, 0)
	fragmentOfAUDPPacket[timeExceededHeaderBytes+ipv6HeaderBytes] = 17
	if _, err := parseTimeExceededMessage(fragmentOfAUDPPacket, 6); err == nil {
		t.Fatal("the fragment of a UDP packet was accepted")
	}
}

// macOS converts the length field of the quoted header to host byte order before it delivers the message, so
// the checksum of the delivered bytes is wrong. The parser must accept the message.
func TestParseTimeExceededMessageAcceptsTheHostOrderLengthOfMacOS(t *testing.T) {
	message := timeExceededMessage(5, net.IPv4(192, 0, 2, 1), 0x4321, 8, 56)
	lengthField := message[timeExceededHeaderBytes+2 : timeExceededHeaderBytes+4]
	lengthField[0], lengthField[1] = lengthField[1], lengthField[0]
	if internetChecksum(message) == 0 {
		t.Fatal("the test message must have a wrong checksum")
	}
	quoted, err := parseTimeExceededMessage(message, 4)
	if err != nil || quoted.sequenceNumber != 8 {
		t.Fatalf("%+v, %v", quoted, err)
	}
}

func TestParseTimeExceededMessageRejectsOtherMessages(t *testing.T) {
	destination := net.IPv4(1, 1, 1, 1)
	valid := timeExceededMessage(5, destination, 1, 2, 0)
	for length := range valid {
		if _, err := parseTimeExceededMessage(valid[:length], 4); err == nil {
			t.Fatalf("the first %d of %d bytes were accepted", length, len(valid))
		}
	}
	echoReply := echoMessage{messageType: typeEchoReplyIPv4, identifier: 1, sequenceNumber: 2}.marshal()
	if _, err := parseTimeExceededMessage(echoReply, 4); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("echo reply: %v", err)
	}
	reassemblyTimeExceeded := timeExceededMessage(5, destination, 1, 2, 0)
	reassemblyTimeExceeded[1] = 1
	if _, err := parseTimeExceededMessage(reassemblyTimeExceeded, 4); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("code 1: %v", err)
	}
	// The type numbers of ICMP and ICMPv6 differ, so the parser must reject an IPv4 message as an ICMPv6
	// message.
	if _, err := parseTimeExceededMessage(valid, 6); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("IPv4 message on an IPv6 socket: %v", err)
	}
	// Each case changes one byte of the quoted packet.
	cases := []struct {
		name   string
		offset int
		value  byte
	}{
		{name: "quoted IP version 6", offset: timeExceededHeaderBytes, value: 0x65},
		{name: "quoted header of 16 bytes", offset: timeExceededHeaderBytes, value: 0x44},
		{name: "quoted header longer than the message", offset: timeExceededHeaderBytes, value: 0x4f},
		{name: "quoted UDP packet", offset: timeExceededHeaderBytes + 9, value: 17},
		{name: "quoted echo reply", offset: timeExceededHeaderBytes + minimumIPv4HeaderBytes, value: typeEchoReplyIPv4},
		{name: "quoted echo request with a code", offset: timeExceededHeaderBytes + minimumIPv4HeaderBytes + 1, value: 3},
	}
	for _, testCase := range cases {
		message := timeExceededMessage(5, destination, 1, 2, 0)
		message[testCase.offset] = testCase.value
		if _, err := parseTimeExceededMessage(message, 4); err == nil {
			t.Fatalf("%s: accepted", testCase.name)
		}
	}
}

func TestParseTimeExceededMessageIPv6RejectsOtherMessages(t *testing.T) {
	destination := net.ParseIP("2001:db8::1")
	valid := timeExceededMessageIPv6(destination, 1, 2, 0)
	for length := range valid {
		if _, err := parseTimeExceededMessage(valid[:length], 6); err == nil {
			t.Fatalf("the first %d of %d bytes were accepted", length, len(valid))
		}
	}
	echoReply := echoMessage{messageType: typeEchoReplyIPv6, identifier: 1, sequenceNumber: 2}.marshal()
	if _, err := parseTimeExceededMessage(echoReply, 6); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("echo reply: %v", err)
	}
	reassemblyTimeExceeded := timeExceededMessageIPv6(destination, 1, 2, 0)
	reassemblyTimeExceeded[1] = 1
	if _, err := parseTimeExceededMessage(reassemblyTimeExceeded, 6); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("code 1: %v", err)
	}
	// Type 3 means "time exceeded" in ICMPv6, but "destination unreachable" in ICMP.
	if _, err := parseTimeExceededMessage(valid, 4); !errors.Is(err, errNotTimeExceeded) {
		t.Fatalf("ICMPv6 message on an IPv4 socket: %v", err)
	}
	// Each case changes one byte of the quoted packet.
	cases := []struct {
		name   string
		offset int
		value  byte
	}{
		{name: "quoted IP version 4", offset: timeExceededHeaderBytes, value: 0x45},
		{name: "quoted UDP packet", offset: timeExceededHeaderBytes + 6, value: 17},
		{name: "quoted echo reply", offset: timeExceededHeaderBytes + ipv6HeaderBytes, value: typeEchoReplyIPv6},
		{name: "quoted echo request with a code", offset: timeExceededHeaderBytes + ipv6HeaderBytes + 1, value: 3},
	}
	for _, testCase := range cases {
		message := timeExceededMessageIPv6(destination, 1, 2, 0)
		message[testCase.offset] = testCase.value
		if _, err := parseTimeExceededMessage(message, 6); err == nil {
			t.Fatalf("%s: accepted", testCase.name)
		}
	}
}

func FuzzParseTimeExceededMessage(f *testing.F) {
	f.Add(timeExceededMessage(5, net.IPv4(1, 1, 1, 1), 0xbeef, 7, 0))
	f.Add(timeExceededMessage(15, net.IPv4(8, 8, 8, 8), 1, 65535, 56))
	f.Add(timeExceededMessageIPv6(net.ParseIP("2001:db8::1"), 0xbeef, 7, 56))
	f.Add(timeExceededMessageIPv6ForFragment(net.ParseIP("2001:db8::1"), 0xbeef, 7, 0))
	f.Add([]byte{typeTimeExceededIPv4, 0, 0, 0, 0, 0, 0, 0, 0x4f})
	f.Fuzz(func(t *testing.T, data []byte) {
		quoted, err := parseTimeExceededMessage(data, 4)
		if err == nil && len(quoted.destination) != net.IPv4len {
			t.Fatalf("destination % x is not an IPv4 address", []byte(quoted.destination))
		}
		quoted, err = parseTimeExceededMessage(data, 6)
		if err == nil && len(quoted.destination) != net.IPv6len {
			t.Fatalf("destination % x is not an IPv6 address", []byte(quoted.destination))
		}
	})
}

// ---------------------------------------------------------------- replies

func TestParseReplyRecognizesEchoRepliesAndTimeExceeded(t *testing.T) {
	socket := &Socket{ipVersion: 4, echoIdentifier: 0x1234}
	destination := net.IPv4(1, 1, 1, 1)
	router := net.IPv4(10, 0, 0, 1)

	echoReply := echoMessage{
		messageType:    typeEchoReplyIPv4,
		identifier:     0x1234,
		sequenceNumber: 5,
		payload:        []byte("token"),
	}.marshal()
	for _, packet := range [][]byte{echoReply, withOuterIPv4Header(echoReply, destination)} {
		reply, answersThisSocket := socket.parseReply(packet, destination)
		if !answersThisSocket || reply.Kind != ReplyKindEchoReply || reply.SequenceNumber != 5 || string(reply.Payload) != "token" {
			t.Fatalf("echo reply: %+v, %v", reply, answersThisSocket)
		}
		if !reply.From.Equal(destination) || !reply.RequestDestination.Equal(destination) {
			t.Fatalf("echo reply addresses: %+v", reply)
		}
	}

	timeExceeded := timeExceededMessage(5, destination, 0x1234, 6, 56)
	for _, packet := range [][]byte{timeExceeded, withOuterIPv4Header(timeExceeded, router)} {
		reply, answersThisSocket := socket.parseReply(packet, router)
		if !answersThisSocket || reply.Kind != ReplyKindTimeExceeded || reply.SequenceNumber != 6 || reply.Payload != nil {
			t.Fatalf("time exceeded: %+v, %v", reply, answersThisSocket)
		}
		if !reply.From.Equal(router) || !reply.RequestDestination.Equal(destination) {
			t.Fatalf("time exceeded addresses: %+v", reply)
		}
	}

	// Raw sockets receive all ICMP packets on the host. The following packets do not belong to a request of this
	// socket.
	ownEchoRequest := echoMessage{messageType: typeEchoRequestIPv4, identifier: 0x1234, sequenceNumber: 5}.marshal()
	otherPackets := map[string][]byte{
		"echo reply to another socket":    echoMessage{messageType: typeEchoReplyIPv4, identifier: 0x9999, sequenceNumber: 5}.marshal(),
		"echo request of this socket":     ownEchoRequest,
		"time exceeded of another socket": timeExceededMessage(5, destination, 0x9999, 6, 0),
		"truncated packet":                timeExceeded[:20],
		"empty packet":                    {},
	}
	for name, packet := range otherPackets {
		if reply, answersThisSocket := socket.parseReply(packet, router); answersThisSocket {
			t.Fatalf("%s: accepted as %+v", name, reply)
		}
	}
}

func TestParseReplyRecognizesEchoRepliesAndTimeExceededIPv6(t *testing.T) {
	socket := &Socket{ipVersion: 6, echoIdentifier: 0x1234}
	destination := net.ParseIP("2606:4700:4700::1111")
	router := net.ParseIP("2001:db8::1")

	echoReply := echoMessage{
		messageType:    typeEchoReplyIPv6,
		identifier:     0x1234,
		sequenceNumber: 5,
		payload:        []byte("token"),
	}.marshal()
	reply, answersThisSocket := socket.parseReply(echoReply, destination)
	if !answersThisSocket || reply.Kind != ReplyKindEchoReply || reply.SequenceNumber != 5 || string(reply.Payload) != "token" {
		t.Fatalf("echo reply: %+v, %v", reply, answersThisSocket)
	}
	if !reply.From.Equal(destination) || !reply.RequestDestination.Equal(destination) {
		t.Fatalf("echo reply addresses: %+v", reply)
	}

	timeExceeded := timeExceededMessageIPv6(destination, 0x1234, 6, 56)
	reply, answersThisSocket = socket.parseReply(timeExceeded, router)
	if !answersThisSocket || reply.Kind != ReplyKindTimeExceeded || reply.SequenceNumber != 6 || reply.Payload != nil {
		t.Fatalf("time exceeded: %+v, %v", reply, answersThisSocket)
	}
	if !reply.From.Equal(router) || !reply.RequestDestination.Equal(destination) {
		t.Fatalf("time exceeded addresses: %+v", reply)
	}

	fragmentTimeExceeded := timeExceededMessageIPv6ForFragment(destination, 0x1234, 7, 0)
	reply, answersThisSocket = socket.parseReply(fragmentTimeExceeded, router)
	if !answersThisSocket || reply.Kind != ReplyKindTimeExceeded || reply.SequenceNumber != 7 {
		t.Fatalf("time exceeded for a fragment: %+v, %v", reply, answersThisSocket)
	}

	otherPackets := map[string][]byte{
		"IPv4 time exceeded on an IPv6 socket": timeExceededMessage(5, net.IPv4(1, 1, 1, 1), 0x1234, 6, 0),
		"time exceeded of another socket":      timeExceededMessageIPv6(destination, 0x9999, 6, 0),
		"echo reply to another socket":         echoMessage{messageType: typeEchoReplyIPv6, identifier: 0x9999, sequenceNumber: 5}.marshal(),
		"echo request of this socket":          echoMessage{messageType: typeEchoRequestIPv6, identifier: 0x1234, sequenceNumber: 5}.marshal(),
		"truncated packet":                     timeExceeded[:20],
		"empty packet":                         {},
	}
	for name, packet := range otherPackets {
		if reply, answersThisSocket := socket.parseReply(packet, router); answersThisSocket {
			t.Fatalf("%s: accepted as %+v", name, reply)
		}
	}
}

func TestSendersShareTheIdentifierAndAnswerOnTheFirstSocket(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, NeedsRouterReplies: true, TypeOfService: 0x10})
	defer socket.Close()
	for _, invalidTimeToLive := range []int{-1, 0, 256} {
		if _, err := socket.OpenSender(invalidTimeToLive); err == nil {
			t.Fatalf("time to live %d accepted", invalidTimeToLive)
		}
	}
	// The loopback interface does not decrement the time to live, so the request with the time to live 1
	// arrives. Its reply shows that the first socket receives the replies to the requests of its senders.
	for sequence, timeToLive := range []int{1, 2, 255} {
		sender, err := socket.OpenSender(timeToLive)
		if err != nil {
			t.Fatalf("time to live %d: %v", timeToLive, err)
		}
		defer sender.Close()
		if sender.EchoIdentifier() != socket.EchoIdentifier() || sender.Kind() != socket.Kind() {
			t.Fatalf("sender has the identifier %d and the kind %v, want %d and %v",
				sender.EchoIdentifier(), sender.Kind(), socket.EchoIdentifier(), socket.Kind())
		}
		reply, err := pingLoopback(sender, socket, uint16(sequence), []byte("limited time to live"))
		if err != nil || reply.ReceivedAt.IsZero() {
			t.Fatalf("time to live %d: %+v, %v", timeToLive, reply, err)
		}
	}
}

func TestSocketKindForRouterReplies(t *testing.T) {
	automaticKind, err := socketKindForRouterReplies(SocketKindAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	rawKind, err := socketKindForRouterReplies(SocketKindRaw)
	if err != nil || rawKind != SocketKindRaw {
		t.Fatalf("raw: %v, %v", rawKind, err)
	}
	_, datagramErr := socketKindForRouterReplies(SocketKindUnprivilegedDatagram)
	if datagramSocketsDeliverRouterReplies {
		if automaticKind != SocketKindAutomatic || datagramErr != nil {
			t.Fatalf("datagram sockets deliver router replies, but automatic became %v and datagram failed with %v", automaticKind, datagramErr)
		}
		return
	}
	if automaticKind != SocketKindRaw || datagramErr == nil {
		t.Fatalf("datagram sockets do not deliver router replies, but automatic became %v and datagram failed with %v", automaticKind, datagramErr)
	}
}
