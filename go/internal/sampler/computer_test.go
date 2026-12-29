package sampler

import (
	"fmt"
	"testing"
	"time"
)

// testComputer simulates the program around a sampler and the network. Its clocks do not advance in real
// time.
type testComputer struct {
	t       *testing.T
	sampler *Sampler
	now     Reading
	// routers is the number of routers between the computer and each target. The router at hop n responds after
	// n milliseconds.
	routers int
	// isSilent returns true for pings that do not receive a response. If it is nil, every ping receives one.
	isSilent func(request PingRequest) bool
	// sendFailure is the failure of every ping, or nil if pings can be sent.
	sendFailure *Failure
	// network is the prefix of the addresses of the routers.
	network string
	// lookUp returns the address of a target. If it is nil, the address consists of "address of" and the
	// identifier.
	lookUp       func(lookup Lookup) (string, *Failure)
	answers      []testAnswer
	requests     []sentRequest
	lookups      []Lookup
	wakes        int
	lastWork     Work
	observations []Observation
}

// testAnswer is a response that has not arrived yet.
type testAnswer struct {
	number    uint64
	answer    Answer
	arrivesAt time.Duration
}

type sentRequest struct {
	PingRequest
	sentAt time.Duration
}

const targetRoundTripTime = 20 * time.Millisecond

var testStart = time.Date(2026, time.January, 5, 8, 0, 0, 0, time.UTC)

func newTestComputer(t *testing.T, plan Plan) *testComputer {
	t.Helper()
	now := Reading{Wall: testStart}
	return &testComputer{t: t, sampler: New(plan, now), now: now}
}

func pingTarget(identifier string) Target {
	return Target{
		Identifier: identifier,
		Pace:       Pace{Normal: time.Second, Saving: 5 * time.Second},
		Timeout:    1500 * time.Millisecond,
	}
}

func routedTarget(identifier string) Target {
	target := pingTarget(identifier)
	target.RoutePace = Pace{Normal: 5 * time.Second, Saving: 25 * time.Second}
	target.MaximumHops = 30
	return target
}

func planOf(targets ...Target) Plan {
	return Plan{Targets: targets, RouteTurn: Pace{Normal: time.Second, Saving: 5 * time.Second}}
}

// run performs the due work for this duration and advances the clocks accordingly. It stops early when the
// sampler has finished.
func (computer *testComputer) run(duration time.Duration) {
	computer.t.Helper()
	end := computer.now.Awake + duration
	for {
		computer.wake()
		if computer.now.Awake >= end || computer.lastWork.IsFinished {
			return
		}
		next := min(end, computer.lastWork.NextAt)
		for _, answer := range computer.answers {
			next = min(next, answer.arrivesAt)
		}
		if next < computer.now.Awake {
			computer.t.Fatalf("the next event at %v lies before %v", next, computer.now.Awake)
		}
		computer.pass(next - computer.now.Awake)
	}
}

// wake performs all work that is due now.
func (computer *testComputer) wake() {
	computer.wakes++
	computer.deliverAnswers()
	for {
		work := computer.sampler.Due(computer.now)
		computer.lastWork = work
		if len(work.Lookups) == 0 && len(work.Pings) == 0 {
			break
		}
		for _, lookup := range work.Lookups {
			computer.answerLookup(lookup)
		}
		for _, request := range work.Pings {
			computer.send(request)
		}
		if len(work.Lookups) == 0 {
			break
		}
	}
	computer.observations = append(computer.observations, computer.sampler.Take()...)
}

func (computer *testComputer) send(request PingRequest) {
	computer.requests = append(computer.requests, sentRequest{PingRequest: request, sentAt: computer.now.Awake})
	if computer.sendFailure != nil {
		computer.sampler.NotSent(request.Number, *computer.sendFailure, computer.now)
		return
	}
	computer.sampler.Sent(request.Number, computer.now)
	if computer.isSilent == nil || !computer.isSilent(request) {
		computer.answers = append(computer.answers, computer.answerTo(request))
	}
}

// pass advances both clocks, as while the computer is awake.
func (computer *testComputer) pass(duration time.Duration) {
	computer.now.Awake += duration
	computer.now.Wall = computer.now.Wall.Add(duration)
}

// sleep advances only the time of day, as while the computer sleeps.
func (computer *testComputer) sleep(duration time.Duration) {
	computer.now.Wall = computer.now.Wall.Add(duration)
}

func (computer *testComputer) answerLookup(lookup Lookup) {
	computer.lookups = append(computer.lookups, lookup)
	address := "address of " + lookup.TargetIdentifier
	var failure *Failure
	if computer.lookUp != nil {
		address, failure = computer.lookUp(lookup)
	}
	computer.sampler.LookedUp(lookup, address, failure, computer.now)
}

func (computer *testComputer) answerTo(request PingRequest) testAnswer {
	isFromTarget := request.HopNumber == DirectPing || request.HopNumber > computer.routers
	answer := testAnswer{
		number:    request.Number,
		answer:    Answer{From: "target", IsFromTarget: true},
		arrivesAt: computer.now.Awake + targetRoundTripTime,
	}
	if !isFromTarget {
		answer.answer = Answer{From: fmt.Sprintf("%srouter %d", computer.network, request.HopNumber)}
		answer.arrivesAt = computer.now.Awake + time.Duration(request.HopNumber)*time.Millisecond
	}
	answer.answer.ReceivedAt = answer.arrivesAt
	return answer
}

func (computer *testComputer) deliverAnswers() {
	var remaining []testAnswer
	for _, answer := range computer.answers {
		if answer.arrivesAt > computer.now.Awake {
			remaining = append(remaining, answer)
			continue
		}
		computer.sampler.Answered(answer.number, answer.answer, computer.now)
	}
	computer.answers = remaining
}

// pings returns the finished pings to a hop of a target. The hop number 0 selects the pings to the target
// itself.
func (computer *testComputer) pings(identifier string, hopNumber int) []Ping {
	var pings []Ping
	for _, observation := range computer.observations {
		ping, isPing := observation.(Ping)
		if isPing && ping.TargetIdentifier == identifier && ping.HopNumber == hopNumber {
			pings = append(pings, ping)
		}
	}
	return pings
}

func observationsOf[Kind Observation](computer *testComputer) []Kind {
	var found []Kind
	for _, observation := range computer.observations {
		if typed, isKind := observation.(Kind); isKind {
			found = append(found, typed)
		}
	}
	return found
}

func countOutcomes(pings []Ping) map[Outcome]int {
	counts := map[Outcome]int{}
	for _, ping := range pings {
		counts[ping.Outcome]++
	}
	return counts
}

func requireOutcomes(t *testing.T, pings []Ping, want map[Outcome]int) {
	t.Helper()
	counts := countOutcomes(pings)
	for _, outcome := range []Outcome{OutcomeAnswered, OutcomeLost, OutcomeNotSent, OutcomeDiscarded} {
		if counts[outcome] != want[outcome] {
			t.Fatalf("%d pings are %s, want %d (all: %v)", counts[outcome], outcome, want[outcome], counts)
		}
	}
}
