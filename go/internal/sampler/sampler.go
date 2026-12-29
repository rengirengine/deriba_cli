// Package sampler determines when each target is pinged and records the result of each ping.
//
// The package does not use a clock, timers, goroutines or sockets. It receives every time and every event as
// an argument and returns the work that is due. Therefore, tests can simulate a sleep of the computer and a
// whole week within seconds. The package probe contains the program around the sampler that sends the pings.
//
// This program calls Due, performs the returned work and reports the events through the other methods. It
// calls Due again after each report and at the time Work.NextAt.
package sampler

import (
	"cmp"
	"slices"
	"time"
)

// NetworkCheckInterval is the time between two checks of the network. NetworkChange can be recorded this much
// later than the actual change.
const NetworkCheckInterval = 5 * time.Second

// checkReportDelay is the additional time that a check has for its report after its timeout. The program
// around the sampler enforces the timeout itself.
const checkReportDelay = 5 * time.Second

// These values limit the number of pings that are sent together. Network interfaces can lose packets when
// they receive too many at once.
const (
	smallestBurst   = 20
	burstsPerSecond = 25
	pauseAfterBurst = 10 * time.Millisecond
)

type Plan struct {
	Targets []Target
	// RouteTurn is the time between the sweeps to different targets. The sweeps take turns, because all routes
	// start at the same router and routers limit the rate of their replies.
	RouteTurn Pace
	// IsSaving is true while the computer saves energy.
	IsSaving bool
}

type Sampler struct {
	targets  []*sampledTarget
	isSaving bool
	// startedAt is the start of all ping schedules. The pings to all targets are sent together, so the computer
	// wakes less often.
	startedAt     time.Duration
	latest        Reading
	routeTurn     Pace
	routeTurns    schedule
	networkChecks schedule
	network       Network
	// knowsNetwork is false until the first check of the network.
	knowsNetwork bool
	// connectedNetwork is the latest network with a route to the internet.
	connectedNetwork Network
	// burstSize is the number of pings since the latest pause between two bursts.
	burstSize int
	// burstEndsAt is the end of the pause after the latest ping.
	burstEndsAt time.Duration
	// lastNumber is the number of the latest ping or lookup.
	lastNumber   uint64
	openPings    map[uint64]*openPing
	observations []Observation
}

type Failure struct {
	Reason  Reason
	Message string
}

// Work contains the actions that the program around the sampler must perform now. A new lookup or check
// replaces the running one for the same target. The program must end the running one, because the sampler
// ignores its result.
type Work struct {
	Lookups []Lookup
	Pings   []PingRequest
	// ChecksNetwork is true if the program must check the network and call NetworkChecked.
	ChecksNetwork bool
	// NextAt is the time on the clock Reading.Awake at which the program must call Due again.
	NextAt time.Duration
	// IsFinished is true if all targets have a limited number of pings and all results are available.
	IsFinished bool
}

// Lookup requests the address of a target. The program reports the result with LookedUp.
type Lookup struct {
	Number           uint64
	TargetIdentifier string
}

// PingRequest requests a ping or a check. The program calls Sent when it has left the computer, or NotSent if
// it could not be sent. After Sent, the program calls Answered for the reply to a ping or Checked at the end
// of a check.
type PingRequest struct {
	Number           uint64
	TargetIdentifier string
	// Address is the current address of the target.
	Address string
	// HopNumber is the time to live of the ping. It is 0 for a ping to the target itself, which uses the default
	// time to live.
	HopNumber int
}

type openPing struct {
	number    uint64
	target    *sampledTarget
	address   string
	hopNumber int
	position  int
	interval  time.Duration
	sentAt    Reading
	expiresAt time.Duration
	// sweep is nil for a ping to the target itself.
	sweep *sweep
}

func New(plan Plan, now Reading) *Sampler {
	sampler := &Sampler{
		isSaving:      plan.IsSaving,
		startedAt:     now.Awake,
		latest:        now,
		routeTurn:     plan.RouteTurn,
		routeTurns:    newSchedule(now.Awake, plan.RouteTurn.interval(plan.IsSaving)),
		networkChecks: newSchedule(now.Awake, NetworkCheckInterval),
		openPings:     map[uint64]*openPing{},
	}
	for _, target := range plan.Targets {
		sampled := &sampledTarget{Target: target}
		sampled.address.text = target.KnownAddress
		sampled.address.lookupDueAt = now.Awake
		sampled.pings = newSchedule(now.Awake, target.Pace.interval(plan.IsSaving))
		if target.RoutePace.Normal > 0 {
			sampled.route = newRoute(target.MaximumHops, now.Awake)
		}
		sampler.targets = append(sampler.targets, sampled)
	}
	for routeIndex, target := range sampler.routedTargets() {
		start, interval := sampler.routeTiming(target, routeIndex)
		target.route.schedule = newSchedule(start, interval)
	}
	return sampler
}

