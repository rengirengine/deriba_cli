package sampler

import (
	"slices"
	"time"
)

// searchPingPause is the longest pause between two pings of a search. The target often responds before the
// search has sent pings to all possible hops.
const searchPingPause = 10 * time.Millisecond

// route is the state of the pings to the routers between the computer and a target.
//
// The sampler pings the routers in sweeps. Each sweep sends one ping to each hop of the route. The ping to
// hop n has the time to live n, so it expires at the router of this hop, which replies. The last ping of a
// sweep reaches the target itself, so the sampler detects changes in the length of the route.
type route struct {
	schedule    schedule
	maximumHops int
	sweepCount  int
	// destinationHop is the smallest time to live with which a ping reached the target, or 0 if it is unknown.
	destinationHop int
	// missedTarget is true if the latest ping to destinationHop did not receive a response.
	missedTarget bool
	// lastRouterHop is the largest hop number at which a router responded.
	lastRouterHop int
	// routers contains the routers of the known route. A hop has several routers if they share the traffic.
	routers map[router]bool
	// sweep is the sweep whose pings are being sent, or nil between two sweeps.
	sweep *sweep
	// searchDueAt is the earliest time of the next search after a failed one.
	searchDueAt      time.Duration
	searchRetryDelay time.Duration
	// earlyEnd is the number of the last router hop that the latest search reached. All searches since
	// earlyEndSince ended at this hop. It is noEarlyEnd before the first search and after a response from the
	// target.
	earlyEnd      int
	earlyEndSince time.Duration
	// recordedLength is the latest length that the sampler recorded, or nil before the first one. Its At is
	// zero.
	recordedLength *RouteLength
}

type router struct {
	hopNumber int
	address   string
}

// sweep is a series of pings, one to each hop of a route.
type sweep struct {
	position int
	nextHop  int
	// isSearch is true if the sweep increases the time to live until the target responds.
	isSearch      bool
	nextPingAt    time.Duration
	openPingCount int
	// lastRouterHop is the largest hop number at which a router responded to a ping of this sweep.
	lastRouterHop int
	// routers contains the routers that responded to a ping of this sweep.
	routers []router
}

func newRoute(maximumHops int, now time.Duration) *route {
	return &route{maximumHops: maximumHops, searchDueAt: now, routers: map[router]bool{}, earlyEnd: noEarlyEnd}
}

func (route *route) routerCount() int {
	if route.destinationHop > 0 {
		return route.destinationHop - 1
	}
	return route.lastRouterHop
}

// hasSweepsLeft returns false after the last sweep. The limit 0 stands for an unlimited number of sweeps.
func (route *route) hasSweepsLeft(sweepLimit int) bool {
	return sweepLimit == 0 || route.sweepCount < sweepLimit
}

// startSweep starts the due sweep. The sweep searches for the target if the length of the route is unknown.
//
// If the target responds to other pings but did not respond to the last ping of the previous sweep, it may be
// further away than before. The sweep then searches for it again.
func (route *route) startSweep(isTargetAnswering bool, now time.Duration) {
	if route.missedTarget && isTargetAnswering && route.destinationHop > 0 {
		route.lastRouterHop = route.destinationHop - 1
		route.destinationHop = 0
		route.allowSearch(now)
	}
	route.missedTarget = false
	isSearch := route.destinationHop == 0 && now >= route.searchDueAt
	route.sweep = &sweep{
		position:   route.sweepCount,
		nextHop:    1,
		isSearch:   isSearch,
		nextPingAt: now,
	}
	route.sweepCount++
	route.schedule.advance(now)
}

// addRouter stores a router that responded to a ping of the sweep. The routers of a sweep become part of the
// known route when the sweep has reached lastRouterHop of the route.
func (route *route) addRouter(sweep *sweep, hopNumber int, address string) {
	sweep.routers = append(sweep.routers, router{hopNumber: hopNumber, address: address})
	sweep.lastRouterHop = max(sweep.lastRouterHop, hopNumber)
	route.lastRouterHop = max(route.lastRouterHop, hopNumber)
	if sweep.lastRouterHop == route.lastRouterHop {
		route.learnRouters(sweep)
	}
}

func (route *route) learnRouters(sweep *sweep) {
	for _, router := range sweep.routers {
		route.routers[router] = true
	}
}

// endsAtNewRouter returns true if the last router that responded to the sweep is not on the known route.
func (route *route) endsAtNewRouter(sweep *sweep) bool {
	return slices.ContainsFunc(sweep.routers, func(router router) bool {
		return router.hopNumber == sweep.lastRouterHop && !route.routers[router]
	})
}

