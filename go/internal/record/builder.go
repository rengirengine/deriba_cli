package record

import (
	"maps"
	"slices"
	"time"

	"deriba/internal/link"
	"deriba/internal/minute"
	"deriba/internal/sampler"
)

var minuteLength = minute.Length()

// These durations depend on minuteLength, because some tests shorten a minute.
var (
	// decisionDelay is the time after which a lost ping counts even without a later response of its target.
	// After a pause, lost pings are ignored for the same time, because the network needs time to reconnect.
	decisionDelay = minuteLength
	// shortestStop is the shortest time without a running recorder that is recorded as a pause. A restart with a
	// new configuration takes less time and must not end a silence.
	shortestStop = minuteLength / 6
	// shortestClockChange is the shortest backward correction of the clock that causes a ClockSetBack. After a
	// smaller one, Builder.now remains unchanged until the clock has caught up.
	shortestClockChange = minuteLength
	// longestStep limits the time between two observations. Longer times occur only in a damaged log and would
	// create an enormous number of minutes.
	longestStep = 24 * 60 * minuteLength
)

// Builder calculates the records. The recorder calls Start before the first observation and whenever a new
// sampler starts, and it calls Add for each observation.
type Builder struct {
	targets []*target
	// waiting contains the unprocessed observations, sorted by time. The sampler reports a response before the
	// loss of an earlier ping, whose timeout is still running.
	waiting []waitingObservation
	// now is the time up to which all observations are processed.
	now     time.Time
	minutes []*openMinute
	// pause is the latest pause, until a ping counts after it.
	pause   *Pause
	network sampler.Network
	// knowsNetwork is false until the first NetworkChange.
	knowsNetwork bool
	// connectedNetwork is the latest network with a route to the internet.
	connectedNetwork sampler.Network
	records          []Record
}

// waitingObservation is an observation with the time by which it is sorted. One of the pointers is not nil.
type waitingObservation struct {
	At            time.Time              `json:"at"`
	Ping          *sampler.Ping          `json:"ping,omitempty"`
	RouteLength   *sampler.RouteLength   `json:"route_length,omitempty"`
	NetworkChange *sampler.NetworkChange `json:"network_change,omitempty"`
}

type openMinute struct {
	StartedAt time.Time                `json:"started_at"`
	Targets   map[string]*targetSeries `json:"targets"`
	Link      *link.SampleDocument     `json:"link"`
}

func (minute *openMinute) endsAt() time.Time {
	return minute.StartedAt.Add(minuteLength)
}

// targetSeries contains the pings to a target and to its routers in one minute.
type targetSeries struct {
	Direct         series          `json:"direct"`
	Routers        map[int]*series `json:"routers"`
	RouterCount    int             `json:"router_count"`
	DestinationHop int             `json:"destination_hop"`
}

// Start begins the measurement or continues it with a new list of targets. If at least shortestStop has
// elapsed since the last observation, it records a pause.
func (builder *Builder) Start(targetIdentifiers []string, at time.Time) {
	builder.processWaiting(nil)
	gap := at.Sub(builder.now)
	switch {
	case builder.now.IsZero():
		builder.beginAt(at)
	case gap <= -shortestClockChange:
		builder.setClockBack(ClockSetBack{From: builder.now, To: at})
	case gap >= shortestStop:
		builder.interrupt(Pause{StartedAt: builder.now, EndedAt: at, Cause: sampler.PausedByStop})
	default:
		builder.passTimeUntil(at)
	}
	builder.setTargets(targetIdentifiers)
}

// setTargets replaces the targets. Remaining targets keep their state.
func (builder *Builder) setTargets(identifiers []string) {
	previous := builder.targets
	builder.targets = nil
	for _, identifier := range identifiers {
		position := slices.IndexFunc(previous, func(target *target) bool { return target.Identifier == identifier })
		if position < 0 {
			builder.targets = append(builder.targets, &target{builder: builder, Identifier: identifier, SettlingSince: builder.now})
			continue
		}
		builder.targets = append(builder.targets, previous[position])
		previous = slices.Delete(previous, position, position+1)
	}
	for _, removed := range previous {
		removed.countHeldPings()
		removed.endSilence(builder.now, EndedByStop)
	}
}

