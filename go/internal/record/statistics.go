package record

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"deriba/internal/sampler"
)

// Statistics summarizes the pings to one target, or to one router on its route, within a period such as a
// minute.
type Statistics struct {
	// Sent is the number of pings that left the computer.
	Sent int
	// Lost is the number of sent pings without a response.
	Lost int
	// NotSent is the number of pings that could not leave the computer. They are not part of Sent and Lost, but
	// LossPercent includes them.
	NotSent int
	// MeasuredSeconds is the sum of the intervals of the pings.
	MeasuredSeconds float64
	// LossPercent is the lost share of MeasuredSeconds, so each ping is weighted by its interval. It is NaN
	// without pings.
	LossPercent float64
	// Reason is the most frequent reason of the lost pings, and Message is the latest message with that reason.
	// Reason is ReasonBlocked if the computer blocked all pings.
	Reason  sampler.Reason
	Message string
	// The round-trip times are NaN if no ping was answered.
	MedianMilliseconds  float64
	FastestMilliseconds float64
	SlowestMilliseconds float64
	// JitterMilliseconds is the mean difference between consecutive round-trip times. It is NaN for fewer than
	// two responses.
	JitterMilliseconds float64
	// DistributionMilliseconds contains the median of each twentieth of the sorted round-trip times. It is nil
	// if no ping was answered.
	DistributionMilliseconds []float64
}

// DistributionLength is the number of values in DistributionMilliseconds.
const DistributionLength = 20

// NewStatistics expects the pings of one series in the order in which they were sent. Discarded pings do not
// count.
func NewStatistics(pings []sampler.Ping) Statistics {
	return collect(pings).statistics()
}

// AnsweringAddresses returns the addresses that responded to the pings of one series, sorted by descending
// frequency and then alphabetically.
func AnsweringAddresses(pings []sampler.Ping) []string {
	return collect(pings).addresses()
}

func collect(pings []sampler.Ping) *series {
	var collected series
	for _, ping := range pings {
		collected.add(ping)
	}
	return &collected
}

type series struct {
	Sent         int           `json:"sent"`
	Lost         int           `json:"lost"`
	NotSent      int           `json:"not_sent"`
	MeasuredTime time.Duration `json:"measured_nanoseconds"`
	LostTime     time.Duration `json:"lost_nanoseconds"`
	// RoundTripTimes is in the order in which the pings were sent.
	RoundTripTimes []time.Duration `json:"round_trip_times_nanoseconds"`
	Failures       failureCounter  `json:"failures"`
	Blocked        failureCounter  `json:"blocked"`
	// LatestAddress is the address of the latest ping that has one.
	LatestAddress string         `json:"latest_address"`
	AnswersFrom   map[string]int `json:"answers_from"`
}

// add counts a ping. Discarded pings do not count, but the reason of blocked pings is stored.
func (series *series) add(ping sampler.Ping) {
	if ping.Address != "" {
		series.LatestAddress = ping.Address
	}
	switch ping.Outcome {
	case sampler.OutcomeDiscarded:
		if ping.Reason == sampler.ReasonBlocked {
			series.Blocked.add(ping)
		}
		return
	case sampler.OutcomeAnswered:
		series.Sent++
		series.RoundTripTimes = append(series.RoundTripTimes, ping.RoundTripTime)
		if series.AnswersFrom == nil {
			series.AnswersFrom = map[string]int{}
		}
		series.AnswersFrom[ping.Address]++
	case sampler.OutcomeLost:
		series.Sent++
		series.Lost++
	case sampler.OutcomeNotSent:
		series.NotSent++
	}
	series.MeasuredTime += ping.Interval
	if ping.Outcome != sampler.OutcomeAnswered {
		series.LostTime += ping.Interval
		series.Failures.add(ping)
	}
}

func (series *series) statistics() Statistics {
	statistics := Statistics{
		Sent:                series.Sent,
		Lost:                series.Lost,
		NotSent:             series.NotSent,
		MeasuredSeconds:     series.MeasuredTime.Seconds(),
		LossPercent:         math.NaN(),
		MedianMilliseconds:  math.NaN(),
		FastestMilliseconds: math.NaN(),
		SlowestMilliseconds: math.NaN(),
		JitterMilliseconds:  jitterMilliseconds(series.RoundTripTimes),
	}
	if series.Sent+series.NotSent == 0 {
		statistics.Reason, statistics.Message = series.Blocked.mostFrequent()
	} else {
		statistics.Reason, statistics.Message = series.Failures.mostFrequent()
	}
	if series.MeasuredTime > 0 {
		statistics.LossPercent = 100 * series.LostTime.Seconds() / series.MeasuredTime.Seconds()
	}
	count := len(series.RoundTripTimes)
	if count == 0 {
		return statistics
	}
	sorted := slices.Clone(series.RoundTripTimes)
	slices.Sort(sorted)
	statistics.MedianMilliseconds = milliseconds(sorted[count/2])
	statistics.FastestMilliseconds = milliseconds(sorted[0])
	statistics.SlowestMilliseconds = milliseconds(sorted[count-1])
	for part := range DistributionLength {
		middle := (2*part + 1) * count / (2 * DistributionLength)
		statistics.DistributionMilliseconds = append(statistics.DistributionMilliseconds, milliseconds(sorted[middle]))
	}
	return statistics
}

func jitterMilliseconds(roundTripTimes []time.Duration) float64 {
	if len(roundTripTimes) < 2 {
		return math.NaN()
	}
	var sum time.Duration
	for index := 1; index < len(roundTripTimes); index++ {
		sum += (roundTripTimes[index] - roundTripTimes[index-1]).Abs()
	}
	return milliseconds(sum) / float64(len(roundTripTimes)-1)
}

func (series *series) addresses() []string {
	return slices.SortedFunc(maps.Keys(series.AnswersFrom), func(first string, second string) int {
		return cmp.Or(series.AnswersFrom[second]-series.AnswersFrom[first], strings.Compare(first, second))
	})
}

type failureCounter struct {
	Counts   map[sampler.Reason]int    `json:"counts"`
	Messages map[sampler.Reason]string `json:"messages"`
}

func (counter *failureCounter) add(ping sampler.Ping) {
	if counter.Counts == nil {
		counter.Counts = map[sampler.Reason]int{}
		counter.Messages = map[sampler.Reason]string{}
	}
	counter.Counts[ping.Reason]++
	if ping.Message != "" {
		counter.Messages[ping.Reason] = ping.Message
	}
}

// mostFrequent returns the most frequent reason and its latest message, or empty strings if no ping was lost.
func (counter *failureCounter) mostFrequent() (sampler.Reason, string) {
	reason := MostFrequent(counter.Counts)
	return reason, counter.Messages[reason]
}

// MostFrequent returns the key with the highest count, or the alphabetically first of several such keys. It
// ignores the empty key, which means unknown. The result is empty if there are no other keys.
func MostFrequent[Key ~string, Count int | float64](counts map[Key]Count) Key {
	var mostFrequent Key
	var highest Count
	for key, count := range counts {
		if key != "" && (count > highest || (count == highest && key < mostFrequent)) {
			mostFrequent = key
			highest = count
		}
	}
	return mostFrequent
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}
