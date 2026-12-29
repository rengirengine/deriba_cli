package linkload

// This file contains the rules that determine whether a busy link affects the measurements.

import "math"

// Effect is the result of a comparison between a busy and an idle link.
type Effect string

const (
	EffectNone              Effect = "none"
	EffectSlower            Effect = "slower"
	EffectMoreLoss          Effect = "more_loss"
	EffectSlowerAndMoreLoss Effect = "slower_and_more_loss"
	// EffectUnknown means that there are too few measurements for a comparison.
	EffectUnknown Effect = "unknown"
)

// MinimumMinutes is the number of minutes that both states require for a comparison. Fewer minutes can differ
// by chance.
const MinimumMinutes = 3

// A busy link counts as slower if its median is at least slowerFactor times the idle median and at least
// slowerMinimumMilliseconds above it. The second condition excludes the small differences in a fast local
// network.
const (
	slowerFactor              = 1.5
	slowerMinimumMilliseconds = 10.0
)

// A busy link has more loss if its loss is at least moreLossMinimumPercent percentage points above that of
// the idle link and at least moreLossMinimumPings were lost. For a target with one ping per minute, a single
// lost ping already results in a high percentage.
const (
	moreLossMinimumPercent = 2.0
	moreLossMinimumPings   = 3
)

func effectOf(idle Summary, busy Summary) Effect {
	if idle.Minutes < MinimumMinutes || busy.Minutes < MinimumMinutes {
		return EffectUnknown
	}
	// If a median is unknown (NaN), both comparisons are false.
	isSlower := busy.MedianMilliseconds >= slowerFactor*idle.MedianMilliseconds &&
		busy.MedianMilliseconds-idle.MedianMilliseconds >= slowerMinimumMilliseconds
	hasMoreLoss := busy.LossPercent-idle.LossPercent >= moreLossMinimumPercent && busy.lostPings >= moreLossMinimumPings
	switch {
	case isSlower && hasMoreLoss:
		return EffectSlowerAndMoreLoss
	case isSlower:
		return EffectSlower
	case hasMoreLoss:
		return EffectMoreLoss
	}
	return EffectNone
}

// In a load test, the connection counts as slower if the round-trip time is at least testSlowerFactor times
// the idle time and at least testSlowerMinimumMilliseconds above it. These limits are higher than those
// above, because the test saturates the connection.
const (
	testSlowerFactor              = 2.0
	testSlowerMinimumMilliseconds = 50.0
)

// EffectOfTest compares the round-trip times of the loaded and the idle connection. Both can be NaN.
func EffectOfTest(idleMilliseconds float64, loadedMilliseconds float64) Effect {
	switch {
	case math.IsNaN(idleMilliseconds) || math.IsNaN(loadedMilliseconds) || idleMilliseconds <= 0:
		return EffectUnknown
	case loadedMilliseconds >= testSlowerFactor*idleMilliseconds && loadedMilliseconds-idleMilliseconds >= testSlowerMinimumMilliseconds:
		return EffectSlower
	}
	return EffectNone
}
