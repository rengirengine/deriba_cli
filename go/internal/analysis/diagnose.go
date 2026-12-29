package analysis

// This file builds the document of `deriba diagnose --json`.

import (
	"fmt"
	"math"
	"slices"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/jsonvalue"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

// DiagnoseDocument is the JSON document of `deriba diagnose --json`. Its fields are sorted by their JSON
// names.
type DiagnoseDocument struct {
	Advice []string `json:"advice"`
	// Cause is the reason of the problem and more specific than Location (see package diagnosis).
	Cause       diagnosis.Cause `json:"cause"`
	Explanation []string        `json:"explanation"`
	Link        LinkDocument    `json:"link"`
	// Location names the part of the network that has the problem (see package diagnosis).
	Location     diagnosis.Location `json:"location"`
	Marks        []timeline.Mark    `json:"marks"`
	Observations []string           `json:"observations"`
	// Severity is ok, degraded, down or unknown.
	Severity               diagnosis.Severity       `json:"severity"`
	Summary                string                   `json:"summary"`
	Targets                []DiagnoseTargetDocument `json:"targets"`
	WindowEndUnixSeconds   int64                    `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds int64                    `json:"window_start_unix_seconds"`
}

// Place returns the summary for a notification, such as "The problem is in your Wi-Fi connection." It is empty
// if the connection works, was not measured or has a problem with an unknown location. If a VPN hides the
// router, Place returns the summary although the location is unknown.
func (document DiagnoseDocument) Place() string {
	switch document.Location {
	case diagnosis.LocationOK, diagnosis.LocationNotMeasured:
		return ""
	case diagnosis.LocationUnknown:
		if document.Cause != diagnosis.CauseRouterHiddenByVPN {
			return ""
		}
	}
	return document.Summary
}

type DiagnoseTargetDocument struct {
	TargetIdentifier string `json:"target_identifier"`
	ProbeName        string `json:"probe_name"`
	Host             string `json:"host"`
	// Address is the address that was pinged last, or null if it is unknown.
	Address *string `json:"address"`
	// Layer is router, local_network, internet or this_computer.
	Layer diagnosis.Layer `json:"layer"`
	// IPVersion is 4 or 6, or null if the target is not restricted to one IP version.
	IPVersion *int `json:"ip_version"`
	// State is ok, slow, lossy, down or unknown.
	State diagnosis.State `json:"state"`
	record.StatisticsDocument
	UsualMedianMilliseconds *float64 `json:"usual_median_milliseconds"`
	Problem                 string   `json:"problem"`
}

// Diagnose determines the location of a problem in the window. A problem that is ongoing at the end of the
// window is diagnosed with the measurements since its start, because the connection may have been intact in
// the earlier part of the window.
func Diagnose(facts Facts) DiagnoseDocument {
	facts.Targets = slices.DeleteFunc(slices.Clone(facts.Targets), func(target Target) bool { return target.IsRemoved })
	connection := newConnection(facts)
	network := connection.networkAt(connection.window.EndUnixSeconds)
	link := connection.linkDuring(connection.window, network)
	problems := connection.problems(connection.decidingTargets())
	countedTime := connection.countedTime(problems)
	readings := connection.readingsInWindow(network, problems, countedTime)
	result := diagnosis.Diagnose(readings, link)
	current, isFailing := problemAt(connection.window.EndUnixSeconds, problems)
	if isFailing {
		readings = current.readingsOf(readings)
		result = current.diagnosis
		link.IsConnected = current.Kind != outage.NotConnected
	} else {
		loss := connection.presentLoss(problems, countedTime)
		if loss.isExplained && isAboutTheConnection(result.Location) {
			result = loss.diagnosisOf(readings, result.Severity)
		}
		connection.mentionDowntime(&result, connection.window.Seconds()-countedTime.Seconds())
	}
	if result.Location == diagnosis.LocationNotMeasured {
		// The marks explain why the window does not contain measurements.
		result.Explanation = append(result.Explanation, describePauses(facts.Marks, facts.Now)...)
	}
	result.Advice = append(result.Advice, routeAdvice(result.Location, facts.Targets, readings)...)
	targets := []DiagnoseTargetDocument{}
	for index, target := range connection.targets {
		targets = append(targets, newDiagnoseTargetDocument(target, readings[index], target.addressDuring(connection.window)))
	}
	// The lists are copied into empty lists, because a nil list would become null in JSON.
	return DiagnoseDocument{
		Advice:                 append([]string{}, result.Advice...),
		Cause:                  result.Cause,
		Explanation:            append([]string{}, result.Explanation...),
		Link:                   newLinkDocument(link, network),
		Location:               result.Location,
		Marks:                  append([]timeline.Mark{}, facts.Marks...),
		Observations:           append([]string{}, result.Observations...),
		Severity:               result.Severity,
		Summary:                result.Summary,
		Targets:                targets,
		WindowEndUnixSeconds:   int64(connection.window.EndUnixSeconds),
		WindowStartUnixSeconds: int64(connection.window.StartUnixSeconds),
	}
}

// decidingTargets returns the targets that determine whether the connection is up. These are the internet
// targets, or the router if there are none. Other devices in the local network do not count, because they can
// respond without a route to the internet.
func (connection *connection) decidingTargets() []outage.Target {
	if len(connection.internet) == 0 {
		return connection.router
	}
	return connection.internet
}

// problemAt returns the problem during which none of the deciding targets responded at unixSeconds. The
// second result is false if there is none.
func problemAt(unixSeconds float64, problems []problem) (problem, bool) {
	for _, problem := range problems {
		for _, silence := range problem.SilentTime {
			if silence.StartUnixSeconds < unixSeconds && silence.EndUnixSeconds >= unixSeconds {
				return problem, true
			}
		}
	}
	return problem{}, false
}

// isAboutTheConnection returns true if a problem with this location can affect all targets on the internet. A
// single server can fail for an unrelated reason at the same time.
func isAboutTheConnection(location diagnosis.Location) bool {
	switch location {
	case diagnosis.LocationWiFi, diagnosis.LocationLocalNetwork, diagnosis.LocationProvider,
		diagnosis.LocationVPNOrProvider, diagnosis.LocationLoad, diagnosis.LocationUnknown:
		return true
	}
	return false
}

// presentLoss returns the current packet loss. The list of problems includes packet loss only after two full
// minutes. Until then, the time since the latest outage is treated as a period of packet loss.
func (connection *connection) presentLoss(problems []problem, countedTime outage.Periods) problem {
	loss, hasLoss := connection.latestLoss(problems)
	if hasLoss || len(countedTime) == 0 {
		return loss
	}
	latest := countedTime[len(countedTime)-1]
	incident := outage.Incident{Period: latest, Kind: outage.PacketLoss, LossyTime: outage.Periods{latest}}
	deciding := connection.decidingTargets()
	restarts := connection.restarts(outage.Find(deciding), deciding)
	return connection.explain(connection.newProblem(incident, latest.StartUnixSeconds), problems, restarts)
}

// latestLoss returns the latest problem of the window that is not over: packet loss or an outage that keeps
// recurring. The second result is false if there is none.
func (connection *connection) latestLoss(problems []problem) (problem, bool) {
	for _, problem := range slices.Backward(problems) {
		if len(problem.LossyTime.Within(connection.window)) > 0 || connection.returnsAgain(problem) {
			return problem, true
		}
	}
	return problem{}, false
}

// fewestRepeatedOutages is the number of outages, each less than a minute after the previous one, from which
// on the outage counts as recurring.
const fewestRepeatedOutages = 3

// returnsAgain returns true if the outage consists of repeated short interruptions and the next one is
// likely. Losses of the network do not count, because a computer that has a network again is connected.
func (connection *connection) returnsAgain(problem problem) bool {
	isRepeated := len(problem.SilentTime.Within(connection.window)) >= fewestRepeatedOutages
	isRecent := connection.window.EndUnixSeconds-problem.EndUnixSeconds < outage.ShortestGapSeconds
	return problem.Kind == outage.Outage && isRepeated && isRecent
}

// readingsOf replaces the readings of the targets with those of the problem. The loss of targets that were
// not measured during the problem becomes unknown.
func (problem problem) readingsOf(targets []diagnosis.Reading) []diagnosis.Reading {
	readings := slices.Clone(targets)
	for index, target := range targets {
		position := slices.IndexFunc(problem.readings, func(reading diagnosis.Reading) bool {
			return reading.TargetIdentifier == target.TargetIdentifier
		})
		if position < 0 {
			readings[index].LossPercent = math.NaN()
			continue
		}
		readings[index] = problem.readings[position]
	}
	return readings
}

// countedTime returns the window without the outages that are over, because they do not reflect the current
// state of the connection.
func (connection *connection) countedTime(problems []problem) outage.Periods {
	countedTime := outage.Periods{connection.window}
	for _, problem := range problems {
		if !connection.returnsAgain(problem) {
			countedTime = countedTime.Subtract(problem.SilentTime)
		}
	}
	return countedTime
}

// mentionDowntime adds the total duration of the outages that are over to a diagnosis of the current state.
func (connection *connection) mentionDowntime(result *diagnosis.Diagnosis, downSeconds float64) {
	if downSeconds < 1 {
		return
	}
	downtime := textfmt.DurationInTwoUnits(int64(math.Round(downSeconds)))
	list := []string{"Run `deriba outages` to list the outages with their times and locations."}
	if len(connection.internet) == 0 {
		// `deriba outages` lists outages of the internet targets only.
		list = nil
	}
	if result.Location == diagnosis.LocationOK {
		result.Summary = fmt.Sprintf("Your internet connection is working again after an interruption of %s.", downtime)
		result.Explanation = append(result.Explanation, list...)
		return
	}
	result.Observations = append(result.Observations, fmt.Sprintf("Your internet connection was interrupted for %s. "+
		"Deriba did not include this time in the results of the targets.", downtime))
	result.Observations = append(result.Observations, list...)
}

// settlingSeconds is the time after an outage within which all targets are measured again. The longest
// interval between two pings is one minute, and requests to websites take up to 10 seconds.
const settlingSeconds = 70

// timeSinceReturn returns the time since the latest outage. The second result is false if the outage ended
// more than settlingSeconds before the end of the window. It is also false during heavy packet loss, because
// the connection is then not restored.
func (connection *connection) timeSinceReturn(problems []problem, countedTime outage.Periods) (outage.Period, bool) {
	if len(countedTime) == 0 {
		return outage.Period{}, false
	}
	latest := countedTime[len(countedTime)-1]
	loss, hasLoss := connection.latestLoss(problems)
	if hasLoss && isMostlyLossy(loss.Incident) && loss.EndUnixSeconds >= latest.StartUnixSeconds {
		return outage.Period{}, false
	}
	return latest, latest.StartUnixSeconds > connection.window.StartUnixSeconds && latest.Seconds() < settlingSeconds
}

// measureCounted returns the measurements of a target in the counted time. The targets are not pinged
// simultaneously. Therefore, the silence of a single target can exceed the outage by some seconds, which are
// excluded as well.
func (connection *connection) measureCounted(target outage.Target, countedTime outage.Periods) outage.Measurements {
	outages := outage.Periods{connection.window}.Subtract(countedTime)
	settledAt := connection.window.EndUnixSeconds - settlingSeconds
	return target.Measure(countedTime.Subtract(target.SilencesDuring(outages, settledAt)))
}

// fewestLostPings is the number of lost pings of an internet target that indicates a problem in the counted
// time, even if this time is short. If all internet targets lost fewer pings, the loss is calculated for the
// whole window, because such pings often belong to the start or the end of an outage.
const fewestLostPings = 3

// readingsInWindow returns the readings of all targets in the counted time of the window.
func (connection *connection) readingsInWindow(network pinglog.NetworkDocument, problems []problem, countedTime outage.Periods) []diagnosis.Reading {
	inNetwork := connection.timeIn(network)
	tunnelConnectedAt, hasTunnel := connection.tunnelConnectedAt(connection.window.StartUnixSeconds)
	sinceReturn, isSettling := connection.timeSinceReturn(problems, countedTime)
	failingSince := connection.failingSince(problems)
	losesFewPings := !slices.ContainsFunc(connection.decidingTargets(), func(target outage.Target) bool {
		// Targets that do not respond at all do not indicate the quality of the connection.
		isSilent := target.WasSilentBefore(connection.window.EndUnixSeconds)
		return !isSilent && connection.measureCounted(target, countedTime).LostPings >= fewestLostPings
	})
	var readings []diagnosis.Reading
	for _, target := range connection.targets {
		address := target.addressDuring(connection.window)
		layer := diagnosis.LayerOf(target.Host, address, network.GatewayAddresses)
		statistics := target.Statistics
		reading := diagnosis.Reading{
			TargetIdentifier:        target.TargetIdentifier,
			Layer:                   layer,
			IPVersion:               target.IPVersion,
			Pings:                   float64(statistics.Sent + statistics.NotSent),
			LostPings:               float64(statistics.Lost + statistics.NotSent),
			LossPercent:             statistics.LossPercent,
			MedianMilliseconds:      statistics.MedianMilliseconds,
			Reason:                  statistics.Reason,
			WasSilentBefore:         target.wasSilentBefore(failingSince, address, layer),
			UsualMedianMilliseconds: target.usualMedianBefore(connection.window.StartUnixSeconds, inNetwork),
			SlowedWithTunnel:        hasTunnel && target.slowedWithTunnel(tunnelConnectedAt, connection.window, inNetwork),
		}
		if layer != diagnosis.LayerInternet {
			reading.HarmlessLossPercent = connection.harmlessLoss(target.all, failingSince)
		}
		if countedTime.Seconds() < connection.window.Seconds() {
			counted := connection.measureCounted(target.all, countedTime)
			reading.Pings = counted.Pings
			reading.LostPings = counted.LostPings
			reading.LossPercent = counted.LossPercent
			if losesFewPings {
				whole := target.all.Measure(outage.Periods{connection.window})
				reading.LossPercent = counted.LossPercent * counted.MeasuredSeconds / whole.MeasuredSeconds
			}
		}
		if target.all.WasSilentBefore(connection.window.EndUnixSeconds) {
			// The target is down now, regardless of the earlier part of the window.
			reading.LostPings = reading.Pings
			reading.LossPercent = 100
		}
		if isSettling && layer == diagnosis.LayerInternet && !target.all.HasAnsweredIn(sinceReturn) {
			// The earlier pings do not show whether the target responds now.
			reading.LossPercent = math.NaN()
		}
		reading.PossibleLossPercent = reading.LossPercent
		readings = append(readings, reading)
	}
	return readings
}

// failingSince returns the start of the problem that the readings of the window show. This is the start of
// the first packet loss in the window. Without packet loss, it is the start of an outage that was ongoing
// when the window began, or the start of the window.
func (connection *connection) failingSince(problems []problem) float64 {
	for _, problem := range problems {
		if len(problem.LossyTime.Within(connection.window)) > 0 {
			return problem.failingSinceUnixSeconds
		}
	}
	first, wasFailing := problemAt(connection.window.StartUnixSeconds, problems)
	if wasFailing {
		return first.failingSinceUnixSeconds
	}
	return connection.window.StartUnixSeconds
}

func newDiagnoseTargetDocument(target measuredTarget, reading diagnosis.Reading, address string) DiagnoseTargetDocument {
	document := DiagnoseTargetDocument{
		TargetIdentifier:        target.TargetIdentifier,
		ProbeName:               target.ProbeName,
		Host:                    target.Host,
		Layer:                   reading.Layer,
		IPVersion:               jsonvalue.NullWhenZero(target.IPVersion),
		State:                   reading.State(),
		StatisticsDocument:      target.Statistics.Document(),
		UsualMedianMilliseconds: jsonvalue.RoundedOrNull(reading.UsualMedianMilliseconds),
		Problem:                 target.Problem,
	}
	if address != "" {
		document.Address = &address
	}
	return document
}

// routeAdvice suggests `deriba hops` for the first target that has a problem and whose route is measured. The
// route does not provide additional information about problems in the local network or in name resolution.
func routeAdvice(location diagnosis.Location, targets []Target, readings []diagnosis.Reading) []string {
	switch location {
	case diagnosis.LocationOK, diagnosis.LocationNotMeasured, diagnosis.LocationNotConnected,
		diagnosis.LocationWiFi, diagnosis.LocationLocalNetwork, diagnosis.LocationNameResolution:
		return nil
	}
	for targetIndex, target := range targets {
		if target.MeasuresHops && readings[targetIndex].State().IsBad() {
			return []string{fmt.Sprintf("Run `deriba hops %s` to find the first router with a longer round-trip time or packet loss.", target.TargetIdentifier)}
		}
	}
	return nil
}

// maximumDescribedPauses limits the number of pauses in an explanation.
const maximumDescribedPauses = 8

// describePauses returns one sentence for each period in which the recorder did not measure, such as "The
// computer was asleep from 02:10:00 to 06:55:00."
func describePauses(marks []timeline.Mark, now time.Time) []string {
	var sentences []string
	for _, mark := range marks {
		if !mark.Kind.IsPause() || len(sentences) == maximumDescribedPauses {
			continue
		}
		subject := "The recorder was not running"
		if mark.Kind == timeline.Asleep {
			subject = "The computer was asleep"
		}
		times := textfmt.ClockTimes(time.Unix(mark.StartUnixSeconds, 0), time.Unix(mark.EndUnixSeconds, 0), now)
		sentences = append(sentences, fmt.Sprintf("%s from %s.", subject, times))
	}
	return sentences
}