func (sampler *Sampler) routedTargets() []*sampledTarget {
	var routed []*sampledTarget
	for _, target := range sampler.targets {
		if target.route != nil {
			routed = append(routed, target)
		}
	}
	return routed
}

// targetsInOrderOfSweeps sorts the routed targets by the time at which their next sweep is due.
func (sampler *Sampler) targetsInOrderOfSweeps() []*sampledTarget {
	routed := sampler.routedTargets()
	slices.SortStableFunc(routed, func(first *sampledTarget, second *sampledTarget) int {
		return cmp.Compare(first.route.schedule.dueAt, second.route.schedule.dueAt)
	})
	return routed
}

// routeTiming returns the start and the interval of the sweeps of a routed target. The targets take turns, so
// the interval increases if the turns of all targets do not fit into it.
func (sampler *Sampler) routeTiming(target *sampledTarget, routeIndex int) (time.Duration, time.Duration) {
	turn := sampler.routeTurn.interval(sampler.isSaving)
	start := sampler.startedAt + time.Duration(routeIndex)*turn
	allTurns := time.Duration(len(sampler.routedTargets())) * turn
	return start, max(target.RoutePace.interval(sampler.isSaving), allTurns)
}

// KnownAddresses returns the addresses of the targets by identifier, so that a new sampler can reuse them
// (see Target.KnownAddress). It omits addresses that are not valid in the latest network.
func (sampler *Sampler) KnownAddresses() map[string]string {
	addresses := map[string]string{}
	for _, target := range sampler.targets {
		if target.address.text != "" && target.address.isValidIn(sampler.connectedNetwork) {
			addresses[target.Identifier] = target.address.text
		}
	}
	return addresses
}

// Take returns the observations since the last call in the order in which they were recorded.
func (sampler *Sampler) Take() []Observation {
	taken := sampler.observations
	sampler.observations = nil
	return taken
}

// CompleteUntil returns the time of day before which all pings have ended. The observations up to the latest
// call of Take contain all pings that were sent before this time. The result is at least ClockTolerance
// behind the current time, because the system can set the clock back by this amount without a ClockSetBack.
func (sampler *Sampler) CompleteUntil() time.Time {
	completeUntil := sampler.latest.Wall.Add(-ClockTolerance)
	for _, ping := range sampler.openPings {
		if ping.sentAt.Wall.Before(completeUntil) {
			completeUntil = ping.sentAt.Wall
		}
	}
	return completeUntil
}

// Due returns the work that is due now.
func (sampler *Sampler) Due(now Reading) Work {
	sampler.observe(now)
	sampler.endOverduePings()
	if sampler.latest.Awake >= sampler.burstEndsAt {
		sampler.burstSize = 0
	}
	var work Work
	if now.Awake >= sampler.networkChecks.dueAt {
		work.ChecksNetwork = true
		sampler.networkChecks.advance(now.Awake)
	}
	for _, target := range sampler.targets {
		sampler.planLookup(target, &work)
	}
	for _, target := range sampler.targets {
		sampler.planPing(target, &work)
	}
	// Sweeps that have started come first, because their turn has not ended.
	for _, target := range sampler.routedTargets() {
		if target.route.hasUnsentPings() {
			sampler.planSweep(target, &work)
		}
	}
	for _, target := range sampler.targetsInOrderOfSweeps() {
		sampler.planSweep(target, &work)
	}
	work.NextAt = sampler.nextDueAt()
	if sampler.isBurstFull() {
		work.NextAt = sampler.burstEndsAt
	}
	work.IsFinished = sampler.isFinished()
	return work
}

// largestBurst returns the number of pings that may be sent together. It increases with the number of
// targets, so that all targets can be pinged within a second.
func (sampler *Sampler) largestBurst() int {
	return max(smallestBurst, len(sampler.targets)/burstsPerSecond)
}

// isBurstFull returns true if further pings must wait for a pause.
func (sampler *Sampler) isBurstFull() bool {
	return sampler.burstSize >= sampler.largestBurst()
}

