package icmp

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// DefaultTimeToLive is the default of macOS and Linux for sockets without an explicit time to live. The
// administrator of a computer can change it.
const DefaultTimeToLive = 64

type ReplyKind int

const (
	ReplyKindEchoReply ReplyKind = iota + 1
	// ReplyKindTimeExceeded is sent by the router at which the time to live of the echo request reached zero.
	ReplyKindTimeExceeded
)

// Reply is an ICMP message that the Socket received in response to one of its echo requests.
type Reply struct {
	Kind ReplyKind
	// From is the destination of the request for an echo reply, and the address of a router on the path for a
	// "time exceeded" message.
	From net.IP
	// RequestDestination is the address to which the echo request was sent. It equals From for an echo reply.
	RequestDestination net.IP
	SequenceNumber     uint16
	// Payload is a slice of the buffer passed to ReceiveReply, not a copy. It is nil for a "time exceeded"
	// message, because routers quote the payload in part or not at all.
	Payload []byte
	// ReceivedAt is the receive time of the kernel if the system provides it. Otherwise, it is the time at which
	// this process read the message.
	ReceivedAt time.Time
}

// senderReceiveBufferBytes is small to save memory. The sockets of OpenSender are not read, but the kernel
// copies every incoming ICMP packet to each raw socket, and on macOS to each datagram socket.
const senderReceiveBufferBytes = 4096

// OpenSender opens an additional socket that sends echo requests with the identifier of this socket and the
// given time to live (the hop limit of IPv6). The replies and the "time exceeded" messages arrive on this
// socket, which must be opened with NeedsRouterReplies.
//
// Do not change the time to live between two requests on one socket. A firewall can delay a packet and send
// it with the options that the socket has at that later time, so the request would expire at the wrong hop.
// The content filter LuLu on macOS delays the first packets of a process in this way.
func (socket *Socket) OpenSender(timeToLive int) (*Socket, error) {
	if timeToLive < 1 || timeToLive > 255 {
		return nil, fmt.Errorf("icmp: time to live %d is not between 1 and 255", timeToLive)
	}
	kernelAssignsIdentifier := socket.kind == SocketKindUnprivilegedDatagram && !datagramSocketsDeliverRouterReplies
	if kernelAssignsIdentifier {
		return nil, errors.New("unprivileged datagram sockets cannot measure routers on this operating system. Write socket = raw in the settings of the probe")
	}
	sender, err := listenWithKind(socket.kind, socket.ipVersion, socket.source)
	if err != nil {
		return nil, err
	}
	sender.echoIdentifier = socket.echoIdentifier
	sender.source = socket.source
	err = sender.prepareSender(socket.typeOfService, timeToLive)
	if err != nil {
		_ = sender.Close()
		return nil, err
	}
	return sender, nil
}

func (socket *Socket) prepareSender(typeOfService int, timeToLive int) error {
	err := socket.applyTypeOfService(typeOfService)
	if err != nil {
		return err
	}
	err = setTimeToLive(socket.connection, socket.ipVersion, timeToLive)
	if err != nil {
		return fmt.Errorf("cannot set the time to live of the pings to %d: %w", timeToLive, err)
	}
	// The sender sends echo requests of the same size as the socket that opened it.
	setBufferSizes(socket.connection, senderReceiveBufferBytes, socketBufferBytes)
	return nil
}

// ReceiveReply waits for the next echo reply or "time exceeded" message for an echo request with this
// socket's identifier. It skips all other packets and returns an error when the socket is closed. The socket
// receives "time exceeded" messages if it was opened with NeedsRouterReplies. The buffer must hold a whole
// packet.
func (socket *Socket) ReceiveReply(buffer []byte) (Reply, error) {
	for {
		byteCount, sender, receivedAt, err := socket.readPacket(buffer)
		if err != nil {
			return Reply{}, err
		}
		reply, answersThisSocket := socket.parseReply(buffer[:byteCount], sender)
		if !answersThisSocket {
			continue
		}
		reply.ReceivedAt = receivedAt
		return reply, nil
	}
}

// parseReply decodes a received packet. The second result is false if the packet does not belong to an echo
// request of this socket. Raw sockets receive many such packets, for example the echo requests of this
// process and the replies to other programs.
func (socket *Socket) parseReply(packet []byte, sender net.IP) (Reply, bool) {
	replyType := typeEchoReplyIPv4
	if socket.ipVersion == 6 {
		replyType = typeEchoReplyIPv6
	}
	if socket.ipVersion == 4 {
		packet = stripIPv4HeaderIfPresent(packet)
	}
	message, err := parseEchoMessage(packet, socket.ipVersion)
	if err == nil {
		reply := Reply{
			Kind:               ReplyKindEchoReply,
			From:               sender,
			RequestDestination: sender,
			SequenceNumber:     message.sequenceNumber,
			Payload:            message.payload,
		}
		answersThisSocket := message.messageType == replyType && message.identifier == socket.echoIdentifier
		return reply, answersThisSocket
	}
	quotedRequest, err := parseTimeExceededMessage(packet, socket.ipVersion)
	if err != nil || quotedRequest.identifier != socket.echoIdentifier {
		return Reply{}, false
	}
	reply := Reply{
		Kind:               ReplyKindTimeExceeded,
		From:               sender,
		RequestDestination: quotedRequest.destination,
		SequenceNumber:     quotedRequest.sequenceNumber,
	}
	return reply, true
}

// socketKindForRouterReplies returns the kind of socket that receives the "time exceeded" messages of
// routers. Linux reports them to datagram sockets through the error queue, which this package does not read.
func socketKindForRouterReplies(requestedKind SocketKind) (SocketKind, error) {
	if datagramSocketsDeliverRouterReplies {
		return requestedKind, nil
	}
	if requestedKind == SocketKindUnprivilegedDatagram {
		return requestedKind, errors.New("unprivileged datagram sockets do not receive the responses of the routers on this operating system. Write socket = raw in the settings of the probe")
	}
	return SocketKindRaw, nil
}

func rawSocketPermissionHint(operatingSystem string, isSandboxed bool) string {
	if isSandboxed {
		return "The App Store version supports only the unprivileged datagram socket. Remove the setting socket = raw"
	}
	if operatingSystem == "linux" {
		return "Allow raw sockets for Deriba with `sudo setcap cap_net_raw+ep $(command -v deriba)`, or run the recorder as root"
	}
	return "Run the recorder as root"
}
