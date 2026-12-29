package monitor

import (
	"reflect"
	"slices"

	"deriba/internal/config"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
)

type Plan struct {
	sampling probe.SamplingPlan
	// Targets describes the targets of sampling for the log.
	Targets []pinglog.TargetDocument
}

func NewPlan(configuration *config.Configuration) Plan {
	plan := Plan{sampling: configuration.SamplingPlan(), Targets: []pinglog.TargetDocument{}}
	measurements := measurementsOf(plan.sampling)
	for _, target := range configuration.MeasuredTargets() {
		measurement := measurements[target.Identifier]
		document := pinglog.TargetDocument{
			TargetIdentifier: target.Identifier,
			Title:            target.Title,
			Host:             target.Host,
			ProbeType:        measurement.probeType,
			IntervalSeconds:  target.Pace.Interval.Seconds(),
			Settings:         probe.MeasurementSettings(measurement.probeType, measurement.probeSettings, measurement.target.Settings),
		}
		ipVersion := configuration.FixedIPVersion(target)
		if ipVersion != 0 {
			document.IPVersion = &ipVersion
		}
		if target.Pace.RouteInterval > 0 {
			routeIntervalSeconds := target.Pace.RouteInterval.Seconds()
			document.RouteIntervalSeconds = &routeIntervalSeconds
		}
		plan.Targets = append(plan.Targets, document)
	}
	return plan
}

// withKnownAddresses adds the addresses that the earlier sampling has resolved. It does this only for targets
// that both plans measure in the same way.
func withKnownAddresses(plan probe.SamplingPlan, earlierPlan probe.SamplingPlan, addresses map[string]string) probe.SamplingPlan {
	measurements := measurementsOf(plan)
	earlierMeasurements := measurementsOf(earlierPlan)
	plan.Probes = slices.Clone(plan.Probes)
	for probeIndex := range plan.Probes {
		targets := slices.Clone(plan.Probes[probeIndex].Targets)
		for targetIndex, target := range targets {
			if reflect.DeepEqual(measurements[target.Identifier], earlierMeasurements[target.Identifier]) {
				targets[targetIndex].KnownAddress = addresses[target.Identifier]
			}
		}
		plan.Probes[probeIndex].Targets = targets
	}
	return plan
}

// measurement contains everything that determines how a target is measured, except its pace.
type measurement struct {
	probeType     string
	probeSettings probe.Settings
	target        probe.Target
}

func measurementsOf(plan probe.SamplingPlan) map[string]measurement {
	measurements := map[string]measurement{}
	for _, sampledProbe := range plan.Probes {
		for _, target := range sampledProbe.Targets {
			measurements[target.Identifier] = measurement{
				probeType:     sampledProbe.ProbeType,
				probeSettings: sampledProbe.ProbeSettings,
				target:        target.Target,
			}
		}
	}
	return measurements
}
