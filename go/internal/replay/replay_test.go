package replay

import (
	"flag"
	"fmt"
	"slices"
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/sampler"
)

var playStart = time.Date(2026, time.March, 2, 7, 30, 0, 0, time.UTC)

// recording contains the results of a simulation.
type recording struct {
	builder        record.Builder
	pings          []sampler.Ping
	sleeps         []sampler.Pause
	networkChanges []sampler.NetworkChange
	// interruptions contains the times at which open pings were discarded, by reason.
	interruptions map[sampler.Reason][]time.Time
	records       []record.Record
	outages       []Outage
	computer      *computer
	fates         []fate
}

func targetIdentifiers() []string {
	var identifiers []string
	for _, target := range targets {
		identifiers = append(identifiers, target.document.TargetIdentifier)
	}
	return identifiers
}

func playAndRecord(periods []Period, seed uint64) *recording {
	recording := &recording{
		computer:      newComputer(newPlan(), playStart, seed),
		interruptions: map[sampler.Reason][]time.Time{},
	}
	identifiers := targetIdentifiers()
	recording.computer.start = func(at time.Time) {
		recording.interrupted(sampler.ReasonStopped, at)
		recording.builder.Start(identifiers, at)
	}
	recording.computer.receive = recording.receive
	recording.computer.receiveFate = func(fate fate) {
		recording.fates = append(recording.fates, fate)
	}
	recording.outages = recording.computer.play(periods)
	recording.interrupted(sampler.ReasonStopped, recording.computer.now.Wall)
	// A final sleep finishes all minutes.
	end := recording.computer.now.Wall
	recording.receive([]sampler.Observation{sampler.Pause{StartedAt: end, EndedAt: end.Add(time.Hour)}}, end)
	return recording
}

func (recording *recording) interrupted(reason sampler.Reason, at time.Time) {
	recording.interruptions[reason] = append(recording.interruptions[reason], at)
}

func (recording *recording) receive(observations []sampler.Observation, completeUntil time.Time) {
	for _, observation := range observations {
		recording.builder.Add(observation)
		switch observation := observation.(type) {
		case sampler.Ping:
			recording.pings = append(recording.pings, observation)
		case sampler.Pause:
			recording.sleeps = append(recording.sleeps, observation)
			recording.interrupted(sampler.ReasonSlept, observation.StartedAt)
		case sampler.NetworkChange:
			recording.networkChanges = append(recording.networkChanges, observation)
			recording.interrupted(sampler.ReasonNetworkChanged, observation.At)
		}
	}
	recording.builder.Advance(completeUntil)
	recording.records = append(recording.records, recording.builder.Take()...)
}

// silences returns the records of the silences that have ended.
func (recording *recording) silences() []record.Silence {
	var silences []record.Silence
	for _, entry := range recording.records {
		silence, isSilence := entry.(record.Silence)
		if isSilence && silence.EndedBy != record.EndedByNothing {
			silences = append(silences, silence)
		}
	}
	return silences
}

// networkCount is the number of simulated networks. Before a release, use several of them, for example with
// the option -networks 12.
var networkCount = flag.Uint64("networks", 1, "the number of invented networks with which the week is played")

func TestTheWeekGivesTheRightRecords(t *testing.T) {
	periods := Week()
	if testing.Short() {
		periods = Day(3)
	}
	for seed := range *networkCount {
		recording := playAndRecord(periods, seed+1)
		t.Logf("network %d: %d pings, %d sleeps, %d outages, %d records", seed+1,
			len(recording.pings), len(recording.sleeps), len(recording.outages), len(recording.records))
		t.Run("each ping has the right outcome", recording.requireRightOutcomes)
		t.Run("the records agree with a second calculation", recording.requireSameResults)
		t.Run("each outage has its silence", recording.requireSilencesOfOutages)
		t.Run("the computer wakes rarely on battery", recording.requireFewWakes)
	}
}

// pingKey identifies a ping of a simulation.
type pingKey struct {
	targetIdentifier string
	hopNumber        int
	sentAt           int64
}

