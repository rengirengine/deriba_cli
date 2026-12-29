package probe

// The files sampling*.go measure targets continuously. The package sampler contains only the logic. It
// decides which pings and lookups are due and how each ping counts. These files provide the clock, the timer,
// the sockets and the goroutines. This file contains the main loop.

import (
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

type SampledTarget struct {
	Target
	// KnownAddress is the address of the target from the previous sampling, or empty (see
	// Sampling.KnownAddresses).
	KnownAddress string
	Pace         sampler.Pace
	// RoutePace is the pace at which the routers along the path are pinged. One sweep pings each router once.
	// RoutePace is zero if the route is not measured.
	RoutePace sampler.Pace
	// PingCount limits the number of pings. 0 means that the target is measured until the sampling ends.
	PingCount int
}

type SampledProbe struct {
	ProbeType     string
	ProbeSettings Settings
	Targets       []SampledTarget
}

// SamplingPlan describes what a sampling measures. The identifiers of the targets must be unique across all
// probes.
type SamplingPlan struct {
	Probes []SampledProbe
	// RouteTurn is the time between the sweeps to two consecutive targets (see sampler.Plan). It is required
	// only if a target has a RoutePace.
	RouteTurn sampler.Pace
	// IsSaving is true while the computer saves energy, for example on battery. The paces then use their Saving
	// interval.
	IsSaving bool
}

// SamplingReport contains the changes since the previous report.
type SamplingReport struct {
	// SentPings contains the pings that have left the computer. The result of each ping follows as a
	// sampler.Ping with the same SentAt.
	SentPings    []SentPing
	Observations []sampler.Observation
	// Network describes the network after the latest sampler.NetworkChange in Observations. It is nil if the
	// network did not change.
	Network *NetworkDescription
	// CompleteUntil is the time of day before which every ping has ended. No later report contains a ping that
	// was sent before this time. If such a ping of SentPings has no result, it was discarded, for example
	// because the computer slept while several pings were being sent.
	CompleteUntil time.Time
}

// SentPing is a ping or a check that has left the computer.
type SentPing struct {
	TargetIdentifier string
	// HopNumber is sampler.DirectPing for a ping to the target itself (see sampler.Ping).
	HopNumber int
	SentAt    time.Time
}

type Sampling struct {
	corePlan sampler.Plan
	// targets contains the settings of each target by identifier.
	targets map[string]*samplingTarget
	// isLimited is true if all targets have a PingCount.
	isLimited bool
	isSaving  atomic.Bool
	// knownAddresses is nil until Run ends (see KnownAddresses).
	knownAddresses map[string]string
	// savingChanged wakes the loop after a call of SetSaving. Its buffer has one element.
	savingChanged chan struct{}

	// These fields connect the sampling to the operating system. Tests replace them, and measureWith replaces
	// newNetwork and openSocket.
	operatingSystem string
	readClock       func() sampler.Reading
	openSocket      openSocketFunction
	newNetwork      func() *networkFacts
	describeNetwork func() NetworkDescription
}

// NewSampling checks the plan. Errors about a setting have the type *SettingError, as in ValidateSettings.
func NewSampling(plan SamplingPlan) (*Sampling, error) {
	programStart := time.Now()
	sampling := &Sampling{
		corePlan:        sampler.Plan{RouteTurn: plan.RouteTurn},
		targets:         map[string]*samplingTarget{},
		isLimited:       true,
		savingChanged:   make(chan struct{}, 1),
		operatingSystem: runtime.GOOS,
		readClock:       func() sampler.Reading { return sampler.NewReading(time.Now(), programStart) },
		openSocket:      openSystemSocket,
		newNetwork:      newNetworkFacts,
		describeNetwork: describeConnection,
	}
	sampling.isSaving.Store(plan.IsSaving)
	for _, probe := range plan.Probes {
		err := sampling.addProbe(probe)
		if err != nil {
			return nil, err
		}
	}
	err := sampling.checkRouteTurn()
	if err != nil {
		return nil, err
	}
	return sampling, nil
}

// SetSaving changes the pace of a running sampling. It is safe to call from any goroutine.
func (sampling *Sampling) SetSaving(isSaving bool) {
	sampling.isSaving.Store(isSaving)
	notify(sampling.savingChanged)
}

// notify wakes a goroutine that waits for a channel with a buffer of one element. It never blocks.
func notify(channel chan<- struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}

// Run measures until ctx ends, or until all targets of a limited plan have their results. It calls receive
// with each report, always from the same goroutine. receive must return quickly, because it delays the next
// pings.
func (sampling *Sampling) Run(ctx context.Context, receive func(SamplingReport)) {
	// The checks must not be canceled together with ctx, because the sampler would count a canceled check as
	// lost. They are canceled after the sampler has stopped.
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := sampling.newRun(lifetime, receive)
	for ctx.Err() == nil {
		isFinished := run.turn()
		if isFinished {
			break
		}
		run.wait(ctx)
	}
	run.takeEvents()
	run.core.Stop(run.readClock())
	run.deliver(true)
	run.closeSockets()
	cancel()
	run.workers.Wait()
	sampling.knownAddresses = run.core.KnownAddresses()
}

// KnownAddresses returns the addresses of the targets at the end of Run, by target identifier. The next
// sampling can use them so that its first pings do not wait for a lookup.
func (sampling *Sampling) KnownAddresses() map[string]string {
	return sampling.knownAddresses
}

// receiverDelay is the time that the receiver goroutines get to deliver replies that arrived while the
// process was stopped. It applies to each turn that is late by more than this time. Timers are normally one
// or two milliseconds late, so other turns are not delayed.
const receiverDelay = 20 * time.Millisecond

// pauseAfterFailedPing is the time before the next turn after a ping could not be sent. The interface may be
// busy, so the next pings must not follow immediately.
const pauseAfterFailedPing = 10 * time.Millisecond

// eventBufferLength limits the number of pending events. The receivers stop reading from their sockets while
// the buffer is full.
const eventBufferLength = 1024

const maximumParallelLookups = 20

// samplingEvent is a result of another goroutine. The loop calls it with the time at which it processes the
// event.
type samplingEvent func(now sampler.Reading)

// samplingRun is the state of one call of Run. Only the goroutine of the loop may change it. The other
// goroutines read only the fields that never change, and pass their results to the loop with post.
type samplingRun struct {
	*Sampling
	core    *sampler.Sampler
	receive func(SamplingReport)
	events  chan samplingEvent
	// lifetime ends when the workers must stop. The workers are all other goroutines of the run.
	lifetime context.Context
	workers  sync.WaitGroup
	// nextTurnAt is the time at which the next turn is due, on the clock that excludes sleep
	// (sampler.Reading.Awake).
	nextTurnAt time.Duration
	// sentPings contains the pings since the latest report.
	sentPings []SentPing

	// lookupSlots contains one element for each lookup in progress.
	lookupSlots    chan struct{}
	runningLookups runningWork
	runningChecks  runningWork
	// addressesInUse contains the address of the latest ping to each target. It can differ from the latest
	// lookup, because the sampler ignores some results.
	addressesInUse map[string]string
	// network is nil until the first network check has ended.
	network           *NetworkDescription
	isCheckingNetwork bool
	// destinationKinds caches kindOf for the addresses that were pinged in the current network.
	destinationKinds map[string]destinationKind
	// answeredKinds contains the kinds of destinations that have responded in the current network. A new map is
	// created when the network changes (see hasNewWay), so that late replies from the previous network do not
	// count for the current one.
	answeredKinds map[destinationKind]bool

	// sockets contains the open sockets by their options. retiredSockets contains sockets that no longer send,
	// but still receive replies.
	sockets        map[icmp.ListenOptions]*echoSockets
	retiredSockets []*echoSockets
	// echoRequests contains the latest echo request for each sequence number.
	echoRequests       []echoRequest
	nextSequenceNumber uint16
	// token is the start of the payload of each echo request (see newPayloadToken).
	token [8]byte
}

func (sampling *Sampling) newRun(lifetime context.Context, receive func(SamplingReport)) *samplingRun {
	now := sampling.readClock()
	plan := sampling.corePlan
	plan.IsSaving = sampling.isSaving.Load()
	addressesInUse := map[string]string{}
	for _, target := range plan.Targets {
		addressesInUse[target.Identifier] = target.KnownAddress
	}
	return &samplingRun{
		Sampling:         sampling,
		core:             sampler.New(plan, now),
		receive:          receive,
		events:           make(chan samplingEvent, eventBufferLength),
		lifetime:         lifetime,
		nextTurnAt:       now.Awake,
		lookupSlots:      make(chan struct{}, maximumParallelLookups),
		runningLookups:   runningWork{},
		runningChecks:    runningWork{},
		addressesInUse:   addressesInUse,
		destinationKinds: map[string]destinationKind{},
		answeredKinds:    map[destinationKind]bool{},
		sockets:          map[icmp.ListenOptions]*echoSockets{},
		echoRequests:     make([]echoRequest, sequenceNumberCount),
		token:            newPayloadToken(),
	}
}

// turn processes the pending events and starts the work that is due. The result is true if the plan is
// finished.
func (run *samplingRun) turn() bool {
	run.takeEvents()
	now := run.readClock()
	run.closeRetiredSockets(now)
	run.core.PowerChanged(run.isSaving.Load(), now)
	work := run.core.Due(now)
	run.nextTurnAt = work.NextAt
	for _, lookup := range work.Lookups {
		run.startLookup(lookup)
	}
	for _, request := range work.Pings {
		run.addressesInUse[request.TargetIdentifier] = request.Address
		target := run.targets[request.TargetIdentifier]
		if target.check != nil {
			run.startCheck(request, target)
		} else {
			run.sendEchoRequest(request, target)
		}
	}
	if work.ChecksNetwork {
		run.checkNetwork()
	}
	run.deliver(work.ChecksNetwork)
	return work.IsFinished
}

// takeEvents passes the pending events to the sampler. After the process was stopped, the loop can continue
// before the receivers of the sockets. The receivers get some time first, because the sampler would otherwise
// count pings as lost although their replies are already in the sockets.
func (run *samplingRun) takeEvents() {
	delay := run.readClock().Awake - run.nextTurnAt
	if delay > receiverDelay {
		time.Sleep(receiverDelay)
	}
	for {
		select {
		case event := <-run.events:
			event(run.readClock())
		default:
			return
		}
	}
}

// deliver passes the new observations and sent pings to the caller of Run. If isReportDue is true, it also
// sends an empty report, because the caller needs the current CompleteUntil.
func (run *samplingRun) deliver(isReportDue bool) {
	report := SamplingReport{SentPings: run.sentPings, Observations: run.core.Take()}
	run.sentPings = nil
	if slices.ContainsFunc(report.Observations, isNetworkChange) {
		report.Network = run.network
	}
	isEmpty := len(report.SentPings) == 0 && len(report.Observations) == 0
	if isEmpty && !isReportDue {
		return
	}
	report.CompleteUntil = run.core.CompleteUntil()
	run.receive(report)
}

func isNetworkChange(observation sampler.Observation) bool {
	_, isChange := observation.(sampler.NetworkChange)
	return isChange
}

// wait returns at the next event, at the time of the next turn, after a call of SetSaving, or when ctx ends.
func (run *samplingRun) wait(ctx context.Context) {
	timer := time.NewTimer(run.nextTurnAt - run.readClock().Awake)
	defer timer.Stop()
	select {
	case event := <-run.events:
		event(run.readClock())
	case <-timer.C:
	case <-run.savingChanged:
	case <-ctx.Done():
	}
}

// post passes an event to the loop. It drops the event if the run has ended.
func (run *samplingRun) post(event samplingEvent) {
	select {
	case run.events <- event:
	case <-run.lifetime.Done():
	}
}

// recordSend tells the sampler that a ping has left the computer and adds it to the next report.
func (run *samplingRun) recordSend(request sampler.PingRequest, sentAt sampler.Reading) {
	run.core.Sent(request.Number, sentAt)
	run.sentPings = append(run.sentPings, SentPing{
		TargetIdentifier: request.TargetIdentifier,
		HopNumber:        request.HopNumber,
		SentAt:           sentAt.Wall,
	})
}

// failPing reports a ping that could not be sent. The sampler determined the time of the next turn before the
// failure, so the turn is moved forward. A limited plan can end with this turn.
func (run *samplingRun) failPing(number uint64, failure sampler.Failure) {
	now := run.readClock()
	run.core.NotSent(number, failure, now)
	run.nextTurnAt = min(run.nextTurnAt, now.Awake+pauseAfterFailedPing)
}

// checkNetwork examines the internet connection in the background, unless a check is already in progress.
// Limited plans do not check it, because Measure compares the connection at the start with that at the end.
func (run *samplingRun) checkNetwork() {
	if run.isLimited || run.isCheckingNetwork {
		return
	}
	run.isCheckingNetwork = true
	run.workers.Go(func() {
		network := run.describeNetwork()
		run.post(func(now sampler.Reading) {
			run.isCheckingNetwork = false
			run.setNetwork(network, now)
		})
	})
}

// setNetwork stores the current network. If it has changed, the sockets are replaced, because they can be
// bound to an address or interface that no longer exists.
func (run *samplingRun) setNetwork(network NetworkDescription, now sampler.Reading) {
	run.core.NetworkChecked(coreNetwork(network), now)
	earlier := run.network
	run.network = &network
	if earlier == nil || earlier.Summary() == network.Summary() {
		return
	}
	run.destinationKinds = map[string]destinationKind{}
	if hasNewWay(*earlier, network) {
		run.answeredKinds = map[destinationKind]bool{}
	}
	for _, sockets := range run.sockets {
		run.retireSockets(sockets)
	}
}

// coreNetwork returns the description of the network for the sampler. The field of an IP version is empty if
// this version does not reach the internet.
func coreNetwork(network NetworkDescription) sampler.Network {
	var description sampler.Network
	if network.IPv4.ReachesInternet {
		description.IPv4 = network.IPv4.summary(4)
	}
	if network.IPv6.ReachesInternet {
		description.IPv6 = network.IPv6.summary(6)
	}
	return description
}
