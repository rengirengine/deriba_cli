package probe

// This file measures targets with a fixed number of pings, for `deriba ping` and `deriba doctor`. It uses the
// same Sampling as the daemon, with a limited PingCount.

import (
	"context"
	"fmt"
	"time"

	"deriba/internal/sampler"
)

// MaximumPingCount is the limit per target.
const MaximumPingCount = 1000

type MeasurementRequest struct {
	ProbeType     string
	ProbeSettings Settings
	Targets       []Target
	// PingCount is the number of pings to each target.
	PingCount int
	// Interval is the time between two pings to the same target. For probe types that measure routes, it is the
	// time between the pings to two consecutive targets (see plan).
	Interval time.Duration
}

type Measurement struct {
	// Targets has the order of the request.
	Targets []TargetMeasurement
	// Notes describes how the targets were measured, for example the kind of ICMP socket. `deriba ping` prints
	// the notes above its table.
	Notes []string
}

type TargetMeasurement struct {
	// Pings contains the pings to the target itself in the order of sending. It is empty if the measurement
	// ended before the first ping.
	Pings []sampler.Ping
	// IsRouteMeasured is true if the routers along the path were pinged, even if the pings could not leave the
	// computer. It is false for probe types that do not measure routes, for hosts that cannot be resolved, and
	// if the socket for the replies of the routers could not be opened.
	IsRouteMeasured bool
	// Routers is in ascending order of the hop numbers. It is empty if the target is the first hop or if none of
	// the routers responded.
	Routers []RouterMeasurement
	// DestinationHopNumber is the hop number of the target (see sampler.RouteLength), or 0 if it is unknown.
	DestinationHopNumber int
}

type RouterMeasurement struct {
	// HopNumber is 1 for the first router after this computer.
	HopNumber int
	Pings     []sampler.Ping
}

// Measure pings each target of the request PingCount times. It returns an error only if the request or its
// settings are invalid. The measurement ends early when ctx ends or when none of its ICMP sockets can be
// opened.
func Measure(ctx context.Context, request MeasurementRequest) (Measurement, error) {
	if request.PingCount < 1 || request.PingCount > MaximumPingCount {
		return Measurement{}, fmt.Errorf("the number of pings per target must be between 1 and %d (it is %d)", MaximumPingCount, request.PingCount)
	}
	plan, err := request.plan()
	if err != nil {
		return Measurement{}, err
	}
	sampling, err := NewSampling(plan)
	if err != nil {
		return Measurement{}, err
	}
	return measureWith(ctx, sampling, request), nil
}

// plan returns the plan of the sampling. If routes are measured, the targets are pinged one after the other.
// All routes share their first routers, which limit the rate of their replies. Simultaneous pings to all
// targets would exceed that limit and appear as packet loss.
func (request MeasurementRequest) plan() (SamplingPlan, error) {
	selectedType, err := lookupType(request.ProbeType)
	if err != nil {
		return SamplingPlan{}, err
	}
	var plan SamplingPlan
	probe := SampledProbe{ProbeType: request.ProbeType, ProbeSettings: request.ProbeSettings}
	for _, target := range request.Targets {
		sampledTarget := SampledTarget{
			Target:    target,
			Pace:      sampler.FixedPace(request.Interval),
			PingCount: request.PingCount,
		}
		if selectedType.description.MeasuresHops {
			allTurns := request.Interval * time.Duration(len(request.Targets))
			sampledTarget.Pace = sampler.FixedPace(allTurns)
			sampledTarget.RoutePace = sampledTarget.Pace
			plan.RouteTurn = sampler.FixedPace(request.Interval)
		}
		probe.Targets = append(probe.Targets, sampledTarget)
	}
	plan.Probes = []SampledProbe{probe}
	return plan, nil
}

// measureWith runs the sampling and collects its results. All lookups and checks share one networkFacts.
func measureWith(ctx context.Context, sampling *Sampling, request MeasurementRequest) Measurement {
	samplingContext, cancelSampling := context.WithCancel(ctx)
	defer cancelSampling()
	network := sampling.newNetwork()
	sampling.newNetwork = func() *networkFacts { return network }
	collector := newMeasurementCollector(request)
	sampling.openSocket = collector.noteSockets(sampling.openSocket)
	networkAtStart := sampling.describeNetwork()
	sampling.Run(samplingContext, func(report SamplingReport) {
		collector.receive(report)
		if collector.isBlocked() {
			cancelSampling()
		}
	})
	networkAtEnd := sampling.describeNetwork()
	measurement := Measurement{
		Targets: collector.results(),
		Notes:   collector.socketNotes,
	}
	measurement.Notes = append(measurement.Notes, collector.methodNotes(sampling, network)...)
	measurement.Notes = append(measurement.Notes, interruptionNotes(collector.interruptedFor)...)
	measurement.Notes = append(measurement.Notes, collector.connectionNotes(networkAtStart, networkAtEnd)...)
	return measurement
}