// requireRightOutcomes compares the recorded outcome of each ping with its simulated fate.
func (recording *recording) requireRightOutcomes(t *testing.T) {
	results := make(map[pingKey]sampler.Ping, len(recording.pings))
	resultCount := 0
	for _, ping := range recording.pings {
		// Pings without an address are never requested.
		if ping.Reason != sampler.ReasonNoAddress {
			resultCount++
			results[pingKey{ping.TargetIdentifier, ping.HopNumber, ping.SentAt.UnixNano()}] = ping
		}
	}
	requestCount := len(recording.fates)
	if resultCount != requestCount || len(results) != requestCount {
		t.Errorf("%d pings have %d results, and %d of them are different", requestCount, resultCount, len(results))
	}
	wrongCount := 0
	for _, fate := range recording.fates {
		result, isFound := results[pingKey{fate.targetIdentifier, fate.hopNumber, fate.sentAt.UnixNano()}]
		if isFound && recording.isRightOutcome(result, fate) {
			continue
		}
		wrongCount++
		if wrongCount <= 10 {
			t.Errorf("the ping %+v has the result %+v", fate, result)
		}
	}
	if wrongCount > 0 {
		t.Errorf("%d of %d pings have a wrong result", wrongCount, requestCount)
	}
}

func (recording *recording) isRightOutcome(result sampler.Ping, fate fate) bool {
	const timeout = 1500 * time.Millisecond
	isAnsweredInTime := fate.answerDelay > 0 && fate.answerDelay <= timeout
	switch {
	case result.Outcome == sampler.OutcomeAnswered:
		return isAnsweredInTime && result.RoundTripTime == fate.answerDelay
	case result.Outcome == sampler.OutcomeLost:
		return fate.hasLeft && !isAnsweredInTime
	case result.Outcome == sampler.OutcomeNotSent:
		return !fate.hasLeft
	case result.Reason == sampler.ReasonBeyondRoute:
		// The target responds beyond the last router. During an outage, the end of the route is unknown.
		return !isAnsweredInTime || result.HopNumber > routerCount
	}
	// The interruption must have occurred while the ping was open. The timer that ends the wait for a response
	// can be delayed.
	wait := timeout + longestLateness
	if isAnsweredInTime {
		wait = fate.answerDelay
	}
	return slices.ContainsFunc(recording.interruptionsAfter(result.Reason, fate.sentAt), func(at time.Time) bool {
		return at.Sub(fate.sentAt) <= wait
	})
}

// interruptionsAfter returns a list with the first interruption for this reason after moment. The list is
// empty if there is none.
func (recording *recording) interruptionsAfter(reason sampler.Reason, moment time.Time) []time.Time {
	interruptions := recording.interruptions[reason]
	next, _ := slices.BinarySearchFunc(interruptions, moment, time.Time.Compare)
	return interruptions[next:min(next+1, len(interruptions))]
}

func (recording *recording) requireFewWakes(t *testing.T) {
	perSecond := float64(recording.computer.wakeCount) / recording.computer.awakeOnBattery.Seconds()
	t.Logf("%.2f wakes per second", perSecond)
	if perSecond > 3 {
		t.Errorf("the recorder woke %.2f times per second on battery, want at most 3", perSecond)
	}
}

// requireSilencesOfOutages compares the recorded silences with the simulated outages.
func (recording *recording) requireSilencesOfOutages(t *testing.T) {
	silences := recording.silences()
	for _, silence := range silences {
		isExplained := slices.ContainsFunc(recording.outages, func(outage Outage) bool {
			return !silence.EndedAt.Before(outage.StartedAt) && !silence.StartedAt.After(outage.EndedAt)
		})
		if !isExplained {
			t.Errorf("silence %s without an outage", describeSilence(silence))
		}
	}
	found := 0
	for _, outage := range recording.outages {
		for _, target := range targets {
			identifier := target.document.TargetIdentifier
			if outage.BrokenHop > target.distance || !recording.isVisible(outage, identifier) {
				continue
			}
			found++
			isRecorded := slices.ContainsFunc(silences, func(silence record.Silence) bool {
				return silence.TargetIdentifier == identifier && isSilenceOf(silence, outage)
			})
			if !isRecorded {
				t.Errorf("the outage from %v until %v at hop %d is not a silence of %s", outage.StartedAt, outage.EndedAt, outage.BrokenHop, identifier)
			}
		}
	}
	t.Logf("%d of %d silences of outages are visible", found, len(targets)*len(recording.outages))
	if found < len(recording.outages) {
		t.Errorf("only %d silences of %d outages are visible, so the test checks too little", found, len(recording.outages))
	}
}

