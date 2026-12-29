package record

import (
	"time"

	"deriba/internal/sampler"
)

// target is a measured target with the state that determines which of its lost pings count.
type target struct {
	builder    *Builder
	Identifier string `json:"identifier"`
	// RouterCount and DestinationHop are the latest length of the route (see sampler.RouteLength).
	RouterCount    int `json:"router_count"`
	DestinationHop int `json:"destination_hop"`
	// SettlingSince is the end of the latest pause. While it is set, lost pings do not count. It becomes zero
	// with the first response or after decisionDelay.
	SettlingSince time.Time `json:"settling_since"`
	// Held contains the undecided lost pings to the target and to its routers. They count after the next
	// response of the target or after decisionDelay.
	Held []sampler.Ping `json:"held"`
	// IsSilent is true if the target has not responded for decisionDelay. Lost pings then count immediately.
	IsSilent bool `json:"is_silent"`
	// Silence contains the consecutive lost pings to the target itself. It is nil after a response.
	Silence *openSilence `json:"silence"`
	// LostNetwork is true if the computer lost its network after the latest response of the target. A pause
	// resets it, because Wi-Fi often disconnects shortly before a sleep.
	LostNetwork bool `json:"lost_network"`
	// EarlierSilences are the previous parts of a silence that network changes divided. They are recorded when
	// their lost pings count.
	EarlierSilences []*openSilence `json:"earlier_silences"`
	// BlockedSince is the time of the first ping in an uninterrupted series of blocked pings, or zero.
	BlockedSince time.Time `json:"blocked_since"`
}

// openSilence is a silence without its final record. It may still be too short to be recorded.
type openSilence struct {
	StartedAt time.Time `json:"started_at"`
	// EndedAt is zero while the silence continues.
	EndedAt   time.Time       `json:"ended_at"`
	LostPings int             `json:"lost_pings"`
	Failures  failureCounter  `json:"failures"`
	Address   string          `json:"address"`
	Network   sampler.Network `json:"network"`
	// FollowsNetworkLoss has the same meaning as in Silence.
	FollowsNetworkLoss bool `json:"follows_network_loss"`
	// IsRecorded is true if the silence has its first record.
	IsRecorded bool `json:"is_recorded"`
}

// beganWithChange returns true if the silence is attributed to the network change that was detected now. The
// sampler detects the loss of a network several seconds late, when pings are already lost. Silences that are
// still too short for a record are also attributed to the change.
func (silence *openSilence) beganWithChange(now time.Time, network sampler.Network) bool {
	const longestDelay = sampler.NetworkCheckInterval + time.Second
	isLateNotice := !network.IsConnected() && now.Sub(silence.StartedAt) <= longestDelay
	return isLateNotice || silence.LostPings < silenceLength
}

// beganWithoutNetworkAfter returns true if the silence began after moment and without a network.
func (silence *openSilence) beganWithoutNetworkAfter(moment time.Time) bool {
	return !silence.Network.IsConnected() && silence.StartedAt.After(moment)
}

// addPing expects the pings in the order in which they were sent.
func (target *target) addPing(ping sampler.Ping) {
	isDirect := ping.HopNumber == sampler.DirectPing
	isBlocked := ping.Outcome == sampler.OutcomeDiscarded && ping.Reason == sampler.ReasonBlocked
	if isDirect && !isBlocked {
		target.BlockedSince = time.Time{}
	}
	switch {
	case ping.Outcome == sampler.OutcomeDiscarded:
		if isDirect && isBlocked {
			if target.BlockedSince.IsZero() {
				target.BlockedSince = ping.SentAt
			}
			target.builder.addToMinute(target, ping)
		}
	case ping.Outcome == sampler.OutcomeAnswered:
		if isDirect {
			target.countHeldPings()
			target.endSilence(ping.SentAt, EndedByAnswer)
			target.SettlingSince = time.Time{}
			target.LostNetwork = false
		}
		target.builder.count(target, ping)
	case !target.SettlingSince.IsZero():
		// Lost pings do not count while the network reconnects after a pause.
	default:
		if isDirect {
			target.extendSilence(ping)
		}
		if target.IsSilent {
			target.builder.count(target, ping)
		} else {
			target.Held = append(target.Held, ping)
		}
	}
}

