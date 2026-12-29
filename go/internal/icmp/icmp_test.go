package icmp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ---------------------------------------------------------------- checksum

// internetChecksumFromRFC1071 is the reference implementation from RFC 1071, which adds big-endian 16-bit
// words in a 32-bit accumulator.
func internetChecksumFromRFC1071(data []byte) uint16 {
	var sum uint32
	for len(data) >= 2 {
		sum += uint32(data[0])<<8 | uint32(data[1])
		data = data[2:]
	}
	if len(data) == 1 {
		sum += uint32(data[0]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

func TestInternetChecksumRFC1071Example(t *testing.T) {
	// Section 3 of RFC 1071 gives ddf2 as the one's complement sum of these bytes.
	if got := internetChecksum([]byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7}); got != ^uint16(0xddf2) {
		t.Fatalf("internetChecksum = %#04x, want %#04x", got, ^uint16(0xddf2))
	}
}

func TestInternetChecksumAgainstRFCAlgorithm(t *testing.T) {
	rng := rand.New(rand.NewSource(1071))
	buffer := make([]byte, 70000)
	for iteration := range 20000 {
		length := rng.Intn(300)
		if iteration%50 == 0 {
			length = rng.Intn(69000)
		}
		offset := rng.Intn(17)
		data := buffer[offset : offset+length]
		switch iteration % 3 {
		case 0:
			rng.Read(data)
		case 1:
			for i := range data {
				data[i] = 0xff // to test end-around carries
			}
		default:
			for i := range data {
				data[i] = byte(0xf0 | rng.Intn(16))
			}
		}
		if got, want := internetChecksum(data), internetChecksumFromRFC1071(data); got != want {
			t.Fatalf("length %d offset %d: %#04x, want %#04x", length, offset, got, want)
		}
	}
}

func TestEchoRequestChecksumVerifiesToZero(t *testing.T) {
	packet := echoMessage{
		messageType:    typeEchoRequestIPv4,
		identifier:     0xbeef,
		sequenceNumber: 513,
		payload:        []byte("deriba payload"),
	}.marshal()
	if len(packet) != 8+14 || packet[0] != 8 || packet[1] != 0 {
		t.Fatalf("header % x", packet[:8])
	}
	if binary.BigEndian.Uint16(packet[4:]) != 0xbeef || binary.BigEndian.Uint16(packet[6:]) != 513 {
		t.Fatalf("identifier/sequence % x", packet[4:8])
	}
	if internetChecksum(packet) != 0 {
		t.Fatal("a receiver summing the packet must get 0")
	}
}

func FuzzInternetChecksum(f *testing.F) {
	f.Add([]byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7})
	f.Fuzz(func(t *testing.T, data []byte) {
		if got, want := internetChecksum(data), internetChecksumFromRFC1071(data); got != want {
			t.Fatalf("%#04x, want %#04x", got, want)
		}
	})
}

// ---------------------------------------------------------------- messages

func TestParseEchoMessageRoundTripAndValidation(t *testing.T) {
	original := echoMessage{
		messageType:    typeEchoReplyIPv4,
		identifier:     7,
		sequenceNumber: 65535,
		payload:        bytes.Repeat([]byte{0xab}, 1400),
	}
	parsed, err := parseEchoMessage(original.marshal(), 4)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.messageType != original.messageType || parsed.identifier != 7 || parsed.sequenceNumber != 65535 || !bytes.Equal(parsed.payload, original.payload) {
		t.Fatalf("round trip: %+v", parsed)
	}
	corrupted := original.marshal()
	corrupted[10] ^= 1
	if _, err := parseEchoMessage(corrupted, 4); err == nil {
		t.Fatal("IPv4 message with a wrong checksum accepted")
	}
	if _, err := parseEchoMessage([]byte{0, 0, 0}, 4); err == nil {
		t.Fatal("message shorter than the 8-byte header accepted")
	}
	destinationUnreachable := echoMessage{messageType: 3}.marshal()
	if _, err := parseEchoMessage(destinationUnreachable, 4); err == nil {
		t.Fatal("non-echo message accepted")
	}
	// The kernel verifies ICMPv6 checksums, so parseEchoMessage must accept a wrong one.
	v6 := echoMessage{messageType: typeEchoReplyIPv6, identifier: 1, sequenceNumber: 2}.marshal()
	v6[2], v6[3] = 0x12, 0x34
	if m, err := parseEchoMessage(v6, 6); err != nil || m.messageType != typeEchoReplyIPv6 {
		t.Fatalf("v6: %v %+v", err, m)
	}
	if _, err := parseEchoMessage(v6, 5); err == nil {
		t.Fatal("IP version 5 accepted")
	}
}

func TestStripIPv4HeaderIfPresent(t *testing.T) {
	message := echoMessage{
		messageType:    typeEchoReplyIPv4,
		identifier:     1,
		sequenceNumber: 1,
		payload:        []byte("x"),
	}.marshal()
	for _, headerWords := range []int{5, 6, 15} {
		header := make([]byte, headerWords*4)
		header[0] = 0x40 | byte(headerWords)
		if got := stripIPv4HeaderIfPresent(append(header, message...)); !bytes.Equal(got, message) {
			t.Fatalf("IHL %d: % x", headerWords, got)
		}
	}
	if got := stripIPv4HeaderIfPresent(message); !bytes.Equal(got, message) {
		t.Fatal("stripped a message that had no IP header")
	}
	if got := stripIPv4HeaderIfPresent([]byte{0x4f, 0, 0}); len(got) != 3 {
		t.Fatal("stripped a header longer than the packet")
	}
}

// ---------------------------------------------------------------- sockets

// skipWithoutIPv6Loopback skips a test if the loopback interface does not have the address ::1, for example
// in containers without IPv6.
func skipWithoutIPv6Loopback(t *testing.T) {
	t.Helper()
	connection, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("the IPv6 loopback address ::1 is not available on this machine: %v", err)
	}
	connection.Close()
}