// isVisible returns true if the outage must have led to a silence. At least three pings must be lost. In
// addition, the outage must not begin within two minutes after a sleep, and no sleep may follow shortly after
// its start.
func (recording *recording) isVisible(outage Outage, identifier string) bool {
	lostPings := 0
	for _, ping := range recording.pingsBetween(outage.StartedAt, outage.EndedAt) {
		if ping.TargetIdentifier == identifier && ping.HopNumber == 0 && ping.Outcome == sampler.OutcomeLost {
			lostPings++
		}
	}
	for _, sleep := range recording.sleeps {
		beginsSoonAfterSleep := outage.StartedAt.After(sleep.StartedAt) && outage.StartedAt.Before(sleep.EndedAt.Add(2*time.Minute))
		endsWithSleep := sleep.StartedAt.After(outage.StartedAt) && sleep.StartedAt.Before(outage.StartedAt.Add(70*time.Second))
		if beginsSoonAfterSleep || (endsWithSleep && sleep.StartedAt.Before(outage.EndedAt.Add(10*time.Second))) {
			return false
		}
	}
	return lostPings >= 3
}

// pingsBetween returns the pings that were sent in this period. The pings are sorted by the time at which
// they ended. Therefore, the search begins ten seconds earlier.
func (recording *recording) pingsBetween(start time.Time, end time.Time) []sampler.Ping {
	first, _ := slices.BinarySearchFunc(recording.pings, start.Add(-10*time.Second), func(ping sampler.Ping, moment time.Time) int {
		return ping.SentAt.Compare(moment)
	})
	var pings []sampler.Ping
	for _, ping := range recording.pings[first:] {
		if ping.SentAt.After(end.Add(10 * time.Second)) {
			break
		}
		if !ping.SentAt.Before(start) && ping.SentAt.Before(end) {
			pings = append(pings, ping)
		}
	}
	return pings
}

// isSilenceOf returns true if the silence begins and ends with the outage. The tolerance is necessary because
// up to two pings before and after the outage can be lost by chance, and pings are up to five seconds apart.
// A sleep or the preceding loss of the Wi-Fi can end the silence earlier.
func isSilenceOf(silence record.Silence, outage Outage) bool {
	const tolerance = 16 * time.Second
	beginsTogether := silence.StartedAt.Sub(outage.StartedAt).Abs() <= tolerance
	endsWithSleep := silence.EndedBy == record.EndedBySleep || silence.EndedBy == record.EndedByNetworkChange
	endsTogether := silence.EndedAt.Sub(outage.EndedAt).Abs() <= tolerance
	return beginsTogether && (endsWithSleep || endsTogether)
}

func describeSilence(silence record.Silence) string {
	return fmt.Sprintf("of %s from %s until %s (%s) with %d pings (%s)", silence.TargetIdentifier,
		silence.StartedAt.Format(time.StampMilli), silence.EndedAt.Format(time.StampMilli), silence.EndedBy, silence.LostPings, silence.Network)
}

func (recording *recording) requireSameResults(t *testing.T) {
	got := results{counts: map[string]pingCounts{}}
	for _, entry := range recording.records {
		if minute, isMinute := entry.(record.Minute); isMinute {
			got.addMinute(minute)
		}
	}
	for _, silence := range recording.silences() {
		got.silences = append(got.silences, describeSilence(silence))
	}
	got.require(t, expectedResults(recording.pings, recording.sleeps, recording.networkChanges))
}
