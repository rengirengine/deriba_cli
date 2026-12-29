package analysis

// This file detects routers that lose pings permanently. Many routers respond to pings with low priority,
// although they forward all other packets.

import (
	"slices"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
)

const (
	// harmlessLossSeconds is the length of the period before a problem that is examined. Packet loss of the
	// router in this period is harmless if the internet targets responded.
	harmlessLossSeconds = 5 * 60
	// shortestSilenceAnswers is the number of consecutive responses that such a router must miss before its
	// silence is no longer attributed to chance.
	shortestSilenceAnswers = 5
)

// harmlessLoss returns the packet loss of a target in the local network immediately before unixSeconds, in
// percent. It returns 0 if the loss is low. It also returns 0 if an internet target lost pings, because both
// losses may have the same cause.
func (connection *connection) harmlessLoss(near outage.Target, unixSeconds float64) float64 {
	before := outage.Periods{{StartUnixSeconds: unixSeconds - harmlessLossSeconds, EndUnixSeconds: unixSeconds}}
	losesPings := func(target outage.Target) bool {
		// A loss of 100% does not count, because the target may no longer exist.
		measurements := target.Measure(before)
		return diagnosis.LosesPings(measurements.LossPercent, measurements.LostPings) && measurements.LossPercent < 100
	}
	if !losesPings(near) || slices.ContainsFunc(connection.internet, losesPings) {
		return 0
	}
	return near.Measure(before).LossPercent
}

// isUsualSilence returns true if a silence of the router may be chance, because the router lost many pings
// even before the problem.
func (connection *connection) isUsualSilence(silence outage.Period, problemStartUnixSeconds float64) bool {
	for _, target := range connection.router {
		harmlessLossPercent := connection.harmlessLoss(target, problemStartUnixSeconds)
		usualAnswers := silence.Seconds() / target.LongestInterval(silence) * (1 - harmlessLossPercent/100)
		if harmlessLossPercent > 0 && usualAnswers < shortestSilenceAnswers {
			return true
		}
	}
	return false
}
