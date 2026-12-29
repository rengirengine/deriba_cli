// Package live calculates the output of `deriba live` while the pings are running. A Series contains the
// pings to a host or to a router on the route to it. It returns the rows of the graph and a summary of all
// pings.
package live

import (
	"math"
	"slices"
	"time"

	"deriba/internal/record"
	"deriba/internal/sampler"
)

// rememberedAnswerCount limits the responses that are kept for the median and the jitter, so that the memory
// usage remains constant during long measurements.
const rememberedAnswerCount = 3600

// Series contains the pings to one host or router. Results can arrive in a different order than the pings
// were sent.
type Series struct {
	interval time.Duration
	// rows contains the rows that TakeRows has not returned yet.
	rows []*pendingRow
	// hasEnded is true after the last ping was sent.
	hasEnded bool

	// These fields include only pings with a result.
	answeredPings int
	lostPings     int
	unsentPings   int
	fastest       time.Duration
	slowest       time.Duration
	// latestAnswers contains the latest answered pings, ordered by send time.
	latestAnswers []sampler.Ping
	// latestPing is the latest ping with a result. It excludes discarded pings unless they were blocked.
	latestPing sampler.Ping
	address    string
}

// Summary describes all pings of a series except discarded ones. Unknown times are NaN.
type Summary struct {
	// Sent includes the waiting pings. Lost is the number of sent pings without a response.
	Sent int
	Lost int
	// NotSent is the number of pings that the computer could not send.
	NotSent int
	// Waiting is the number of pings without a result.
	Waiting int
	// LastMilliseconds is the round-trip time of the latest ping with a result. It is NaN if that ping was not
	// answered.
	LastMilliseconds float64
	// MedianMilliseconds and JitterMilliseconds include only the latest rememberedAnswerCount responses (see
	// record.Statistics).
	MedianMilliseconds  float64
	FastestMilliseconds float64
	SlowestMilliseconds float64
	JitterMilliseconds  float64
}

// LossPercent returns the percentage of lost and unsent pings among the pings with a result. It returns NaN
// if there are none.
func (summary Summary) LossPercent() float64 {
	endedPings := summary.Sent + summary.NotSent - summary.Waiting
	if endedPings == 0 {
		return math.NaN()
	}
	return 100 * float64(summary.Lost+summary.NotSent) / float64(endedPings)
}

// NewSeries returns an empty series. interval is the planned time between two pings that are added with
// PingSent.
func NewSeries(interval time.Duration) *Series {
	return &Series{interval: interval}
}

// PingSent adds a ping that is waiting for its result.
func (series *Series) PingSent(sentAt time.Time) {
	row := series.rowAt(sentAt, series.interval)
	row.pingCount++
	row.waitingPings = append(row.waitingPings, sentAt)
}

// PingEnded adds the result of a ping. PingSent is not called before for pings that could not be sent, and
// for series that contain only results.
func (series *Series) PingEnded(ping sampler.Ping) {
	row := series.endWait(ping)
	row.endedPings = append(row.endedPings, ping)
	switch ping.Outcome {
	case sampler.OutcomeAnswered:
		series.addAnswer(ping)
	case sampler.OutcomeLost:
		series.lostPings++
	case sampler.OutcomeNotSent:
		series.unsentPings++
	}
	if ping.Address != "" {
		series.address = ping.Address
	}
	wasInterrupted := ping.Outcome == sampler.OutcomeDiscarded && ping.Reason != sampler.ReasonBlocked
	if !wasInterrupted && !ping.SentAt.Before(series.latestPing.SentAt) {
		series.latestPing = ping
	}
}

func (series *Series) addAnswer(ping sampler.Ping) {
	if series.answeredPings == 0 {
		series.fastest = ping.RoundTripTime
	}
	series.fastest = min(series.fastest, ping.RoundTripTime)
	series.slowest = max(series.slowest, ping.RoundTripTime)
	series.answeredPings++
	index := len(series.latestAnswers)
	for index > 0 && series.latestAnswers[index-1].SentAt.After(ping.SentAt) {
		index--
	}
	series.latestAnswers = slices.Insert(series.latestAnswers, index, ping)
	if len(series.latestAnswers) > rememberedAnswerCount {
		series.latestAnswers = series.latestAnswers[1:]
	}
}

// ClockSetBack adjusts the times of the stored pings after the clock was set back by this duration.
// Otherwise, they would be later than those of new pings.
func (series *Series) ClockSetBack(by time.Duration) {
	series.latestPing.SentAt = series.latestPing.SentAt.Add(-by)
	for index := range series.latestAnswers {
		series.latestAnswers[index].SentAt = series.latestAnswers[index].SentAt.Add(-by)
	}
}

// DiscardPingsBefore removes the waiting pings that were sent before moment. No results will arrive for them.
func (series *Series) DiscardPingsBefore(moment time.Time) {
	for _, row := range series.rows {
		row.waitingPings = slices.DeleteFunc(row.waitingPings, func(sentAt time.Time) bool {
			return sentAt.Before(moment)
		})
	}
}

// End allows TakeRows to return the last row even if it is not full.
func (series *Series) End() {
	series.hasEnded = true
}

// Address returns the latest address that was pinged or that responded, or an empty string if it is unknown.
func (series *Series) Address() string {
	return series.address
}

// Message returns the error message of the latest ping. It is empty if the ping was answered or timed out.
func (series *Series) Message() string {
	return series.latestPing.Message
}

func (series *Series) Summary() Summary {
	waitingPings := 0
	for _, row := range series.rows {
		waitingPings += len(row.waitingPings)
	}
	latest := record.NewStatistics(series.latestAnswers)
	summary := Summary{
		Sent:                series.answeredPings + series.lostPings + waitingPings,
		Lost:                series.lostPings,
		NotSent:             series.unsentPings,
		Waiting:             waitingPings,
		LastMilliseconds:    math.NaN(),
		MedianMilliseconds:  latest.MedianMilliseconds,
		FastestMilliseconds: math.NaN(),
		SlowestMilliseconds: math.NaN(),
		JitterMilliseconds:  latest.JitterMilliseconds,
	}
	if series.latestPing.Outcome == sampler.OutcomeAnswered {
		summary.LastMilliseconds = milliseconds(series.latestPing.RoundTripTime)
	}
	if series.answeredPings > 0 {
		summary.FastestMilliseconds = milliseconds(series.fastest)
		summary.SlowestMilliseconds = milliseconds(series.slowest)
	}
	return summary
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}
