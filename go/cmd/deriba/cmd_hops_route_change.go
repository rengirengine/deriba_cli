package main

// This file finds the latest change of a route. Measurements before the change can belong to other routers
// with the same hop numbers.

import (
	"fmt"
	"slices"
	"time"

	"deriba/internal/history"
	"deriba/internal/pinglog"
)

type routeChange struct {
	at time.Time
	// isOtherNetwork is true if the computer changed to another network at this time. The recorder does not
	// write a new route record if the routers remain the same.
	isOtherNetwork bool
}

// latestRouteChange returns the latest change of the route within the window, or nil if there was none.
func latestRouteChange(routes []*pinglog.RouteRecord, networks []*pinglog.NetworkRecord, part comparablePart) *routeChange {
	differs := func(before pinglog.Route, after pinglog.Route) bool {
		return kindOfRouteDifferences(routeDifferences(before, after)) == routeEntryRouteChanged
	}
	return latestChange(routes, networks, part, differs)
}

// latestRouterChange returns the latest change of the router at a hop within the window, or nil if there was
// none. While a hop does not respond, its router is unknown, which does not count as a change.
func latestRouterChange(routes []*pinglog.RouteRecord, networks []*pinglog.NetworkRecord, part comparablePart, hopNumber int) *routeChange {
	var known []string
	differs := func(before pinglog.Route, after pinglog.Route) bool {
		addresses := addressesOfHop(before, hopNumber)
		if len(addresses) > 0 {
			known = addresses
		}
		addressesAfter := addressesOfHop(after, hopNumber)
		difference, _ := hopAddressDifference(hopNumber, known, addressesAfter)
		return len(addressesAfter) > 0 && difference.changesRoute
	}
	change := latestChange(routes, networks, part, differs)
	if change == nil || !change.at.After(part.window.start) {
		return nil
	}
	return change
}

// addressesOfHop returns the addresses from which a hop responded. It returns an empty list if the route does
// not contain the hop.
func addressesOfHop(route pinglog.Route, hopNumber int) []string {
	if hopNumber > len(route.Hops) {
		return []string{}
	}
	return emptyWhenNil(route.Hops[hopNumber-1].Addresses)
}

// latestChange returns the latest change of the network or the route within the window. differs returns true
// if the difference between two consecutive routes counts as a change.
//
// The recorder discards the route when the computer changes to another network or the target gets another
// host. The first route after such an event is part of the same change, although it is recorded later.
func latestChange(routes []*pinglog.RouteRecord, networks []*pinglog.NetworkRecord, part comparablePart, differs func(before pinglog.Route, after pinglog.Route) bool) *routeChange {
	var latest *routeChange
	add := func(change routeChange) {
		isInside := change.at.After(part.selected.start) && change.at.Before(part.selected.end)
		if isInside && (latest == nil || change.at.After(latest.at)) {
			latest = &change
		}
	}
	beginnings := networkChanges(networks)
	for _, changedAt := range beginnings {
		add(routeChange{at: changedAt, isOtherNetwork: true})
	}
	beginnings = append(beginnings, part.changedAt)
	for index := 1; index < len(routes); index++ {
		earlierAt := pinglog.TimeOfUnixSeconds(routes[index-1].UnixSeconds)
		at := pinglog.TimeOfUnixSeconds(routes[index].UnixSeconds)
		isDifferent := differs(routes[index-1].Route, routes[index].Route)
		isFirstRoute := slices.ContainsFunc(beginnings, func(beginning time.Time) bool {
			return beginning.After(earlierAt) && !beginning.After(at)
		})
		if isDifferent && !isFirstRoute {
			add(routeChange{at: at})
		}
	}
	return latest
}

// networkChanges returns the times at which the computer changed to another network.
func networkChanges(networks []*pinglog.NetworkRecord) []time.Time {
	var changes []time.Time
	var earlier *pinglog.NetworkRecord
	for _, network := range networks {
		if earlier != nil && !network.Network.IsSameAs(earlier.Network) {
			changes = append(changes, pinglog.TimeOfUnixSeconds(network.UnixSeconds))
		}
		earlier = network
	}
	return changes
}

// since returns the part of the window after the change. If change is nil, it returns the part unchanged.
func (part comparablePart) since(change *routeChange) comparablePart {
	if change != nil && change.at.After(part.window.start) {
		part.window.start = change.at
	}
	return part
}

// inKeptRows removes the incomplete hours at the start and the end of the part if the history no longer
// contains the minutes of the routers for them. The minutes of the target are kept for longer, but its
// results must cover the same time as those of the routers. If the part does not contain a complete hour, it
// remains unchanged.
func (part comparablePart) inKeptRows(now time.Time) comparablePart {
	hours, hasCompleteHour := part.window.completeHours()
	if !hasCompleteHour {
		return part
	}
	oldestMinute := now.Add(-history.KeptRouterMinutes)
	if part.window.start.Before(oldestMinute) {
		part.window.start = hours.start
	}
	if part.window.end.Before(oldestMinute) {
		part.window.end = hours.end
	}
	return part
}

// completeHours returns the complete hours within the window, or false if there are none.
func (window timeWindow) completeHours() (timeWindow, bool) {
	hours := timeWindow{start: window.start.Truncate(time.Hour), end: window.end.Truncate(time.Hour)}
	if hours.start.Before(window.start) {
		hours.start = hours.start.Add(time.Hour)
	}
	return hours, hours.start.Before(hours.end)
}

// describeRouteChange explains that the results of `deriba hops` start at the change. It returns an empty
// string if the route did not change, or if the target was measured differently at a later time.
func describeRouteChange(change *routeChange, part comparablePart) string {
	if change == nil || !change.at.After(part.changedAt) {
		return ""
	}
	start := "this change"
	if part.window.start.After(change.at) {
		start = "the next full hour"
	}
	return fmt.Sprintf("%s The results begin with %s, because other routers forwarded your packets before. Use `%s` to see the earlier measurements.",
		change.describe("The route"), start, untilOption(change.at))
}

func (change routeChange) describe(subject string) string {
	if change.isOtherNetwork {
		return fmt.Sprintf("The computer connected to another network at %s.", localClock(change.at.Unix()))
	}
	return fmt.Sprintf("%s changed at %s.", subject, localClock(change.at.Unix()))
}
