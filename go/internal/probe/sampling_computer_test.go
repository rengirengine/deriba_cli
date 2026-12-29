package probe

// This file simulates the computer for the tests of a sampling. It uses the clock of a synctest bubble and
// sockets in memory.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

// memoryComputer simulates a clock, a network and sockets.
type memoryComputer struct {
	startedAt time.Time
	// mutex protects the fields below, which the goroutines of a sampling share with the test.
	mutex sync.Mutex
	// sleptFor is the time by which the time of day is ahead of the time awake.
	sleptFor time.Duration
	// stoppedUntil is the time until which the process is stopped.
	stoppedUntil time.Time
	// sockets contains the listening sockets in the order in which they were opened. openError can return an
	// error for a socket that must fail to open. senderError is the error that OpenSender returns, or nil.
	sockets     []*memorySocket
	openError   func(options icmp.ListenOptions) error
	senderError error
	// sendErrors contains the send error for each address. Each send blocks for sendDuration after the packet
	// has left.
	sendErrors   map[string]error
	sendDuration time.Duration
	// roundTripTimes contains the round-trip time for each address. Other addresses do not respond.
	roundTripTimes map[string]time.Duration
	// routerCount is the number of routers before each address. The router at hop n responds after n
	// milliseconds.
	routerCount int
	// changeReply modifies each reply before it arrives, unless it is nil.
	changeReply func(reply *icmp.Reply)
	// hosts contains the addresses of each host name. A lookup takes lookupDelay.
	hosts       map[string][]string
	lookupDelay time.Duration
	// network describes the internet connection. describeNetwork takes networkDelay.
	network      NetworkDescription
	networkDelay time.Duration
}

const (
	routerAddress = "192.168.1.1"
	firstAddress  = "192.0.2.1"
	secondAddress = "192.0.2.2"
	silentAddress = "192.0.2.99"
)

var (
	homeNetwork   = wirelessNetwork("192.168.1.23")
	officeNetwork = wirelessNetwork("10.20.0.7")
)

func wirelessNetwork(sourceAddress string) NetworkDescription {
	return NetworkDescription{IPv4: IPVersionDescription{
		ReachesInternet: true,
		InterfaceName:   "en0",
		SourceAddress:   netip.MustParseAddr(sourceAddress),
	}}
}

// newMemoryComputer returns a computer on which all addresses except silentAddress respond after 20 ms.
func newMemoryComputer(t *testing.T) *memoryComputer {
	t.Helper()
	useLocalNetworks(t, "192.168.1.0/24")
	useRoutes(t, true)
	useTunnel(t, false)
	return &memoryComputer{
		startedAt:  time.Now(),
		sendErrors: map[string]error{},
		roundTripTimes: map[string]time.Duration{
			routerAddress: 20 * time.Millisecond,
			firstAddress:  20 * time.Millisecond,
			secondAddress: 20 * time.Millisecond,
		},
		hosts:        map[string][]string{},
		network:      homeNetwork,
		networkDelay: time.Millisecond,
	}
}

// after changes the fields of the computer after a delay, while a sampling is running.
func (computer *memoryComputer) after(delay time.Duration, change func()) {
	time.AfterFunc(delay, func() {
		computer.mutex.Lock()
		defer computer.mutex.Unlock()
		change()
	})
}

func (computer *memoryComputer) readClock() sampler.Reading {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	now := time.Now()
	return sampler.Reading{Wall: now.Add(computer.sleptFor).Round(0), Awake: now.Sub(computer.startedAt)}
}

// stopProcess simulates a stopped process. The calling goroutine continues first, and the receivers of the
// sockets follow 5 ms later.
func (computer *memoryComputer) stopProcess(duration time.Duration) {
	computer.mutex.Lock()
	computer.stoppedUntil = time.Now().Add(duration)
	computer.mutex.Unlock()
	time.Sleep(duration)
}

// waitWhileStopped blocks a receiver until the process continues.
func (computer *memoryComputer) waitWhileStopped() {
	computer.mutex.Lock()
	remainingTime := time.Until(computer.stoppedUntil)
	computer.mutex.Unlock()
	if remainingTime > 0 {
		time.Sleep(remainingTime + 5*time.Millisecond)
	}
}

