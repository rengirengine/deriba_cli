package sampler

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTargetsArePingedTogetherAtTheirIntervals(t *testing.T) {
	slowTarget := pingTarget("slow")
	slowTarget.Pace = FixedPace(5 * time.Second)
	computer := newTestComputer(t, planOf(pingTarget("fast"), slowTarget))
	computer.run(10*time.Second - time.Millisecond)
	requireOutcomes(t, computer.pings("fast", 0), map[Outcome]int{OutcomeAnswered: 10})
	requireOutcomes(t, computer.pings("slow", 0), map[Outcome]int{OutcomeAnswered: 2})
	for _, ping := range computer.pings("fast", 0) {
		if ping.RoundTripTime != targetRoundTripTime || ping.Address != "address of fast" {
			t.Fatalf("ping %+v: want the round-trip time %v and the address of the target", ping, targetRoundTripTime)
		}
	}
	// The computer wakes once to send the pings to both targets and once more to receive the responses.
	if computer.wakes > 21 {
		t.Errorf("the computer woke %d times for 10 moments with pings", computer.wakes)
	}
}

func TestPingsWithoutAnAnswerInTimeAreLost(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("silent")))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.run(3*time.Second - time.Millisecond)
	pings := computer.pings("silent", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeLost: 2})
	if pings[0].Reason != ReasonNoAnswer || !pings[0].SentAt.Equal(testStart) {
		t.Errorf("ping %+v: want the reason %s and the time of the send", pings[0], ReasonNoAnswer)
	}
}

func TestLateAndRepeatedAnswersAreIgnored(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.wake()
	number := computer.requests[0].Number
	answer := Answer{From: "target", IsFromTarget: true, ReceivedAt: 30 * time.Millisecond}
	computer.pass(30 * time.Millisecond)
	computer.sampler.Answered(number, answer, computer.now)
	computer.sampler.Answered(number, answer, computer.now)
	computer.run(970 * time.Millisecond)
	secondNumber := computer.requests[1].Number
	computer.pass(1600 * time.Millisecond)
	answer.ReceivedAt = computer.now.Awake
	computer.sampler.Answered(secondNumber, answer, computer.now)
	computer.observations = append(computer.observations, computer.sampler.Take()...)
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 1, OutcomeLost: 1})
}

func TestAnAnswerFromBeforeItsPingUsesTheTimeOfItsArrival(t *testing.T) {
	// The wall clock was set between the arrival of the response and its reading. The kernel then reports an
	// arrival before the send time.
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.wake()
	computer.pass(40 * time.Millisecond)
	computer.sampler.Answered(computer.requests[0].Number, Answer{IsFromTarget: true, ReceivedAt: -time.Second}, computer.now)
	computer.observations = append(computer.observations, computer.sampler.Take()...)
	pings := computer.pings("a", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeAnswered: 1})
	if pings[0].RoundTripTime != 40*time.Millisecond {
		t.Errorf("round-trip time %v, want 40ms", pings[0].RoundTripTime)
	}
}

func TestALateTimerDoesNotCauseABurst(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(2 * time.Second)
	computer.pass(10300 * time.Millisecond)
	computer.run(1700 * time.Millisecond)
	var sentAt []time.Duration
	for _, request := range computer.requests {
		sentAt = append(sentAt, request.sentAt)
	}
	want := []time.Duration{0, time.Second, 2 * time.Second, 12300 * time.Millisecond, 13 * time.Second, 14 * time.Second}
	if !slices.Equal(sentAt, want) {
		t.Errorf("the pings left at %v, want %v", sentAt, want)
	}
}

func TestNoPingFollowsAfterTheCompleteTime(t *testing.T) {
	// The system corrects the clock by less than ClockTolerance.
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(950 * time.Millisecond)
	completeUntil := computer.sampler.CompleteUntil()
	computer.sleep(-400 * time.Millisecond)
	computer.run(100 * time.Millisecond)
	if ping := computer.pings("a", 0)[1]; ping.SentAt.Before(completeUntil) {
		t.Errorf("a ping from %v follows after everything was complete until %v", ping.SentAt, completeUntil)
	}
}

