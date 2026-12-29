package sampler

import "time"

// This file contains the methods through which the program around the sampler reports events.

// LookedUp reports the result of a lookup. The argument text is the address, and failure is nil if the lookup
// succeeded.
func (sampler *Sampler) LookedUp(lookup Lookup, text string, failure *Failure, now Reading) {
	sampler.observe(now)
	for _, target := range sampler.targets {
		if target.address.lookupNumber == lookup.Number {
			target.address.endLookup(text, failure, sampler.connectedNetwork, now.Awake)
		}
	}
}

// Sent reports the time at which a ping left the computer. The program must call it immediately after the
// send and before it reports a response. The computer may have slept since the sampler requested the ping.
func (sampler *Sampler) Sent(number uint64, sentAt Reading) {
	sampler.observe(sentAt)
	ping, isOpen := sampler.openPings[number]
	if isOpen {
		sampler.setSentAt(ping, sentAt)
	}
}

// NotSent reports a ping or a check that could not leave the computer.
func (sampler *Sampler) NotSent(number uint64, failure Failure, now Reading) {
	sampler.observe(now)
	ping, isOpen := sampler.openPings[number]
	if !isOpen {
		return
	}
	if ping.sweep != nil {
		ping.target.route.stopSearch()
	}
	sampler.fail(ping, failure)
}

// CheckResult is the result of a check, such as a connection to a server.
type CheckResult struct {
	RoundTripTime time.Duration
	// Address is the address that was checked. If it is empty, the address of the request applies.
	Address string
	// Failure is nil if the check succeeded.
	Failure *Failure
}

func (sampler *Sampler) Checked(number uint64, result CheckResult, now Reading) {
	sampler.observe(now)
	ping, isOpen := sampler.openPings[number]
	if !isOpen {
		return
	}
	if result.Address != "" {
		ping.address = result.Address
	}
	if result.Failure != nil {
		sampler.fail(ping, *result.Failure)
		return
	}
	sampler.succeed(ping, result.RoundTripTime, "")
}

// Answer is the reply to an echo request.
type Answer struct {
	From string
	// IsFromTarget is false if a router replied because the time to live of the ping expired.
	IsFromTarget bool
	// ReceivedAt is the arrival time on the clock Reading.Awake.
	ReceivedAt time.Duration
}

// Answered reports the reply to an echo request. The sampler ignores replies to pings that have ended, such
// as second or late replies.
func (sampler *Sampler) Answered(number uint64, answer Answer, now Reading) {
	sampler.observe(now)
	ping, isOpen := sampler.openPings[number]
	if !isOpen {
		return
	}
	roundTripTime := answer.ReceivedAt - ping.sentAt.Awake
	if roundTripTime < 0 {
		// The kernel takes the arrival time from the wall clock, which was set between the arrival and this call.
		roundTripTime = now.Awake - ping.sentAt.Awake
	}
	switch {
	case roundTripTime > ping.target.Timeout:
		sampler.fail(ping, Failure{Reason: ReasonNoAnswer})
	case ping.hopNumber != DirectPing:
		sampler.recordHopAnswer(ping, answer, roundTripTime)
	case answer.IsFromTarget:
		sampler.succeed(ping, roundTripTime, "")
	}
	// A ping with the default time to live that expired at a router remains open and becomes lost after its
	// timeout. The route is then too long or contains a loop.
}

// recordHopAnswer records the reply to a ping with a limited time to live. The reply can also change the
// known end of the route.
func (sampler *Sampler) recordHopAnswer(ping *openPing, answer Answer, roundTripTime time.Duration) {
	route := ping.target.route
	if answer.IsFromTarget {
		if route.destinationHop == 0 || ping.hopNumber < route.destinationHop {
			route.destinationHop = ping.hopNumber
		}
		route.missedTarget = false
		route.earlyEnd = noEarlyEnd
		sampler.finish(ping, Ping{Outcome: OutcomeDiscarded, Reason: ReasonBeyondRoute})
		return
	}
	isFurther := route.destinationHop > 0 && ping.hopNumber >= route.destinationHop
	if isFurther {
		route.continueSearch(ping.sweep, ping.hopNumber, sampler.latest.Awake)
	}
	route.addRouter(ping.sweep, ping.hopNumber, answer.From)
	sampler.succeed(ping, roundTripTime, answer.From)
}

