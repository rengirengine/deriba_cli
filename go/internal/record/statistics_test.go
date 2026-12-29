package record

import (
	"math"
	"slices"
	"testing"
	"time"

	"deriba/internal/sampler"
)

func answeredAfter(roundTripTimesMilliseconds ...int) series {
	var collected series
	for _, roundTripTime := range roundTripTimesMilliseconds {
		collected.add(sampler.Ping{
			Outcome:       sampler.OutcomeAnswered,
			RoundTripTime: time.Duration(roundTripTime) * time.Millisecond,
			Interval:      time.Second,
			Address:       "192.0.2.1",
		})
	}
	return collected
}

func TestStatisticsOfTheRoundTripTimes(t *testing.T) {
	collected := answeredAfter(40, 10, 30, 20)
	statistics := collected.statistics()
	if statistics.MedianMilliseconds != 30 || statistics.FastestMilliseconds != 10 || statistics.SlowestMilliseconds != 40 {
		t.Errorf("statistics %+v: want the median 30, which is the upper one of the two in the middle, between 10 and 40", statistics)
	}
	// The differences are 30, 20 and 10.
	if statistics.JitterMilliseconds != 20 {
		t.Errorf("jitter %v, want 20", statistics.JitterMilliseconds)
	}
	wantAt := map[int]float64{0: 10, 4: 10, 5: 20, 10: 30, 14: 30, 15: 40, 19: 40}
	for index, want := range wantAt {
		if got := statistics.DistributionMilliseconds[index]; got != want {
			t.Errorf("value %d of the distribution is %v, want %v", index, got, want)
		}
	}
}

func TestTheDistributionContainsTheMiddleOfEachTwentieth(t *testing.T) {
	var roundTripTimes []int
	for roundTripTime := range 60 {
		roundTripTimes = append(roundTripTimes, roundTripTime)
	}
	collected := answeredAfter(roundTripTimes...)
	distribution := collected.statistics().DistributionMilliseconds
	for index, value := range distribution {
		if want := float64(3*index + 1); value != want {
			t.Errorf("value %d of the distribution is %v, want %v", index, value, want)
		}
	}
}

func TestStatisticsWithoutAnAnswerAreUnknown(t *testing.T) {
	var collected series
	statistics := collected.statistics()
	for name, value := range map[string]float64{
		"loss":    statistics.LossPercent,
		"median":  statistics.MedianMilliseconds,
		"fastest": statistics.FastestMilliseconds,
		"slowest": statistics.SlowestMilliseconds,
		"jitter":  statistics.JitterMilliseconds,
	} {
		if !math.IsNaN(value) {
			t.Errorf("the %s of a minute without pings is %v, want NaN", name, value)
		}
	}
	if statistics.DistributionMilliseconds != nil {
		t.Errorf("distribution %v, want none", statistics.DistributionMilliseconds)
	}
}

func TestTheLossFollowsTheTimeThatThePingsStandFor(t *testing.T) {
	// The computer was on battery for a part of the minute, so the lost ping represents five seconds.
	collected := answeredAfter(10, 10, 10, 10, 10)
	collected.add(sampler.Ping{Outcome: sampler.OutcomeLost, Reason: sampler.ReasonNoAnswer, Interval: 5 * time.Second})
	statistics := collected.statistics()
	if statistics.MeasuredSeconds != 10 || statistics.LossPercent != 50 {
		t.Errorf("statistics %+v: want 50 percent of 10 seconds", statistics)
	}
}

func TestTheMostFrequentReasonAndAddressWin(t *testing.T) {
	var pings []sampler.Ping
	reasons := []sampler.Reason{sampler.ReasonNoRoute, sampler.ReasonRefused, sampler.ReasonRefused, sampler.ReasonNoAnswer}
	for _, reason := range reasons {
		pings = append(pings, sampler.Ping{Outcome: sampler.OutcomeLost, Reason: reason, Message: "message of " + string(reason)})
	}
	for _, address := range []string{"192.0.2.9", "192.0.2.2", "192.0.2.2", "192.0.2.9", "192.0.2.5"} {
		pings = append(pings, sampler.Ping{Outcome: sampler.OutcomeAnswered, Address: address})
	}
	statistics := NewStatistics(pings)
	if statistics.Reason != sampler.ReasonRefused || statistics.Message != "message of refused" {
		t.Errorf("reason %q with the message %q, want refused", statistics.Reason, statistics.Message)
	}
	wantAddresses := []string{"192.0.2.2", "192.0.2.9", "192.0.2.5"}
	if addresses := AnsweringAddresses(pings); !slices.Equal(addresses, wantAddresses) {
		t.Errorf("addresses %v, want %v", addresses, wantAddresses)
	}
}