// Add must be called in the order in which the sampler made the observations.
func (builder *Builder) Add(observation sampler.Observation) {
	switch observation := observation.(type) {
	case sampler.Ping:
		builder.wait(waitingObservation{At: observation.SentAt, Ping: &observation})
	case sampler.RouteLength:
		builder.wait(waitingObservation{At: observation.At, RouteLength: &observation})
	case sampler.NetworkChange:
		builder.wait(waitingObservation{At: observation.At, NetworkChange: &observation})
	case sampler.Pause:
		builder.processWaiting(nil)
		builder.interrupt(Pause{StartedAt: observation.StartedAt, EndedAt: observation.EndedAt, Cause: observation.Cause})
	case sampler.ClockSetBack:
		builder.processWaiting(nil)
		if observation.From.Sub(observation.To) >= shortestClockChange {
			builder.setClockBack(ClockSetBack{From: observation.From, To: observation.To})
		}
	}
}

// AddLink stores the sample of the minute that began at minuteStartedAt. It ignores samples for finished
// minutes.
func (builder *Builder) AddLink(minuteStartedAt time.Time, sample link.Sample) {
	minute := builder.minuteAt(minuteStartedAt)
	if minute != nil {
		document := sample.Document()
		minute.Link = &document
	}
}

// Advance processes the observations before completeUntil. All pings sent before that time must have been
// added (see sampler.Sampler.CompleteUntil).
func (builder *Builder) Advance(completeUntil time.Time) {
	builder.processWaiting(&completeUntil)
	builder.passTimeUntil(completeUntil)
}

// Networks returns the networks that later records may contain.
func (builder *Builder) Networks() []sampler.Network {
	networks := []sampler.Network{builder.network}
	for _, target := range builder.targets {
		for _, silence := range target.EarlierSilences {
			networks = append(networks, silence.Network)
		}
		if target.Silence != nil {
			networks = append(networks, target.Silence.Network)
		}
	}
	for _, observation := range builder.waiting {
		if observation.NetworkChange != nil {
			networks = append(networks, observation.NetworkChange.Network)
		}
	}
	return networks
}

// OpenSilence identifies a silence that has a record but has not ended.
type OpenSilence struct {
	TargetIdentifier string
	StartedAt        time.Time
}

func (builder *Builder) OpenSilences() []OpenSilence {
	var silences []OpenSilence
	for _, target := range builder.targets {
		if target.Silence != nil && target.Silence.IsRecorded {
			silences = append(silences, OpenSilence{TargetIdentifier: target.Identifier, StartedAt: target.Silence.StartedAt})
		}
	}
	return silences
}

// Take returns the finished records and removes them from the builder.
func (builder *Builder) Take() []Record {
	taken := builder.records
	builder.records = nil
	return taken
}

// wait inserts the observation after all others with an earlier or equal time.
func (builder *Builder) wait(observation waitingObservation) {
	position := len(builder.waiting)
	for position > 0 && builder.waiting[position-1].At.After(observation.At) {
		position--
	}
	builder.waiting = slices.Insert(builder.waiting, position, observation)
}

// processWaiting processes the observations before the limit, or all of them if the limit is nil.
func (builder *Builder) processWaiting(limit *time.Time) {
	processed := 0
	for _, observation := range builder.waiting {
		if limit != nil && !observation.At.Before(*limit) {
			break
		}
		builder.passTimeUntil(observation.At)
		builder.process(observation)
		processed++
	}
	builder.waiting = slices.Delete(builder.waiting, 0, processed)
}

func (builder *Builder) process(observation waitingObservation) {
	switch {
	case observation.Ping != nil:
		target := builder.findTarget(observation.Ping.TargetIdentifier)
		if target != nil {
			ping := *observation.Ping
			// After a small correction of the clock, the minute of SentAt may already be finished.
			ping.SentAt = builder.now
			target.addPing(ping)
		}
	case observation.RouteLength != nil:
		target := builder.findTarget(observation.RouteLength.TargetIdentifier)
		if target != nil {
			target.RouterCount = observation.RouteLength.RouterCount
			target.DestinationHop = observation.RouteLength.DestinationHopNumber
		}
	case observation.NetworkChange != nil:
		builder.changeNetwork(observation.NetworkChange.Network)
	}
}

