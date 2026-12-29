package analysis

// This file assigns one location to each period with a connection problem. A long outage is divided into
// parts if its cause changes, for example if the router restarts while the provider is down.

import (
	"fmt"
	"math"
	"slices"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/nanstats"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/textfmt"
)

const (
	// shortestPartSeconds is the minimum length of a part of an outage that receives its own location.
	shortestPartSeconds = 30
	// shortestLossyPartSeconds is this minimum before or after a restart if the outage consists mostly of packet
	// loss. It is longer because packet loss is known only for whole minutes.
	shortestLossyPartSeconds = 2 * 60
	// shortestSecondsAtNetworkChange is the duration from which on an outage is no longer attributed to a
	// simultaneous network change.
	shortestSecondsAtNetworkChange = 60
	// shortestSecondsInNewNetwork is this limit for an ongoing outage. A network that blocks pings looks like an
	// outage until a website has responded. The website is requested once a minute, and the time of its response
	// is known only to the minute.
	shortestSecondsInNewNetwork = 130
	// longerLossFactor specifies how many times longer the minutes with packet loss must last than the silences
	// of all targets before they are used to locate a problem.
	longerLossFactor = 2
)

// problem is an incident, or a part of an incident, with one location.
type problem struct {
	outage.Incident
	// failingSinceUnixSeconds is the start of the failure. For the later parts of an outage, it is earlier than
	// the start of the part.
	failingSinceUnixSeconds float64
	// network is the network of the computer, and link contains the averages of its link.
	network pinglog.NetworkDocument
	link    diagnosis.Link
	// readings contains the measurements of the targets. They cover shownSeconds of the problem.
	readings     []diagnosis.Reading
	shownSeconds float64
	diagnosis    diagnosis.Diagnosis
	// isExplained is true if the location is not derived from the readings, because the computer was not
	// connected, its network changed or a device possibly restarted. The reason is a sentence for the user. It
	// is empty if the computer was not connected.
	isExplained bool
	reason      string
}

// problems returns the connection problems in chronological order. The measurements of the deciding targets
// determine whether the connection was up.
func (connection *connection) problems(deciding []outage.Target) []problem {
	var problems []problem
	failingSince := math.Inf(-1)
	latestEnd := math.Inf(-1)
	incidents := connection.withoutOwnRepairs(outage.Find(deciding))
	restarts := connection.restarts(incidents, deciding)
	for _, incident := range incidents {
		if incident.StartUnixSeconds-latestEnd >= outage.ShortestGapSeconds {
			failingSince = incident.StartUnixSeconds
		}
		latestEnd = incident.EndUnixSeconds
		for _, part := range connection.partsOf(incident, restarts) {
			next := connection.newProblem(part, failingSince)
			problems = append(problems, connection.explain(next, problems, restarts))
		}
	}
	return joinProblems(problems)
}

// partsOf divides an outage at the times at which its location can change: when the router stops or starts
// responding, when it is connected after a restart, and when the network of the computer changes. If the
// outage consists mostly of packet loss, only restarts divide it, because the router is then often silent by
// chance.
func (connection *connection) partsOf(incident outage.Incident, restarts []restart) []outage.Incident {
	if incident.Kind != outage.Outage {
		return []outage.Incident{incident}
	}
	var moments []float64
	if isMostlyLossy(incident) {
		moments = momentsOfRestarts(restarts, incident.Period, shortestLossyPartSeconds)
	} else {
		moments = append(momentsOfRestarts(restarts, incident.Period, shortestPartSeconds), connection.networkChanges...)
		for _, silence := range connection.silencesOfRouter(incident.Period) {
			moments = append(moments, silence.StartUnixSeconds, silence.EndUnixSeconds)
		}
	}
	slices.Sort(moments)
	edges := []float64{incident.StartUnixSeconds}
	for _, moment := range moments {
		isLongBefore := moment-edges[len(edges)-1] >= shortestPartSeconds
		isLongAfter := incident.EndUnixSeconds-moment >= shortestPartSeconds
		if isLongBefore && isLongAfter {
			edges = append(edges, moment)
		}
	}
	edges = append(edges, incident.EndUnixSeconds)
	var parts []outage.Incident
	for index, edge := range edges[1:] {
		part, hasProblem := incident.Within(outage.Period{StartUnixSeconds: edges[index], EndUnixSeconds: edge})
		if hasProblem {
			parts = append(parts, part)
		}
	}
	return parts
}

