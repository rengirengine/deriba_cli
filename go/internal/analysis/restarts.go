package analysis

// This file detects possible restarts of the router. After a restart, routers respond to pings before they
// are connected to the internet. This phase resembles an outage of the provider.

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
)

const (
	// shortestConnectingSeconds and longestConnectingSeconds limit the time that a router needs to connect to
	// the internet after it responds again. A brief Wi-Fi failure ends without this delay.
	shortestConnectingSeconds = 10
	longestConnectingSeconds  = 5 * 60
	// shortestFailureBeforeRestartSeconds is how long the internet targets must have been silent before the
	// router. After this time, the router is not considered the cause.
	shortestFailureBeforeRestartSeconds = 60
)

// restart is a period in which an internet failure may be the consequence of a router restart. It begins with
// the failure and ends longestConnectingSeconds after the router responded again.
type restart struct {
	outage.Period
	// The router did not respond between stoppedAt and returnedAt. If lostNetwork is true, the computer lost its
	// network at stoppedAt and reconnected at returnedAt.
	stoppedAt   float64
	returnedAt  float64
	lostNetwork bool
}

// restarts returns the possible restarts of the router in chronological order. They do not overlap. Each
// silence of the router and each loss of the network is a possible restart, with these exceptions: an
// internet target responded during it or soon after it, the internet targets had failed long before it, or
// the silence is likely chance.
func (connection *connection) restarts(incidents []outage.Incident, deciding []outage.Target) []restart {
	var silences []outage.Period
	for _, incident := range incidents {
		silences = append(silences, incident.SilentTime...)
	}
	silentTime := outage.NewPeriods(silences...)
	_, answeredTime := timesOf(deciding)
	var restarts []restart
	for _, next := range connection.interruptions() {
		behindRouter := connection.timeBehindRouterAt(next.stoppedAt)
		if next.lostNetwork {
			behindRouter = connection.timeBehindRouterAt(next.returnedAt + longestNoticeDelay.Seconds())
		}
		if connection.worksAfterReturn(next, silentTime, answeredTime.Intersect(behindRouter)) || next.worksWithoutRouter(deciding, behindRouter) {
			continue
		}
		next.Period = outage.Period{StartUnixSeconds: next.stoppedAt, EndUnixSeconds: next.returnedAt + longestConnectingSeconds}
		failure, hasFailedBefore := silentTime.At(next.stoppedAt)
		if hasFailedBefore {
			next.StartUnixSeconds = failure.StartUnixSeconds
		}
		last := len(restarts) - 1
		continuesLast := last >= 0 && next.StartUnixSeconds <= restarts[last].EndUnixSeconds
		if continuesLast {
			// The previous restart explains the failure until this time.
			next.StartUnixSeconds = restarts[last].EndUnixSeconds
		}
		failure = outage.Period{StartUnixSeconds: next.StartUnixSeconds, EndUnixSeconds: next.stoppedAt}
		silence := outage.Period{StartUnixSeconds: next.stoppedAt, EndUnixSeconds: next.returnedAt}
		switch {
		case failure.Seconds() >= shortestFailureBeforeRestartSeconds:
			continue
		case !next.lostNetwork && connection.isUsualSilence(silence, failure.StartUnixSeconds):
			continue
		case continuesLast:
			restarts[last].EndUnixSeconds = max(restarts[last].EndUnixSeconds, next.EndUnixSeconds)
			restarts[last].returnedAt = max(restarts[last].returnedAt, next.returnedAt)
			restarts[last].lostNetwork = restarts[last].lostNetwork || next.lostNetwork
		default:
			restarts = append(restarts, next)
		}
	}
	return restarts
}

// interruptions returns the silences of the router and the losses of the network in chronological order. A
// silence that ended because the computer slept or the recorder stopped lasts until the next response of the
// router.
func (connection *connection) interruptions() []restart {
	var interruptions []restart
	for _, silence := range connection.routerSilentTime {
		returnedAt := silence.EndUnixSeconds
		if !connection.routerAnsweredTime.Contains(returnedAt) {
			returnedAt = connection.routerAnsweredTime.StartAfter(returnedAt)
		}
		interruptions = append(interruptions, restart{stoppedAt: silence.StartUnixSeconds, returnedAt: returnedAt})
	}
	for _, loss := range connection.timeWithoutNetwork {
		interruptions = append(interruptions, restart{stoppedAt: loss.StartUnixSeconds, returnedAt: loss.EndUnixSeconds, lostNetwork: true})
	}
	for _, silence := range connection.Records.Silences {
		// Losses of the network are often too short to be recorded as a silence.
		if silence.FollowsNetworkLoss && !connection.hasAnsweredSinceLoss(silence.StartedUnixSeconds) {
			interruptions = append(interruptions, restart{stoppedAt: silence.StartedUnixSeconds, returnedAt: silence.StartedUnixSeconds, lostNetwork: true})
		}
	}
	slices.SortStableFunc(interruptions, func(first restart, second restart) int { return cmp.Compare(first.stoppedAt, second.stoppedAt) })
	return interruptions
}

// hasAnsweredSinceLoss returns true if a target responded between the latest loss of the network and
// unixSeconds. The current silence of such a target does not have FollowsNetworkLoss set. This flag can still
// be set for a website that was not requested in between.
func (connection *connection) hasAnsweredSinceLoss(unixSeconds float64) bool {
	return slices.ContainsFunc(connection.Records.Silences, func(silence *pinglog.SilenceRecord) bool {
		containsMoment := silence.StartedUnixSeconds <= unixSeconds && (silence.EndedUnixSeconds == nil || *silence.EndedUnixSeconds > unixSeconds)
		return containsMoment && !silence.FollowsNetworkLoss && silence.Network.IsConnected
	})
}

