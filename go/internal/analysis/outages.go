package analysis

// This file builds the document of `deriba outages --json`.

import (
	"math"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/jsonvalue"
	"deriba/internal/nanstats"
	"deriba/internal/outage"
	"deriba/internal/record"
	"deriba/internal/sampler"
	"deriba/internal/timeline"
)

// OutagesDocument is the JSON document of `deriba outages --json`. Its fields are sorted by their JSON names.
type OutagesDocument struct {
	// DownSeconds is the time in which none of the internet targets responded although the computer was
	// connected.
	DownSeconds float64                  `json:"down_seconds"`
	Incidents   []OutageIncidentDocument `json:"incidents"`
	// MeasuredSeconds is the time in which the internet targets were measured.
	MeasuredSeconds float64 `json:"measured_seconds"`
	// OnlyHoursUntilUnixSeconds is the time from which on minutes are stored. It is null if minutes exist for
	// the whole window.
	OnlyHoursUntilUnixSeconds *int64                 `json:"only_hours_until_unix_seconds"`
	Targets                   []OutageTargetDocument `json:"targets"`
	WindowEndUnixSeconds      int64                  `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds    int64                  `json:"window_start_unix_seconds"`
}

type OutageIncidentDocument struct {
	OutagePeriodDocument
	// Kind is outage, packet_loss or not_connected.
	Kind      outage.Kind `json:"kind"`
	IsOngoing bool        `json:"is_ongoing"`
	// DownSeconds is the total duration of the Outages.
	DownSeconds float64 `json:"down_seconds"`
	// LossPercent is the average packet loss of the internet targets in the period. Reason is the most frequent
	// reason for their lost pings.
	LossPercent *float64        `json:"loss_percent"`
	Reason      *sampler.Reason `json:"reason"`
	// Outages contains the parts of the period in which none of the internet targets responded.
	Outages []OutagePeriodDocument `json:"outages"`
	// Location names the part of the network that had the problem, with the values of `deriba diagnose`.
	Location diagnosis.Location `json:"location"`
	// Cause is the reason of the problem, with the values of `deriba diagnose`.
	Cause       diagnosis.Cause `json:"cause"`
	Summary     string          `json:"summary"`
	Explanation []string        `json:"explanation"`
	// Link contains the network during the period and the averages of the link.
	Link    LinkDocument                   `json:"link"`
	Marks   []timeline.Mark                `json:"marks"`
	Targets []OutageIncidentTargetDocument `json:"targets"`
}

type OutagePeriodDocument struct {
	StartUnixSeconds float64 `json:"start_unix_seconds"`
	EndUnixSeconds   float64 `json:"end_unix_seconds"`
	DurationSeconds  float64 `json:"duration_seconds"`
}

// OutageIncidentTargetDocument contains the measurements of one target during the outages, the minutes with
// packet loss or the time without a network of an incident.
type OutageIncidentTargetDocument struct {
	TargetIdentifier        string          `json:"target_identifier"`
	Layer                   diagnosis.Layer `json:"layer"`
	State                   diagnosis.State `json:"state"`
	LossPercent             *float64        `json:"loss_percent"`
	Reason                  *sampler.Reason `json:"reason"`
	MedianMilliseconds      *float64        `json:"median_milliseconds"`
	UsualMedianMilliseconds *float64        `json:"usual_median_milliseconds"`
}

type OutageTargetDocument struct {
	TargetIdentifier string          `json:"target_identifier"`
	ProbeName        string          `json:"probe_name"`
	Host             string          `json:"host"`
	Layer            diagnosis.Layer `json:"layer"`
	// IPVersion is 4 or 6, or null if the target is not restricted to one IP version.
	IPVersion *int `json:"ip_version"`
	// Problem is the reason why the measurements of the target cannot be read, or an empty string.
	Problem string `json:"problem"`
}

// Outages lists the periods in which the internet connection failed or lost packets, with the location of
// each problem.
func Outages(facts Facts) OutagesDocument {
	connection := newConnection(facts)
	document := OutagesDocument{
		Incidents:              []OutageIncidentDocument{},
		Targets:                []OutageTargetDocument{},
		WindowEndUnixSeconds:   int64(connection.window.EndUnixSeconds),
		WindowStartUnixSeconds: int64(connection.window.StartUnixSeconds),
	}
	if facts.MinutesStartedAt.After(facts.Window.Start) {
		unixSeconds := facts.MinutesStartedAt.Unix()
		document.OnlyHoursUntilUnixSeconds = &unixSeconds
	}
	for _, target := range connection.targets {
		measured := target.all.Within(connection.window)
		if target.IsRemoved && len(measured.Rows)+len(measured.Silences) == 0 {
			// The target was removed before the window.
			continue
		}
		address := target.addressDuring(connection.window)
		document.Targets = append(document.Targets, OutageTargetDocument{
			TargetIdentifier: target.TargetIdentifier,
			ProbeName:        target.ProbeName,
			Host:             target.Host,
			Layer:            connection.layerAt(target, address, connection.window.EndUnixSeconds),
			IPVersion:        jsonvalue.NullWhenZero(target.IPVersion),
			Problem:          target.Problem,
		})
	}
	var silentTime outage.Periods
	downSeconds := 0.0
	for _, problem := range connection.problems(connection.internet) {
		part, hasProblem := problem.Within(connection.window)
		if !hasProblem {
			continue
		}
		silentTime = append(silentTime, part.SilentTime...)
		if part.Kind == outage.Outage {
			downSeconds += part.SilentTime.Seconds()
		}
		problem.Incident = part
		document.Incidents = append(document.Incidents, connection.describeProblem(problem))
	}
	document.DownSeconds = jsonvalue.Rounded(downSeconds)
	document.MeasuredSeconds = jsonvalue.Rounded(outage.MeasuredSeconds(connection.internet, outage.NewPeriods(silentTime...), connection.window))
	return document
}

func (connection *connection) describeProblem(problem problem) OutageIncidentDocument {
	lossPercent, reason := lossDuring(problem.Incident, connection.internet)
	// The lists are copied into empty lists, because a nil list would become null in JSON.
	document := OutageIncidentDocument{
		OutagePeriodDocument: newOutagePeriodDocument(problem.Period),
		Kind:                 problem.Kind,
		IsOngoing:            connection.isOngoing(problem.Incident),
		LossPercent:          jsonvalue.RoundedOrNull(lossPercent),
		Reason:               jsonvalue.NullWhenZero(reason),
		Outages:              []OutagePeriodDocument{},
		Location:             problem.diagnosis.Location,
		Cause:                problem.diagnosis.Cause,
		Summary:              problem.diagnosis.Summary,
		Explanation:          append([]string{}, problem.diagnosis.Explanation...),
		Link:                 newLinkDocument(problem.link, problem.network),
		Marks:                append([]timeline.Mark{}, connection.marksDuring(problem.Period)...),
		Targets:              []OutageIncidentTargetDocument{},
	}
	if problem.Kind == outage.Outage {
		document.DownSeconds = jsonvalue.Rounded(problem.SilentTime.Seconds())
		for _, period := range problem.SilentTime {
			document.Outages = append(document.Outages, newOutagePeriodDocument(period))
		}
	}
	for _, reading := range problem.readings {
		document.Targets = append(document.Targets, newOutageIncidentTargetDocument(reading))
	}
	return document
}

func (connection *connection) marksDuring(period outage.Period) []timeline.Mark {
	return timeline.Overlapping(connection.Marks, int64(period.StartUnixSeconds), int64(math.Ceil(period.EndUnixSeconds)))
}

func newOutagePeriodDocument(period outage.Period) OutagePeriodDocument {
	return OutagePeriodDocument{
		StartUnixSeconds: jsonvalue.Rounded(period.StartUnixSeconds),
		EndUnixSeconds:   jsonvalue.Rounded(period.EndUnixSeconds),
		DurationSeconds:  jsonvalue.Rounded(period.Seconds()),
	}
}

func newOutageIncidentTargetDocument(reading diagnosis.Reading) OutageIncidentTargetDocument {
	return OutageIncidentTargetDocument{
		TargetIdentifier:        reading.TargetIdentifier,
		Layer:                   reading.Layer,
		State:                   reading.State(),
		LossPercent:             jsonvalue.RoundedOrNull(reading.LossPercent),
		Reason:                  jsonvalue.NullWhenZero(reading.Reason),
		MedianMilliseconds:      jsonvalue.RoundedOrNull(reading.MedianMilliseconds),
		UsualMedianMilliseconds: jsonvalue.RoundedOrNull(reading.UsualMedianMilliseconds),
	}
}

// isOngoing returns true if an incident has not ended. Ongoing outages last until the current time, and
// ongoing packet loss lasts until the latest minute.
func (connection *connection) isOngoing(incident outage.Incident) bool {
	endsNow := connection.Now.Sub(connection.Window.End) < time.Minute
	if !endsNow {
		return false
	}
	if incident.EndUnixSeconds >= connection.window.EndUnixSeconds {
		return true
	}
	lastRowEnd := math.Inf(-1)
	for _, target := range connection.targets {
		if target.unwrittenTime.Seconds() > 0 {
			lastRowEnd = max(lastRowEnd, target.unwrittenTime.StartUnixSeconds)
		}
	}
	return len(incident.LossyTime) > 0 && incident.EndUnixSeconds == lastRowEnd
}

// lossDuring returns the average packet loss in an incident and the most frequent reason for the lost pings.
// The loss is 100% while none of the targets responds. For the remaining time, only targets with a short ping
// interval count, because websites often load normally despite packet loss.
func lossDuring(incident outage.Incident, targets []outage.Target) (float64, sampler.Reason) {
	otherTime := outage.Periods{incident.Period}.Subtract(incident.SilentTime)
	var lossPercents []float64
	lostPingsByReason := map[sampler.Reason]float64{}
	for _, target := range outage.FastTargets(targets, otherTime) {
		lossPercents = append(lossPercents, target.Measure(otherTime).LossPercent)
	}
	for _, target := range targets {
		for reason, lostPings := range target.Measure(outage.Periods{incident.Period}).LostPingsByReason {
			lostPingsByReason[reason] += lostPings
		}
	}
	reason := record.MostFrequent(lostPingsByReason)
	otherLossPercent := nanstats.Summarize(lossPercents).Mean()
	if math.IsNaN(otherLossPercent) {
		return 100, reason
	}
	silentShare := incident.SilentTime.Seconds() / incident.Seconds()
	return 100*silentShare + otherLossPercent*(1-silentShare), reason
}