func (builder *Builder) findTarget(identifier string) *target {
	for _, target := range builder.targets {
		if target.Identifier == identifier {
			return target
		}
	}
	return nil
}

// changeNetwork ends or divides the silences, because a silence belongs to a single network. Before a change
// to a different network, lost pings count immediately. After the loss of a network, they remain undecided,
// because Wi-Fi often disconnects shortly before a sleep. Samplers also report the network when they start,
// so the network may be unchanged.
func (builder *Builder) changeNetwork(network sampler.Network) {
	if builder.knowsNetwork && network == builder.network {
		return
	}
	isOtherNetwork := builder.connectedNetwork.IsConnected() && network.IsConnected() && !network.IsSameAs(builder.connectedNetwork)
	isOtherState := network.IsConnected() != builder.network.IsConnected()
	for _, target := range builder.targets {
		if !network.IsConnected() && target.SettlingSince.IsZero() {
			target.LostNetwork = true
		}
		switch {
		case isOtherNetwork:
			target.countHeldPings()
			target.endSilence(builder.now, EndedByNetworkChange)
			// The sampler reports the length of the route in the new network after it has found the target there.
			target.RouterCount = 0
			target.DestinationHop = 0
		case isOtherState:
			target.divideSilence(builder.now, network)
		}
	}
	builder.knowsNetwork = true
	builder.network = network
	if network.IsConnected() {
		builder.connectedNetwork = network
	}
	builder.record(NetworkChange{At: builder.now, Network: network})
}

// interrupt handles a period without measurements.
func (builder *Builder) interrupt(pause Pause) {
	builder.passTimeUntil(pause.StartedAt)
	silenceEnd := EndedBySleep
	if pause.Cause == sampler.PausedByStop {
		silenceEnd = EndedByStop
	}
	for _, target := range builder.targets {
		target.interrupt(pause.EndedAt, silenceEnd)
	}
	if builder.pause == nil {
		builder.pause = &pause
	} else {
		builder.pause.EndedAt = pause.EndedAt
	}
	// Minutes entirely within the pause are not recorded. The pause can end before builder.now, which does not
	// advance after a small backward correction of the clock.
	if pause.EndedAt.After(builder.now) {
		builder.now = pause.EndedAt
	}
	builder.finishMinutes()
	builder.openMinute(builder.now)
}

// setClockBack finishes all open minutes and continues at the earlier time.
func (builder *Builder) setClockBack(change ClockSetBack) {
	for _, target := range builder.targets {
		target.interrupt(change.To, EndedByClockChange)
	}
	for _, minute := range builder.minutes {
		builder.record(builder.finishedMinute(minute))
	}
	builder.minutes = nil
	if builder.pause != nil {
		// Computers often start with a wrong clock and correct it after the network is connected. The end of the
		// pause is therefore corrected by the same amount.
		endedAt := builder.pause.EndedAt.Add(change.To.Sub(change.From))
		if endedAt.After(builder.pause.StartedAt) {
			builder.pause.EndedAt = endedAt
		}
	}
	builder.finishPause()
	builder.record(change)
	builder.beginAt(change.To)
}

func (builder *Builder) beginAt(moment time.Time) {
	builder.now = moment
	builder.openMinute(moment)
}

// passTimeUntil advances the builder. It ignores earlier times.
func (builder *Builder) passTimeUntil(moment time.Time) {
	if !moment.After(builder.now) {
		return
	}
	if moment.Sub(builder.now) > longestStep {
		builder.interrupt(Pause{StartedAt: builder.now, EndedAt: moment, Cause: sampler.PausedByStop})
		return
	}
	for {
		next := builder.minutes[len(builder.minutes)-1].endsAt()
		if next.After(moment) {
			break
		}
		builder.openMinute(next)
	}
	builder.now = moment
	for _, target := range builder.targets {
		target.passTimeUntil(moment)
	}
	if builder.pause != nil && moment.Sub(builder.pause.EndedAt) >= 2*decisionDelay {
		// Even a lost ping would count by now. Either the computer blocks all pings, or there are no targets.
		builder.finishPause()
	}
	builder.finishMinutes()
}

