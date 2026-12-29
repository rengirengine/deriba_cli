package diagnosis

import (
	"math"
	"slices"

	"deriba/internal/nanstats"
	"deriba/internal/sampler"
)

type State string

const (
	StateOK State = "ok"
	// StateSlow means that the median is far above the usual median of the target.
	StateSlow  State = "slow"
	StateLossy State = "lossy"
	// StateDown means that nearly all pings were lost.
	StateDown State = "down"
	// StateUnknown means that the window does not contain enough measurements.
	StateUnknown State = "unknown"
)

func (state State) IsBad() bool {
	return state == StateSlow || state == StateLossy || state == StateDown
}

// These constants determine the state of a target.
const (
	// downLossPercent is below 100, so a target is still down if it responded to a single ping in the window.
	downLossPercent  = 95.0
	lossyLossPercent = 5.0
	// minimumLostPings prevents a single lost ping from counting as a problem if only a few were sent.
	minimumLostPings = 2.0
	// A target is slow if its median is at least slowFactor times its usual median and at least
	// slowMinimumMilliseconds higher. The second condition excludes small differences in a fast local network.
	slowFactor              = 2.0
	slowMinimumMilliseconds = 20.0
	// minimumUsualHours is the number of hours with measurements that UsualMedian requires.
	minimumUsualHours = 6
)

// FastFactor is the highest ratio of two ping intervals at which the losses of two targets are compared. A
// target with a longer interval sends too few pings.
const FastFactor = 5

// LosesPings returns true if the loss is high enough to be a problem.
func LosesPings(lossPercent float64, lostPings float64) bool {
	return lossPercent >= lossyLossPercent && lostPings >= minimumLostPings
}

// Reading contains the measurements of one target in the window and its usual values from the time before the
// window.
type Reading struct {
	TargetIdentifier string
	Layer            Layer
	// IPVersion is 4 or 6 for a target that is measured over a fixed IP version, otherwise 0.
	IPVersion int
	// Pings and LostPings include the pings that could not leave the computer.
	Pings     float64
	LostPings float64
	// LossPercent is the share of time in which pings were lost. It is NaN without a ping.
	LossPercent float64
	// PossibleLossPercent is the highest possible loss over the whole duration of a problem, because the exact
	// times of single lost pings are unknown. LossPercent covers only the minutes in which the problem is
	// visible. Both are equal if the diagnosis covers the whole window.
	PossibleLossPercent float64
	// MedianMilliseconds is the median of the round-trip times. It is NaN without an answer.
	MedianMilliseconds float64
	// Reason is the most frequent reason for lost or blocked pings. It is empty if there are none.
	Reason sampler.Reason
	// WasSilentBefore is true if the target had not responded for a long time before the problem. Some routers
	// ignore pings, and the server of a target may no longer exist, so such a target does not help to locate the
	// problem.
	WasSilentBefore bool
	// StoppedWithInternet is true if the target stopped responding at about the same time as the targets on the
	// internet.
	StoppedWithInternet bool
	// HarmlessLossPercent is the loss of a near target immediately before the problem, while the targets on the
	// internet responded normally. It is 0 for other targets.
	HarmlessLossPercent float64
	// UsualMedianMilliseconds is the result of UsualMedian for the time before the window.
	UsualMedianMilliseconds float64
	// SlowedWithTunnel is true if the round-trip times increased at about the time when the VPN connected.
	SlowedWithTunnel bool
}

// UsualMedian returns the median of hourly medians. It is NaN if fewer than minimumUsualHours of them contain
// an answer.
func UsualMedian(mediansMilliseconds []float64) float64 {
	if nanstats.Summarize(mediansMilliseconds).CountOfNumbers < minimumUsualHours {
		return math.NaN()
	}
	return nanstats.Median(mediansMilliseconds)
}

func (reading Reading) State() State {
	losesPings := LosesPings(reading.LossPercent, reading.LostPings)
	switch {
	case !reading.isMeasured():
		return StateUnknown
	case losesPings && reading.LossPercent >= downLossPercent:
		return StateDown
	case losesPings:
		return StateLossy
	case reading.isSlow():
		return StateSlow
	case reading.LossPercent >= lossyLossPercent:
		// A single lost ping does not prove that the target responds normally.
		return StateUnknown
	}
	return StateOK
}

// isMeasured returns true if the target has pings in the window. State can still be StateUnknown.
func (reading Reading) isMeasured() bool {
	return !math.IsNaN(reading.LossPercent)
}

// isBlocked returns true if this computer did not permit the pings.
func (reading Reading) isBlocked() bool {
	return !reading.isMeasured() && reading.Reason == sampler.ReasonBlocked
}

func (reading Reading) isSlow() bool {
	// Comparisons with NaN are false.
	return reading.MedianMilliseconds >= slowFactor*reading.UsualMedianMilliseconds &&
		IsDelayed(reading.MedianMilliseconds, reading.UsualMedianMilliseconds)
}

