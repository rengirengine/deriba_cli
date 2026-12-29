// Package outage detects problems of the internet connection by comparing the targets on the internet. If a
// single target does not respond, the target has a problem of its own. In an outage, none of the targets
// responds. During packet loss, more than half of them lose pings.
//
// The start and the end of a silence are exact. The times of other lost pings are known only per row, which
// covers a minute, or an hour for older data.
package outage

import (
	"cmp"
	"math"
	"slices"
)

type Kind string

const (
	// Outage is a period in which none of the targets on the internet responded for at least a part of the time.
	Outage Kind = "outage"
	// PacketLoss is a period in which the targets on the internet lost pings, but did not all stop responding at
	// the same time.
	PacketLoss Kind = "packet_loss"
	// NotConnected is a period in which the computer was not connected to a network.
	NotConnected Kind = "not_connected"
)

type Incident struct {
	Period
	Kind Kind
	// SilentTime is the time in which none of the targets responded.
	SilentTime Periods
	// LossyTime contains the periods of the rows in which the targets lost pings.
	LossyTime Periods
}

// Find returns the incidents in chronological order and without overlaps. The measurements should begin an
// hour before the time of interest, because Find ignores targets that stopped responding long before the
// others.
func Find(targets []Target) []Incident {
	observed := make([]observedTarget, 0, len(targets))
	for _, target := range targets {
		observed = append(observed, observe(target))
	}
	var incidents []Incident
	var silentTime, withoutNetwork []Period
	for _, silence := range commonSilences(observed) {
		shortestSeconds := shortestOutageIntervals * silence.longestInterval()
		if silence.Seconds() < shortestSeconds {
			continue
		}
		silentTime = append(silentTime, silence.withEdges())
		connected := silence.timeWithNetwork()
		for _, period := range connected {
			if period.Seconds() >= shortestSeconds {
				incidents = append(incidents, Incident{Period: period, Kind: Outage, SilentTime: Periods{period}})
			}
		}
		for _, period := range (Periods{silence.Period}).Subtract(connected) {
			incidents = append(incidents, Incident{Period: period, Kind: NotConnected, SilentTime: Periods{period}})
			withoutNetwork = append(withoutNetwork, period)
		}
	}
	incidents = append(incidents, packetLosses(observed, silentTime, NewPeriods(withoutNetwork...))...)
	return joinIncidents(incidents)
}

// ShortestGapSeconds is the shortest time between two incidents. Problems with a shorter gap are combined
// into one incident.
const ShortestGapSeconds = 60

// joinIncidents combines incidents that overlap or are less than ShortestGapSeconds apart. It does not
// combine a NotConnected incident with an outage or packet loss.
func joinIncidents(incidents []Incident) []Incident {
	slices.SortStableFunc(incidents, func(first Incident, second Incident) int {
		return cmp.Compare(first.StartUnixSeconds, second.StartUnixSeconds)
	})
	var groups [][]Incident
	latestEnd := math.Inf(-1)
	for _, incident := range incidents {
		last := len(groups) - 1
		isNext := incident.StartUnixSeconds-latestEnd < ShortestGapSeconds
		if isNext && (groups[last][0].Kind == NotConnected) == (incident.Kind == NotConnected) {
			groups[last] = append(groups[last], incident)
			latestEnd = max(latestEnd, incident.EndUnixSeconds)
			continue
		}
		groups = append(groups, []Incident{incident})
		latestEnd = incident.EndUnixSeconds
	}
	joined := make([]Incident, 0, len(groups))
	for _, group := range groups {
		joined = append(joined, Join(group...))
	}
	return joined
}

// Join combines consecutive incidents. The result is an outage if one of them is an outage.
func Join(incidents ...Incident) Incident {
	joined := Incident{Period: incidents[0].Period, Kind: incidents[0].Kind}
	var silentTime, lossyTime []Period
	for _, incident := range incidents {
		joined.EndUnixSeconds = max(joined.EndUnixSeconds, incident.EndUnixSeconds)
		silentTime = append(silentTime, incident.SilentTime...)
		lossyTime = append(lossyTime, incident.LossyTime...)
		if incident.Kind == Outage {
			joined.Kind = Outage
		}
	}
	joined.SilentTime = NewPeriods(silentTime...)
	joined.LossyTime = NewPeriods(lossyTime...)
	return joined
}

// Within returns the part of the incident in a period. The second result is false if this part does not
// contain a problem.
func (incident Incident) Within(period Period) (Incident, bool) {
	part := Incident{
		Kind:       incident.Kind,
		SilentTime: incident.SilentTime.Within(period),
		LossyTime:  incident.LossyTime.Within(period),
	}
	times := NewPeriods(slices.Concat(part.SilentTime, part.LossyTime)...)
	if len(times) == 0 {
		return Incident{}, false
	}
	part.Period = Period{
		StartUnixSeconds: times[0].StartUnixSeconds,
		EndUnixSeconds:   times[len(times)-1].EndUnixSeconds,
	}
	if part.Kind == Outage && len(part.SilentTime) == 0 {
		part.Kind = PacketLoss
	}
	return part, true
}

// MeasuredSeconds returns the time of the window in which at least one target was measured. It includes
// silentTime for which no row has been written yet.
func MeasuredSeconds(targets []Target, silentTime Periods, window Period) float64 {
	longestTimes := map[Period]float64{}
	for _, target := range targets {
		for _, row := range Overlapping(target.Rows, window) {
			part := row.Within(window)
			measuredShare := min(row.MeasuredSeconds/row.Seconds(), 1)
			longestTimes[part] = max(longestTimes[part], measuredShare*part.Seconds())
		}
	}
	seconds := 0.0
	rows := make([]Period, 0, len(longestTimes))
	for row, longestTime := range longestTimes {
		seconds += max(longestTime, silentTime.Within(row).Seconds())
		rows = append(rows, row)
	}
	return seconds + silentTime.Within(window).Subtract(NewPeriods(rows...)).Seconds()
}
