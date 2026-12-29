package main

// This file contains the state of a measurement by `deriba live`.

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/live"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// liveMeasurement contains the pings to all hosts. One goroutine adds the reports of the sampler, while
// another one prints the results.
type liveMeasurement struct {
	mutex   sync.Mutex
	targets []*liveTarget
	events  []liveEventLine
	// network describes the internet connection. It is empty until the first check of the network.
	network string
}

// liveTarget contains the pings to one host and to the routers on its route.
type liveTarget struct {
	identifier    string
	routeInterval time.Duration
	pings         *live.Series
	// hops contains the pings to each hop, starting with hop 1. To find the end of a route, the sampler also
	// pings hops beyond it, so only the first routerCount hops are routers.
	hops        []*live.Series
	routerCount int
}

func newLiveMeasurement(plan livePlan) *liveMeasurement {
	measurement := &liveMeasurement{network: plan.network}
	for _, target := range plan.targets {
		measurement.targets = append(measurement.targets, &liveTarget{
			identifier:    target.identifier,
			routeInterval: target.routeInterval,
			pings:         live.NewSeries(target.interval),
		})
	}
	return measurement
}

// receive adds a report of the sampler.
func (measurement *liveMeasurement) receive(report probe.SamplingReport) {
	measurement.mutex.Lock()
	defer measurement.mutex.Unlock()
	for _, ping := range report.SentPings {
		measurement.target(ping.TargetIdentifier).hop(ping.HopNumber).PingSent(ping.SentAt)
	}
	for _, observation := range report.Observations {
		measurement.observe(observation)
	}
	for _, series := range measurement.allSeries() {
		series.DiscardPingsBefore(report.CompleteUntil)
	}
}

// end completes the last rows after the final report.
func (measurement *liveMeasurement) end() {
	measurement.mutex.Lock()
	defer measurement.mutex.Unlock()
	for _, series := range measurement.allSeries() {
		series.End()
	}
}

// takeEvents returns the events since the previous call.
func (measurement *liveMeasurement) takeEvents() []liveEventLine {
	measurement.mutex.Lock()
	defer measurement.mutex.Unlock()
	events := measurement.events
	measurement.events = nil
	return events
}

// takeLine returns the state of the measurement and the rows that were completed since the previous call.
func (measurement *liveMeasurement) takeLine(kind liveLineKind, now time.Time) liveUpdateLine {
	measurement.mutex.Lock()
	defer measurement.mutex.Unlock()
	line := liveUpdateLine{Kind: kind, UnixSeconds: pinglog.UnixSeconds(now), Targets: []liveTargetDocument{}}
	for _, target := range measurement.targets {
		line.Targets = append(line.Targets, target.takeDocument())
	}
	return line
}

func (measurement *liveMeasurement) target(identifier string) *liveTarget {
	index := slices.IndexFunc(measurement.targets, func(target *liveTarget) bool {
		return target.identifier == identifier
	})
	return measurement.targets[index]
}

// allSeries returns the pings to all hosts and all hops.
func (measurement *liveMeasurement) allSeries() []*live.Series {
	var all []*live.Series
	for _, target := range measurement.targets {
		all = append(all, target.pings)
		all = append(all, target.hops...)
	}
	return all
}

// observe adds an observation of the sampler. If the plan contains no description of the network, the first
// NetworkChange provides it. The recorder also reports the network when it starts. Such a report creates an
// event only if the network differs.
func (measurement *liveMeasurement) observe(observation sampler.Observation) {
	switch observation := observation.(type) {
	case sampler.Ping:
		target := measurement.target(observation.TargetIdentifier)
		target.hop(observation.HopNumber).PingEnded(observation)
		if observation.Outcome != sampler.OutcomeDiscarded {
			// Discarded pings went to hops beyond the end of the route.
			target.routerCount = max(target.routerCount, observation.HopNumber)
		}
	case sampler.RouteLength:
		measurement.target(observation.TargetIdentifier).routerCount = observation.RouterCount
	case sampler.Pause:
		measurement.addPause(observation)
	case sampler.ClockSetBack:
		setBackBy := observation.From.Sub(observation.To)
		for _, series := range measurement.allSeries() {
			series.ClockSetBack(setBackBy)
		}
		measurement.addEvent(observation.To, observation.To, liveEventClockSetBack,
			fmt.Sprintf("The clock of the computer was set back by about %s.", aboutDuration(setBackBy)))
	case sampler.NetworkChange:
		network := observation.Network.String()
		if measurement.network != "" && network != measurement.network {
			measurement.addEvent(observation.At, observation.At, liveEventNetworkChanged, describeNetworkChange(measurement.network, network))
		}
		measurement.network = network
	}
}

