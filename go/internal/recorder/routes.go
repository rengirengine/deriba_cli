package recorder

import (
	"maps"
	"reflect"
	"slices"
	"time"

	"deriba/internal/minute"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

// maximumHopAddresses is the maximum number of addresses that are stored for one hop.
const maximumHopAddresses = 8

// answersOfANewRouter is the number of responses after which a new router replaces the known one if the known
// router did not respond in the meantime. If routers share the traffic, they respond alternately, and none of
// them is absent for that many responses.
const answersOfANewRouter = 10

// routes contains the latest route to each target. A single minute does not reveal the complete route,
// because some routers respond rarely and routers that share the traffic respond alternately. Therefore, the
// routes include the results of earlier minutes.
type routes struct {
	// ByTarget contains the routes by target identifier.
	ByTarget map[string]knownRoute `json:"by_target"`
	// Network is the network to which the routes belong. It has been in use since NetworkSince, or from the
	// beginning if NetworkSince is zero.
	Network      sampler.Network `json:"network"`
	NetworkSince time.Time       `json:"network_since"`
	// Since contains the time from which on a target is measured in its current form. It has no entries for the
	// first targets of a calculation, because no earlier target can have the same identifier.
	Since map[string]time.Time `json:"since"`
}

type knownRoute struct {
	pinglog.Route
	// RecordedAt is the time in the latest record of the route.
	RecordedAt time.Time `json:"recorded_at"`
	// NewRouters contains at most one entry per hop.
	NewRouters []newRouter `json:"new_routers"`
}

// newRouter is a router that began to respond at the hop of a known router. It is kept separately until it is
// clear whether both routers share the traffic.
type newRouter struct {
	HopNumber int `json:"hop_number"`
	// Addresses can belong to several new routers.
	Addresses []string `json:"addresses"`
	// Since is the end of the minute with the first response. This minute also contains pings to the known
	// router.
	Since time.Time `json:"since"`
	// AnswerCount is the number of responses in the minutes in which the known router did not respond.
	AnswerCount int `json:"answer_count"`
}

// changeNetwork removes the routes if the computer uses another network. The routes are kept if the computer
// loses its network briefly and returns to the same one.
func (routes *routes) changeNetwork(change record.NetworkChange) {
	if !change.Network.IsConnected() {
		return
	}
	if routes.Network.IsConnected() && !change.Network.IsSameAs(routes.Network) {
		routes.ByTarget = nil
		routes.NetworkSince = change.At
	}
	routes.Network = change.Network
}

// setClockBack moves all later times to the time to which the clock was set back. Otherwise, the next
// routes would be ignored or recorded with a time in the future. It returns new records of the routes that
// were already recorded with a later time.
func (routes *routes) setClockBack(to time.Time) []*pinglog.RouteRecord {
	var corrected []*pinglog.RouteRecord
	routes.NetworkSince = earlier(routes.NetworkSince, to)
	for identifier, since := range routes.Since {
		routes.Since[identifier] = earlier(since, to)
	}
	for _, identifier := range slices.Sorted(maps.Keys(routes.ByTarget)) {
		route := routes.ByTarget[identifier]
		if route.RecordedAt.After(to) {
			route.RecordedAt = to
			corrected = append(corrected, pinglog.NewRouteRecord(to, identifier, route.Route))
		}
		for index := range route.NewRouters {
			route.NewRouters[index].Since = earlier(route.NewRouters[index].Since, to)
		}
		routes.ByTarget[identifier] = route
	}
	return corrected
}

// startTargets removes the routes to all targets except those that are measured as before. The routes to the
// other current targets begin at startedAt, which is the zero time for the first targets.
func (routes *routes) startTargets(current []string, unchanged []string, startedAt time.Time) {
	maps.DeleteFunc(routes.ByTarget, func(identifier string, _ knownRoute) bool {
		return !slices.Contains(unchanged, identifier)
	})
	since := map[string]time.Time{}
	for _, identifier := range current {
		targetSince := startedAt
		if slices.Contains(unchanged, identifier) {
			targetSince = routes.Since[identifier]
		}
		if !targetSince.IsZero() {
			since[identifier] = targetSince
		}
	}
	routes.Since = since
}

// addMinute returns a record for each target whose route has changed.
func (routes *routes) addMinute(minute record.Minute) []*pinglog.RouteRecord {
	if minute.StartedAt.Before(routes.NetworkSince) {
		// This minute may contain routers of the previous network.
		return nil
	}
	var changes []*pinglog.RouteRecord
	for _, target := range minute.Targets {
		if target.RouterCount == 0 && target.DestinationHopNumber == 0 {
			continue
		}
		if minute.StartedAt.Before(routes.Since[target.TargetIdentifier]) {
			// This minute may contain routers on the way to the previous host of the target.
			continue
		}
		earlier, isKnown := routes.ByTarget[target.TargetIdentifier]
		route := earlier.continueWith(target, minute.StartedAt)
		isSameRoute := isKnown && reflect.DeepEqual(route.Route, earlier.Route)
		if isSameRoute {
			route.RecordedAt = earlier.RecordedAt
		} else {
			changes = append(changes, pinglog.NewRouteRecord(route.RecordedAt, target.TargetIdentifier, route.Route))
		}
		if routes.ByTarget == nil {
			routes.ByTarget = map[string]knownRoute{}
		}
		routes.ByTarget[target.TargetIdentifier] = route
	}
	return changes
}

// continueWith returns the route after a minute. If the destination did not respond, its hop number is
// retained, because this also happens during outages.
//
// A changed route is recorded with the end of the minute in which it was detected, because this minute also
// contains pings to the previous routers. The times of the records of a route decrease only after the clock
// was set back.
func (earlier knownRoute) continueWith(target record.TargetMinute, minuteStartedAt time.Time) knownRoute {
	minuteEndedAt := minuteStartedAt.Add(minute.Length())
	route := knownRoute{Route: pinglog.Route{
		DestinationHopNumber: earlier.DestinationHopNumber,
		Hops:                 []pinglog.RouteHop{},
	}}
	hopCount := len(earlier.Hops)
	switch {
	case target.DestinationHopNumber > 0:
		route.DestinationHopNumber = &target.DestinationHopNumber
		hopCount = target.DestinationHopNumber - 1
	case earlier.DestinationHopNumber == nil:
		hopCount = target.RouterCount
	}
	hasOtherLength := earlier.DestinationHopNumber != nil && *earlier.DestinationHopNumber != *route.DestinationHopNumber
	isOtherRoute := hasOtherLength || hopCount < len(earlier.Hops)
	var changedAt time.Time
	if isOtherRoute {
		changedAt = minuteEndedAt
	}
	for hopNumber := 1; hopNumber <= hopCount; hopNumber++ {
		hop := earlier.hop(hopNumber)
		for _, router := range target.Routers {
			if router.HopNumber == hopNumber {
				hop = hop.continueWith(router, minuteEndedAt, isOtherRoute)
			}
		}
		changedAt = later(changedAt, hop.replacedAt)
		route.Hops = append(route.Hops, pinglog.RouteHop{HopNumber: hopNumber, Addresses: append([]string{}, hop.addresses...)})
		if hop.newRouter != nil {
			route.NewRouters = append(route.NewRouters, *hop.newRouter)
		}
	}
	if changedAt.IsZero() {
		changedAt = minuteStartedAt
	}
	route.RecordedAt = later(changedAt, earlier.RecordedAt)
	return route
}

type knownHop struct {
	addresses []string
	// newRouter is nil if only the known router responds.
	newRouter *newRouter
	// replacedAt is the time from which on the hop has only new addresses. It is zero if the hop kept its
	// addresses in the latest minute.
	replacedAt time.Time
}

func (route knownRoute) hop(hopNumber int) knownHop {
	var hop knownHop
	if hopNumber <= len(route.Hops) {
		hop.addresses = route.Hops[hopNumber-1].Addresses
	}
	for _, router := range route.NewRouters {
		if router.HopNumber == hopNumber {
			hop.newRouter = &router
		}
	}
	return hop
}

// continueWith returns the hop after a minute in which it was pinged. New addresses are added to the known
// ones if a known address responds again after them, because the routers then share the traffic. They replace
// the known addresses after answersOfANewRouter responses without them, or immediately if the length of the
// route changed in this minute. A hop that did not respond is not changed.
func (hop knownHop) continueWith(router record.RouterMinute, minuteEndedAt time.Time, isOtherRoute bool) knownHop {
	var newAddresses []string
	for _, address := range router.Addresses {
		if !slices.Contains(hop.addresses, address) {
			newAddresses = append(newAddresses, address)
		}
	}
	hasKnownAnswer := len(newAddresses) < len(router.Addresses)
	switch {
	case len(hop.addresses) == 0:
		return knownHop{addresses: joinAddresses(nil, newAddresses)}
	case hasKnownAnswer && hop.newRouter != nil && !isOtherRoute:
		addresses := joinAddresses(hop.addresses, hop.newRouter.Addresses)
		return knownHop{addresses: joinAddresses(addresses, newAddresses)}
	case len(newAddresses) == 0:
		return hop
	}
	waiting := newRouter{HopNumber: router.HopNumber, Since: minuteEndedAt}
	if hop.newRouter != nil {
		waiting = *hop.newRouter
	}
	waiting.Addresses = joinAddresses(waiting.Addresses, newAddresses)
	if !hasKnownAnswer {
		waiting.AnswerCount += router.Sent - router.Lost
	}
	if isOtherRoute || waiting.AnswerCount >= answersOfANewRouter {
		return knownHop{addresses: waiting.Addresses, replacedAt: waiting.Since}
	}
	return knownHop{addresses: hop.addresses, newRouter: &waiting}
}

// joinAddresses appends the addresses that are not yet known, up to maximumHopAddresses.
func joinAddresses(known []string, others []string) []string {
	addresses := slices.Clone(known)
	for _, address := range others {
		if !slices.Contains(addresses, address) && len(addresses) < maximumHopAddresses {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

func earlier(first time.Time, second time.Time) time.Time {
	if second.Before(first) {
		return second
	}
	return first
}

func later(first time.Time, second time.Time) time.Time {
	if second.After(first) {
		return second
	}
	return first
}
