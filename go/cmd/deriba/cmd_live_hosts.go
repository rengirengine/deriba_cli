package main

// This file measures the hosts that are given on the command line of `deriba live`.

import (
	"context"
	"fmt"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// The routes to the hosts are measured in turn, because they share their first routers, which limit the rate
// of their responses.
const (
	liveRouteInterval = 5 * time.Second
	liveRouteTurn     = time.Second
)

// newHostPlan returns a plan with one target per host. The intervals remain the same on battery power, because
// the user is watching the results.
func newHostPlan(options liveOptions, startedAt time.Time) (livePlan, *usageProblem) {
	probeSettings, targetSettings, problem := readProbeSettings(
		options.probeTypeName, options.timeoutSeconds, options.settingAssignments)
	if problem != nil {
		return livePlan{}, problem
	}
	routeInterval, routeTurn := options.routeTiming()
	plan := livePlan{heading: options.describe(), startedAt: startedAt}
	sampledProbe := probe.SampledProbe{ProbeType: options.probeTypeName, ProbeSettings: probeSettings}
	for _, host := range options.hosts {
		plan.targets = append(plan.targets, liveTargetPlan{
			identifier:    host,
			host:          host,
			probeType:     options.probeTypeName,
			interval:      options.interval,
			routeInterval: routeInterval,
		})
		sampledProbe.Targets = append(sampledProbe.Targets, probe.SampledTarget{
			Target:    probe.Target{Identifier: host, Host: host, Settings: targetSettings},
			Pace:      sampler.FixedPace(options.interval),
			RoutePace: sampler.FixedPace(routeInterval),
			PingCount: options.pingCount,
		})
	}
	sampling, err := probe.NewSampling(probe.SamplingPlan{
		Probes:    []probe.SampledProbe{sampledProbe},
		RouteTurn: sampler.FixedPace(routeTurn),
	})
	if err != nil {
		return livePlan{}, newUsageProblem("%v", err)
	}
	plan.run = func(ctx context.Context, receive func(probe.SamplingReport)) error {
		sampling.Run(ctx, receive)
		return nil
	}
	return plan, nil
}

// routeTiming returns the interval between two pings to the same router and the time between the routes of
// two hosts. Both are 0 if the routers are not measured.
func (options liveOptions) routeTiming() (time.Duration, time.Duration) {
	hostCount := time.Duration(len(options.hosts))
	switch {
	case !options.measuresRoutes:
		return 0, 0
	case options.pingCount > 0:
		return options.interval, options.interval / hostCount
	}
	return max(liveRouteInterval, options.interval, hostCount*liveRouteTurn), liveRouteTurn
}

// describe returns the text above the table.
func (options liveOptions) describe() string {
	description := fmt.Sprintf("Deriba is measuring %s with the probe %s at intervals of %g s",
		textfmt.Count(len(options.hosts), "host"), options.probeTypeName, options.interval.Seconds())
	if options.measuresRoutes {
		routeInterval, _ := options.routeTiming()
		description += fmt.Sprintf(" and the routers along the path at intervals of %g s", routeInterval.Seconds())
	}
	if options.pingCount > 0 {
		return description + fmt.Sprintf(". The measurement ends after %s per host.", textfmt.Count(options.pingCount, "ping"))
	}
	return description + ". Press Ctrl-C to end the measurement."
}