func (builder *Builder) openMinute(moment time.Time) {
	startedAt := moment.Truncate(minuteLength)
	if builder.minuteAt(startedAt) == nil {
		builder.minutes = append(builder.minutes, &openMinute{StartedAt: startedAt, Targets: map[string]*targetSeries{}})
	}
}

func (builder *Builder) minuteAt(moment time.Time) *openMinute {
	startedAt := moment.Truncate(minuteLength)
	for _, minute := range builder.minutes {
		if minute.StartedAt.Equal(startedAt) {
			return minute
		}
	}
	return nil
}

// finishMinutes records the minutes that have ended. Minutes with undecided lost pings remain open.
func (builder *Builder) finishMinutes() {
	for len(builder.minutes) > 0 {
		minute := builder.minutes[0]
		if minute.endsAt().After(builder.now) || builder.holdsPingBefore(minute.endsAt()) {
			return
		}
		builder.record(builder.finishedMinute(minute))
		builder.minutes = builder.minutes[1:]
	}
}

func (builder *Builder) holdsPingBefore(moment time.Time) bool {
	for _, target := range builder.targets {
		if len(target.Held) > 0 && target.Held[0].SentAt.Before(moment) {
			return true
		}
	}
	return false
}

func (builder *Builder) record(record Record) {
	builder.records = append(builder.records, record)
}

func (builder *Builder) finishPause() {
	if builder.pause != nil {
		builder.record(*builder.pause)
		builder.pause = nil
	}
}

// count adds a ping to its minute. The first ping that counts after a pause also causes the record of the
// pause.
func (builder *Builder) count(target *target, ping sampler.Ping) {
	builder.finishPause()
	builder.addToMinute(target, ping)
}

func (builder *Builder) addToMinute(target *target, ping sampler.Ping) {
	minute := builder.minuteAt(ping.SentAt)
	if minute == nil {
		panic("record: a minute must stay open until all of its pings have been decided")
	}
	minute.seriesOf(target.Identifier, ping.HopNumber).add(ping)
	collected := minute.Targets[target.Identifier]
	collected.RouterCount = target.RouterCount
	collected.DestinationHop = target.DestinationHop
}

// seriesOf returns the series of a target, or of one of its routers if hopNumber is not 0.
func (minute *openMinute) seriesOf(targetIdentifier string, hopNumber int) *series {
	target, isKnown := minute.Targets[targetIdentifier]
	if !isKnown {
		target = &targetSeries{Routers: map[int]*series{}}
		minute.Targets[targetIdentifier] = target
	}
	if hopNumber == sampler.DirectPing {
		return &target.Direct
	}
	router, isKnown := target.Routers[hopNumber]
	if !isKnown {
		router = &series{}
		target.Routers[hopNumber] = router
	}
	return router
}

// finishedMinute returns the record of a minute. The current targets come first in their order, followed by
// targets that were removed during the minute.
func (builder *Builder) finishedMinute(minute *openMinute) Minute {
	finished := Minute{StartedAt: minute.StartedAt}
	if minute.Link != nil {
		sample := minute.Link.Sample()
		finished.Link = &sample
	}
	for _, target := range builder.targets {
		collected, hasPings := minute.Targets[target.Identifier]
		if !hasPings {
			collected = &targetSeries{}
		}
		finished.Targets = append(finished.Targets, collected.targetMinute(target.Identifier))
		delete(minute.Targets, target.Identifier)
	}
	for _, identifier := range slices.Sorted(maps.Keys(minute.Targets)) {
		finished.Targets = append(finished.Targets, minute.Targets[identifier].targetMinute(identifier))
	}
	return finished
}

func (collected *targetSeries) targetMinute(identifier string) TargetMinute {
	result := TargetMinute{
		TargetIdentifier:     identifier,
		Address:              collected.Direct.LatestAddress,
		Statistics:           collected.Direct.statistics(),
		RouterCount:          collected.RouterCount,
		DestinationHopNumber: collected.DestinationHop,
	}
	for _, hopNumber := range slices.Sorted(maps.Keys(collected.Routers)) {
		router := collected.Routers[hopNumber]
		result.Routers = append(result.Routers, RouterMinute{
			HopNumber:  hopNumber,
			Addresses:  router.addresses(),
			Statistics: router.statistics(),
		})
	}
	return result
}