// IsDelayed returns true if the median is at least slowMinimumMilliseconds higher than the earlier one. It is
// false if one of them is NaN.
func IsDelayed(medianMilliseconds float64, earlierMedianMilliseconds float64) bool {
	return medianMilliseconds-earlierMedianMilliseconds >= slowMinimumMilliseconds
}

// comparableReadings removes targets in StateOK that sent too few pings to disprove a problem on the
// internet. For example, a web page loads once a minute and responds normally at a packet loss of 10%,
// because the computer retransmits lost packets. Such a target only proves that the connection is not
// completely down.
func comparableReadings(readings []Reading) []Reading {
	mostPings := 0.0
	for _, reading := range readings {
		state := reading.State()
		if reading.Layer == LayerInternet && (state == StateLossy || state == StateSlow) {
			mostPings = max(mostPings, reading.Pings)
		}
	}
	return slices.DeleteFunc(slices.Clone(readings), func(reading Reading) bool {
		return reading.State() == StateOK && FastFactor*reading.Pings < mostPings
	})
}

type group struct {
	known []Reading
	bad   []Reading
	ok    []Reading
}

func groupOf(readings []Reading, include func(Reading) bool) group {
	var result group
	for _, reading := range readings {
		state := reading.State()
		if !include(reading) || state == StateUnknown {
			continue
		}
		result.known = append(result.known, reading)
		if state.IsBad() {
			result.bad = append(result.bad, reading)
		} else {
			result.ok = append(result.ok, reading)
		}
	}
	return result
}

func layerGroup(readings []Reading, layer Layer) group {
	return groupOf(readings, func(reading Reading) bool { return reading.Layer == layer })
}

// allBad returns true if the group has measurements and all its targets have a problem.
func (targets group) allBad() bool {
	return len(targets.known) > 0 && len(targets.ok) == 0
}

// answers returns true if at least one target of the group is not down.
func (targets group) answers() bool {
	return slices.ContainsFunc(targets.known, func(reading Reading) bool { return reading.State() != StateDown })
}

// hasHarmlessLoss returns true if the target with the lowest loss already lost pings before the problem.
func (targets group) hasHarmlessLoss() bool {
	return len(targets.known) > 0 && bestOf(targets.known).HarmlessLossPercent > 0
}

func (targets group) answeredBefore() group {
	return groupOf(targets.known, func(reading Reading) bool { return !reading.WasSilentBefore })
}

// isUnresolved returns true if the only reason for the bad targets is that their host names could not be
// resolved.
func (targets group) isUnresolved() bool {
	hasOtherProblem := func(reading Reading) bool { return reading.Reason != sampler.ReasonNoAddress }
	return len(targets.bad) > 0 && !slices.ContainsFunc(targets.bad, hasOtherProblem)
}

// sharesDelay returns true if at least one target is slow and all others are clearly slower than usual. A
// tunnel adds a similar delay to all targets, which does not double the round-trip time of a distant target.
// Therefore, a distant target is not in StateSlow. Targets without a usual median are ignored.
func (targets group) sharesDelay() bool {
	isPunctual := func(reading Reading) bool {
		isUsualKnown := !math.IsNaN(reading.UsualMedianMilliseconds)
		return reading.hasLoss() || isUsualKnown && !IsDelayed(reading.MedianMilliseconds, reading.UsualMedianMilliseconds)
	}
	return len(targets.bad) > 0 && !slices.ContainsFunc(targets.known, isPunctual)
}

// slowedWithTunnel returns true if all bad targets became slower when the VPN connected.
func (targets group) slowedWithTunnel() bool {
	return !slices.ContainsFunc(targets.bad, func(reading Reading) bool { return !reading.SlowedWithTunnel })
}

func (targets group) anyDown() bool {
	return slices.ContainsFunc(targets.bad, func(reading Reading) bool { return reading.State() == StateDown })
}

// farMoreLossFactor is the ratio above which one loss is far higher than another.
const farMoreLossFactor = 2.0

func (reading Reading) losesFarMoreThan(other Reading) bool {
	return reading.hasLoss() && reading.LossPercent > farMoreLossFactor*other.LossPercent
}

// withoutHarmlessLoss reduces the loss to the part that the problem added. The result is the share of lost
// pings among those that the target would normally answer.
func (reading Reading) withoutHarmlessLoss() Reading {
	reading.LossPercent = max(100*(reading.LossPercent-reading.HarmlessLossPercent)/(100-reading.HarmlessLossPercent), 0)
	return reading
}

// hasLoss returns true if the target is lossy or down.
func (reading Reading) hasLoss() bool {
	return reading.State() == StateLossy || reading.State() == StateDown
}

// lowestPossibleLoss returns the lowest PossibleLossPercent, or infinity without readings.
func lowestPossibleLoss(readings []Reading) float64 {
	lowest := math.Inf(1)
	for _, reading := range readings {
		lowest = min(lowest, reading.PossibleLossPercent)
	}
	return lowest
}

// bestOf returns the reading with the lowest loss. readings must not be empty.
func bestOf(readings []Reading) Reading {
	best := readings[0]
	for _, reading := range readings[1:] {
		if reading.LossPercent < best.LossPercent {
			best = reading
		}
	}
	return best
}