// nextDueAt returns the time of the next action or of the next ping timeout, whichever comes first.
func (sampler *Sampler) nextDueAt() time.Duration {
	dueAt := sampler.networkChecks.dueAt
	for _, target := range sampler.targets {
		dueAt = min(dueAt, target.nextDueAt(sampler.routeTurns.dueAt))
	}
	for _, ping := range sampler.openPings {
		dueAt = min(dueAt, ping.expiresAt)
	}
	return dueAt
}

// isFinished returns true when all pings and sweeps of a limited plan have ended.
func (sampler *Sampler) isFinished() bool {
	for _, target := range sampler.targets {
		if target.hasPingsLeft() || target.hasSweepsToAwait(sampler.routeTurns.dueAt) {
			return false
		}
	}
	return len(sampler.openPings) == 0
}

func (sampler *Sampler) planLookup(target *sampledTarget, work *Work) {
	if sampler.latest.Awake < target.address.lookupDueAt {
		return
	}
	sampler.lastNumber++
	target.address.startLookup(sampler.lastNumber)
	work.Lookups = append(work.Lookups, Lookup{Number: sampler.lastNumber, TargetIdentifier: target.Identifier})
}

func (sampler *Sampler) planPing(target *sampledTarget, work *Work) {
	now := sampler.latest.Awake
	isDue := now >= target.nextPingAt()
	if !isDue || sampler.isBurstFull() {
		return
	}
	if target.address.text == "" {
		sampler.endPingsWithoutAddress(target)
		return
	}
	ping := &openPing{
		target:    target,
		hopNumber: DirectPing,
		position:  target.pingCount,
		interval:  target.pings.interval,
	}
	target.pingCount++
	target.openPingCount++
	target.pings.advance(now)
	sampler.open(ping, work)
}

// planSweep adds the due pings to the routers of the target. The pings of a normal sweep are sent together.
// The pings of a search are sent one after another, because the target often responds before all hops have
// been pinged.
func (sampler *Sampler) planSweep(target *sampledTarget, work *Work) {
	now := sampler.latest.Awake
	if now < target.nextRouterPingAt(sampler.routeTurns.dueAt) {
		return
	}
	route := target.route
	if route.sweep == nil {
		route.startSweep(target.isAnswering, now)
		sampler.routeTurns.advance(now)
	}
	sweep := route.sweep
	for route.hasUnsentPings() && now >= sweep.nextPingAt && !sampler.isBurstFull() {
		ping := &openPing{
			target:    target,
			hopNumber: sweep.nextHop,
			position:  sweep.position,
			interval:  route.schedule.interval,
			sweep:     sweep,
		}
		sweep.openPingCount++
		sweep.nextHop++
		if sweep.isSearch {
			sweep.nextPingAt = now + route.pauseOfSearch(sampler.routeTurns.interval)
		}
		sampler.open(ping, work)
		sampler.routeTurns.advance(now)
	}
	if route.sweepHasEnded() {
		route.endSweep(now)
	}
}

// open registers a ping that the program must send.
func (sampler *Sampler) open(ping *openPing, work *Work) {
	sampler.burstSize++
	sampler.burstEndsAt = sampler.latest.Awake + pauseAfterBurst
	sampler.lastNumber++
	ping.number = sampler.lastNumber
	ping.address = ping.target.address.text
	sampler.setSentAt(ping, sampler.latest)
	sampler.openPings[ping.number] = ping
	work.Pings = append(work.Pings, PingRequest{
		Number:           ping.number,
		TargetIdentifier: ping.target.Identifier,
		Address:          ping.address,
		HopNumber:        ping.hopNumber,
	})
}

func (sampler *Sampler) setSentAt(ping *openPing, sentAt Reading) {
	ping.sentAt = sentAt
	ping.expiresAt = sentAt.Awake + ping.target.Timeout
	if ping.target.IsCheck {
		ping.expiresAt += checkReportDelay
	}
}

// openPingsWaitingUntil returns the open pings that expire at or before this time, in the order in which they
// were sent.
func (sampler *Sampler) openPingsWaitingUntil(moment time.Duration) []*openPing {
	var waiting []*openPing
	for _, ping := range sampler.openPings {
		if ping.expiresAt <= moment {
			waiting = append(waiting, ping)
		}
	}
	slices.SortFunc(waiting, func(first *openPing, second *openPing) int {
		return cmp.Compare(first.number, second.number)
	})
	return waiting
}
