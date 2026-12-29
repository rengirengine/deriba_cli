package linkload

import (
	"math"
	"testing"
)

const busyRate = 1e6

// minuteOf returns a minute with 60 pings. The rates are in Mbit/s.
func minuteOf(medianMilliseconds float64, lostPings int, received float64, sent float64) Minute {
	return Minute{
		MeasuredSeconds:       60,
		LostPings:             lostPings,
		LossPercent:           100 * float64(lostPings) / 60,
		MedianMilliseconds:    medianMilliseconds,
		ReceivedBitsPerSecond: received * 1e6,
		SentBitsPerSecond:     sent * 1e6,
	}
}

func TestTheStateOfTheLink(t *testing.T) {
	cases := []struct {
		received float64
		sent     float64
		want     state
	}{
		{0, 0, idle},
		{0.999, 0.999, idle},
		{1, 0, receiving},
		{0, 1, sending},
		// The acknowledgments of a fast download can exceed the busy rate.
		{100, 2, receiving},
		{0.5, 20, sending},
		{3, 3, receiving},
		{math.NaN(), 5, unknown},
		{5, math.NaN(), unknown},
	}
	for _, testCase := range cases {
		got := minuteOf(10, 0, testCase.received, testCase.sent).stateOf(busyRate)
		if got != testCase.want {
			t.Errorf("the state with %v and %v Mbit/s is %s, want %s", testCase.received, testCase.sent, got, testCase.want)
		}
	}
}

func TestCompareGroupsTheMinutesByTheStateOfTheLink(t *testing.T) {
	unknown := math.NaN()
	minutes := []Minute{
		minuteOf(10, 0, 0.1, 0.1), minuteOf(12, 0, 0.2, 0.1), minuteOf(11, 0, 0, 0), minuteOf(13, 0, 0.5, 0.2),
		minuteOf(14, 0, 40, 1), minuteOf(12, 0, 50, 1.5), minuteOf(13, 0, 30, 0.5),
		// All pings in the last minute of the upload were lost. This minute counts for the loss but does not have a
		// median.
		minuteOf(80, 6, 0.3, 8), minuteOf(95, 12, 0.2, 9), minuteOf(unknown, 60, 0.2, 9),
		minuteOf(11, 0, unknown, unknown),
		// A minute without pings
		{LossPercent: unknown, MedianMilliseconds: unknown},
	}
	comparison := Compare(minutes, busyRate)
	want := Comparison{
		Idle:      Summary{Minutes: 4, MedianMilliseconds: 11.5},
		Receiving: Summary{Minutes: 3, MedianMilliseconds: 13},
		Sending: Summary{
			Minutes:            3,
			MedianMilliseconds: 87.5,
			LossPercent:        comparison.Sending.LossPercent,
			lostPings:          78,
		},
		MinutesWithoutLink: 1,
		ReceivingEffect:    EffectNone,
		SendingEffect:      EffectSlowerAndMoreLoss,
	}
	if comparison != want || math.Abs(comparison.Sending.LossPercent-43.333) > 0.001 {
		t.Errorf("the comparison is %+v, want %+v with a loss of 43.333 %%", comparison, want)
	}
	// With a higher rate, more minutes are idle.
	comparison = Compare(minutes, 20*busyRate)
	if comparison.Idle.Minutes != 7 || comparison.Receiving.Minutes != 3 || comparison.Sending.Minutes != 0 {
		t.Errorf("the comparison with a busy rate of 20 Mbit/s is %+v", comparison)
	}
}

func TestTheLossOfAMinuteCountsByItsMeasuredTime(t *testing.T) {
	// The computer was awake for two seconds, and one of two pings was lost.
	shortMinute := Minute{
		MeasuredSeconds:    2,
		LostPings:          1,
		LossPercent:        50,
		MedianMilliseconds: 10,
	}
	comparison := Compare([]Minute{shortMinute, minuteOf(10, 0, 0, 0)}, busyRate)
	if want := 100 * 1.0 / 62; math.Abs(comparison.Idle.LossPercent-want) > 1e-9 {
		t.Errorf("the loss is %v %%, want %v %%", comparison.Idle.LossPercent, want)
	}
}