func TestChecksOfATargetDoNotOverlap(t *testing.T) {
	webPage := Target{
		Identifier: "page",
		IsCheck:    true,
		Pace:       FixedPace(2 * time.Second),
		Timeout:    10 * time.Second,
	}
	computer := newTestComputer(t, planOf(webPage))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.run(5 * time.Second)
	if len(computer.requests) != 1 {
		t.Fatalf("%d checks started while the first one was running", len(computer.requests))
	}
	success := CheckResult{RoundTripTime: 5 * time.Second, Address: "192.0.2.7"}
	computer.sampler.Checked(computer.requests[0].Number, success, computer.now)
	computer.run(time.Second)
	failure := CheckResult{Failure: &Failure{Reason: ReasonWrongAnswer, Message: "HTTP 503"}}
	computer.sampler.Checked(computer.requests[1].Number, failure, computer.now)
	computer.run(time.Second)
	pings := computer.pings("page", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeAnswered: 1, OutcomeLost: 1})
	if pings[0].RoundTripTime != 5*time.Second || pings[0].Address != "192.0.2.7" {
		t.Errorf("check %+v: want the time and the address of the result", pings[0])
	}
	if pings[1].Message != "HTTP 503" || pings[1].Address != "address of page" {
		t.Errorf("check %+v: want the message of the result and the address of the lookup", pings[1])
	}
}

func TestBlockedPingsAreNotCounted(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.sendFailure = &Failure{Reason: ReasonBlocked, Message: "not permitted"}
	computer.run(500 * time.Millisecond)
	pings := computer.pings("a", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeDiscarded: 1})
	if pings[0].Message != "not permitted" {
		t.Errorf("message %q, want the reason why the ping was blocked", pings[0].Message)
	}
}

func TestTheComputerWakesRarelyWhileItSavesEnergy(t *testing.T) {
	plan := planOf(pingTarget("a"), pingTarget("b"), pingTarget("c"), routedTarget("d"))
	plan.IsSaving = true
	computer := newTestComputer(t, plan)
	computer.routers = 10
	computer.run(10 * time.Minute)
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 120})
	if perSecond := float64(computer.wakes) / 600; perSecond > 3 {
		t.Errorf("the computer woke %.1f times per second, want at most 3", perSecond)
	}
}

func TestThePaceFollowsThePower(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(20 * time.Second)
	computer.sampler.PowerChanged(true, computer.now)
	computer.run(20 * time.Second)
	computer.sampler.PowerChanged(false, computer.now)
	computer.run(20*time.Second - time.Millisecond)
	var sentAt []int
	for _, request := range computer.requests {
		sentAt = append(sentAt, int(request.sentAt/time.Second))
	}
	want := []int{}
	for second := range 21 {
		want = append(want, second)
	}
	want = append(want, 25, 30, 35, 40)
	for second := 41; second < 60; second++ {
		want = append(want, second)
	}
	if !slices.Equal(sentAt, want) {
		t.Errorf("the pings left at %v, want %v", sentAt, want)
	}
	pings := computer.pings("a", 0)
	if pings[0].Interval != time.Second || pings[22].Interval != 5*time.Second {
		t.Errorf("intervals %v and %v, want 1s and 5s", pings[0].Interval, pings[22].Interval)
	}
}

func TestTheFirstPingDoesNotWaitAfterAChangeOfThePower(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	lookup := computer.sampler.Due(computer.now).Lookups[0]
	computer.pass(100 * time.Millisecond)
	computer.sampler.PowerChanged(true, computer.now)
	computer.pass(100 * time.Millisecond)
	computer.sampler.LookedUp(lookup, "192.0.2.1", nil, computer.now)
	if work := computer.sampler.Due(computer.now); len(work.Pings) != 1 {
		t.Errorf("the first ping does not follow the lookup, and it is due at %v", work.NextAt)
	}
}

func TestABurstHasALimitAcrossSeveralCalls(t *testing.T) {
	var targets []Target
	for index := range 300 {
		targets = append(targets, pingTarget(fmt.Sprint(index)))
	}
	now := Reading{Wall: testStart}
	sampler := New(planOf(targets...), now)
	sent := 0
	for _, lookup := range sampler.Due(now).Lookups {
		now = Reading{Wall: now.Wall.Add(10 * time.Microsecond), Awake: now.Awake + 10*time.Microsecond}
		sampler.LookedUp(lookup, "192.0.2.1", nil, now)
		sent += len(sampler.Due(now).Pings)
	}
	if sent > smallestBurst {
		t.Errorf("%d pings left within %v, want at most %d", sent, now.Awake, smallestBurst)
	}
}