func (computer *memoryComputer) describeNetwork() NetworkDescription {
	time.Sleep(computer.networkDelay)
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	return computer.network
}

// newNetwork returns an IPv4 network on which the names in hosts can be resolved.
func (computer *memoryComputer) newNetwork() *networkFacts {
	network := fakeNetwork(true, false, "", nil)
	network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		time.Sleep(computer.lookupDelay)
		computer.mutex.Lock()
		defer computer.mutex.Unlock()
		var addresses []net.IPAddr
		for _, address := range computer.hosts[host] {
			addresses = append(addresses, net.IPAddr{IP: net.ParseIP(address)})
		}
		if len(addresses) == 0 {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		return addresses, nil
	}
	return network
}

func (computer *memoryComputer) openSocket(options icmp.ListenOptions) (echoSocket, error) {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	if computer.openError != nil {
		err := computer.openError(options)
		if err != nil {
			return nil, err
		}
	}
	socket := &memorySocket{
		computer: computer,
		options:  options,
		replies:  make(chan icmp.Reply, 100),
		failure:  make(chan error, 1),
		closed:   make(chan struct{}),
	}
	socket.listener = socket
	computer.sockets = append(computer.sockets, socket)
	return socket, nil
}

// memorySocket implements echoSocket for a memoryComputer.
type memorySocket struct {
	computer *memoryComputer
	options  icmp.ListenOptions
	// timeToLive is 0 for the default time to live.
	timeToLive int
	// listener receives the replies to the pings of this socket. It is the socket itself unless OpenSender
	// opened the socket.
	listener *memorySocket
	replies  chan icmp.Reply
	// failure breaks the socket. ReceiveReply returns the error.
	failure   chan error
	closed    chan struct{}
	closeOnce sync.Once
}

func (socket *memorySocket) SendEchoRequest(destination net.IPAddr, sequenceNumber uint16, payload []byte) error {
	computer := socket.computer
	defer time.Sleep(computer.sendDuration)
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	if socket.isClosed() {
		return net.ErrClosed
	}
	if err := computer.sendErrors[destination.String()]; err != nil {
		return err
	}
	roundTripTime, isAnswering := computer.roundTripTimes[destination.String()]
	reply := icmp.Reply{
		Kind:               icmp.ReplyKindEchoReply,
		From:               destination.IP,
		RequestDestination: destination.IP,
		SequenceNumber:     sequenceNumber,
		Payload:            bytes.Clone(payload),
	}
	expiresAtRouter := socket.timeToLive > 0 && socket.timeToLive <= computer.routerCount
	if expiresAtRouter {
		roundTripTime = time.Duration(socket.timeToLive) * time.Millisecond
		reply.Kind = icmp.ReplyKindTimeExceeded
		reply.From = routerAtHop(socket.timeToLive)
		reply.Payload = nil
	}
	if computer.changeReply != nil {
		computer.changeReply(&reply)
	}
	if isAnswering || expiresAtRouter {
		time.AfterFunc(roundTripTime, func() { socket.listener.deliver(reply) })
	}
	return nil
}

// routerAtHop returns the address of the router with this hop number.
func routerAtHop(hopNumber int) net.IP {
	return net.IPv4(10, 0, 0, byte(hopNumber))
}

// deliver adds a reply to the buffer of the socket with the time of day of its arrival, as a kernel does.
func (socket *memorySocket) deliver(reply icmp.Reply) {
	reply.ReceivedAt = socket.computer.readClock().Wall
	select {
	case socket.replies <- reply:
	case <-socket.closed:
	}
}

func (socket *memorySocket) ReceiveReply(buffer []byte) (icmp.Reply, error) {
	select {
	case reply := <-socket.replies:
		socket.computer.waitWhileStopped()
		if socket.isClosed() {
			// Closing a socket discards the packets in its buffer.
			return icmp.Reply{}, net.ErrClosed
		}
		payloadBytes := copy(buffer, reply.Payload)
		reply.Payload = buffer[:payloadBytes]
		return reply, nil
	case err := <-socket.failure:
		return icmp.Reply{}, err
	case <-socket.closed:
		return icmp.Reply{}, net.ErrClosed
	}
}

