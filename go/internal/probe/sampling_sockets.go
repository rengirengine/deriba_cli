package probe

// This file sends the echo requests of a sampling. The sockets remain open, because opening a socket for each
// ping would take more resources than the ping.

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"syscall"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

const sequenceNumberCount = math.MaxUint16 + 1

// numberedPayloadBytes is the length of the token and the ping number at the start of each payload. Shorter
// payloads contain only the token.
const numberedPayloadBytes = 16

// echoSocket contains the methods of icmp.Socket that a sampling uses. Tests replace it with sockets in
// memory.
type echoSocket interface {
	// String describes the socket for the notes of a measurement.
	String() string
	SendEchoRequest(destination net.IPAddr, sequenceNumber uint16, payload []byte) error
	ReceiveReply(buffer []byte) (icmp.Reply, error)
	OpenSender(timeToLive int) (echoSocket, error)
	Close() error
}

type systemSocket struct {
	*icmp.Socket
}

func (socket systemSocket) String() string {
	return fmt.Sprintf("%s socket with the echo identifier %d", socket.Kind(), socket.EchoIdentifier())
}

// OpenSender wraps icmp.Socket.OpenSender, whose result type is not echoSocket.
func (socket systemSocket) OpenSender(timeToLive int) (echoSocket, error) {
	sender, err := socket.Socket.OpenSender(timeToLive)
	if err != nil {
		return nil, err
	}
	return systemSocket{Socket: sender}, nil
}

type openSocketFunction func(options icmp.ListenOptions) (echoSocket, error)

func openSystemSocket(options icmp.ListenOptions) (echoSocket, error) {
	socket, err := icmp.Listen(options)
	if err != nil {
		return nil, err
	}
	return systemSocket{Socket: socket}, nil
}

// echoSockets contains the open sockets with the same options.
type echoSockets struct {
	options icmp.ListenOptions
	// listener receives all replies. It also sends the pings to the targets themselves, which use the default
	// time to live.
	listener echoSocket
	// senders contains one socket per time to live for the pings to routers (see icmp.Socket.OpenSender).
	senders map[int]echoSocket
	// lastAnswerDueAt is the time awake at which the timeout of the latest ping ends.
	lastAnswerDueAt time.Duration
}

// senderFor returns the socket for pings with this hop number and opens it if necessary.
func (sockets *echoSockets) senderFor(hopNumber int) (echoSocket, error) {
	if hopNumber == sampler.DirectPing {
		return sockets.listener, nil
	}
	sender, isOpen := sockets.senders[hopNumber]
	if isOpen {
		return sender, nil
	}
	sender, err := sockets.listener.OpenSender(hopNumber)
	if err != nil {
		return nil, fmt.Errorf("cannot open the socket for the pings to the router at hop %d: %w", hopNumber, err)
	}
	sockets.senders[hopNumber] = sender
	return sender, nil
}

// close closes the sockets, which also ends the goroutine of receiveReplies.
func (sockets *echoSockets) close() {
	for _, sender := range sockets.senders {
		_ = sender.Close()
	}
	_ = sockets.listener.Close()
}

// echoRequest is a sent echo request, to which replies are matched.
type echoRequest struct {
	// pingNumber is the number that the sampler assigned to the ping.
	pingNumber  uint64
	destination net.IP
	kind        destinationKind
	// answeredKinds is the map of the run at the time of sending.
	answeredKinds map[destinationKind]bool
	sockets       *echoSockets
}

// sendEchoRequest sends the echo request of a ping. Only pings to routers use a socket that receives the
// replies of routers. On Linux, this socket requires more privileges, and pings to the target itself must not
// fail because of them.
func (run *samplingRun) sendEchoRequest(request sampler.PingRequest, target *samplingTarget) {
	echo := target.echo
	destination := addressFromText(request.Address)
	options := icmp.ListenOptions{
		IPVersion:          ipVersionOf(destination),
		SocketKind:         echo.socketKind,
		SourceAddress:      echo.sourceAddress,
		TypeOfService:      echo.typeOfService,
		NeedsRouterReplies: request.HopNumber != sampler.DirectPing,
	}
	sockets, err := run.socketsFor(options)
	if err != nil {
		run.failPing(request.Number, socketFailure(options, err))
		return
	}
	sender, err := sockets.senderFor(request.HopNumber)
	if err != nil {
		run.failPing(request.Number, socketFailure(options, err))
		run.retireSockets(sockets)
		return
	}
	kind := run.kindOf(request.Address)
	sequenceNumber := run.nextSequenceNumber
	run.nextSequenceNumber++
	run.echoRequests[sequenceNumber] = echoRequest{
		pingNumber:    request.Number,
		destination:   destination.IP,
		kind:          kind,
		answeredKinds: run.answeredKinds,
		sockets:       sockets,
	}
	payload := run.payloadOf(request.Number, echo.payloadBytes)
	sentAt := run.readClock()
	err = sender.SendEchoRequest(destination, sequenceNumber, payload)
	if err != nil {
		run.failPing(request.Number, sendFailure(run.operatingSystem, err, run.answeredKinds[kind]))
		if errors.Is(err, syscall.EADDRNOTAVAIL) {
			run.retireSockets(sockets)
		}
		return
	}
	run.recordSend(request, sentAt)
	sockets.lastAnswerDueAt = max(sockets.lastAnswerDueAt, sentAt.Awake+target.timeout)
}

