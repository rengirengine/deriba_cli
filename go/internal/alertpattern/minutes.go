package alertpattern

// This file converts the minutes of a target into the values that patterns are compared with.

import (
	"math"
	"time"

	"deriba/internal/minute"
)

// Minute contains the measurements of a target during one minute. Unknown numbers are NaN.
type Minute struct {
	StartedAt          time.Time
	Sent               int
	Lost               int
	NotSent            int
	LossPercent        float64
	MedianMilliseconds float64
}

// HistoryOfMinutes returns the values of consecutive minutes, which must be in chronological order. It uses
// only the minutes after the last gap, because the elements of a pattern represent consecutive minutes.
func HistoryOfMinutes(kind Kind, minutes []Minute, completeSinceStart bool) History {
	first := firstAfterLastGap(minutes)
	history := History{CompleteSinceStart: completeSinceStart && first == 0}
	for _, minute := range minutes[first:] {
		history.Values = append(history.Values, minute.value(kind))
	}
	return history
}

// firstAfterLastGap returns the index of the first minute after the last gap.
func firstAfterLastGap(minutes []Minute) int {
	for index := len(minutes) - 1; index > 0; index-- {
		if !minutes[index].StartedAt.Equal(minutes[index-1].StartedAt.Add(minute.Length())) {
			return index
		}
	}
	return 0
}

func (measured Minute) value(kind Kind) float64 {
	switch kind {
	case KindPacketLossPercent:
		return measured.lossPercent()
	case KindMedianRoundTripTimeMilliseconds:
		return measured.MedianMilliseconds
	}
	return math.NaN()
}

// lossPercent returns 0 if a single ping was lost, unless it was the only one. Slow checks and laptops on
// battery send only a few pings per minute, so one lost ping would otherwise appear as a high loss.
func (measured Minute) lossPercent() float64 {
	isOnlyPing := measured.Sent+measured.NotSent == 1
	if measured.Lost+measured.NotSent == 1 && !isOnlyPing {
		return 0
	}
	return measured.LossPercent
}
