package main

import (
	"testing"

	"deriba/internal/record"
)

// The tables display one decimal. A small loss must not appear as 0.0, and a single answer must not appear as
// a complete loss.
func TestASmallLossIsVisibleInTheTables(t *testing.T) {
	for want, lossPercent := range map[string]float64{"0.0": 0, "<0.1": 0.04, "12.3": 12.34, ">99.9": 99.97, "100.0": 100} {
		if got := percentOrDash(&lossPercent); got != want {
			t.Errorf("the loss %g is %q, want %q", lossPercent, got, want)
		}
	}
	// The loss in a document has three decimals. The number of lost pings is more precise.
	loss := 0.0
	statistics := record.StatisticsDocument{Sent: 500_000, Lost: 1, LossPercent: &loss}
	if got := statisticsCells(statistics)[1]; got != "<0.1" {
		t.Errorf("one lost ping among 500,000 is a loss of %q, want <0.1", got)
	}
}
