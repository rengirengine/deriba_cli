//go:build unix

package icmp

import (
	"bytes"
	"fmt"
	"net"
	"syscall"
	"testing"
	"time"
)

// largePayloadsBytes are payload sizes that exceed the default 8 KiB buffers of ICMP sockets on macOS. The
// kernel drops the reply to 8160 bytes, because it does not fit into the receive buffer. It refuses to send
// 8972 bytes, the payload that tests a path MTU of 9000 bytes.
var largePayloadsBytes = []int{8160, 8972}

// largestICMPMessageBytes is the limit of the payload length field of IPv6 and of the total length field of
// IPv4.
const largestICMPMessageBytes = 65535

func TestLoopbackWithLargePayloads(t *testing.T) {
	for _, kind := range []SocketKind{SocketKindUnprivilegedDatagram, SocketKindRaw} {
		for _, ipVersion := range []int{4, 6} {
			t.Run(fmt.Sprintf("%v IPv%d", kind, ipVersion), func(t *testing.T) {
				socket := listenOrSkip(t, ListenOptions{IPVersion: ipVersion, SocketKind: kind})
				defer socket.Close()
				for sequence, payloadBytes := range largePayloadsBytes {
					payload := bytes.Repeat([]byte{0x5a}, payloadBytes)
					_, err := pingLoopback(socket, socket, uint16(sequence), payload)
					if err != nil {
						t.Errorf("%d-byte payload: %v", payloadBytes, err)
					}
				}
			})
		}
	}
}

// Senders need the same send buffer as the socket that opened them. The loopback interface does not decrement
// the time to live, so the replies arrive on the socket that opened the sender.
func TestSendersSendLargePayloads(t *testing.T) {
	for _, ipVersion := range []int{4, 6} {
		t.Run(fmt.Sprintf("IPv%d", ipVersion), func(t *testing.T) {
			socket := listenOrSkip(t, ListenOptions{IPVersion: ipVersion, NeedsRouterReplies: true})
			defer socket.Close()
			sender, err := socket.OpenSender(DefaultTimeToLive)
			if err != nil {
				t.Fatal(err)
			}
			defer sender.Close()
			for sequence, payloadBytes := range largePayloadsBytes {
				payload := bytes.Repeat([]byte{0xa5}, payloadBytes)
				_, err := pingLoopback(sender, socket, uint16(sequence), payload)
				if err != nil {
					t.Errorf("%d-byte payload: %v", payloadBytes, err)
				}
			}
		})
	}
}

// The receive buffers of the senders stay small, because the kernel copies incoming ICMP messages to them
// although the package does not read them. Linux doubles the sizes that a program requests, up to twice
// net.core.rmem_max or net.core.wmem_max.
func TestSocketBuffersHoldTheLargestMessages(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, NeedsRouterReplies: true})
	defer socket.Close()
	sender, err := socket.OpenSender(DefaultTimeToLive)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	buffers := map[string]int{
		"receive buffer of the socket": integerSocketOption(t, socket, syscall.SOL_SOCKET, syscall.SO_RCVBUF),
		"send buffer of the socket":    integerSocketOption(t, socket, syscall.SOL_SOCKET, syscall.SO_SNDBUF),
		"send buffer of the sender":    integerSocketOption(t, sender, syscall.SOL_SOCKET, syscall.SO_SNDBUF),
	}
	for name, bufferBytes := range buffers {
		if bufferBytes <= largestICMPMessageBytes {
			t.Errorf("the %s holds %d bytes, which is not more than %d bytes", name, bufferBytes, largestICMPMessageBytes)
		}
	}
	senderReceiveBufferBytes := integerSocketOption(t, sender, syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	if senderReceiveBufferBytes >= buffers["receive buffer of the socket"] {
		t.Errorf("the receive buffer of the sender holds %d bytes, not fewer than the %d bytes of the socket",
			senderReceiveBufferBytes, buffers["receive buffer of the socket"])
	}
}

// The test reads the replies after it has sent the last request, so the receive buffer must hold all of them.
// The default buffer of macOS, 8 KiB, held fewer than half of the replies to 100 requests.
func TestReceiveBufferHoldsABurstOfReplies(t *testing.T) {
	const requestCount = 100
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4, SocketKind: SocketKindUnprivilegedDatagram})
	defer socket.Close()
	payload := []byte("burst")
	for sequence := range requestCount {
		err := socket.SendEchoRequest(net.IPAddr{IP: net.IPv4(127, 0, 0, 1)}, uint16(sequence), payload)
		if err != nil {
			t.Fatal(err)
		}
	}
	err := socket.connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	receivedSequenceNumbers := map[uint16]bool{}
	buffer := make([]byte, 65536)
	for len(receivedSequenceNumbers) < requestCount {
		reply, err := socket.ReceiveReply(buffer)
		if err != nil {
			t.Fatalf("received %d of %d replies: %v", len(receivedSequenceNumbers), requestCount, err)
		}
		if bytes.Equal(reply.Payload, payload) {
			receivedSequenceNumbers[reply.SequenceNumber] = true
		}
	}
}