// momentsOfRestarts returns the start and the end of the restarts in a period. It omits times within
// shortestSeconds of the start or the end of the period.
func momentsOfRestarts(restarts []restart, period outage.Period, shortestSeconds float64) []float64 {
	var moments []float64
	for _, restart := range outage.Overlapping(restarts, period) {
		if restart.StartUnixSeconds-period.StartUnixSeconds >= shortestSeconds {
			moments = append(moments, restart.StartUnixSeconds)
		}
		if period.EndUnixSeconds-restart.EndUnixSeconds >= shortestSeconds {
			moments = append(moments, restart.EndUnixSeconds)
		}
	}
	return moments
}

// silencesOfRouter returns the periods in which the router did not respond, without those that are short or
// usual.
func (connection *connection) silencesOfRouter(period outage.Period) outage.Periods {
	return slices.DeleteFunc(connection.routerSilentTime.Within(period), func(silence outage.Period) bool {
		return silence.Seconds() < shortestPartSeconds || connection.isUsualSilence(silence, period.StartUnixSeconds)
	})
}

// newProblem locates a problem with the measurements of its period.
func (connection *connection) newProblem(incident outage.Incident, failingSinceUnixSeconds float64) problem {
	// The recorder detects a network change with a delay. At the start of the incident, the previous network may
	// still be recorded. Therefore, the network in the middle of the incident is used.
	network := connection.networkAt((incident.StartUnixSeconds + incident.EndUnixSeconds) / 2)
	result := problem{
		Incident:                incident,
		failingSinceUnixSeconds: failingSinceUnixSeconds,
		network:                 network,
		link:                    connection.linkDuring(incident.Period, network),
		shownSeconds:            incident.Seconds(),
	}
	result.link.IsConnected = incident.Kind != outage.NotConnected
	inNetwork := connection.timeIn(network)
	for _, target := range connection.targetsDuring(incident.Period) {
		reading := readingDuring(incident, target, network)
		reading.WasSilentBefore = target.wasSilentBefore(failingSinceUnixSeconds, target.addressDuring(incident.Period), reading.Layer)
		reading.UsualMedianMilliseconds = target.usualMedianBefore(incident.StartUnixSeconds, inNetwork)
		reading.StoppedWithInternet = target.all.FellSilentAt(failingSinceUnixSeconds)
		if reading.Layer != diagnosis.LayerInternet {
			reading.HarmlessLossPercent = connection.harmlessLoss(target.all, failingSinceUnixSeconds)
		}
		result.readings = append(result.readings, reading)
	}
	result.diagnosis = diagnoseIncident(result.readings, result.link)
	return result
}

// explain replaces the location of the problem if the readings are not conclusive. The problems in before are
// in chronological order.
func (connection *connection) explain(current problem, before []problem, restarts []restart) problem {
	change, isAtChange := connection.networkChangeAt(current.Period)
	restart, isInRestart := restartDuring(restarts, current.Period)
	device, isAfterDevice := connection.deviceRestartDuring(current)
	switch {
	case current.Kind == outage.NotConnected:
		current.isExplained = true
	case isAtChange && connection.isTooShortForNetworkChange(current):
		current.hidePlace(diagnosis.CauseNetworkChange, fmt.Sprintf("The computer connected to another network at about the same time (%s).", connection.clockTime(change)),
			"Wait two minutes. If the problem continues, run `deriba diagnose` again.")
	case current.isInLocalNetwork():
	case isInRestart:
		current.explainByRestart(before, connection.describeRestart(restart, current.EndUnixSeconds))
	case isAfterDevice:
		current.hidePlace(diagnosis.CauseDeviceRestart, device, "Wait a few minutes, and restart the modem and the router if the problem continues.")
	}
	return current
}

// isTooShortForNetworkChange returns true if the problem may be a consequence of a simultaneous network
// change. It returns false if the connection had already failed behind the same router for some time.
func (connection *connection) isTooShortForNetworkChange(current problem) bool {
	shortestSeconds := float64(shortestSecondsAtNetworkChange)
	if connection.isOngoing(current.Incident) {
		shortestSeconds = shortestSecondsInNewNetwork
	}
	if current.Kind != outage.Outage || current.Seconds() >= shortestSeconds {
		return false
	}
	change, isAtChange := connection.networkChangeAt(outage.Period{
		StartUnixSeconds: current.failingSinceUnixSeconds,
		EndUnixSeconds:   current.EndUnixSeconds,
	})
	hasFailedBefore := isAtChange && change-current.failingSinceUnixSeconds >= shortestSecondsAtNetworkChange
	return !hasFailedBefore || !hasSameRouter(
		connection.networkAt(current.failingSinceUnixSeconds),
		connection.networkAt(current.EndUnixSeconds+longestNoticeDelay.Seconds()),
	)
}

