package outage

// This file detects packet loss that is not an outage.

import (
	"math"
	"slices"

	"deriba/internal/diagnosis"
)

const (
	// longestSecondsWithoutLoss is the longest interruption within one period of packet loss.
	longestSecondsWithoutLoss = 5 * 60
	// shortestLossSeconds is the minimum total length of the lossy rows in a period of packet loss.
	shortestLossSeconds = 2 * 60
	// longSilenceSeconds is the length from which a silence does not count as packet loss. If all targets are
	// silent, it is an outage. Otherwise, the target or its IP version has a separate problem.
	longSilenceSeconds = 60
)

// countedRow contains the pings of a row that count as possible packet loss.
type countedRow struct {
	Row
	intervalSeconds float64
}

// packetLosses returns the periods of packet loss. It ignores pings that were sent while all targets were
// silent and excludes times without a network. A period continues over a short time without loss, but not
// over a time without counted pings.
func packetLosses(targets []observedTarget, silentTime []Period, withoutNetwork Periods) []Incident {
	rows := map[Period][]countedRow{}
	for _, target := range targets {
		uncounted := slices.Clone(silentTime)
		for _, silence := range target.silentTime {
			if silence.Seconds() >= longSilenceSeconds {
				uncounted = append(uncounted, silence)
			}
		}
		uncountedTime := NewPeriods(uncounted...)
		for _, row := range target.Rows {
			rest := row.Without(uncountedTime)
			if rest.Pings >= 1 {
				rows[row.Period] = append(rows[row.Period], countedRow{Row: rest, intervalSeconds: target.IntervalSeconds})
			}
		}
	}
	var lossy, counted []Period
	for period, rowsOfTargets := range rows {
		counted = append(counted, period)
		if mostLosePings(rowsOfTargets) {
			lossy = append(lossy, period)
		}
	}
	countedTime := NewPeriods(counted...).Subtract(withoutNetwork)
	var losses []Incident
	for _, period := range NewPeriods(lossy...).Subtract(withoutNetwork) {
		if len(losses) > 0 {
			last := &losses[len(losses)-1]
			gap := Period{StartUnixSeconds: last.EndUnixSeconds, EndUnixSeconds: period.StartUnixSeconds}
			isCounted := countedTime.Within(gap).Seconds() == gap.Seconds()
			if isCounted && gap.Seconds() <= longestSecondsWithoutLoss {
				last.EndUnixSeconds = period.EndUnixSeconds
				last.LossyTime = append(last.LossyTime, period)
				continue
			}
		}
		losses = append(losses, Incident{Period: period, Kind: PacketLoss, LossyTime: Periods{period}})
	}
	return slices.DeleteFunc(losses, func(loss Incident) bool {
		return loss.LossyTime.Seconds() < shortestLossSeconds
	})
}

// FastTargets returns the targets that were measured in the periods, except those that send too few pings for
// a comparison of the losses.
func FastTargets(targets []Target, periods Periods) []Target {
	isMeasured := func(target Target) bool { return target.Measure(periods).MeasuredSeconds > 0 }
	shortestInterval := math.Inf(1)
	var measured []Target
	for _, target := range targets {
		if isMeasured(target) {
			measured = append(measured, target)
			shortestInterval = min(shortestInterval, target.IntervalSeconds)
		}
	}
	return slices.DeleteFunc(measured, func(target Target) bool {
		return target.IntervalSeconds > diagnosis.FastFactor*shortestInterval
	})
}

// mostLosePings returns true if more than half of the fast targets lost pings in the same row. It ignores
// slower targets, because a target with one ping per minute cannot lose the required two pings.
func mostLosePings(rows []countedRow) bool {
	shortestInterval := math.Inf(1)
	for _, row := range rows {
		shortestInterval = min(shortestInterval, row.intervalSeconds)
	}
	fast, lossy := 0, 0
	for _, row := range rows {
		if row.intervalSeconds > diagnosis.FastFactor*shortestInterval {
			continue
		}
		fast++
		if diagnosis.LosesPings(row.LossPercent, row.LostPings) {
			lossy++
		}
	}
	return 2*lossy > fast
}
