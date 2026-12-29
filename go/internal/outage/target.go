package outage

import (
	"math"
	"slices"
	"time"

	"deriba/internal/sampler"
)

type Target struct {
	// IntervalSeconds is the configured time between two pings. The recorder uses a longer interval when the
	// computer saves energy.
	IntervalSeconds float64
	// Rows and Silences are in chronological order.
	Rows     []Row
	Silences []Silence
	// UnwrittenTime is the measured time after the last row. The recorder writes the row of a minute some time
	// after its end, but reports a long silence earlier. Therefore, the target responded in this time except
	// during its silences.
	UnwrittenTime Period
}

// Silence is a time in which a target did not respond, from the first lost ping to the next answer.
type Silence struct {
	Period
	// Reason is the most frequent reason for the lost pings.
	Reason sampler.Reason
	// HasNetwork is false if the computer was not connected to a network, so the pings could not leave it.
	HasNetwork bool
	// LostPings is 0 if the silence has not ended.
	LostPings float64
}

// Row contains the pings to a target in a minute or in an hour. Pings that could not leave the computer count
// as lost.
type Row struct {
	Period
	Pings     float64
	LostPings float64
	// MeasuredSeconds is the time that the pings represent. LossPercent is the share of this time in which they
	// were lost.
	MeasuredSeconds float64
	LossPercent     float64
	// Reason is the most frequent reason for the lost pings.
	Reason sampler.Reason
	// MedianMilliseconds is the median of the round-trip times. It is NaN without an answer.
	MedianMilliseconds float64
}

// Within returns the measurements in a period. Silences that began before the period keep their start.
func (target Target) Within(period Period) Target {
	part := Target{
		IntervalSeconds: target.IntervalSeconds,
		UnwrittenTime:   target.UnwrittenTime.Within(period),
	}
	for _, silence := range Overlapping(target.Silences, period) {
		silence.EndUnixSeconds = min(silence.EndUnixSeconds, period.EndUnixSeconds)
		part.Silences = append(part.Silences, silence)
	}
	for _, row := range Overlapping(target.Rows, period) {
		if row.Within(period) != row.Period {
			row = target.partOf(row, period)
		}
		part.Rows = append(part.Rows, row)
	}
	return part
}

// partOf returns the part of a row in a period. Silences are assigned to the exact time at which they
// occurred.
func (target Target) partOf(row Row, period Period) Row {
	part := row.Within(period)
	measured := target.Measure(Periods{part})
	return Row{
		Period:             part,
		Pings:              measured.Pings,
		LostPings:          measured.LostPings,
		MeasuredSeconds:    measured.MeasuredSeconds,
		LossPercent:        measured.LossPercent,
		Reason:             row.Reason,
		MedianMilliseconds: row.MedianMilliseconds,
	}
}

func (target Target) SilentTime(period Period) Periods {
	var silences []Period
	for _, silence := range Overlapping(target.Silences, period) {
		silences = append(silences, silence.Within(period))
	}
	return NewPeriods(silences...)
}

// SilentAndAnsweredTime returns the times in which the target was silent and the times in which it responded.
// For all other times, it is unknown whether the target responded.
func (target Target) SilentAndAnsweredTime() (Periods, Periods) {
	silences := make([]Period, 0, len(target.Silences))
	for _, silence := range target.Silences {
		silences = append(silences, silence.Period)
	}
	answered := []Period{target.UnwrittenTime}
	for _, row := range target.Rows {
		if row.Pings > row.LostPings {
			answered = append(answered, row.Period)
		}
	}
	silentTime := NewPeriods(silences...)
	return silentTime, NewPeriods(answered...).Subtract(silentTime)
}

// WasSilentBefore returns true if the target was silent during the whole minute before the moment at which
// the other targets stopped responding.
func (target Target) WasSilentBefore(unixSeconds float64) bool {
	before := Period{StartUnixSeconds: unixSeconds - longestSecondsBetweenSilences, EndUnixSeconds: unixSeconds}
	return target.SilentTime(before).Seconds() == before.Seconds()
}