func (socket *memorySocket) OpenSender(timeToLive int) (echoSocket, error) {
	socket.computer.mutex.Lock()
	defer socket.computer.mutex.Unlock()
	if socket.computer.senderError != nil {
		return nil, socket.computer.senderError
	}
	sender := &memorySocket{
		computer:   socket.computer,
		options:    socket.options,
		timeToLive: timeToLive,
		listener:   socket,
		closed:     make(chan struct{}),
	}
	return sender, nil
}

func (socket *memorySocket) String() string {
	return "socket in memory"
}

func (socket *memorySocket) Close() error {
	socket.closeOnce.Do(func() { close(socket.closed) })
	return nil
}

func (socket *memorySocket) isClosed() bool {
	select {
	case <-socket.closed:
		return true
	default:
		return false
	}
}

// everySecond is the pace of the targets in most tests.
var everySecond = sampler.Pace{Normal: time.Second, Saving: 5 * time.Second}

func pingedHost(identifier string, host string) SampledTarget {
	return SampledTarget{Target: Target{Identifier: identifier, Host: host}, Pace: everySecond}
}

func planOf(probeType string, targets ...SampledTarget) SamplingPlan {
	return SamplingPlan{Probes: []SampledProbe{{ProbeType: probeType, Targets: targets}}, RouteTurn: everySecond}
}

// newSampling returns a sampling that uses the simulated computer, which runs macOS.
func (computer *memoryComputer) newSampling(t *testing.T, plan SamplingPlan) *Sampling {
	t.Helper()
	sampling, err := NewSampling(plan)
	if err != nil {
		t.Fatal(err)
	}
	sampling.operatingSystem = "darwin"
	sampling.readClock = computer.readClock
	sampling.openSocket = computer.openSocket
	sampling.newNetwork = computer.newNetwork
	sampling.describeNetwork = computer.describeNetwork
	return sampling
}

// measure runs a sampling of the plan for this duration, or until it is finished, and returns the
// observations.
func (computer *memoryComputer) measure(t *testing.T, plan SamplingPlan, duration time.Duration) []sampler.Observation {
	t.Helper()
	return observe(computer.newSampling(t, plan), duration)
}

// observe runs the sampling for this duration, or until it is finished, and returns the observations.
func observe(sampling *Sampling, duration time.Duration) []sampler.Observation {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()
	var observations []sampler.Observation
	sampling.Run(ctx, func(report SamplingReport) {
		observations = append(observations, report.Observations...)
	})
	return observations
}

func observationsOf[Kind sampler.Observation](observations []sampler.Observation) []Kind {
	var found []Kind
	for _, observation := range observations {
		if typed, isKind := observation.(Kind); isKind {
			found = append(found, typed)
		}
	}
	return found
}

// pingsTo returns the pings to a hop of a target. Hop number 0 is the target itself.
func pingsTo(observations []sampler.Observation, identifier string, hopNumber int) []sampler.Ping {
	var pings []sampler.Ping
	for _, ping := range observationsOf[sampler.Ping](observations) {
		if ping.TargetIdentifier == identifier && ping.HopNumber == hopNumber {
			pings = append(pings, ping)
		}
	}
	return pings
}

// requireOutcomes checks the number of pings by outcome. The keys of want consist of the outcome and the
// reason, if there is one.
func requireOutcomes(t *testing.T, pings []sampler.Ping, want map[string]int) {
	t.Helper()
	counts := map[string]int{}
	for _, ping := range pings {
		outcome := string(ping.Outcome)
		if ping.Reason != "" {
			outcome += " " + string(ping.Reason)
		}
		counts[outcome]++
	}
	if fmt.Sprint(counts) != fmt.Sprint(want) {
		t.Fatalf("got the outcomes %v, want %v, in %+v", counts, want, pings)
	}
}