// pauseOfSearch returns the pause between two pings of a search. A search takes at most a quarter of a turn,
// including the pauses after its bursts. If its last ping left in the second half of the turn, the other
// targets would lose a turn (see schedule.advance). The second quarter is a reserve for late timers. If a
// turn is shorter than 120 ms, the pauses after the bursts use a part of this reserve.
func (route *route) pauseOfSearch(turn time.Duration) time.Duration {
	pausesAfterBursts := time.Duration(route.maximumHops/smallestBurst) * pauseAfterBurst
	timeForPauses := max(0, turn/4-pausesAfterBursts)
	return min(searchPingPause, timeForPauses/time.Duration(route.maximumHops))
}

// continueSearch searches for a target that is further away than before. A router has replied to a ping with
// the time to live hopNumber, which previously reached the target. The search continues after the last hop
// that the sweep has pinged.
func (route *route) continueSearch(sweep *sweep, hopNumber int, now time.Duration) {
	route.destinationHop = 0
	route.lastRouterHop = hopNumber
	sweep.isSearch = true
	sweep.nextPingAt = now
	route.sweep = sweep
}

func (route *route) lastHopOfSweep() int {
	switch {
	case route.destinationHop > 0:
		return route.destinationHop
	case route.sweep.isSearch:
		return route.maximumHops
	}
	return route.lastRouterHop
}

func (route *route) hasUnsentPings() bool {
	return route.sweep != nil && route.sweep.nextHop <= route.lastHopOfSweep()
}

// sweepHasEnded returns true when the current sweep has sent its pings. A search must also have reached the
// target or received the results of all its pings, because the next sweep needs the length of the route.
func (route *route) sweepHasEnded() bool {
	if route.sweep == nil || route.hasUnsentPings() {
		return false
	}
	return !route.sweep.isSearch || route.destinationHop > 0 || route.sweep.openPingCount == 0
}

func (route *route) endSweep(now time.Duration) {
	if route.sweep.isSearch {
		route.endSearch(now)
	}
	route.sweep = nil
}

// longestEarlyEnd is the time after which the route to a target that does not respond is shortened, if all
// searches during this time ended at the same earlier router. It is longer than most outages.
const longestEarlyEnd = 12 * time.Hour

// noEarlyEnd is a hop number at which a search cannot end.
const noEarlyEnd = -1

// hasEndedEarlyForLong returns true if all searches during longestEarlyEnd ended at the same router before
// the known end of the route.
func (route *route) hasEndedEarlyForLong(sweep *sweep, now time.Duration) bool {
	if sweep.lastRouterHop >= route.lastRouterHop || sweep.lastRouterHop != route.earlyEnd {
		route.earlyEnd = sweep.lastRouterHop
		route.earlyEndSince = now
	}
	return now-route.earlyEndSince >= longestEarlyEnd
}

// endSearch applies the result of a search. The delay before the next search increases with each failure.
//
// The route to a target that never responds ends at its last router. During an outage, this router does not
// respond either. Therefore, a search that reached only known routers does not shorten the route, and the
// pings to the missing routers count as lost.
func (route *route) endSearch(now time.Duration) {
	if route.destinationHop > 0 {
		route.searchRetryDelay = 0
	} else {
		route.searchRetryDelay = nextRetryDelay(route.searchRetryDelay, longestSearchDelay)
		route.searchDueAt = now + route.searchRetryDelay
		if route.endsAtNewRouter(route.sweep) || route.hasEndedEarlyForLong(route.sweep, now) {
			route.lastRouterHop = route.sweep.lastRouterHop
			clear(route.routers)
			route.learnRouters(route.sweep)
		}
	}
}

// stopSearch prevents further pings of the current search, because the computer currently cannot send them.
func (route *route) stopSearch() {
	if route.sweep != nil && route.sweep.isSearch {
		route.sweep.nextHop = route.maximumHops + 1
	}
}

// interrupt ends the current sweep without a result.
func (route *route) interrupt(now time.Duration) {
	route.sweep = nil
	route.allowSearch(now)
}

// allowSearch permits the next sweep to search for the target, even if a search failed recently.
func (route *route) allowSearch(now time.Duration) {
	route.searchDueAt = now
	route.searchRetryDelay = 0
}

// forget discards the known route after the computer has changed to another network.
func (route *route) forget() {
	// The recorder also discards the length, so an equal length must be reported again.
	route.recordedLength = nil
	route.destinationHop = 0
	route.lastRouterHop = 0
	route.earlyEnd = noEarlyEnd
	clear(route.routers)
}
