// Package linkload compares the measurements of a target with the simultaneous traffic of the link. Many
// connections respond quickly while they are idle but slowly during uploads or downloads. The recorder stores
// the traffic of each minute, so the minutes can be grouped by the state of the link: idle, receiving or
// sending.
package linkload

import (
	"math"

	"deriba/internal/nanstats"
)

// Minute contains the measurements of one minute. Unknown numbers are NaN.
type Minute struct {
	// MeasuredSeconds is the sum of the intervals of the pings. Minutes without pings have the value 0 and are
	// ignored.
	MeasuredSeconds    float64
	LostPings          int
	LossPercent        float64
	MedianMilliseconds float64
	// These rates describe the traffic of the link.
	ReceivedBitsPerSecond float64
	SentBitsPerSecond     float64
}

type state string

const (
	// idle means that both rates were below the busy rate.
	idle state = "idle"
	// receiving means that the link was busy and received at least as much as it sent, for example during a
	// download.
	receiving state = "receiving"
	// sending means that the link was busy and sent more than it received, for example during an upload or a
	// backup.
	sending state = "sending"
	// unknown means that the traffic was not recorded.
	unknown state = "unknown"
)

// stateOf uses the direction with more traffic, because downloads also send acknowledgments and uploads also
// receive them.
func (minute Minute) stateOf(busyBitsPerSecond float64) state {
	received := minute.ReceivedBitsPerSecond
	sent := minute.SentBitsPerSecond
	switch {
	case math.IsNaN(received) || math.IsNaN(sent):
		return unknown
	case received < busyBitsPerSecond && sent < busyBitsPerSecond:
		return idle
	case sent > received:
		return sending
	}
	return receiving
}

type Summary struct {
	// Minutes is the number of minutes with pings.
	Minutes int
	// MedianMilliseconds is the median of the medians per minute. It is NaN if no ping was answered.
	MedianMilliseconds float64
	// LossPercent is the loss of the minutes, weighted by MeasuredSeconds. It is NaN if there are no minutes.
	LossPercent float64
	lostPings   int
}

func summarize(minutes []Minute) Summary {
	summary := Summary{Minutes: len(minutes)}
	var medians []float64
	measuredSeconds := 0.0
	lostSeconds := 0.0
	for _, minute := range minutes {
		medians = append(medians, minute.MedianMilliseconds)
		summary.lostPings += minute.LostPings
		measuredSeconds += minute.MeasuredSeconds
		lostSeconds += minute.MeasuredSeconds * minute.LossPercent / 100
	}
	summary.MedianMilliseconds = nanstats.Median(medians)
	// The result is NaN if there are no minutes.
	summary.LossPercent = 100 * lostSeconds / measuredSeconds
	return summary
}

type Comparison struct {
	Idle      Summary
	Receiving Summary
	Sending   Summary
	// MinutesWithoutLink is the number of minutes with pings for which the traffic is unknown.
	MinutesWithoutLink int
	ReceivingEffect    Effect
	SendingEffect      Effect
}

// Compare groups the minutes by the state of the link. The link is busy if it reaches busyBitsPerSecond in at
// least one direction.
func Compare(minutes []Minute, busyBitsPerSecond float64) Comparison {
	minutesByState := map[state][]Minute{}
	for _, minute := range minutes {
		if minute.MeasuredSeconds > 0 {
			state := minute.stateOf(busyBitsPerSecond)
			minutesByState[state] = append(minutesByState[state], minute)
		}
	}
	comparison := Comparison{
		Idle:               summarize(minutesByState[idle]),
		Receiving:          summarize(minutesByState[receiving]),
		Sending:            summarize(minutesByState[sending]),
		MinutesWithoutLink: len(minutesByState[unknown]),
	}
	comparison.ReceivingEffect = effectOf(comparison.Idle, comparison.Receiving)
	comparison.SendingEffect = effectOf(comparison.Idle, comparison.Sending)
	return comparison
}
