package record

import (
	"math"
	"testing"
)

func TestDistinctLossPercent(t *testing.T) {
	for _, c := range []struct {
		lossPercent float64
		pingCount   int
		lostCount   int
		want        float64
	}{
		{lossPercent: 0, pingCount: 500_000, lostCount: 0, want: 0},
		{lossPercent: 0, pingCount: 500_000, lostCount: 1, want: 0.001},
		{lossPercent: 12.5, pingCount: 8, lostCount: 1, want: 12.5},
		{lossPercent: 100, pingCount: 500_000, lostCount: 499_999, want: 99.999},
		{lossPercent: 100, pingCount: 500_000, lostCount: 500_000, want: 100},
	} {
		if got := DistinctLossPercent(c.lossPercent, c.pingCount, c.lostCount); got != c.want {
			t.Errorf("DistinctLossPercent(%v, %d, %d) = %v, want %v", c.lossPercent, c.pingCount, c.lostCount, got, c.want)
		}
	}
	if got := DistinctLossPercent(math.NaN(), 0, 0); !math.IsNaN(got) {
		t.Errorf("DistinctLossPercent() without a ping = %v, want NaN", got)
	}
}