// timeWithoutNetwork returns the periods in which targets lost pings because the computer was not connected
// to a network.
func timeWithoutNetwork(targets []outage.Target) outage.Periods {
	var periods []outage.Period
	for _, target := range targets {
		for _, silence := range target.Silences {
			if !silence.HasNetwork {
				periods = append(periods, silence.Period)
			}
		}
	}
	return outage.NewPeriods(periods...)
}

// timesOf returns the periods in which at least one target was silent, and those in which at least one target
// responded.
func timesOf(targets []outage.Target) (outage.Periods, outage.Periods) {
	var silent, answered []outage.Period
	for _, target := range targets {
		silentTime, answeredTime := target.SilentAndAnsweredTime()
		silent = append(silent, silentTime...)
		answered = append(answered, answeredTime...)
	}
	return outage.NewPeriods(silent...), outage.NewPeriods(answered...)
}

// worksAfterReturn returns true if an internet target responded through this router soon after the router
// returned. It returns false if the targets are still silent, because the result is not known yet.
func (connection *connection) worksAfterReturn(restart restart, silentTime outage.Periods, answeredTime outage.Periods) bool {
	if math.IsInf(restart.returnedAt, 1) {
		return false
	}
	failures := outage.Overlapping(silentTime, outage.Period{
		StartUnixSeconds: restart.returnedAt + shortestConnectingSeconds,
		EndUnixSeconds:   restart.returnedAt + longestConnectingSeconds,
	})
	if len(failures) == 0 {
		silence, isSilent := silentTime.At(restart.returnedAt)
		return !isSilent || silence.EndUnixSeconds < connection.window.EndUnixSeconds
	}
	untilFailure := outage.Period{StartUnixSeconds: restart.returnedAt, EndUnixSeconds: failures[0].StartUnixSeconds}
	return len(answeredTime.Within(untilFailure)) > 0
}

// worksWithoutRouter returns true if an internet target responded while the router was silent. Such a router
// ignores pings, or a VPN blocks them.
func (restart restart) worksWithoutRouter(deciding []outage.Target, behindRouter outage.Periods) bool {
	if restart.lostNetwork {
		return false
	}
	silence := outage.Period{StartUnixSeconds: restart.stoppedAt + shortestConnectingSeconds, EndUnixSeconds: restart.returnedAt}
	return slices.ContainsFunc(deciding, func(target outage.Target) bool {
		return slices.ContainsFunc(behindRouter.Within(silence), target.HasAnsweredIn)
	})
}

// restartDuring returns the possible restart that covers more than half of a period. The second result is
// false if there is none.
func restartDuring(restarts []restart, period outage.Period) (restart, bool) {
	for _, restart := range outage.Overlapping(restarts, period) {
		if restart.Within(period).Seconds() > period.Seconds()/2 {
			return restart, true
		}
	}
	return restart{}, false
}

// describeRestart describes the state of a possible restart at untilUnixSeconds.
func (connection *connection) describeRestart(restart restart, untilUnixSeconds float64) string {
	stopped, returned := "The router stopped responding", "The router responded again"
	if restart.lostNetwork {
		stopped, returned = "The computer lost its network", "The computer returned to its network"
	}
	if restart.returnedAt < untilUnixSeconds {
		return fmt.Sprintf("%s at %s. If the router restarted, it requires a few minutes to reconnect to the internet.",
			returned, connection.clockTime(restart.returnedAt))
	}
	return fmt.Sprintf("%s at %s. The problem may have begun in the local network.", stopped, connection.clockTime(restart.stoppedAt))
}

// explainByRestart attributes a problem to a possible restart. If the problem immediately before it was in
// the local network, its location is adopted. Otherwise, the location is unknown.
func (problem *problem) explainByRestart(before []problem, description string) {
	problem.hidePlace(diagnosis.CauseRouterRestart, description, "Wait a few minutes, and restart the router if the problem continues.")
	last := len(before) - 1
	if last >= 0 && before[last].isInLocalNetwork() && before[last].isSoonBefore(*problem) {
		problem.diagnosis.Location = before[last].diagnosis.Location
		problem.diagnosis.Summary = before[last].diagnosis.Summary
	}
}

// deviceRestartDuring describes the restart of another device in the local network, such as a modem, that
// stopped responding together with the internet targets. The second result is false if no such restart covers
// more than half of the problem.
func (connection *connection) deviceRestartDuring(current problem) (string, bool) {
	location := current.diagnosis.Location
	if location != diagnosis.LocationProvider && location != diagnosis.LocationVPNOrProvider {
		return "", false
	}
	aroundStart := outage.Period{
		StartUnixSeconds: current.failingSinceUnixSeconds - shortestFailureBeforeRestartSeconds,
		EndUnixSeconds:   current.failingSinceUnixSeconds + shortestFailureBeforeRestartSeconds,
	}
	for _, target := range connection.targets {
		index := slices.IndexFunc(current.readings, func(reading diagnosis.Reading) bool {
			return reading.TargetIdentifier == target.TargetIdentifier && reading.Layer == diagnosis.LayerLocalNetwork && reading.StoppedWithInternet
		})
		if index < 0 {
			continue
		}
		for _, silence := range outage.Overlapping(target.all.Silences, aroundStart) {
			restart := outage.Period{StartUnixSeconds: silence.StartUnixSeconds, EndUnixSeconds: silence.EndUnixSeconds + longestConnectingSeconds}
			if restart.Within(current.Period).Seconds() > current.Seconds()/2 {
				return fmt.Sprintf("%s stopped responding at about the same time and responded again at %s. "+
					"If this device restarted, it requires a few minutes to reconnect to the internet.",
					target.TargetIdentifier, connection.clockTime(silence.EndUnixSeconds)), true
			}
		}
	}
	return "", false
}