// FellSilentAt returns true if the target stopped responding at about the same time as the other targets.
func (target Target) FellSilentAt(unixSeconds float64) bool {
	after := Period{StartUnixSeconds: unixSeconds, EndUnixSeconds: unixSeconds + longestSecondsBetweenSilences}
	return !target.WasSilentBefore(unixSeconds) && len(target.SilentTime(after)) > 0
}

// SilencesDuring returns the silences that belong to the outages. The silence of a target can begin some
// seconds before the outage and end after it, for example if IPv6 returns later than IPv4. If it began much
// earlier, only one ping interval before the outage counts, because the rest is another problem. The same
// applies to the end of a silence that ended after settledAt, because packet loss may have begun.
func (target Target) SilencesDuring(outages Periods, settledAt float64) Periods {
	var silences []Period
	for _, outage := range outages {
		for _, silence := range Overlapping(target.Silences, outage) {
			part := silence.Period
			if part.StartUnixSeconds < outage.StartUnixSeconds-longestSecondsBetweenSilences {
				part.StartUnixSeconds = outage.StartUnixSeconds - target.LongestInterval(outage)
			}
			if part.EndUnixSeconds > settledAt {
				part.EndUnixSeconds = min(part.EndUnixSeconds, outage.EndUnixSeconds+target.LongestInterval(outage))
			}
			silences = append(silences, part)
		}
	}
	return NewPeriods(silences...)
}

// LongestInterval returns the longest time between two pings in a period. It is calculated from the silences
// for times without a row.
func (target Target) LongestInterval(period Period) float64 {
	longest := target.IntervalSeconds
	for _, row := range Overlapping(target.Rows, period) {
		if row.Pings > 0 {
			longest = max(longest, row.MeasuredSeconds/row.Pings)
		}
	}
	for _, silence := range Overlapping(target.Silences, period) {
		if silence.LostPings > 0 {
			longest = max(longest, silence.Seconds()/silence.LostPings)
		}
	}
	return longest
}

// Without removes the pings that were sent in silentTime, all of which were lost.
func (row Row) Without(silentTime Periods) Row {
	silentSeconds := silentTime.Within(row.Period).Seconds()
	if silentSeconds == 0 || row.Pings == 0 {
		return row
	}
	silentPings := silentSeconds * row.Pings / row.MeasuredSeconds
	lostSeconds := max(row.LossPercent/100*row.MeasuredSeconds-silentSeconds, 0)
	row.Pings = max(row.Pings-silentPings, 0)
	row.LostPings = max(row.LostPings-silentPings, 0)
	row.MeasuredSeconds = max(row.MeasuredSeconds-silentSeconds, 0)
	row.LossPercent = 0
	if row.MeasuredSeconds > 0 {
		row.LossPercent = min(100*lostSeconds/row.MeasuredSeconds, 100)
	}
	return row
}

// Measurements summarizes the pings of a target in a list of periods.
type Measurements struct {
	Pings     float64
	LostPings float64
	// MostLostPings is the highest possible number of lost pings in the periods. It assumes that as many single
	// lost pings of each row as possible occurred within them.
	MostLostPings float64
	// MeasuredSeconds is the time that the pings represent. LossPercent is the share of this time in which they
	// were lost. It is NaN without a ping.
	MeasuredSeconds   float64
	LossPercent       float64
	LostPingsByReason map[sampler.Reason]float64
	// MediansMilliseconds contains the medians of the rows with an answer.
	MediansMilliseconds []float64
}

