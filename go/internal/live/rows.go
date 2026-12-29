package live

// This file contains the rows of a series. New rows are started by pings and not by a timer, so the time in
// which the computer slept does not produce rows.

import (
	"slices"
	"time"

	"deriba/internal/history"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

const shortestRowLength = time.Second

// RowLength returns the duration of a row, which is the smallest multiple of the ping interval that is at
// least one second.
func RowLength(interval time.Duration) time.Duration {
	pingsPerRow := (shortestRowLength + interval - 1) / interval
	return pingsPerRow * interval
}

// Row contains the results of consecutive pings.
type Row struct {
	history.Row
	// Length is the duration of the row (see RowLength). It can differ between rows, because the ping interval
	// can change.
	Length time.Duration
}

// pendingRow collects the pings of a row until TakeRows returns it.
type pendingRow struct {
	// interval is the planned time between two pings.
	interval    time.Duration
	firstPingAt time.Time
	// pingCount includes pings that are waiting for a result and discarded ones.
	pingCount int
	// waitingPings contains the send times of the pings without a result.
	waitingPings []time.Time
	endedPings   []sampler.Ping
}

// accepts returns true if a ping with this send time belongs to the row. Because pings can be late, the limit
// is half an interval after the planned time of the last ping. A ping that was sent after the clock was set
// back starts a new row.
func (row *pendingRow) accepts(sentAt time.Time, interval time.Duration) bool {
	acceptsUntil := row.firstPingAt.Add(RowLength(interval) - interval/2)
	return row.interval == interval && !sentAt.Before(row.firstPingAt) && sentAt.Before(acceptsUntil)
}

// rowAt returns the row for a ping with this send time. It starts a new row if the last one does not accept
// the ping.
func (series *Series) rowAt(sentAt time.Time, interval time.Duration) *pendingRow {
	if len(series.rows) > 0 {
		lastRow := series.rows[len(series.rows)-1]
		if lastRow.accepts(sentAt, interval) {
			return lastRow
		}
	}
	row := &pendingRow{interval: interval, firstPingAt: sentAt}
	series.rows = append(series.rows, row)
	return row
}

// endWait returns the row of a completed ping. It assigns the ping to a row if PingSent was not called for
// it.
func (series *Series) endWait(ping sampler.Ping) *pendingRow {
	for _, row := range series.rows {
		index := slices.IndexFunc(row.waitingPings, ping.SentAt.Equal)
		if index >= 0 {
			row.waitingPings = slices.Delete(row.waitingPings, index, index+1)
			return row
		}
	}
	row := series.rowAt(ping.SentAt, ping.Interval)
	row.pingCount++
	return row
}

// TakeRows returns the rows that were completed since the last call. A row is complete when all its pings
// were sent and have a result. Lost pings have a result only after their timeout, so rows can be returned out
// of order.
func (series *Series) TakeRows() []Row {
	var finished []Row
	var pending []*pendingRow
	for index, row := range series.rows {
		isLast := index == len(series.rows)-1
		expectsPings := isLast && !series.hasEnded && row.pingCount < int(RowLength(row.interval)/row.interval)
		if expectsPings || len(row.waitingPings) > 0 {
			pending = append(pending, row)
		} else {
			finished = append(finished, row.finish())
		}
	}
	series.rows = pending
	return finished
}

// finish calculates the statistics of the row. Each ping represents the interval before it, so the row starts
// one interval before its first ping. The address is the latest known one.
func (row *pendingRow) finish() Row {
	slices.SortStableFunc(row.endedPings, func(first sampler.Ping, second sampler.Ping) int {
		return first.SentAt.Compare(second.SentAt)
	})
	address := ""
	for _, ping := range row.endedPings {
		if ping.Address != "" {
			address = ping.Address
		}
	}
	statistics := record.NewStatistics(row.endedPings)
	statistics.DistributionMilliseconds = shortDistribution(statistics.DistributionMilliseconds, row.endedPings)
	return Row{
		Row: history.Row{
			StartedAt:  row.firstPingAt.Add(-row.interval),
			Address:    address,
			Statistics: statistics,
		},
		Length: RowLength(row.interval),
	}
}

// shortDistribution returns the sorted round-trip times if there are fewer than the distribution has values.
// Otherwise, the distribution would contain the same time repeatedly.
func shortDistribution(distribution []float64, pings []sampler.Ping) []float64 {
	var roundTripTimes []float64
	for _, ping := range pings {
		if ping.Outcome == sampler.OutcomeAnswered {
			roundTripTimes = append(roundTripTimes, milliseconds(ping.RoundTripTime))
		}
	}
	if len(roundTripTimes) >= len(distribution) {
		return distribution
	}
	slices.Sort(roundTripTimes)
	return roundTripTimes
}