func TestEachOfManyTargetsHasAllItsPings(t *testing.T) {
	var targets []Target
	for index := range 3000 {
		targets = append(targets, pingTarget(fmt.Sprint(index)))
	}
	computer := newTestComputer(t, planOf(targets...))
	computer.run(4*time.Second - time.Millisecond)
	first, last := len(computer.pings("0", 0)), len(computer.pings("2999", 0))
	if first != 4 || last != 4 {
		t.Errorf("the first target has %d pings and the last one %d, want 4", first, last)
	}
}

func TestManyPingsDoNotLeaveAtOnce(t *testing.T) {
	var targets []Target
	for index := range 300 {
		targets = append(targets, pingTarget(fmt.Sprintf("target %d", index)))
	}
	computer := newTestComputer(t, planOf(targets...))
	computer.run(3*time.Second - time.Millisecond)
	sentTogether := map[time.Duration]int{}
	for _, request := range computer.requests {
		sentTogether[request.sentAt]++
	}
	for moment, count := range sentTogether {
		if count > smallestBurst {
			t.Fatalf("%d pings left at %v, want at most %d", count, moment, smallestBurst)
		}
	}
	for _, target := range targets {
		requireOutcomes(t, computer.pings(target.Identifier, 0), map[Outcome]int{OutcomeAnswered: 3})
	}
}

func TestALimitedPlanEndsWithTheLastAnswer(t *testing.T) {
	limited := routedTarget("a")
	limited.PingCount = 4
	limited.RoutePace = limited.Pace
	unknown := pingTarget("unknown")
	unknown.PingCount = 4
	computer := newTestComputer(t, Plan{Targets: []Target{limited, unknown}, RouteTurn: limited.Pace})
	computer.routers = 3
	computer.lookUp = func(lookup Lookup) (string, *Failure) {
		if lookup.TargetIdentifier == "unknown" {
			return "", &Failure{Reason: ReasonNoAddress}
		}
		return "192.0.2.1", nil
	}
	computer.run(time.Minute)
	if !computer.lastWork.IsFinished || computer.now.Awake > 4*time.Second {
		t.Fatalf("finished %v after %v, want the end after the fourth ping", computer.lastWork.IsFinished, computer.now.Awake)
	}
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 4})
	requireOutcomes(t, computer.pings("a", 2), map[Outcome]int{OutcomeAnswered: 4})
	requireOutcomes(t, computer.pings("unknown", 0), map[Outcome]int{OutcomeNotSent: 4})
	for position, ping := range computer.pings("a", 2) {
		if ping.Position != position {
			t.Errorf("the ping %d of the router has the position %d", position, ping.Position)
		}
	}
}

func TestALimitedPlanDoesNotWaitForAnUnknownRoute(t *testing.T) {
	target := routedTarget("a")
	target.PingCount = 3
	computer := newTestComputer(t, planOf(target))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.run(time.Minute)
	last := computer.requests[len(computer.requests)-1].sentAt + target.Timeout
	if computer.now.Awake > last {
		t.Errorf("the plan ended after %v, but its last ping ended after %v", computer.now.Awake, last)
	}
}

func TestStopDiscardsTheOpenPings(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a"), pingTarget("b")))
	computer.run(1005 * time.Millisecond)
	if until := computer.sampler.CompleteUntil(); until.After(testStart.Add(time.Second)) {
		t.Errorf("complete until %v, want no later time than the one of the open pings", until)
	}
	computer.sampler.Stop(computer.now)
	computer.observations = append(computer.observations, computer.sampler.Take()...)
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 1, OutcomeDiscarded: 1})
	if until := computer.sampler.CompleteUntil(); !until.Equal(computer.now.Wall.Add(-ClockTolerance)) {
		t.Errorf("complete until %v, want the present without the tolerance of the clock", until)
	}
}

func TestEachReasonHasItsOutcome(t *testing.T) {
	outcomes := map[Reason]Outcome{
		ReasonNoAnswer:       OutcomeLost,
		ReasonRefused:        OutcomeLost,
		ReasonWrongAnswer:    OutcomeLost,
		ReasonFailed:         OutcomeLost,
		ReasonNoAddress:      OutcomeNotSent,
		ReasonNoRoute:        OutcomeNotSent,
		ReasonSendFailed:     OutcomeNotSent,
		ReasonBlocked:        OutcomeDiscarded,
		ReasonSlept:          OutcomeDiscarded,
		ReasonClockSetBack:   OutcomeDiscarded,
		ReasonNetworkChanged: OutcomeDiscarded,
		ReasonStopped:        OutcomeDiscarded,
		ReasonBeyondRoute:    OutcomeDiscarded,
	}
	for reason, want := range outcomes {
		if outcome := reason.outcome(); outcome != want {
			t.Errorf("the outcome of %s is %s, want %s", reason, outcome, want)
		}
	}
}