// hidePlace replaces the diagnosis of a problem that the measurements cannot locate.
func (problem *problem) hidePlace(cause diagnosis.Cause, reason string, advice string) {
	explanation := append(diagnosis.DescribeInternet(problem.readings), reason)
	problem.diagnosis = diagnosis.UnknownPlace(cause, problem.diagnosis.Severity, explanation, []string{advice})
	problem.isExplained = true
	problem.reason = reason
}

// diagnosisOf returns the diagnosis of an explained problem with other readings, such as the latest ones.
func (problem problem) diagnosisOf(readings []diagnosis.Reading, severity diagnosis.Severity) diagnosis.Diagnosis {
	result := problem.diagnosis
	result.Severity = severity
	result.Explanation = append(diagnosis.DescribeInternet(readings), problem.reason)
	return result
}

func (connection *connection) clockTime(unixSeconds float64) string {
	return textfmt.ClockTime(time.Unix(int64(unixSeconds), 0), connection.Now)
}

func readingDuring(incident outage.Incident, target measuredTarget, network pinglog.NetworkDocument) diagnosis.Reading {
	layer := diagnosis.LayerOf(target.Host, target.addressDuring(incident.Period), network.GatewayAddresses)
	measurements := target.all.Measure(decidingTime(incident, target.all, layer))
	wholePeriod := target.all.Measure(outage.Periods{incident.Period})
	return diagnosis.Reading{
		TargetIdentifier:    target.TargetIdentifier,
		Layer:               layer,
		IPVersion:           target.IPVersion,
		Pings:               measurements.Pings,
		LostPings:           measurements.LostPings,
		LossPercent:         measurements.LossPercent,
		PossibleLossPercent: 100 * wholePeriod.MostLostPings / wholePeriod.Pings,
		MedianMilliseconds:  nanstats.Median(measurements.MediansMilliseconds),
		Reason:              record.MostFrequent(measurements.LostPingsByReason),
	}
}

// decidingTime returns the part of a problem whose pings are used to locate it. This is the time in which
// none of the internet targets responded. If most pings are lost, such silences also occur by chance. In this
// case, the minutes with packet loss are included if they last much longer.
func decidingTime(incident outage.Incident, target outage.Target, layer diagnosis.Layer) outage.Periods {
	switch {
	case isMostlyLossy(incident):
		return outage.NewPeriods(slices.Concat(incident.SilentTime, incident.LossyTime)...)
	case layer == diagnosis.LayerInternet:
		// The target did not respond, or it was measured too rarely to determine this.
		var silentTime outage.Periods
		for _, period := range incident.SilentTime {
			silentTime = append(silentTime, target.SilentTime(period)...)
		}
		return silentTime
	}
	return target.KnownTime(incident.SilentTime)
}

// isMostlyLossy returns true if the minutes with packet loss last much longer than the silences of all
// targets.
func isMostlyLossy(incident outage.Incident) bool {
	return incident.LossyTime.Seconds() >= longerLossFactor*incident.SilentTime.Seconds()
}

// diagnoseIncident locates the problem of an incident. It never returns LocationOK, because an incident is
// always a problem.
func diagnoseIncident(readings []diagnosis.Reading, link diagnosis.Link) diagnosis.Diagnosis {
	result := diagnosis.Diagnose(readings, link)
	if result.Location != diagnosis.LocationOK && result.Location != diagnosis.LocationNotMeasured {
		return result
	}
	// The targets lost their pings in different minutes. None of them had a problem over the whole period.
	return diagnosis.UnknownPlace(diagnosis.CauseScatteredLoss, diagnosis.SeverityDegraded, []string{"The targets on the internet lost pings at different times. " +
		"None of these targets had a problem during the whole period."}, nil)
}

func (problem problem) isInLocalNetwork() bool {
	return problem.diagnosis.Location == diagnosis.LocationWiFi || problem.diagnosis.Location == diagnosis.LocationLocalNetwork
}

// joinProblems merges consecutive problems that have the same location. The readings of the longer problem are
// kept. After a restart of the router, the later readings are kept, because the router responds again.
func joinProblems(problems []problem) []problem {
	var joined []problem
	for _, next := range problems {
		last := len(joined) - 1
		if last < 0 || !joined[last].isContinuedBy(next) {
			joined = append(joined, next)
			continue
		}
		first := joined[last]
		isAfterRestart := next.isExplained && next.isInLocalNetwork()
		if isAfterRestart || next.shownSeconds >= first.shownSeconds {
			joined[last] = next
		}
		joined[last].Incident = outage.Join(first.Incident, next.Incident)
	}
	return joined
}

func (problem problem) isContinuedBy(next problem) bool {
	return problem.isSoonBefore(next) && next.diagnosis.Location == problem.diagnosis.Location
}

func (problem problem) isSoonBefore(next problem) bool {
	return next.StartUnixSeconds-problem.EndUnixSeconds < outage.ShortestGapSeconds
}
