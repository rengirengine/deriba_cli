package analysis

// This file excludes the repairs of Deriba from the diagnosis. A repair can turn off Wi-Fi for a few seconds.
// Without this exclusion, the outage before the repair would end with a period in which the computer has no
// network.

import (
	"slices"

	"deriba/internal/outage"
	"deriba/internal/timeline"
)

const (
	// repairNoticeSeconds is how much earlier than the start of the repair event the recorder can detect the
	// first network change, because the event has whole seconds.
	repairNoticeSeconds = 2
	// repairEchoSeconds is how long after the end of the repair event the network can still change.
	repairEchoSeconds = 15
)

// repairAt returns true if the whole period lies within a repair of Deriba.
func (connection *connection) repairAt(period outage.Period) bool {
	return slices.ContainsFunc(connection.Marks, func(mark timeline.Mark) bool {
		startsInRepair := period.StartUnixSeconds >= float64(mark.StartUnixSeconds)-repairNoticeSeconds
		endsInRepair := period.EndUnixSeconds <= float64(mark.EndUnixSeconds)+repairEchoSeconds
		return mark.Kind == timeline.Repair && startsInRepair && endsInRepair
	})
}

// withoutOwnRepairs merges the time in which a repair turned off the network with the outage before it. It
// drops this time if there was no outage.
func (connection *connection) withoutOwnRepairs(incidents []outage.Incident) []outage.Incident {
	var kept []outage.Incident
	for _, incident := range incidents {
		last := len(kept) - 1
		isAfterRepair := last >= 0 && incident.StartUnixSeconds-kept[last].EndUnixSeconds < outage.ShortestGapSeconds
		switch {
		case incident.Kind != outage.NotConnected || !connection.repairAt(incident.Period):
			kept = append(kept, incident)
		case isAfterRepair && kept[last].Kind != outage.NotConnected:
			kept[last] = outage.Join(kept[last], incident)
		}
	}
	return kept
}