// newPayloadToken returns random bytes for the start of each payload of a run. They exclude replies to other
// programs that use the same echo identifier on a raw socket. If random bytes cannot be read, the token is
// zero and the replies are matched only by their other fields.
func newPayloadToken() [8]byte {
	var token [8]byte
	_, _ = rand.Read(token[:])
	return token
}

func (run *samplingRun) payloadOf(pingNumber uint64, payloadBytes int) []byte {
	payload := make([]byte, payloadBytes)
	copy(payload, run.token[:])
	if len(payload) >= numberedPayloadBytes {
		binary.BigEndian.PutUint64(payload[len(run.token):], pingNumber)
	}
	return payload
}

// isPayloadOf returns true if the payload belongs to the echo request of this ping.
func (run *samplingRun) isPayloadOf(pingNumber uint64, payload []byte) bool {
	// Payloads shorter than the token contain only the start of the token.
	comparedLength := min(len(run.token), len(payload))
	if !bytes.Equal(payload[:comparedLength], run.token[:comparedLength]) {
		return false
	}
	isNumbered := len(payload) >= numberedPayloadBytes
	return !isNumbered || binary.BigEndian.Uint64(payload[len(run.token):]) == pingNumber
}

// socketsFor returns the sockets with these options and opens them if necessary.
func (run *samplingRun) socketsFor(options icmp.ListenOptions) (*echoSockets, error) {
	sockets, isOpen := run.sockets[options]
	if isOpen {
		return sockets, nil
	}
	listener, err := run.openSocket(options)
	if err != nil {
		return nil, err
	}
	sockets = &echoSockets{options: options, listener: listener, senders: map[int]echoSocket{}}
	run.sockets[options] = sockets
	run.workers.Go(func() {
		run.receiveReplies(sockets)
	})
	return sockets, nil
}

// receiveReplies passes the replies to the loop until the listener is closed or fails.
func (run *samplingRun) receiveReplies(sockets *echoSockets) {
	buffer := make([]byte, 65536)
	for {
		reply, err := sockets.listener.ReceiveReply(buffer)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			run.post(func(now sampler.Reading) {
				run.closeBrokenSockets(sockets, err, now)
			})
			return
		}
		// The payload is a slice of buffer, which the next read overwrites.
		reply.Payload = bytes.Clone(reply.Payload)
		run.post(func(now sampler.Reading) {
			run.receiveReply(reply, now)
		})
	}
}

// receiveReply passes a reply to the sampler if it belongs to an echo request of the run. Echo replies must
// contain the payload of the request. Routers do not reliably quote the payload, so their replies are matched
// only by the sequence number and the address of the target.
func (run *samplingRun) receiveReply(reply icmp.Reply, now sampler.Reading) {
	request := run.echoRequests[reply.SequenceNumber]
	wasSent := request.sockets != nil
	if !wasSent || !request.destination.Equal(reply.RequestDestination) {
		return
	}
	isFromTarget := reply.Kind == icmp.ReplyKindEchoReply
	if isFromTarget && !run.isPayloadOf(request.pingNumber, reply.Payload) {
		return
	}
	request.answeredKinds[request.kind] = true
	// The arrival is a time of day, but the sampler needs the time awake. The age is negative if the clock was
	// set back after the arrival.
	age := max(0, now.Wall.Sub(reply.ReceivedAt))
	answer := sampler.Answer{
		From:         reply.From.String(),
		IsFromTarget: isFromTarget,
		ReceivedAt:   now.Awake - age,
	}
	run.core.Answered(request.pingNumber, answer, now)
}

// closeBrokenSockets closes sockets whose receiver has failed. The next ping opens new ones. The pending
// pings of these sockets do not count as lost, because the network is not the cause.
func (run *samplingRun) closeBrokenSockets(sockets *echoSockets, err error, now sampler.Reading) {
	if run.sockets[sockets.options] == sockets {
		delete(run.sockets, sockets.options)
	}
	sockets.close()
	failure := sampler.Failure{
		Reason:  sampler.ReasonBlocked,
		Message: "cannot receive the responses to the echo requests: " + err.Error(),
	}
	for _, request := range run.echoRequests {
		if request.sockets == sockets {
			run.core.NotSent(request.pingNumber, failure, now)
		}
	}
}

// retireSockets makes the next ping open new sockets. The old sockets remain open until the timeout of their
// latest ping, because other targets share them and still expect replies.
func (run *samplingRun) retireSockets(sockets *echoSockets) {
	delete(run.sockets, sockets.options)
	run.retiredSockets = append(run.retiredSockets, sockets)
}

// closeRetiredSockets closes the retired sockets that no longer expect a reply.
func (run *samplingRun) closeRetiredSockets(now sampler.Reading) {
	var waiting []*echoSockets
	for _, sockets := range run.retiredSockets {
		if now.Awake < sockets.lastAnswerDueAt {
			waiting = append(waiting, sockets)
		} else {
			sockets.close()
		}
	}
	run.retiredSockets = waiting
}

func (run *samplingRun) closeSockets() {
	for _, sockets := range run.sockets {
		sockets.close()
	}
	for _, sockets := range run.retiredSockets {
		sockets.close()
	}
}
