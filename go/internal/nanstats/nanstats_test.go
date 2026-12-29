package nanstats

import (
	"math"
	"testing"
)

func TestEmptyInputAndAllNaN(t *testing.T) {
	allNaN := make([]float64, 37)
	for i := range allNaN {
		allNaN[i] = math.NaN()
	}
	for _, values := range [][]float64{nil, {}, {math.NaN()}, allNaN} {
		s := Summarize(values)
		if s.CountOfNumbers != 0 || s.sum != 0 || !math.IsInf(s.Minimum, 1) || !math.IsInf(s.Maximum, -1) {
			t.Fatalf("Summarize(%d values) = %+v, want the empty summary", len(values), s)
		}
		if !math.IsNaN(s.Mean()) {
			t.Fatal("the mean of nothing must be NaN")
		}
	}
}

func TestKnownValues(t *testing.T) {
	// These are round-trip times in seconds with two lost pings.
	values := []float64{0.010, math.NaN(), 0.012, 0.011, math.NaN(), 0.013, 0.009, 0.011, 0.010}
	s := Summarize(values)
	if s.CountOfNumbers != 7 || s.Minimum != 0.009 || s.Maximum != 0.013 {
		t.Fatalf("got %+v", s)
	}
	if math.Abs(s.Mean()-0.076/7) > 1e-15 {
		t.Fatalf("Mean %v", s.Mean())
	}
}

func TestInfinitiesAreNumbersNotGaps(t *testing.T) {
	s := Summarize([]float64{1, math.Inf(1), 2, math.NaN(), 3, 4, 5, 6, 7})
	if s.CountOfNumbers != 8 || !math.IsInf(s.Maximum, 1) || s.Minimum != 1 || !math.IsInf(s.sum, 1) {
		t.Fatalf("+Inf: %+v", s)
	}
	s = Summarize([]float64{math.Inf(-1), 1, math.Inf(1), 2, 3, 4, 5, 6, 7, 8, 9})
	if s.CountOfNumbers != 11 || !math.IsInf(s.Minimum, -1) || !math.IsInf(s.Maximum, 1) || !math.IsNaN(s.sum) {
		t.Fatalf("-Inf and +Inf: %+v (Sum must be NaN because Inf + -Inf is undefined)", s)
	}
}

func TestMedian(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		values []float64
		want   float64
	}{
		{[]float64{3, 1, 2}, 2},
		{[]float64{4, 1, 3, 2}, 2.5},
		{[]float64{nan, 7, nan}, 7},
		{[]float64{5, nan, 1}, 3},
	}
	for _, testCase := range cases {
		if got := Median(testCase.values); got != testCase.want {
			t.Errorf("Median(%v) = %v, want %v", testCase.values, got, testCase.want)
		}
	}
	for _, values := range [][]float64{nil, {}, {nan, nan}} {
		if got := Median(values); !math.IsNaN(got) {
			t.Errorf("Median(%v) = %v, want NaN", values, got)
		}
	}
	// Median must not sort the slice of the caller.
	values := []float64{3, 1, 2}
	Median(values)
	if values[0] != 3 || values[1] != 1 || values[2] != 2 {
		t.Errorf("Median changed its argument to %v", values)
	}
}
