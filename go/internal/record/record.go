// Package record converts the observations of a sampler to records: finished minutes, silences of targets,
// pauses of the measurement, network changes and corrections of the clock.
//
// The rules prevent false alarms when a laptop sleeps. Wi-Fi often disconnects a few seconds before a sleep
// and reconnects up to a minute after it. Therefore, a lost ping does not count until its target responds
// again or a minute has elapsed. In the meantime, the ping is undecided. If the computer sleeps first, the ping
// is ignored, unless the target had already been silent for a minute. Pings lost in the first minute after a
// sleep are ignored until the target responds.
//
// Builder uses only the observations, not the current time. Reading the same observations from a file results
// in the same records.
package record

import (
	"time"

	"deriba/internal/link"
	"deriba/internal/sampler"
)

// Record is a Minute, a Silence, a Pause, a NetworkChange or a ClockSetBack.
type Record interface {
	isRecord()
}

// Minute contains the results of all targets in one minute. If the computer was awake, the minute has a
// record even without pings. After the clock was set back, a minute can have a second record, which replaces
// the first one.
type Minute struct {
	StartedAt time.Time
	// Link describes the link between the computer and its router. It is nil without a sample.
	Link    *link.Sample
	Targets []TargetMinute
}

type TargetMinute struct {
	TargetIdentifier string
	// Address is the latest address that was pinged.
	Address string
	Statistics
	// RouterCount is the number of routers on the route to the target. It is 0 if the route is not measured or
	// not known yet.
	RouterCount int
	// DestinationHopNumber is the hop number of the target. It is 0 if the route is not measured or the number
	// is unknown.
	DestinationHopNumber int
	// Routers contains the routers that were pinged, sorted by hop number.
	Routers []RouterMinute
}

type RouterMinute struct {
	HopNumber int
	// Addresses contains the addresses that responded, the most frequent one first. There are several if routers
	// share the traffic, and none if the router did not respond.
	Addresses []string
	Statistics
}

// silenceLength is the smallest number of consecutive lost pings that form a silence.
const silenceLength = 3

// Silence is a period in which at least silenceLength consecutive pings to a target were lost. After a
// minute, it receives a first record, and another one at its end. Both have the same TargetIdentifier and
// StartedAt.
type Silence struct {
	TargetIdentifier string
	// StartedAt is the time of the first lost ping, or of the network change that divided a longer silence.
	StartedAt time.Time
	// EndedAt is the time of the first answered ping or of another event that ended the silence. It is zero
	// while the silence continues.
	EndedAt time.Time
	EndedBy SilenceEnd
	// LostPings includes pings that could not be sent.
	LostPings int
	// Reason is the most frequent reason of the lost pings, and Message is the latest message with that reason.
	Reason  sampler.Reason
	Message string
	// Address is the address that was pinged at the start.
	Address string
	// Network is the network during the silence. It is empty if the loss of the network caused the silence.
	Network sampler.Network
	// FollowsNetworkLoss is true if the computer reconnected to Network immediately before or at the start of
	// the silence. The disconnection itself may have been too short for a silence.
	FollowsNetworkLoss bool
}

type SilenceEnd string

const (
	// EndedByNothing marks a silence that continues.
	EndedByNothing       SilenceEnd = ""
	EndedByAnswer        SilenceEnd = "answer"
	EndedBySleep         SilenceEnd = "sleep"
	EndedByNetworkChange SilenceEnd = "network_change"
	EndedByClockChange   SilenceEnd = "clock_change"
	// EndedByBlock means that the computer no longer permits Deriba to send pings. The state of the target is
	// then unknown.
	EndedByBlock SilenceEnd = "blocked"
	// EndedByStop means that the target was removed or that the recorder was not running.
	EndedByStop SilenceEnd = "stop"
)

// Pause is a period without measurements. A sleeping computer occasionally wakes for a few seconds, so
// consecutive sleeps form one pause unless a ping counted between them. The pause is recorded when the first
// ping after it counts, or after two minutes. A clock that is set forward also appears as a sleep.
type Pause struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// Cause is the cause of the first sleep or stop in the pause.
	Cause sampler.PauseCause `json:"cause"`
}

type NetworkChange struct {
	At time.Time
	// Network is the network after the change.
	Network sampler.Network
}

// ClockSetBack is a backward correction of the clock by at least a minute. Earlier records can contain times
// that are too late.
type ClockSetBack struct {
	From time.Time
	To   time.Time
}

func (Minute) isRecord()        {}
func (Silence) isRecord()       {}
func (Pause) isRecord()         {}
func (NetworkChange) isRecord() {}
func (ClockSetBack) isRecord()  {}
