package main

// This file determines the part of a window in which a target was measured in the same way. Results before
// and after a change of the host, the probe or a relevant setting must not be combined.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/jsonvalue"
	"deriba/internal/monitor"
	"deriba/internal/pinglog"
	"deriba/internal/textfmt"
)

// measurementWays contains the past and the configured measurement settings of the targets.
type measurementWays struct {
	// recorded contains the lists of targets and the networks since a point in time.
	recorded pinglog.Circumstances
	// configured contains the targets of the configuration in the same form as in the log of the recorder.
	configured []pinglog.TargetDocument
}

func readMeasurementWays(configuration *config.Configuration, since time.Time) (measurementWays, error) {
	recorded, err := pinglog.ReadCircumstances(configuration.General.DataDirectory, since)
	if err != nil {
		return measurementWays{}, err
	}
	return newMeasurementWays(configuration, recorded), nil
}

func newMeasurementWays(configuration *config.Configuration, recorded pinglog.Circumstances) measurementWays {
	return measurementWays{recorded: recorded, configured: monitor.NewPlan(configuration).Targets}
}

// during returns the different settings with which a target was measured in a window, starting with the
// latest ones. If the recorder did not list the target, it returns the settings of the configuration. The
// result is empty if the configuration does not contain the target either.
func (ways measurementWays) during(targetIdentifier string, window timeWindow) []pinglog.TargetDocument {
	var measured []pinglog.TargetDocument
	for moment := window.end; moment.After(window.start); {
		measurement, isKnown := pinglog.MeasurementBefore(ways.recorded.TargetLists, targetIdentifier, moment)
		if !isKnown {
			break
		}
		if !slices.ContainsFunc(measured, measurement.Target.IsMeasuredAs) {
			measured = append(measured, measurement.Target)
		}
		moment = measurement.StartedAt
	}
	index := ways.indexInConfiguration(targetIdentifier)
	if len(measured) == 0 && index >= 0 {
		return ways.configured[index : index+1]
	}
	return measured
}

// indexInConfiguration returns -1 if the target is not in the configuration.
func (ways measurementWays) indexInConfiguration(targetIdentifier string) int {
	return slices.IndexFunc(ways.configured, func(document pinglog.TargetDocument) bool {
		return document.TargetIdentifier == targetIdentifier
	})
}

// comparablePart is the latest part of a window in which a target was measured in the same way.
type comparablePart struct {
	targetIdentifier string
	selected         timeWindow
	// window is the comparable part of the selected window.
	window timeWindow
	// changedAt is the start of the part. It is zero if the target was measured in the same way in the whole
	// window.
	changedAt time.Time
	// otherWay describes the target at the end of the window if it differs from the configuration. Otherwise, it
	// is nil.
	otherWay *pinglog.TargetDocument
}

func (ways measurementWays) comparablePart(targetIdentifier string, window timeWindow) comparablePart {
	part := comparablePart{targetIdentifier: targetIdentifier, selected: window, window: window}
	measurement, isKnown := pinglog.MeasurementBefore(ways.recorded.TargetLists, targetIdentifier, window.end)
	if !isKnown {
		return part
	}
	if measurement.StartedAt.After(window.start) {
		part.changedAt = measurement.StartedAt
		part.window.start = measurement.StartedAt
	}
	index := ways.indexInConfiguration(targetIdentifier)
	if index >= 0 && !ways.configured[index].IsMeasuredAs(measurement.Target) {
		part.otherWay = &measurement.Target
	}
	return part
}

// measuredTarget returns the target with the host, the probe and the intervals of the part. If the probe
// differs from the configuration, ProbeName is the probe type, because the log does not contain the name.
func (part comparablePart) measuredTarget(target *config.TargetSection) *config.TargetSection {
	if part.otherWay == nil {
		return target
	}
	measured := *target
	measured.Host = part.otherWay.Host
	measured.ProbeName = part.otherWay.ProbeType
	measured.Pace.Interval = durationOfSeconds(part.otherWay.IntervalSeconds)
	measured.Pace.RouteInterval = 0
	if part.otherWay.RouteIntervalSeconds != nil {
		measured.Pace.RouteInterval = durationOfSeconds(*part.otherWay.RouteIntervalSeconds)
	}
	return &measured
}

func (part comparablePart) probeType(configuration *config.Configuration, target *config.TargetSection) string {
	if part.otherWay != nil {
		return part.otherWay.ProbeType
	}
	return configuration.Probes[target.ProbeName].Type
}

// ipVersion returns 4 or 6 if the target was always measured over this IP version in the part, and 0
// otherwise.
func (part comparablePart) ipVersion(configuration *config.Configuration, target *config.TargetSection) int {
	if part.otherWay != nil {
		return jsonvalue.ZeroWhenNull(part.otherWay.IPVersion)
	}
	return configuration.FixedIPVersion(target)
}

// dataStart returns the start of the measurement if it is within the selected window, and nil otherwise. The
// parameter dataStartedAt is the start of the first minute of the target in the history.
func (part comparablePart) dataStart(dataStartedAt time.Time) *int64 {
	if dataStartedAt.Before(part.changedAt) {
		dataStartedAt = part.changedAt
	}
	return part.selected.dataStart(dataStartedAt)
}

// withoutRows returns the error for a part that does not contain a complete row of this length.
func (part comparablePart) withoutRows(rowLength time.Duration) error {
	return fmt.Errorf("this time window does not contain a complete period of %s after %s, when the host, the probe or a setting of %s changed. "+
		"Use `%s` to see the measurements before this change",
		textfmt.Duration(int64(rowLength/time.Second)), localClock(part.changedAt.Unix()), part.targetIdentifier, untilOption(part.changedAt))
}

// untilOption returns the option --until for a window that ends at moment. It separates the date and the time
// with a T, so that the user does not have to quote the value.
func untilOption(moment time.Time) string {
	return "--until " + strings.Replace(localClock(moment.Unix()), " ", "T", 1)
}

func printOtherMeasurements(invocation *invocation, parts []comparablePart) {
	for _, note := range describeOtherMeasurements(parts) {
		printWrapped(invocation, note)
	}
}

// describeOtherMeasurements returns notes about targets whose measurement settings changed within the window
// or differ from the configuration.
func describeOtherMeasurements(parts []comparablePart) []string {
	var changes, otherWays []string
	for _, part := range parts {
		if !part.changedAt.IsZero() {
			changes = append(changes, fmt.Sprintf("%s at %s", part.targetIdentifier, localClock(part.changedAt.Unix())))
		}
		if part.otherWay != nil {
			otherWays = append(otherWays, fmt.Sprintf("%s (%s with the probe %s)", part.targetIdentifier, part.otherWay.Host, part.otherWay.ProbeType))
		}
	}
	var notes []string
	if len(changes) > 0 {
		notes = append(notes, "The host, the probe or a setting changed for "+textfmt.JoinWithConjunction(changes, "and")+". "+
			"Deriba omits the earlier measurements, because they are not comparable with the later ones.")
	}
	if len(otherWays) > 0 {
		notes = append(notes, "In this time window, the recorder measured "+textfmt.JoinWithConjunction(otherWays, "and")+
			" with a host, a probe or a setting that differs from your current configuration.")
	}
	return notes
}
