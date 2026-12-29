package outage

// This file detects the times in which none of the targets responded.

import (
	"math"
	"slices"

	"deriba/internal/diagnosis"
)

const (
	// shortestOutageIntervals is the minimum length of an outage in ping intervals. All targets are often silent
	// for a shorter time by coincidence, and also for a longer time if most pings are lost.
	shortestOutageIntervals = 2
	// longestSecondsBetweenSilences is the longest time between the first and the last silence if all targets
	// stop responding for the same reason.
	longestSecondsBetweenSilences = 60
	// longestAnswerSeconds is the longest time between a request to a web page and its response.
	longestAnswerSeconds = 10
	// uncountedSeconds is the longest time before a silence in which lost pings of a target may be missing. The
	// recorder does not count lost pings in the first minute after a sleep, and the row of this minute begins up
	// to a minute earlier.
	uncountedSeconds = 2 * 60
)

// observedTarget contains the times in which a target was silent and in which it responded. For all other
// times, it is unknown whether the target responded.
type observedTarget struct {
	Target
	silentTime   Periods
	answeredTime Periods
}

func observe(target Target) observedTarget {
	silentTime, answeredTime := target.SilentAndAnsweredTime()
	return observedTarget{
		Target:       target,
		silentTime:   silentTime,
		answeredTime: answeredTime,
	}
}

// commonSilence is a time in which none of the targets responded.
type commonSilence struct {
	Period
	// fast contains the targets that determine whether the connection works. All of them stopped responding at
	// about the same time.
	fast []observedTarget
	// slower contains the targets that send too few pings for this, such as a web page that is loaded once a
	// minute.
	slower []observedTarget
	// answeredUntil is the end of the last time in which a fast target responded.
	answeredUntil float64
}

// commonSilences returns the times in which none of the targets responded, in chronological order.
//
// Some networks block pings to the internet but permit other requests. If a slower target responds while the
// fast targets are silent, the function ignores the fast targets and evaluates only the slower ones.
func commonSilences(targets []observedTarget) []commonSilence {
	var silences []commonSilence
	for _, moment := range startsOfSilences(targets) {
		if len(silences) > 0 && moment < silences[len(silences)-1].EndUnixSeconds {
			continue
		}
		silence, isSilent := commonSilenceAt(targets, moment, math.Inf(-1))
		for isSilent && silence.isRefuted() {
			silence, isSilent = commonSilenceAt(silence.slower, moment, silence.answeredUntil)
		}
		if isSilent {
			silences = append(silences, silence)
		}
	}
	return silences
}

// startsOfSilences returns the sorted start times of all silences. For silences that began before the first
// row, it returns the start of this row.
func startsOfSilences(targets []observedTarget) []float64 {
	firstRowStart := math.Inf(1)
	for _, target := range targets {
		if len(target.Rows) > 0 {
			firstRowStart = min(firstRowStart, target.Rows[0].StartUnixSeconds)
		}
	}
	var starts []float64
	for _, target := range targets {
		for _, silence := range target.silentTime {
			if silence.EndUnixSeconds > firstRowStart {
				starts = append(starts, max(silence.StartUnixSeconds, firstRowStart))
			}
		}
	}
	slices.Sort(starts)
	return slices.Compact(starts)
}

// commonSilenceAt returns the common silence that contains the moment. The second result is false if a fast
// target responded at this moment. answeredUntil is the last time at which one of the targets excluded by the
// caller responded.
//
// The function ignores a target that was silent long before the last answer until it responds again, because
// its server may no longer exist.
func commonSilenceAt(targets []observedTarget, moment float64, answeredUntil float64) (commonSilence, bool) {
	latestStart := answeredUntil
	for _, target := range targets {
		silence, isSilent := target.silentTime.At(moment)
		if isSilent {
			latestStart = max(latestStart, silence.StartUnixSeconds)
		}
	}
	shortestInterval := math.Inf(1)
	for _, target := range targets {
		if target.answersAt(moment) || target.fellSilentWith(latestStart, moment) {
			shortestInterval = min(shortestInterval, target.IntervalSeconds)
		}
	}
	var fast, slower []observedTarget
	nextAnswer := math.Inf(1)
	for _, target := range targets {
		if target.IntervalSeconds > diagnosis.FastFactor*shortestInterval {
			slower = append(slower, target)
			continue
		}
		if target.answersAt(moment) {
			return commonSilence{}, false
		}
		fast = append(fast, target)
		answeredUntil = max(answeredUntil, target.answeredTime.endBefore(moment))
		nextAnswer = min(nextAnswer, target.answeredTime.StartAfter(moment))
	}
	latestStart = max(latestStart, answeredUntil)
	fast = slices.DeleteFunc(fast, func(target observedTarget) bool { return !target.fellSilentWith(latestStart, moment) })
	common := commonSilence{
		Period:        Period{StartUnixSeconds: latestStart, EndUnixSeconds: math.Inf(-1)},
		fast:          fast,
		slower:        slower,
		answeredUntil: answeredUntil,
	}
	for _, target := range fast {
		silence, _ := target.silentTime.At(moment)
		common.EndUnixSeconds = max(common.EndUnixSeconds, silence.EndUnixSeconds)
	}
	common.EndUnixSeconds = min(common.EndUnixSeconds, nextAnswer)
	return common, len(fast) > 0
}

func (target observedTarget) answersAt(moment float64) bool {
	_, isAnswering := target.answeredTime.At(moment)
	return isAnswering
}

// fellSilentWith returns true if the target is silent at the moment and this silence began at most
// longestSecondsBetweenSilences before latestStart.
func (target observedTarget) fellSilentWith(latestStart float64, moment float64) bool {
	silence, isSilent := target.silentTime.At(moment)
	return isSilent && silence.StartUnixSeconds >= latestStart-longestSecondsBetweenSilences
}

// isRefuted returns true if a slower target certainly responded between the last answer of the fast targets
// and the end of their silence.
func (common commonSilence) isRefuted() bool {
	requests := Period{
		StartUnixSeconds: max(common.answeredUntil, common.StartUnixSeconds-uncountedSeconds),
		EndUnixSeconds:   common.EndUnixSeconds - longestAnswerSeconds,
	}
	return slices.ContainsFunc(common.slower, func(target observedTarget) bool { return target.hasAnswerIn(requests) })
}

// timeWithNetwork returns the parts of the silence in which the computer was connected to a network.
func (common commonSilence) timeWithNetwork() Periods {
	var connected []Period
	for _, target := range common.fast {
		for _, silence := range Overlapping(target.Silences, common.Period) {
			if silence.HasNetwork {
				connected = append(connected, silence.Period)
			}
		}
	}
	return NewPeriods(connected...).Within(common.Period)
}

// longestInterval returns the longest ping interval of the fast targets during the silence.
func (common commonSilence) longestInterval() float64 {
	longest := 0.0
	for _, target := range common.fast {
		longest = max(longest, target.LongestInterval(common.Period))
	}
	return longest
}

// withEdges extends the silence by one ping interval on each side. The targets are not pinged at the same
// moment, so some of them are silent slightly earlier or later than the others.
func (common commonSilence) withEdges() Period {
	interval := common.longestInterval()
	return Period{
		StartUnixSeconds: common.StartUnixSeconds - interval,
		EndUnixSeconds:   common.EndUnixSeconds + interval,
	}
}
