package analysis

// This file determines which targets were measured at a time and with which settings. It also selects their
// measurements for the package outage.

import (
	"math"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
)

// listing is a period in which a target was measured with the same settings.
type listing struct {
	outage.Period
	target measuredTarget
}

// listings returns the periods in which the target was in these lists. The first list also applies to the
// time before it.
func (target measuredTarget) listings(lists []*pinglog.TargetsRecord) []listing {
	if len(lists) == 0 {
		return []listing{{Period: allTime, target: target}}
	}
	var listings []listing
	for index, list := range lists {
		period := allTime
		if index > 0 {
			period.StartUnixSeconds = list.UnixSeconds
		}
		if index < len(lists)-1 {
			period.EndUnixSeconds = lists[index+1].UnixSeconds
		}
		for _, settings := range list.Targets {
			if settings.TargetIdentifier != target.TargetIdentifier {
				continue
			}
			target.Host = settings.Host
			target.IntervalSeconds = settings.IntervalSeconds
			target.all.IntervalSeconds = settings.IntervalSeconds
			listings = append(listings, listing{Period: period, target: target})
		}
	}
	return joinListings(listings)
}

// joinListings merges consecutive listings that have the same settings.
func joinListings(listings []listing) []listing {
	var joined []listing
	for _, next := range listings {
		if len(joined) > 0 {
			last := &joined[len(joined)-1]
			hasSameSettings := last.target.Host == next.target.Host && last.target.IntervalSeconds == next.target.IntervalSeconds
			if hasSameSettings && last.EndUnixSeconds == next.StartUnixSeconds {
				last.EndUnixSeconds = next.EndUnixSeconds
				continue
			}
		}
		joined = append(joined, next)
	}
	return joined
}

var allTime = outage.Period{StartUnixSeconds: math.Inf(-1), EndUnixSeconds: math.Inf(1)}

// targetsDuring returns the targets that were measured in a period, with their settings at the start of the
// period.
func (connection *connection) targetsDuring(period outage.Period) []measuredTarget {
	var targets []measuredTarget
	for _, listing := range connection.listings {
		isListed := listing.Within(period).Seconds() > 0
		isNew := len(targets) == 0 || targets[len(targets)-1].TargetIdentifier != listing.target.TargetIdentifier
		if isListed && isNew {
			targets = append(targets, listing.target)
		}
	}
	return targets
}

// inLayer returns the measurements from the periods in which the targets were in a layer.
func (connection *connection) inLayer(layer diagnosis.Layer) []outage.Target {
	var targets []outage.Target
	for _, listing := range connection.listings {
		measured := listing.target.measurements(func(address string, unixSeconds float64) bool {
			return connection.layerAt(listing.target, address, unixSeconds) == layer
		})
		part := measured.Within(listing.Period)
		if len(part.Rows)+len(part.Silences) > 0 || part.UnwrittenTime.Seconds() > 0 {
			targets = append(targets, part)
		}
	}
	return targets
}

// measurements returns the rows and silences for whose address and start time the function includes returns
// true.
func (target measuredTarget) measurements(includes func(address string, unixSeconds float64) bool) outage.Target {
	result := outage.Target{IntervalSeconds: target.IntervalSeconds}
	latestAddress := ""
	for _, row := range target.Rows {
		latestAddress = row.Address
		if includes(row.Address, row.StartUnixSeconds) {
			result.Rows = append(result.Rows, row.Row)
		}
	}
	for _, silence := range target.silences {
		if includes(silence.address, silence.StartUnixSeconds) {
			result.Silences = append(result.Silences, silence.Silence)
		}
	}
	if includes(latestAddress, target.unwrittenTime.StartUnixSeconds) {
		result.UnwrittenTime = target.unwrittenTime
	}
	return result
}