func TestCompareWithoutTheTrafficOfTheLink(t *testing.T) {
	unknown := math.NaN()
	comparison := Compare([]Minute{minuteOf(10, 0, unknown, unknown), minuteOf(11, 0, unknown, unknown)}, busyRate)
	if comparison.MinutesWithoutLink != 2 || comparison.Idle.Minutes != 0 || !math.IsNaN(comparison.Idle.MedianMilliseconds) ||
		!math.IsNaN(comparison.Idle.LossPercent) || comparison.SendingEffect != EffectUnknown || comparison.ReceivingEffect != EffectUnknown {
		t.Errorf("the comparison is %+v", comparison)
	}
}

func TestTheEffectOfABusyLink(t *testing.T) {
	summary := func(minutes int, medianMilliseconds float64, lossPercent float64, lostPings int) Summary {
		return Summary{
			Minutes:            minutes,
			MedianMilliseconds: medianMilliseconds,
			LossPercent:        lossPercent,
			lostPings:          lostPings,
		}
	}
	usual := summary(50, 20, 0.5, 15)
	cases := []struct {
		name string
		idle Summary
		busy Summary
		want Effect
	}{
		{"the same", usual, summary(10, 22, 0.5, 3), EffectNone},
		{"slower", usual, summary(10, 30, 0.5, 3), EffectSlower},
		{"more loss", usual, summary(10, 21, 2.5, 15), EffectMoreLoss},
		{"both", usual, summary(10, 200, 30, 180), EffectSlowerAndMoreLoss},
		{"too few busy minutes", usual, summary(2, 200, 30, 36), EffectUnknown},
		{"too few idle minutes", summary(2, 20, 0, 0), summary(10, 200, 30, 180), EffectUnknown},
		{"3 ms instead of 1 ms in a fast local network", summary(50, 1, 0, 0), summary(10, 3, 0, 0), EffectNone},
		{"less than 1.5 times the idle median", usual, summary(10, 29.9, 0.5, 3), EffectNone},
		{"two lost requests of a web page", summary(50, 80, 0, 0), summary(10, 80, 20, 2), EffectNone},
		{"three lost requests of a web page", summary(50, 80, 0, 0), summary(10, 80, 30, 3), EffectMoreLoss},
		{"each ping is lost under load", usual, summary(10, math.NaN(), 100, 600), EffectMoreLoss},
		{"the idle link is not responding either", summary(50, math.NaN(), 100, 3000), summary(10, 40, 100, 600), EffectNone},
	}
	for _, testCase := range cases {
		got := effectOf(testCase.idle, testCase.busy)
		if got != testCase.want {
			t.Errorf("%s: the effect is %s, want %s", testCase.name, got, testCase.want)
		}
	}
}

func TestTheEffectOfALoadTest(t *testing.T) {
	cases := []struct {
		idleMilliseconds   float64
		loadedMilliseconds float64
		want               Effect
	}{
		{20, 40, EffectNone},
		{20, 69.9, EffectNone},
		{20, 70, EffectSlower},
		{60, 119, EffectNone},
		{60, 120, EffectSlower},
		{60, 30, EffectNone},
		{math.NaN(), 120, EffectUnknown},
		{20, math.NaN(), EffectUnknown},
		{0, 120, EffectUnknown},
	}
	for _, testCase := range cases {
		got := EffectOfTest(testCase.idleMilliseconds, testCase.loadedMilliseconds)
		if got != testCase.want {
			t.Errorf("the effect of %v ms instead of %v ms is %s, want %s", testCase.loadedMilliseconds, testCase.idleMilliseconds, got, testCase.want)
		}
	}
}
