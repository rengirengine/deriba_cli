package outage

import (
	"slices"
	"testing"
)

func TestPeriods(t *testing.T) {
	joined := NewPeriods(Period{50, 60}, Period{10, 20}, Period{20, 25}, Period{12, 15}, Period{70, 70}, Period{58, 65})
	if want := (Periods{{10, 25}, {50, 65}}); !slices.Equal(joined, want) {
		t.Fatalf("NewPeriods = %v, want %v", joined, want)
	}
	if got := joined.Seconds(); got != 30 {
		t.Errorf("Seconds = %v, want 30", got)
	}
	others := Periods{{0, 12}, {15, 18}, {20, 55}, {65, 90}}
	if got, want := joined.Intersect(others), (Periods{{10, 12}, {15, 18}, {20, 25}, {50, 55}}); !slices.Equal(got, want) {
		t.Errorf("Intersect = %v, want %v", got, want)
	}
	if got, want := joined.Subtract(others), (Periods{{12, 15}, {18, 20}, {55, 65}}); !slices.Equal(got, want) {
		t.Errorf("Subtract = %v, want %v", got, want)
	}
	if got := joined.Subtract(nil); !slices.Equal(got, joined) {
		t.Errorf("Subtract without other periods = %v, want %v", got, joined)
	}
	if got, want := joined.Within(Period{24, 52}), (Periods{{24, 25}, {50, 52}}); !slices.Equal(got, want) {
		t.Errorf("Within = %v, want %v", got, want)
	}
	// A period includes its start, but not its end.
	if got, want := Overlapping(joined, Period{25, 51}), []Period{{50, 65}}; !slices.Equal(got, want) {
		t.Errorf("Overlapping = %v, want %v", got, want)
	}
}