// TestEveryPingHasOneOutcome simulates random sequences of events. The other tests check the individual
// events.
func TestEveryPingHasOneOutcome(t *testing.T) {
	for seed := range uint64(40) {
		random := rand.New(rand.NewPCG(seed, 1))
		check := Target{
			Identifier: "check",
			IsCheck:    true,
			Pace:       Pace{Normal: 3 * time.Second, Saving: 7 * time.Second},
			Timeout:    2 * time.Second,
		}
		computer := newTestComputer(t, planOf(pingTarget("a"), routedTarget("b"), routedTarget("c"), check))
		computer.isSilent = func(PingRequest) bool { return random.IntN(4) == 0 }
		computer.lookUp = func(lookup Lookup) (string, *Failure) {
			if random.IntN(4) == 0 {
				return "", &Failure{Reason: ReasonNoAddress}
			}
			return "192.0.2.1", nil
		}
		for range 300 {
			playRandomEvent(computer, random)
			computer.run(time.Duration(random.IntN(4000)) * time.Millisecond)
		}
		computer.sampler.Stop(computer.now)
		computer.observations = append(computer.observations, computer.sampler.Take()...)
		requireOneOutcomePerRequest(t, computer)
	}
}

func playRandomEvent(computer *testComputer, random *rand.Rand) {
	networks := []Network{
		{IPv4: "home"},
		{IPv4: "home", IPv6: "home"},
		{IPv4: "office"},
		{},
	}
	switch random.IntN(9) {
	case 0:
		computer.sleep(time.Duration(random.IntN(3_600_000)) * time.Millisecond)
	case 1:
		computer.sleep(-time.Duration(random.IntN(3_600_000)) * time.Millisecond)
	case 2:
		computer.pass(time.Duration(random.IntN(20_000)) * time.Millisecond)
	case 3:
		computer.sampler.NetworkChecked(networks[random.IntN(len(networks))], computer.now)
	case 4:
		computer.sampler.PowerChanged(random.IntN(2) == 0, computer.now)
	case 5:
		computer.routers = random.IntN(35)
	case 6:
		computer.sendFailure = &Failure{Reason: ReasonNoRoute}
	case 7:
		computer.sendFailure = nil
	}
}

// requireOneOutcomePerRequest compares the number of finished pings with the number of requests for each hop
// of each target. Pings to a host without an address do not have a request.
func requireOneOutcomePerRequest(t *testing.T, computer *testComputer) {
	t.Helper()
	open := map[string]int{}
	for _, request := range computer.requests {
		open[fmt.Sprintf("%s hop %d", request.TargetIdentifier, request.HopNumber)]++
	}
	for _, ping := range observationsOf[Ping](computer) {
		if ping.Reason != ReasonNoAddress {
			open[fmt.Sprintf("%s hop %d", ping.TargetIdentifier, ping.HopNumber)]--
		}
	}
	for series, count := range open {
		if count != 0 {
			t.Fatalf("%s: %d more requests than outcomes", series, count)
		}
	}
	if len(computer.sampler.openPings) != 0 {
		t.Fatalf("%d pings are still open", len(computer.sampler.openPings))
	}
}

// TestThePackageReceivesEveryTime ensures that the package does not use the clock, timers, goroutines or
// sockets, because a replay could not control them.
func TestThePackageReceivesEveryTime(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		requireNoClock(t, name, file)
	}
}

func requireNoClock(t *testing.T, name string, file *ast.File) {
	t.Helper()
	allowedImports := []string{`"cmp"`, `"math"`, `"net/netip"`, `"slices"`, `"strings"`, `"time"`}
	readsOfTheClock := []string{"Now", "Since", "Until", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker", "Sleep"}
	for _, imported := range file.Imports {
		if !slices.Contains(allowedImports, imported.Path.Value) {
			t.Errorf("%s imports %s", name, imported.Path.Value)
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if _, isGoroutine := node.(*ast.GoStmt); isGoroutine {
			t.Errorf("%s starts a goroutine", name)
		}
		selector, isSelector := node.(*ast.SelectorExpr)
		if !isSelector {
			return true
		}
		packageName, isIdentifier := selector.X.(*ast.Ident)
		if isIdentifier && packageName.Name == "time" && slices.Contains(readsOfTheClock, selector.Sel.Name) {
			t.Errorf("%s uses time.%s", name, selector.Sel.Name)
		}
		return true
	})
}
