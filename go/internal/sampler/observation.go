package sampler

import "time"

// Observation is a Ping, a Pause, a ClockSetBack, a NetworkChange or a RouteLength.
type Observation interface {
	isObservation()
}

type Outcome string

const (
	OutcomeAnswered Outcome = "answered"
	// OutcomeLost applies to pings without a response before the timeout and to failed checks.
	OutcomeLost    Outcome = "lost"
	OutcomeNotSent Outcome = "not_sent"
	// OutcomeDiscarded applies to pings without a usable result. They must not be counted as sent or as lost.
	OutcomeDiscarded Outcome = "discarded"
)

// Reason explains every outcome except OutcomeAnswered.
type Reason string

// Reasons for lost pings and for pings that were not sent.
const (
	ReasonNoAnswer Reason = "no_answer"
	// ReasonRefused means that the server refused the connection.
	ReasonRefused Reason = "refused"
	// ReasonWrongAnswer means that the response reports an error or lacks the expected text.
	ReasonWrongAnswer Reason = "wrong_answer"
	// ReasonNoAddress means that the address of the host is unknown.
	ReasonNoAddress Reason = "no_address"
	// ReasonNoRoute means that the computer does not have a route to the address, for example without a network
	// connection.
	ReasonNoRoute Reason = "no_route"
	// ReasonSendFailed means that the network interface did not accept the ping.
	ReasonSendFailed Reason = "send_failed"
	// ReasonFailed applies to all other errors of a check.
	ReasonFailed Reason = "failed"
)

// Reasons for discarded pings.
const (
	// ReasonBlocked means that the computer prevented Deriba from sending the ping, for example because of a
	// missing permission. The network is not the cause.
	ReasonBlocked        Reason = "blocked"
	ReasonSlept          Reason = "slept"
	ReasonClockSetBack   Reason = "clock_set_back"
	ReasonNetworkChanged Reason = "network_changed"
	ReasonStopped        Reason = "stopped"
	// ReasonBeyondRoute applies to pings to a hop after the end of the route, where a router does not exist.
	ReasonBeyondRoute Reason = "beyond_route"
)

// DirectPing is the hop number of pings to the target itself.
const DirectPing = 0

// Ping is a ping or a check that has ended. The state that the package record stores contains the JSON forms
// of the observations.
type Ping struct {
	TargetIdentifier string `json:"target_identifier"`
	// HopNumber is 0 for a ping to the target itself. For a ping to a router, it is the time to live.
	HopNumber int `json:"hop_number"`
	// Position counts the pings to the target from 0. All pings of a sweep over the routers have the same
	// position.
	Position int       `json:"position"`
	SentAt   time.Time `json:"sent_at"`
	// Interval is the planned time between two pings of this kind.
	Interval time.Duration `json:"interval_nanoseconds"`
	Outcome  Outcome       `json:"outcome"`
	// Reason is empty for OutcomeAnswered.
	Reason Reason `json:"reason"`
	// RoundTripTime is 0 for every outcome except OutcomeAnswered.
	RoundTripTime time.Duration `json:"round_trip_time_nanoseconds"`
	// Address is the address that was pinged. For a ping to a router, it is the address of the router that
	// responded, or empty.
	Address string `json:"address"`
	// Message describes the error.
	Message string `json:"message"`
}

// Pause is a period without measurements.
type Pause struct {
	StartedAt time.Time
	EndedAt   time.Time
	Cause     PauseCause
}

type PauseCause string

const (
	// PausedBySleep means that the computer slept or that the clock was set forward. The sampler cannot
	// distinguish these cases.
	PausedBySleep PauseCause = "sleep"
	// PausedByStop means that the program did not run while the computer was awake.
	PausedByStop PauseCause = "stop"
)

// ClockSetBack is recorded when the clock was set back by more than ClockTolerance.
type ClockSetBack struct {
	From time.Time
	To   time.Time
}

// NetworkChange is a change of the path to the internet. The first one describes the initial path.
type NetworkChange struct {
	At      time.Time `json:"at"`
	Network Network   `json:"network"`
}

// RouteLength describes where the route to a target ends. The sampler records it after the first search and
// after each change.
type RouteLength struct {
	TargetIdentifier string    `json:"target_identifier"`
	At               time.Time `json:"at"`
	// RouterCount is the number of routers that the sampler pings.
	RouterCount int `json:"router_count"`
	// DestinationHopNumber is the hop number of the target. It is 0 if the target does not respond to pings with
	// a limited time to live.
	DestinationHopNumber int `json:"destination_hop_number"`
}

func (Ping) isObservation()          {}
func (Pause) isObservation()         {}
func (ClockSetBack) isObservation()  {}
func (NetworkChange) isObservation() {}
func (RouteLength) isObservation()   {}