// describeNetworkChange returns the message for a change between two descriptions of the network (see
// sampler.Network).
func describeNetworkChange(previous string, current string) string {
	switch sampler.DescriptionWithoutRoute {
	case current:
		return fmt.Sprintf("The computer lost its connection to the internet over %s.", previous)
	case previous:
		return fmt.Sprintf("The computer is now connected to the internet over %s. "+
			"The round-trip times in different networks are not comparable.", current)
	}
	return fmt.Sprintf("The computer was previously connected to the internet over %s and is now connected over %s. "+
		"The round-trip times before and after the change are not comparable.", previous, current)
}

// addPause adds an event for a period in which Deriba did not measure.
func (measurement *liveMeasurement) addPause(pause sampler.Pause) {
	duration := aboutDuration(pause.EndedAt.Sub(pause.StartedAt))
	if pause.Cause == sampler.PausedByStop {
		measurement.addEvent(pause.StartedAt, pause.EndedAt, liveEventRetroContinued,
			fmt.Sprintf("Deriba could not send any pings for about %s, because the program was suspended while the computer was awake.", duration))
		return
	}
	measurement.addEvent(pause.StartedAt, pause.EndedAt, liveEventComputerWoke,
		fmt.Sprintf("The computer was asleep for about %s, unless its clock was set forward.", duration))
}

// aboutDuration rounds to seconds and returns at least one second.
func aboutDuration(duration time.Duration) string {
	return textfmt.Duration(max(1, int64(math.Round(duration.Seconds()))))
}

// addEvent adds an event for the next call of takeEvents. For an event without a duration, both times are
// equal.
func (measurement *liveMeasurement) addEvent(startedAt time.Time, endedAt time.Time, eventKind liveEventKind, message string) {
	measurement.events = append(measurement.events, liveEventLine{
		Kind:             liveLineEvent,
		UnixSeconds:      pinglog.UnixSeconds(endedAt),
		StartUnixSeconds: pinglog.UnixSeconds(startedAt),
		EventKind:        eventKind,
		Message:          message,
	})
}

// hop returns the pings to this hop, or the pings to the host itself for sampler.DirectPing.
func (target *liveTarget) hop(hopNumber int) *live.Series {
	if hopNumber == sampler.DirectPing {
		return target.pings
	}
	for len(target.hops) < hopNumber {
		target.hops = append(target.hops, live.NewSeries(target.routeInterval))
	}
	return target.hops[hopNumber-1]
}

// takeDocument returns the state of the target. It discards the rows of hops beyond the end of the route.
func (target *liveTarget) takeDocument() liveTargetDocument {
	document := liveTargetDocument{
		TargetIdentifier: target.identifier,
		Address:          jsonvalue.NullWhenZero(target.pings.Address()),
		Message:          jsonvalue.NullWhenZero(target.pings.Message()),
		Rows:             newLiveRows(target.pings.TakeRows()),
		Summary:          newLiveSummary(target.pings.Summary()),
		Hops:             []liveHopDocument{},
	}
	for hopIndex, hop := range target.hops {
		rows := newLiveRows(hop.TakeRows())
		if hopIndex >= target.routerCount {
			continue
		}
		document.Hops = append(document.Hops, liveHopDocument{
			HopNumber: hopIndex + 1,
			Address:   jsonvalue.NullWhenZero(hop.Address()),
			Rows:      rows,
			Summary:   newLiveSummary(hop.Summary()),
		})
	}
	return document
}