// Measure summarizes the pings in the periods. The silences are exact. The other pings of a row are
// distributed evenly over the time in which the target was not silent.
func (target Target) Measure(periods Periods) Measurements {
	result := Measurements{LostPingsByReason: map[sampler.Reason]float64{}}
	lostSeconds := 0.0
	for _, period := range periods {
		interval := target.LongestInterval(period)
		for _, silence := range Overlapping(target.Silences, period) {
			seconds := silence.Within(period).Seconds()
			lostSeconds += seconds
			result.MeasuredSeconds += seconds
			result.Pings += seconds / interval
			result.LostPings += seconds / interval
			result.MostLostPings += seconds / interval
			result.LostPingsByReason[silence.Reason] += seconds / interval
		}
		for _, row := range Overlapping(target.Rows, period) {
			silentTime := target.SilentTime(row.Period)
			otherTime := Periods{row.Period}.Subtract(silentTime)
			otherSeconds := otherTime.Within(period).Seconds()
			others := row.Without(silentTime)
			if others.Pings == 0 || otherSeconds == 0 {
				continue
			}
			share := otherSeconds / otherTime.Seconds()
			lostSeconds += share * others.MeasuredSeconds * others.LossPercent / 100
			result.MeasuredSeconds += share * others.MeasuredSeconds
			result.Pings += share * others.Pings
			result.LostPings += share * others.LostPings
			result.MostLostPings += min(share*others.Pings, others.LostPings)
			result.LostPingsByReason[others.Reason] += share * others.LostPings
			if others.Pings > others.LostPings {
				result.MediansMilliseconds = append(result.MediansMilliseconds, others.MedianMilliseconds)
			}
		}
	}
	// The division returns NaN without a ping.
	result.LossPercent = 100 * lostSeconds / result.MeasuredSeconds
	return result
}

// silencePings is the number of consecutive lost pings from which the recorder stores a silence.
const silencePings = 3

// KnownTime returns the periods in which it is certain whether the target responded: it was silent, or it
// answered at least one ping. Three pings outside a silence also prove an answer, because three consecutive
// lost pings are a silence.
func (target Target) KnownTime(periods Periods) Periods {
	var known Periods
	for _, period := range periods {
		interval := target.LongestInterval(period)
		measuredSeconds := 0.0
		for _, row := range Overlapping(target.Rows, period) {
			if row.Pings > 0 {
				measuredSeconds += row.measuredSecondsIn(period, interval)
			}
		}
		if measuredSeconds >= silencePings*interval || len(target.SilentTime(period)) > 0 || target.hasAnswerIn(period) {
			known = append(known, period)
		}
	}
	return known
}

// measuredSecondsIn returns the time of a period in which pings of the row were certainly sent. If the
// computer slept during the minute, the measured part may lie outside the period. The measured time of a full
// minute can be one interval shorter than the minute. For rows of an hour, the function returns the whole
// overlap, because the computer often sleeps for most of an hour.
func (row Row) measuredSecondsIn(period Period, intervalSeconds float64) float64 {
	inPeriod := row.Within(period).Seconds()
	if row.Seconds() > time.Minute.Seconds() {
		return inPeriod
	}
	outside := row.Seconds() - inPeriod
	return min(inPeriod, max(row.MeasuredSeconds+intervalSeconds-outside, 0))
}

// HasAnsweredIn returns true if the target certainly responded in the period.
func (target Target) HasAnsweredIn(period Period) bool {
	otherTime := Periods{period}.Subtract(target.SilentTime(period))
	return len(target.KnownTime(otherTime)) > 0
}

// hasAnswerIn returns true if the target certainly answered a ping that was sent in the period. Rows do not
// contain the times of the pings. However, an answer must lie in the period if the rest of the row, before
// and after the period, is too short for all answers of the row.
func (target Target) hasAnswerIn(period Period) bool {
	interval := target.LongestInterval(period)
	return slices.ContainsFunc(Overlapping(target.Rows, period), func(row Row) bool {
		otherPings := 0.0
		for _, rest := range (Periods{row.Period}).Subtract(Periods{row.Within(period)}) {
			otherPings += math.Ceil(rest.Seconds() / interval)
		}
		return row.Pings-row.LostPings-otherPings >= 1
	})
}
