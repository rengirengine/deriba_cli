package config

// This file resolves interval, routeinterval and pace, which determine how often a target is measured. They
// are allowed in probe and target sections, and the target takes precedence. For SmokePing files, the
// interval is calculated from step and pings (see scheduling.go).

import (
	"math"
	"strconv"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
)

// paceVariables is in the order in which `deriba config explain` lists the variables.
var paceVariables = []string{"interval", "routeinterval", "pace"}

// Shorter intervals would burden targets and routers. Longer intervals would leave some minutes without a
// ping.
const (
	shortestInterval = time.Second
	longestInterval  = 60 * time.Second
)

// usualRouteInterval is the default time between two pings to the same router. A longer interval of the
// target takes precedence.
const usualRouteInterval = 5 * time.Second

// savingFactor multiplies the intervals while the computer saves energy.
const savingFactor = 5

// longestTimeout limits the timeout setting, because the results of a minute are available only after its
// last ping has ended.
const longestTimeout = 10 * time.Second

const (
	automaticPace = "automatic"
	fixedPace     = "fixed"
)

// PaceSettings describes paceVariables for a probe type. It omits routeinterval if the type does not measure
// routers.
func PaceSettings(typeName string) []probe.SettingDescription {
	description := probe.DescribeKnownType(typeName)
	settings := []probe.SettingDescription{{
		Name:             "interval",
		SettableOnTarget: true,
		DefaultValue:     formatSeconds(description.DefaultInterval),
		Unit:             "seconds",
		Meaning:          "Number of seconds between two pings to the same target, from 1 to 60.",
	}}
	if description.MeasuresHops {
		routeInterval := probe.SettingDescription{
			Name:             "routeinterval",
			SettableOnTarget: true,
			DefaultValue:     formatSeconds(usualRouteInterval),
			Unit:             "seconds",
			Meaning: "Number of seconds between two pings to the same router along the path to the target, from 1 to 60. " +
				"The default is 5, or the value of interval if that is longer.",
		}
		settings = append(settings, routeInterval)
	}
	return append(settings, probe.SettingDescription{
		Name:             "pace",
		SettableOnTarget: true,
		DefaultValue:     automaticPace,
		Meaning: "With the value automatic, Deriba makes the intervals five times as long, up to 60 seconds, while the computer " +
			"runs on battery power or in Low Power Mode. With the value fixed, Deriba never changes the intervals.",
	})
}

type Pace struct {
	Interval time.Duration
	// RouteInterval is the time between two pings to the same router. It is 0 if the probe does not measure
	// routers.
	RouteInterval time.Duration
	// isFixed disables the longer intervals that apply while the computer saves energy.
	isFixed bool
	// variables contains the values and origins of paceVariables, without routeinterval if the probe does not
	// measure routers.
	variables map[string]ResolvedValue
}

func (pace Pace) samplerPace(interval time.Duration) sampler.Pace {
	if pace.isFixed {
		return sampler.FixedPace(interval)
	}
	return sampler.Pace{Normal: interval, Saving: savingInterval(interval)}
}

func savingInterval(interval time.Duration) time.Duration {
	return min(savingFactor*interval, longestInterval)
}

func (builder *configurationBuilder) checkPaceVariable(variable rawVariable) {
	if variable.name == "pace" {
		if variable.value != automaticPace && variable.value != fixedPace {
			builder.fail(variable.position, "pace = %q is not valid. Write %s or %s", variable.value, automaticPace, fixedPace)
		}
		return
	}
	_, isValid := parseInterval(variable.value)
	if !isValid {
		builder.fail(variable.position, "%s = %q is not valid. Write a number of seconds from %s to %s",
			variable.name, variable.value, formatSeconds(shortestInterval), formatSeconds(longestInterval))
	}
}

// parseInterval returns false if the text is not a number of seconds between the shortest and the longest
// interval.
func parseInterval(text string) (time.Duration, bool) {
	seconds, err := strconv.ParseFloat(text, 64)
	isInRange := seconds >= shortestInterval.Seconds() && seconds <= longestInterval.Seconds()
	if err != nil || !isInRange {
		return 0, false
	}
	return time.Duration(math.Round(seconds*1000)) * time.Millisecond, true
}

// formatSeconds returns the duration in configuration syntax, such as "2.5".
func formatSeconds(duration time.Duration) string {
	return strconv.FormatFloat(duration.Seconds(), 'f', -1, 64)
}

// limitTimeout reduces a timeout above longestTimeout and records a warning. It returns other variables
// unchanged.
func (builder *configurationBuilder) limitTimeout(variable rawVariable) rawVariable {
	if variable.name != "timeout" {
		return variable
	}
	seconds, err := strconv.ParseFloat(variable.value, 64)
	if err != nil || !(seconds > longestTimeout.Seconds()) {
		return variable
	}
	builder.warn(variable.position, "Deriba reduces the timeout from %s to %s seconds, because the results of a minute are complete only after "+
		"its last ping has ended", variable.value, formatSeconds(longestTimeout))
	variable.value = formatSeconds(longestTimeout)
	return variable
}

