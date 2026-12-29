package alertpattern

import (
	"math"
	"reflect"
	"testing"
	"time"
)

var minutesStart = time.Date(2026, time.March, 2, 7, 30, 0, 0, time.UTC)

func measuredMinute(number int, lost int, medianMilliseconds float64) Minute {
	return Minute{
		StartedAt:          minutesStart.Add(time.Duration(number) * time.Minute),
		Sent:               60,
		Lost:               lost,
		LossPercent:        float64(lost) / 60 * 100,
		MedianMilliseconds: medianMilliseconds,
	}
}

// describeValues replaces NaN, which does not equal itself.
func describeValues(values []float64) []any {
	described := []any{}
	for _, value := range values {
		if math.IsNaN(value) {
			described = append(described, "unknown")
		} else {
			described = append(described, value)
		}
	}
	return described
}

func TestTheValuesOfAMinute(t *testing.T) {
	unknown := math.NaN()
	for _, test := range []struct {
		what       string
		minute     Minute
		wantLoss   any
		wantMedian any
	}{
		{"half of the pings are lost", measuredMinute(0, 30, 12), 50.0, 12.0},
		{"one ping is lost", measuredMinute(0, 1, 12), 0.0, 12.0},
		{"two pings are lost", Minute{Sent: 40, Lost: 2, LossPercent: 5, MedianMilliseconds: 12}, 5.0, 12.0},
		{"one ping could not be sent", Minute{Sent: 5, NotSent: 1, LossPercent: 17, MedianMilliseconds: 12}, 0.0, 12.0},
		{"one ping is lost and one could not be sent", Minute{Sent: 5, Lost: 1, NotSent: 1, LossPercent: 33, MedianMilliseconds: 12}, 33.0, 12.0},
		{"the only ping is lost", Minute{Sent: 1, Lost: 1, LossPercent: 100, MedianMilliseconds: unknown}, 100.0, "unknown"},
		{"the only ping could not be sent", Minute{NotSent: 1, LossPercent: 100, MedianMilliseconds: unknown}, 100.0, "unknown"},
		{"nothing was measured", Minute{LossPercent: unknown, MedianMilliseconds: unknown}, "unknown", "unknown"},
	} {
		minutes := []Minute{test.minute}
		loss := HistoryOfMinutes(KindPacketLossPercent, minutes, false)
		if got := describeValues(loss.Values); !reflect.DeepEqual(got, []any{test.wantLoss}) {
			t.Errorf("%s: got the loss %v, want %v", test.what, got, test.wantLoss)
		}
		median := HistoryOfMinutes(KindMedianRoundTripTimeMilliseconds, minutes, false)
		if got := describeValues(median.Values); !reflect.DeepEqual(got, []any{test.wantMedian}) {
			t.Errorf("%s: got the median %v, want %v", test.what, got, test.wantMedian)
		}
	}
}

func TestOnlyTheMinutesAfterTheLastGapCount(t *testing.T) {
	for _, test := range []struct {
		what               string
		numbers            []int
		completeSinceStart bool
		wantValues         []any
		wantComplete       bool
	}{
		{"consecutive minutes", []int{0, 1, 2}, false, []any{0.0, 1.0, 2.0}, false},
		{"all minutes since the start", []int{0, 1, 2}, true, []any{0.0, 1.0, 2.0}, true},
		{"a sleep of a minute", []int{0, 1, 3, 4}, true, []any{3.0, 4.0}, false},
		{"two sleeps", []int{0, 2, 3, 7}, true, []any{7.0}, false},
		{"a clock that was set back", []int{5, 6, 3, 4}, true, []any{3.0, 4.0}, false},
		{"the same minute twice", []int{5, 5}, true, []any{5.0}, false},
		{"the first minute", []int{8}, true, []any{8.0}, true},
		{"without a minute", nil, true, []any{}, true},
	} {
		var minutes []Minute
		for _, number := range test.numbers {
			minutes = append(minutes, measuredMinute(number, 0, float64(number)))
		}
		history := HistoryOfMinutes(KindMedianRoundTripTimeMilliseconds, minutes, test.completeSinceStart)
		if got := describeValues(history.Values); !reflect.DeepEqual(got, test.wantValues) {
			t.Errorf("%s: got the values %v, want %v", test.what, got, test.wantValues)
		}
		if history.CompleteSinceStart != test.wantComplete {
			t.Errorf("%s: got %+v, want a history that is complete since the start: %t", test.what, history, test.wantComplete)
		}
	}
}