// listenOrSkip opens a socket. It skips the test if the system does not permit or support the socket.
func listenOrSkip(t *testing.T, options ListenOptions) *Socket {
	t.Helper()
	if options.IPVersion == 6 {
		skipWithoutIPv6Loopback(t)
	}
	socket, err := Listen(options)
	if err != nil && options.NeedsRouterReplies && !datagramSocketsDeliverRouterReplies {
		t.Skipf("the raw socket for router replies is not permitted on this machine: %v", err)
	}
	for _, skipped := range []error{syscall.EACCES, syscall.EPERM, syscall.EPROTONOSUPPORT, syscall.EAFNOSUPPORT} {
		if errors.Is(err, skipped) {
			t.Skipf("this machine does not open ICMP sockets with the options %+v: %v", options, err)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return socket
}

// pingLoopback sends one echo request from sender to the loopback address and returns the reply that receiver
// reads. It returns errors instead of stopping the test, so other goroutines can call it.
func pingLoopback(sender *Socket, receiver *Socket, sequence uint16, payload []byte) (Reply, error) {
	destination := net.IPAddr{IP: net.IPv4(127, 0, 0, 1)}
	if receiver.ipVersion == 6 {
		destination = net.IPAddr{IP: net.IPv6loopback}
	}
	err := sender.SendEchoRequest(destination, sequence, payload)
	if err != nil {
		return Reply{}, fmt.Errorf("SendEchoRequest: %w", err)
	}
	err = receiver.connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err != nil {
		return Reply{}, err
	}
	buffer := make([]byte, 65536)
	for {
		reply, err := receiver.ReceiveReply(buffer)
		if err != nil {
			return Reply{}, fmt.Errorf("ReceiveReply: %w", err)
		}
		if reply.SequenceNumber != sequence || !bytes.Equal(reply.Payload, payload) {
			continue // an older reply, or another prober's traffic on a raw socket
		}
		if reply.Kind != ReplyKindEchoReply || !reply.From.Equal(destination.IP) {
			return Reply{}, fmt.Errorf("the reply is %+v", reply)
		}
		return reply, nil
	}
}

func requireLoopbackPing(t *testing.T, socket *Socket, sequence uint16) Reply {
	t.Helper()
	sentAt := time.Now()
	reply, err := pingLoopback(socket, socket, sequence, []byte("deriba"))
	if err != nil {
		t.Fatal(err)
	}
	roundTripTime := reply.ReceivedAt.Sub(sentAt)
	if roundTripTime <= 0 || roundTripTime > time.Second {
		t.Fatalf("round-trip time %v", roundTripTime)
	}
	return reply
}

// withSourceAddressHint in internal/probe explains EADDRNOTAVAIL to the user, so this error must stay
// unchanged. The address belongs to a network that RFC 5737 reserves for documentation.
func TestSourceAddressOfAnotherNetworkIsReportedAsNotAvailable(t *testing.T) {
	// This socket shows whether the test can run on this system.
	_ = listenOrSkip(t, ListenOptions{IPVersion: 4}).Close()
	socket, err := Listen(ListenOptions{IPVersion: 4, SourceAddress: "192.0.2.77"})
	if err == nil {
		_ = socket.Close()
		t.Skip("this machine has the documentation address 192.0.2.77, or lets sockets use addresses of other computers")
	}
	if !errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.Fatalf("the error %v is not EADDRNOTAVAIL", err)
	}
}

func TestLoopbackWithUnprivilegedDatagramSocket(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, SocketKind: SocketKindUnprivilegedDatagram})
	defer socket.Close()
	if socket.Kind() != SocketKindUnprivilegedDatagram {
		t.Fatalf("Kind() = %v", socket.Kind())
	}
	requireLoopbackPing(t, socket, 1)
}