func (builder *configurationBuilder) resolvePaces() {
	for _, target := range builder.configuration.MeasuredTargets() {
		instance, exists := builder.configuration.Probes[target.ProbeName]
		if !exists {
			// buildTargets has already recorded an error for the unknown probe.
			continue
		}
		target.Pace = resolvePace(target, instance)
	}
}

// resolvePace ignores invalid intervals, because checkPaceVariable has already recorded an error for them.
func resolvePace(target *TargetSection, instance *ProbeInstance) Pace {
	pace := Pace{variables: map[string]ResolvedValue{}}
	pace.variables["interval"] = resolveInterval(target, instance)
	pace.Interval, _ = parseInterval(pace.variables["interval"].Value)
	if probe.DescribeKnownType(instance.Type).MeasuresHops {
		pace.variables["routeinterval"] = resolveRouteInterval(target, instance, pace.Interval)
		pace.RouteInterval, _ = parseInterval(pace.variables["routeinterval"].Value)
	}
	pace.variables["pace"] = resolvePaceVariable(target, instance, pace.Interval)
	pace.isFixed = pace.variables["pace"].Value == fixedPace
	return pace
}

func resolveInterval(target *TargetSection, instance *ProbeInstance) ResolvedValue {
	value, isWritten := findPaceVariable("interval", target, instance)
	if isWritten {
		return value
	}
	if instance.step.isWritten {
		return instance.step.interval()
	}
	interval := probe.DescribeKnownType(instance.Type).DefaultInterval
	return defaultValue(formatSeconds(interval), "the usual interval of "+instance.Type+" probes")
}

func resolveRouteInterval(target *TargetSection, instance *ProbeInstance, interval time.Duration) ResolvedValue {
	value, isWritten := findPaceVariable("routeinterval", target, instance)
	switch {
	case isWritten:
		return value
	case interval > usualRouteInterval:
		return defaultValue(formatSeconds(interval), "the interval of the target, which is longer than "+formatSeconds(usualRouteInterval)+" seconds")
	}
	return defaultValue(formatSeconds(usualRouteInterval), "many routers respond only to a limited number of pings per second")
}

func resolvePaceVariable(target *TargetSection, instance *ProbeInstance, interval time.Duration) ResolvedValue {
	value, isWritten := findPaceVariable("pace", target, instance)
	if isWritten {
		return value
	}
	return defaultValue(automaticPace, "an interval of "+formatSeconds(savingInterval(interval))+" seconds on battery power and in Low Power Mode")
}

// findPaceVariable returns the value of the target, or else that of its probe section.
func findPaceVariable(name string, target *TargetSection, instance *ProbeInstance) (ResolvedValue, bool) {
	value, isSetForTarget := target.effective[name]
	if isSetForTarget {
		return value, true
	}
	value, isSetForProbe := instance.variables[name]
	return value, isSetForProbe
}

func (builder *configurationBuilder) warnAboutRouteInterval(variables map[string]ResolvedValue, typeName string) {
	value, isSet := variables["routeinterval"]
	if !isSet || value.origin != OriginKindSetHere || probe.DescribeKnownType(typeName).MeasuresHops {
		return
	}
	builder.warn(value.position, "Deriba ignores routeinterval in this section, because %s probes do not measure the routers along the path to the target", typeName)
}

// routeTurn is the delay between the pings to the first router of one route and those of the next, because
// all routes begin at the same router, and routers limit the rate of their replies.
const routeTurn = time.Second

// SamplingPlan returns what the worker measures and at which intervals.
func (configuration *Configuration) SamplingPlan() probe.SamplingPlan {
	plan := probe.SamplingPlan{RouteTurn: sampler.FixedPace(routeTurn)}
	for _, probeName := range configuration.ProbeNames() {
		instance := configuration.Probes[probeName]
		probedTargets := configuration.probedTargets(instance)
		if len(probedTargets) == 0 {
			continue
		}
		sampledProbe := probe.SampledProbe{
			ProbeType:     instance.Type,
			ProbeSettings: instance.probeSettings(),
		}
		for targetIndex, target := range configuration.TargetsOfProbe(probeName) {
			sampledTarget := probe.SampledTarget{
				Target: probedTargets[targetIndex],
				Pace:   target.Pace.samplerPace(target.Pace.Interval),
			}
			if target.Pace.RouteInterval > 0 {
				sampledTarget.RoutePace = target.Pace.samplerPace(target.Pace.RouteInterval)
			}
			sampledProbe.Targets = append(sampledProbe.Targets, sampledTarget)
		}
		plan.Probes = append(plan.Probes, sampledProbe)
	}
	return plan
}
