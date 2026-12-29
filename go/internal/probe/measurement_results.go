package probe

import (
	"cmp"
	"slices"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

// measurementCollector collects the reports of a sampling.
type measurementCollector struct {
	probeType string
	targets   []*collectedTarget
	// interruptedFor is the time during which the computer slept or the process was stopped, including the time
	// by which the clock was set back.
	interruptedFor time.Duration
	// openedSockets contains the options of the opened sockets. hasSocketError is true if at least one socket
	// could not be opened.
	openedSockets  []icmp.ListenOptions
	hasSocketError bool
	// socketNotes describes the opened sockets and those that could not be opened.
	socketNotes []string
}

type collectedTarget struct {
	identifier string
	// address is the latest known address of the target. It is empty if the address was never known.
	address string
	pings   []sampler.Ping
	// hops contains the pings by hop number, starting with hop 1. The sampling finds the end of a route by
	// pinging hops that do not exist, so only the first routerCount hops are routers.
	hops                 [][]sampler.Ping
	routerCount          int
	destinationHopNumber int
}

func newMeasurementCollector(request MeasurementRequest) *measurementCollector {
	collector := &measurementCollector{probeType: request.ProbeType}
	for _, target := range request.Targets {
		collector.targets = append(collector.targets, &collectedTarget{identifier: target.Identifier})
	}
	return collector
}

func (collector *measurementCollector) target(identifier string) *collectedTarget {
	index := slices.IndexFunc(collector.targets, func(target *collectedTarget) bool {
		return target.identifier == identifier
	})
	return collector.targets[index]
}

func (collector *measurementCollector) receive(report SamplingReport) {
	for _, observation := range report.Observations {
		switch observation := observation.(type) {
		case sampler.Ping:
			collector.target(observation.TargetIdentifier).add(observation)
		case sampler.RouteLength:
			target := collector.target(observation.TargetIdentifier)
			target.routerCount = observation.RouterCount
			target.destinationHopNumber = observation.DestinationHopNumber
		case sampler.Pause:
			collector.interruptedFor += observation.EndedAt.Sub(observation.StartedAt)
		case sampler.ClockSetBack:
			collector.interruptedFor += observation.From.Sub(observation.To)
		}
	}
}

func (target *collectedTarget) add(ping sampler.Ping) {
	if ping.HopNumber == sampler.DirectPing {
		target.address = cmp.Or(ping.Address, target.address)
		target.pings = append(target.pings, ping)
		return
	}
	for len(target.hops) < ping.HopNumber {
		target.hops = append(target.hops, nil)
	}
	hop := &target.hops[ping.HopNumber-1]
	*hop = append(*hop, ping)
	// The sampler reports the length of the route after the first sweep. If the measurement ends earlier, the
	// result contains the routers that responded.
	if ping.Outcome == sampler.OutcomeAnswered {
		target.routerCount = max(target.routerCount, ping.HopNumber)
	}
}

// isBlocked returns true if the measurement cannot obtain a result, because no socket could be opened. A
// target without a ping still waits for its lookup. Its address can have the other IP version, whose socket
// may be available.
func (collector *measurementCollector) isBlocked() bool {
	if !collector.hasSocketError || len(collector.openedSockets) > 0 {
		return false
	}
	return !slices.ContainsFunc(collector.targets, func(target *collectedTarget) bool {
		return len(target.pings) == 0
	})
}

func (collector *measurementCollector) results() []TargetMeasurement {
	var results []TargetMeasurement
	for _, target := range collector.targets {
		result := TargetMeasurement{
			Pings:                inOrderOfSending(target.pings),
			IsRouteMeasured:      len(target.hops) > 0 && collector.hasRouterSocket(target),
			DestinationHopNumber: target.destinationHopNumber,
		}
		for hopIndex, pings := range target.hops {
			if hopIndex < target.routerCount {
				result.Routers = append(result.Routers, RouterMeasurement{
					HopNumber: hopIndex + 1,
					Pings:     inOrderOfSending(pings),
				})
			}
		}
		results = append(results, result)
	}
	return results
}

// inOrderOfSending sorts the pings by position. They arrive in a different order, because a lost ping ends
// only at its timeout.
func inOrderOfSending(pings []sampler.Ping) []sampler.Ping {
	slices.SortFunc(pings, func(first sampler.Ping, second sampler.Ping) int {
		return cmp.Compare(first.Position, second.Position)
	})
	return pings
}

// hasRouterSocket returns true if the socket for the replies of the routers was opened.
func (collector *measurementCollector) hasRouterSocket(target *collectedTarget) bool {
	return slices.ContainsFunc(collector.openedSockets, func(options icmp.ListenOptions) bool {
		return options.NeedsRouterReplies && options.IPVersion == ipVersionOf(addressFromText(target.address))
	})
}