// NetworkChecked reports the current network. The first call describes the initial network and does not
// discard open pings.
func (sampler *Sampler) NetworkChecked(network Network, now Reading) {
	sampler.observe(now)
	isFirstCheck := !sampler.knowsNetwork
	if network == sampler.network && !isFirstCheck {
		return
	}
	sampler.knowsNetwork = true
	sampler.network = network
	if !isFirstCheck {
		sampler.discardOpenPings(ReasonNetworkChanged)
	}
	sampler.record(NetworkChange{At: now.Wall, Network: network})
	if !network.IsConnected() {
		// The known addresses and routes remain valid until the computer uses another network.
		return
	}
	isFirstNetwork := !sampler.connectedNetwork.IsConnected()
	isOtherNetwork := !isFirstNetwork && !network.IsSameAs(sampler.connectedNetwork)
	sampler.connectedNetwork = network
	for _, target := range sampler.targets {
		if isFirstNetwork {
			target.address.network = network
		}
		if !isFirstCheck {
			target.address.expire(now.Awake)
		}
		if isOtherNetwork && target.route != nil {
			target.route.forget()
		}
	}
}

// PowerChanged reports whether the computer saves energy from now on.
func (sampler *Sampler) PowerChanged(isSaving bool, now Reading) {
	sampler.observe(now)
	if isSaving == sampler.isSaving {
		return
	}
	sampler.isSaving = isSaving
	for _, target := range sampler.targets {
		target.pings.change(sampler.startedAt, target.Pace.interval(isSaving), now.Awake)
	}
	sampler.routeTurns.change(sampler.startedAt, sampler.routeTurn.interval(isSaving), now.Awake)
	for routeIndex, target := range sampler.routedTargets() {
		start, interval := sampler.routeTiming(target, routeIndex)
		target.route.schedule.change(start, interval, now.Awake)
	}
}

// Stop ends the measurement and discards the open pings.
func (sampler *Sampler) Stop(now Reading) {
	sampler.observe(now)
	sampler.discardOpenPings(ReasonStopped)
}

// longestTimeBetweenReadings is the longest time between two readings of a running program, which reads the
// clocks at least for each check of the network. A longer time means that the program was suspended.
const longestTimeBetweenReadings = NetworkCheckInterval + 10*time.Second

// observe compares the clocks with the previous reading. After a pause and after the clock was set back, it
// discards the open pings, because their waiting time is unknown. Readings can arrive slightly out of order,
// so observe ignores older ones.
func (sampler *Sampler) observe(now Reading) {
	if now.Awake < sampler.latest.Awake {
		return
	}
	earlier := sampler.latest
	sampler.latest = now
	jump := wallJump(earlier, now)
	wasStopped := now.Awake-earlier.Awake > longestTimeBetweenReadings
	switch {
	case jump > ClockTolerance:
		sampler.discardOpenPings(ReasonSlept)
		sampler.record(Pause{StartedAt: earlier.Wall, EndedAt: earlier.Wall.Add(jump), Cause: PausedBySleep})
	case jump < -ClockTolerance:
		sampler.discardOpenPings(ReasonClockSetBack)
		sampler.record(ClockSetBack{From: now.Wall.Add(-jump), To: now.Wall})
	case wasStopped:
		sampler.discardOpenPings(ReasonStopped)
		sampler.record(Pause{StartedAt: earlier.Wall, EndedAt: now.Wall, Cause: PausedByStop})
	default:
		return
	}
	sampler.networkChecks.dueAt = now.Awake
	for _, target := range sampler.targets {
		target.address.expire(now.Awake)
	}
}
