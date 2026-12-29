package config

// SmokePing sends `pings` pings per `step` to each target, `hostinterval` apart and beginning `offset` after
// the start of the step. Archives in *** Database *** determine how long it keeps the results.
//
// Deriba measures at an interval instead (see pace.go) and calculates it from step and pings. It ignores the
// other settings. For each setting, it warns once per configuration.

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/textfmt"
)

type smokePingStep struct {
	seconds   int
	pingCount int
	// isWritten is true if the configuration sets step or pings.
	isWritten bool
}

// defaultStep supplies the missing value if only one of step and pings is set.
var defaultStep = smokePingStep{seconds: 300, pingCount: 20}

const (
	// maximumStepSeconds is about 34 years.
	maximumStepSeconds  = 1 << 30
	maximumPingsPerStep = 1000
)

// buildDatabase reads the step and pings that apply to all probes.
func (builder *configurationBuilder) buildDatabase() {
	section, exists := builder.sections["Database"]
	if !exists {
		return
	}
	builder.noSubsections(section, "Database")
	for _, variable := range section.variables {
		switch variable.name {
		case "step", "pings":
			builder.databaseStep = builder.changeStep(builder.databaseStep, variable)
		default:
			builder.unknownVariable(variable, "Database", []string{"step", "pings"})
		}
	}
	builder.warnAboutArchives(section.rows)
}

// resolveStep overrides the values of *** Database *** with those of the probe section.
func (builder *configurationBuilder) resolveStep(instance *ProbeInstance) {
	instance.step = builder.databaseStep
	for _, name := range []string{"step", "pings"} {
		value, isWritten := instance.variables[name]
		if isWritten {
			variable := rawVariable{name: name, value: value.Value, position: value.position}
			instance.step = builder.changeStep(instance.step, variable)
		}
	}
}

// changeStep applies a step or pings variable. For an invalid value, it records an error and keeps the
// previous value.
func (builder *configurationBuilder) changeStep(step smokePingStep, variable rawVariable) smokePingStep {
	if builder.firstStepPosition == nil {
		builder.firstStepPosition = &variable.position
	}
	step.isWritten = true
	number, err := strconv.Atoi(strings.TrimSpace(variable.value))
	isPositive := err == nil && number > 0
	switch {
	case variable.name == "step" && isPositive && number <= maximumStepSeconds:
		step.seconds = number
	case variable.name == "step":
		builder.fail(variable.position, "step = %q is not valid. Write a whole number of seconds from 1 to %d", variable.value, maximumStepSeconds)
	case isPositive && number <= maximumPingsPerStep:
		step.pingCount = number
	default:
		builder.fail(variable.position, "pings = %q is not valid. Write a whole number from 1 to %d", variable.value, maximumPingsPerStep)
	}
	return step
}

// interval returns the interval that results in the same number of pings per step, within the permitted
// limits.
func (step smokePingStep) interval() ResolvedValue {
	interval := time.Duration(step.seconds) * time.Second / time.Duration(step.pingCount)
	interval = min(max(interval, shortestInterval), longestInterval).Round(time.Millisecond)
	return defaultValue(formatSeconds(interval), fmt.Sprintf("%s within %s, according to pings and step%s",
		textfmt.Count(step.pingCount, "ping"), textfmt.Count(step.seconds, "second"), limitHint(interval)))
}

// limitHint returns a note for the shortest and the longest interval, because step and pings may imply an
// interval beyond these limits.
func limitHint(interval time.Duration) string {
	switch interval {
	case shortestInterval:
		return " (the shortest permitted interval)"
	case longestInterval:
		return " (the longest permitted interval)"
	}
	return ""
}

// warnAboutStep states the resulting interval of each probe whose targets do not set interval themselves. It
// returns early if there are errors, because the intervals are then incomplete.
func (builder *configurationBuilder) warnAboutStep() {
	if builder.firstStepPosition == nil || len(builder.errors) > 0 {
		return
	}
	probeNames := map[time.Duration][]string{}
	for _, target := range builder.configuration.MeasuredTargets() {
		interval := target.Pace.Interval
		usesStep := builder.configuration.Probes[target.ProbeName].step.isWritten &&
			target.Pace.variables["interval"].origin == OriginKindDefault
		if usesStep && !slices.Contains(probeNames[interval], target.ProbeName) {
			probeNames[interval] = append(probeNames[interval], target.ProbeName)
		}
	}
	if len(probeNames) == 0 {
		builder.warn(*builder.firstStepPosition,
			"Deriba uses interval as the time between two pings and ignores the settings step and pings. You can delete these two settings")
		return
	}
	var intervals []string
	for _, interval := range slices.Sorted(maps.Keys(probeNames)) {
		intervals = append(intervals, fmt.Sprintf("interval = %s%s for %s",
			formatSeconds(interval), limitHint(interval), textfmt.JoinWithConjunction(probeNames[interval], "and")))
	}
	builder.warn(*builder.firstStepPosition, "Deriba pings without pauses and converts step and pings to %s. "+
		"Write interval in the probe section or in *** Targets *** instead of step and pings", textfmt.JoinWithConjunction(intervals, "and"))
}

// warnAboutTargetStep covers target sections, where SmokePing allows pings for some probes.
func (builder *configurationBuilder) warnAboutTargetStep(variable rawVariable) {
	builder.warnOnce(variable, "Deriba ignores %q in the sections of targets. Write interval instead", variable.name)
}

func (builder *configurationBuilder) warnAboutOffset(variable rawVariable) {
	builder.warnOnce(variable, "the recorder pings all targets continuously and ignores %q. You can delete this setting", variable.name)
}

func (builder *configurationBuilder) warnAboutHostInterval(variable rawVariable) {
	builder.warnOnce(variable, "Deriba ignores %q. Write interval instead, which is the time between two pings to the same target", variable.name)
}

// warnAboutArchives warns about the rows of *** Database ***, which define SmokePing's archives.
func (builder *configurationBuilder) warnAboutArchives(archives []rawRow) {
	if len(archives) == 0 {
		return
	}
	builder.warn(archives[0].position, "Deriba ignores the archives in *** Database ***, because it always keeps the statistics per minute "+
		"for 90 days and the statistics per hour for 5 years. You can delete these lines")
}
