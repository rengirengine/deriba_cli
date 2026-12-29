package pinglog

// This file determines since when a target has been measured in its current way. Results from before a change
// of the host, the probe type, the IP version or a measurement setting are not comparable with later ones.

import "time"

type Measurement struct {
	Target TargetDocument
	// StartedAt is the time at which the measurement of the target changed to this way. It is zero if the lists
	// do not contain a different way before it.
	StartedAt time.Time
}

// MeasurementBefore returns how a target was measured before the given time. If the target was not measured
// immediately before this time, the result describes its latest earlier measurement. The lists come from
// ReadCircumstances or ReadSilences. The second result is false if they do not contain the target before this
// time.
func MeasurementBefore(lists []*TargetsRecord, targetIdentifier string, moment time.Time) (Measurement, bool) {
	var measurement Measurement
	isKnown := false
	for _, list := range lists {
		listedAt := TimeOfUnixSeconds(list.UnixSeconds)
		if !listedAt.Before(moment) {
			continue
		}
		for _, target := range list.Targets {
			if target.TargetIdentifier != targetIdentifier {
				continue
			}
			if isKnown && !target.IsMeasuredAs(measurement.Target) {
				measurement.StartedAt = listedAt
			}
			measurement.Target = target
			isKnown = true
		}
	}
	return measurement, isKnown
}