func TestLoopbackWithRawSocket(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, SocketKind: SocketKindRaw})
	defer socket.Close()
	requireLoopbackPing(t, socket, 2)
}

func TestAutomaticPrefersUnprivilegedDatagram(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, SocketKind: SocketKindAutomatic})
	defer socket.Close()
	if probe, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindUnprivilegedDatagram}); err == nil {
		probe.Close()
		if socket.Kind() != SocketKindUnprivilegedDatagram {
			t.Fatalf("automatic chose %v although datagram sockets work", socket.Kind())
		}
	}
	requireLoopbackPing(t, socket, 3)
}

// TestConcurrentSocketsDoNotStealEachOthersReplies checks that each socket receives the replies to its own
// requests, although raw sockets receive all ICMP packets on the host. The goroutines call t.Errorf, because
// t.Fatal is permitted only in the goroutine of the test.
func TestConcurrentSocketsDoNotStealEachOthersReplies(t *testing.T) {
	var sockets []*Socket
	for _, kind := range []SocketKind{SocketKindRaw, SocketKindRaw, SocketKindUnprivilegedDatagram, SocketKindUnprivilegedDatagram} {
		if s, err := Listen(ListenOptions{IPVersion: 4, SocketKind: kind}); err == nil {
			sockets = append(sockets, s)
		}
	}
	if len(sockets) < 2 {
		t.Skip("need at least two ICMP sockets")
	}
	var wg sync.WaitGroup
	for i, s := range sockets {
		wg.Add(1)
		go func(i int, s *Socket) {
			defer wg.Done()
			defer s.Close()
			for n := range 25 {
				if _, err := pingLoopback(s, s, uint16(1000*i+n), []byte("concurrent")); err != nil {
					t.Errorf("socket %d (%v), ping %d: %v", i, s.Kind(), n, err)
					return
				}
			}
		}(i, s)
	}
	wg.Wait()
}

func TestListenRejectsInvalidOptions(t *testing.T) {
	if _, err := Listen(ListenOptions{IPVersion: 5}); err == nil {
		t.Fatal("IP version 5 accepted")
	}
	if _, err := Listen(ListenOptions{IPVersion: 4, SourceAddress: "not-an-ip"}); err == nil {
		t.Fatal("unparsable source address accepted")
	}
	if os.Getuid() == 0 {
		if _, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindRaw, SourceAddress: "192.0.2.77"}); err == nil {
			t.Fatal("binding an address this host does not have must fail")
		}
	}
	if SocketKindUnprivilegedDatagram.String() != "unprivileged-datagram" || SocketKindRaw.String() != "raw" {
		t.Fatal("socket kind names changed")
	}
}