// passTimeUntil makes all decisions that depend on decisionDelay.
func (target *target) passTimeUntil(moment time.Time) {
	isSettlingOver := !target.SettlingSince.IsZero() && moment.Sub(target.SettlingSince) >= decisionDelay
	if isSettlingOver {
		target.SettlingSince = time.Time{}
	}
	hasWaitedLongEnough := len(target.Held) > 0 && moment.Sub(target.Held[0].SentAt) >= decisionDelay
	if hasWaitedLongEnough {
		target.countHeldPings()
		target.recordEarlierSilences()
		target.IsSilent = true
	}
	isBlocked := !target.BlockedSince.IsZero() && moment.Sub(target.BlockedSince) >= decisionDelay
	if isBlocked {
		target.endSilence(target.BlockedSince, EndedByBlock)
	}
	silence := target.Silence
	isLong := silence != nil && silence.LostPings >= silenceLength && moment.Sub(silence.StartedAt) >= decisionDelay
	if isLong && !silence.IsRecorded {
		silence.IsRecorded = true
		target.recordSilence(silence, EndedByNothing)
	}
}

// countHeldPings counts the lost pings that were undecided.
func (target *target) countHeldPings() {
	for _, ping := range target.Held {
		target.builder.count(target, ping)
	}
	target.Held = nil
}

// interrupt handles a pause. It discards undecided lost pings, because Wi-Fi often disconnects shortly before
// a sleep. For the same reason, it does not record a silence that began without a network during the last
// minute.
func (target *target) interrupt(pauseEndedAt time.Time, silenceEnd SilenceEnd) {
	target.Held = nil
	if target.Silence != nil && target.Silence.beganWithoutNetworkAfter(target.builder.now.Add(-decisionDelay)) {
		target.Silence = nil
	}
	if target.IsSilent {
		target.endSilence(target.builder.now, silenceEnd)
	}
	target.Silence = nil
	target.EarlierSilences = nil
	target.IsSilent = false
	target.LostNetwork = false
	target.SettlingSince = pauseEndedAt
	target.BlockedSince = time.Time{}
}

func (target *target) extendSilence(ping sampler.Ping) {
	if target.Silence == nil {
		target.Silence = &openSilence{
			StartedAt:          ping.SentAt,
			Address:            ping.Address,
			Network:            target.builder.network,
			FollowsNetworkLoss: target.LostNetwork && target.builder.network.IsConnected(),
		}
	}
	target.Silence.LostPings++
	target.Silence.Failures.add(ping)
}

// divideSilence begins a new silence when the computer disconnects or reconnects. The previous part is
// recorded later if its lost pings are still undecided.
func (target *target) divideSilence(now time.Time, network sampler.Network) {
	silence := target.Silence
	if silence == nil {
		return
	}
	if silence.beganWithChange(now, network) {
		silence.Network = network
		silence.FollowsNetworkLoss = network.IsConnected()
		return
	}
	silence.EndedAt = now
	target.EarlierSilences = append(target.EarlierSilences, silence)
	if target.IsSilent {
		target.recordEarlierSilences()
	}
	target.Silence = &openSilence{
		StartedAt:          now,
		Address:            silence.Address,
		Network:            network,
		FollowsNetworkLoss: network.IsConnected(),
	}
}

func (target *target) recordEarlierSilences() {
	for _, silence := range target.EarlierSilences {
		target.recordSilence(silence, EndedByNetworkChange)
	}
	target.EarlierSilences = nil
}

// endSilence ends the current silence and records it if it contains at least silenceLength lost pings.
func (target *target) endSilence(endedAt time.Time, endedBy SilenceEnd) {
	target.IsSilent = false
	target.recordEarlierSilences()
	silence := target.Silence
	if silence == nil {
		return
	}
	if silence.LostPings >= silenceLength {
		silence.EndedAt = endedAt
		target.recordSilence(silence, endedBy)
	}
	target.Silence = nil
}

func (target *target) recordSilence(silence *openSilence, endedBy SilenceEnd) {
	reason, message := silence.Failures.mostFrequent()
	target.builder.record(Silence{
		TargetIdentifier:   target.Identifier,
		StartedAt:          silence.StartedAt,
		EndedAt:            silence.EndedAt,
		EndedBy:            endedBy,
		LostPings:          silence.LostPings,
		Reason:             reason,
		Message:            message,
		Address:            silence.Address,
		Network:            silence.Network,
		FollowsNetworkLoss: silence.FollowsNetworkLoss,
	})
}
