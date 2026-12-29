package sampler

import (
	"math"
	"net/netip"
	"time"
)

// never represents an event that is not scheduled.
const never = time.Duration(math.MaxInt64)

// Pace is the time between the starts of two pings.
type Pace struct {
	Normal time.Duration
	// Saving applies while the computer saves energy.
	Saving time.Duration
}

// FixedPace returns a pace that does not change while the computer saves energy.
func FixedPace(interval time.Duration) Pace {
	return Pace{Normal: interval, Saving: interval}
}

func (pace Pace) interval(isSaving bool) time.Duration {
	if isSaving {
		return pace.Saving
	}
	return pace.Normal
}

type Target struct {
	Identifier string
	// KnownAddress is the address that the previous sampler used for the same host in the same network, or
	// empty. With this address, the first ping does not have to wait for a DNS lookup, which can also fail.
	KnownAddress string
	// IsCheck is true for a target that is measured with a connection or a query, such as a web page. Checks of
	// the same target do not overlap.
	IsCheck bool
	Pace    Pace
	// Timeout is the longest time that a ping waits for its response.
	Timeout time.Duration
	// RoutePace is the pace of the sweeps over the routers. It is zero if the route is not measured.
	RoutePace Pace
	// MaximumHops is the largest time to live that a search for the target uses.
	MaximumHops int
	// PingCount limits the number of pings and the number of sweeps. The value 0 stands for an unlimited
	// measurement.
	PingCount int
}

// addressLifetime is the time after which the sampler looks up the address of a host again.
const addressLifetime = 5 * time.Minute

// Failed lookups and searches are repeated after firstRetryDelay. The delay then doubles until it reaches the
// longest delay. Lookups are repeated more often, because a target without an address cannot be measured.
const (
	firstRetryDelay    = 10 * time.Second
	longestLookupDelay = time.Minute
	longestSearchDelay = 5 * time.Minute
)

// nextRetryDelay returns the delay after another failure. The argument delay is the previous delay, or 0 for
// the first failure.
func nextRetryDelay(delay time.Duration, longest time.Duration) time.Duration {
	if delay == 0 {
		return firstRetryDelay
	}
	return min(2*delay, longest)
}

type address struct {
	// text is empty while the address is unknown.
	text string
	// network is the network in which the address was looked up.
	network Network
	// failure is the failure of the latest lookup. It is nil before the end of the first lookup and after a
	// successful lookup.
	failure *Failure
	// lookupNumber is the number of the running lookup, or 0. The results of other lookups are ignored.
	lookupNumber uint64
	lookupDueAt  time.Duration
	retryDelay   time.Duration
}

// isPending returns true if the address is unknown because the first lookup has not ended.
func (address *address) isPending() bool {
	return address.text == "" && address.failure == nil
}

func (address *address) startLookup(number uint64) {
	address.lookupNumber = number
	address.lookupDueAt = never
}

// endLookup stores the result of a lookup. If the lookup failed, the previous address remains in use as long
// as it is valid in the current network, because a failure of the DNS server does not change the address of
// the host.
func (address *address) endLookup(text string, failure *Failure, network Network, now time.Duration) {
	address.lookupNumber = 0
	if failure == nil {
		address.text = text
		address.network = network
		address.failure = nil
		address.retryDelay = 0
		address.lookupDueAt = now + addressLifetime
		return
	}
	address.failure = failure
	if !address.isValidIn(network) {
		address.text = ""
	}
	address.retryDelay = nextRetryDelay(address.retryDelay, longestLookupDelay)
	address.lookupDueAt = now + address.retryDelay
}

// isValidIn returns true if the address refers to the same computer in this network. A private address, such
// as that of a router, can belong to another computer in another network. A public address is valid in every
// network.
func (address *address) isValidIn(network Network) bool {
	parsed, err := netip.ParseAddr(address.text)
	isPublic := err == nil && parsed.IsGlobalUnicast() && !parsed.IsPrivate()
	return isPublic || network.IsSameAs(address.network)
}

// expire makes the next lookup due immediately, without a retry delay. The result of a running lookup is
// ignored, because it may come from the previous network.
func (address *address) expire(now time.Duration) {
	address.lookupNumber = 0
	address.lookupDueAt = now
	address.retryDelay = 0
}

type sampledTarget struct {
	Target
	address   address
	pings     schedule
	pingCount int
	// openPingCount does not include the pings to the routers.
	openPingCount int
	// isAnswering is true if the latest ping to the target itself received a response.
	isAnswering bool
	// route is nil if the route is not measured.
	route *route
}

func (target *sampledTarget) hasPingsLeft() bool {
	return target.PingCount == 0 || target.pingCount < target.PingCount
}

// nextPingAt returns the time at which the next ping is due. It returns never after the last ping, and while
// the target waits for its first lookup or for the end of a check. Another event ends these waits.
func (target *sampledTarget) nextPingAt() time.Duration {
	isWaitingForCheck := target.IsCheck && target.openPingCount > 0
	if !target.hasPingsLeft() || target.address.isPending() || isWaitingForCheck {
		return never
	}
	return target.pings.dueAt
}

// nextRouterPingAt returns the time at which the next ping to a router is due. A new sweep also waits for the
// next turn. The routers are not pinged while the address of the target is unknown.
func (target *sampledTarget) nextRouterPingAt(nextTurnAt time.Duration) time.Duration {
	route := target.route
	switch {
	case route == nil || target.address.text == "":
		return never
	case route.hasUnsentPings():
		return route.sweep.nextPingAt
	case route.sweep == nil && route.hasSweepsLeft(target.PingCount):
		return max(route.schedule.dueAt, nextTurnAt)
	}
	return never
}

// hasSweepsToAwait returns true while a limited target still has to ping routers. It returns false if the
// next sweep would not ping any hop.
func (target *sampledTarget) hasSweepsToAwait(nextTurnAt time.Duration) bool {
	nextAt := target.nextRouterPingAt(nextTurnAt)
	if nextAt == never {
		return false
	}
	route := target.route
	isEmpty := route.sweep == nil && route.destinationHop == 0 && route.lastRouterHop == 0 && nextAt < route.searchDueAt
	return !isEmpty
}

// nextDueAt returns the next time at which the sampler must act for the target. It does not consider the
// timeouts of open pings.
func (target *sampledTarget) nextDueAt(nextTurnAt time.Duration) time.Duration {
	return min(target.address.lookupDueAt, target.nextPingAt(), target.nextRouterPingAt(nextTurnAt))
}
