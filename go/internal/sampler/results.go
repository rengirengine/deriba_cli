package sampler

// This file contains the code that ends pings and records the results.

import "time"

// record adds an observation for the next call of Take.
func (sampler *Sampler) record(observation Observation) {
	sampler.observations = append(sampler.observations, observation)
}

func (reason Reason) outcome() Outcome {
	switch reason {
	case ReasonNoAnswer, ReasonRefused, ReasonWrongAnswer, ReasonFailed:
		return OutcomeLost
	case ReasonNoAddress, ReasonNoRoute, ReasonSendFailed:
		return OutcomeNotSent
	}
	return OutcomeDiscarded
}

// end closes a ping and records its result. The caller sets the fields that depend on how the ping ended.
func (sampler *Sampler) end(ping *openPing, result Ping) {
	delete(sampler.openPings, ping.number)
	if ping.sweep == nil {
		ping.target.openPingCount--
		result.Address = ping.address
	} else {
		ping.sweep.openPingCount--
	}
	result.TargetIdentifier = ping.target.Identifier
	result.HopNumber = ping.hopNumber
	result.Position = ping.position
	result.SentAt = ping.sentAt.Wall
	result.Interval = ping.interval
	sampler.record(result)
}

// discardOpenPings ends all open pings and the current sweeps without a result. The next sweeps may search
// for their targets immediately.
func (sampler *Sampler) discardOpenPings(reason Reason) {
	for _, target := range sampler.targets {
		if target.route != nil {
			target.route.interrupt(sampler.latest.Awake)
		}
	}
	for _, ping := range sampler.openPingsWaitingUntil(never) {
		sampler.end(ping, Ping{Outcome: OutcomeDiscarded, Reason: reason})
	}
}

// finish ends a ping whose result provides information about its target.
func (sampler *Sampler) finish(ping *openPing, result Ping) {
	sampler.end(ping, result)
	switch {
	case ping.sweep != nil:
		sampler.updateRoute(ping)
	case result.Outcome != OutcomeDiscarded:
		ping.target.updateIsAnswering(result.Outcome == OutcomeAnswered, sampler.latest.Awake)
	}
}

// succeed ends a ping that received a response. The argument router is the address of the router that
// responded, or empty for a ping to the target itself.
func (sampler *Sampler) succeed(ping *openPing, roundTripTime time.Duration, router string) {
	sampler.finish(ping, Ping{Outcome: OutcomeAnswered, RoundTripTime: roundTripTime, Address: router})
}

// fail ends a ping without a response. It discards pings to a hop after the end of the route, because a
// router does not exist there.
func (sampler *Sampler) fail(ping *openPing, failure Failure) {
	result := Ping{Outcome: failure.Reason.outcome(), Reason: failure.Reason, Message: failure.Message}
	switch {
	case ping.hopNumber == DirectPing, result.Outcome == OutcomeDiscarded:
		// The result does not provide information about the route.
	case ping.hopNumber > ping.target.route.routerCount():
		result = Ping{Outcome: OutcomeDiscarded, Reason: ReasonBeyondRoute}
		if ping.hopNumber == ping.target.route.destinationHop {
			ping.target.route.missedTarget = true
		}
	}
	sampler.finish(ping, result)
}

// updateIsAnswering stores whether the target responds. When the target responds again, the next sweep may
// search for the end of its route, because the previous search may have failed during an outage.
func (target *sampledTarget) updateIsAnswering(isAnswering bool, now time.Duration) {
	answersAgain := isAnswering && !target.isAnswering
	target.isAnswering = isAnswering
	if answersAgain && target.route != nil {
		target.route.allowSearch(now)
	}
}

// updateRoute updates the route after the end of a ping to a router. The length of the route is known when
// all pings of a sweep have ended, except during a search.
func (sampler *Sampler) updateRoute(ping *openPing) {
	route := ping.target.route
	if route.sweepHasEnded() {
		route.endSweep(sampler.latest.Awake)
	}
	isSearching := route.sweep != nil && route.sweep.isSearch
	if ping.sweep.openPingCount == 0 && !isSearching {
		sampler.recordRouteLength(ping.target)
	}
}

// endOverduePings ends the pings whose timeout has expired.
func (sampler *Sampler) endOverduePings() {
	for _, ping := range sampler.openPingsWaitingUntil(sampler.latest.Awake) {
		sampler.fail(ping, Failure{Reason: ReasonNoAnswer})
	}
}

// endPingsWithoutAddress records the due ping to a target whose address is unknown. If the number of pings is
// limited, it records all remaining pings at once, because the calling program waits for the results rather
// than for another lookup. The routers of this target are then not pinged either.
func (sampler *Sampler) endPingsWithoutAddress(target *sampledTarget) {
	for {
		sampler.record(Ping{
			TargetIdentifier: target.Identifier,
			HopNumber:        DirectPing,
			Position:         target.pingCount,
			SentAt:           sampler.latest.Wall,
			Interval:         target.pings.interval,
			Outcome:          target.address.failure.Reason.outcome(),
			Reason:           target.address.failure.Reason,
			Message:          target.address.failure.Message,
		})
		target.pingCount++
		isUnlimited := target.PingCount == 0
		if isUnlimited || !target.hasPingsLeft() {
			break
		}
	}
	if !target.hasPingsLeft() && target.route != nil {
		target.route.sweepCount = target.PingCount
	}
	target.pings.advance(sampler.latest.Awake)
}

// recordRouteLength records the end of the route to the target if it differs from the latest record. The
// first length is always recorded, because the recorder can still know the length from before a restart.
func (sampler *Sampler) recordRouteLength(target *sampledTarget) {
	length := RouteLength{
		TargetIdentifier:     target.Identifier,
		RouterCount:          target.route.routerCount(),
		DestinationHopNumber: target.route.destinationHop,
	}
	if target.route.recordedLength != nil && length == *target.route.recordedLength {
		return
	}
	target.route.recordedLength = &length
	recorded := length
	recorded.At = sampler.latest.Wall
	sampler.record(recorded)
}
