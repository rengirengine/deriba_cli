package sampler

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestASearchFindsTheRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.run(20*time.Second - time.Millisecond)
	for hopNumber := 1; hopNumber <= 4; hopNumber++ {
		pings := computer.pings("a", hopNumber)
		requireOutcomes(t, pings, map[Outcome]int{OutcomeAnswered: 4})
		if want := time.Duration(hopNumber) * time.Millisecond; pings[0].RoundTripTime != want {
			t.Errorf("router %d answered after %v, want %v", hopNumber, pings[0].RoundTripTime, want)
		}
	}
	// Each sweep also pings the hop of the target. The search also pings a few hops after it, because the target
	// responds only after 20 ms.
	requireOutcomes(t, computer.pings("a", 5), map[Outcome]int{OutcomeDiscarded: 4})
	requireOutcomes(t, computer.pings("a", 6), map[Outcome]int{OutcomeDiscarded: 1})
	requireOutcomes(t, computer.pings("a", 8), map[Outcome]int{})
	lengths := observationsOf[RouteLength](computer)
	if len(lengths) != 1 || lengths[0].RouterCount != 4 || lengths[0].DestinationHopNumber != 5 {
		t.Errorf("lengths %+v, want one with 4 routers and the target at hop 5", lengths)
	}
}

func TestARouterThatStaysSilentLosesItsPings(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 2 }
	computer.run(17 * time.Second)
	requireOutcomes(t, computer.pings("a", 1), map[Outcome]int{OutcomeAnswered: 4})
	requireOutcomes(t, computer.pings("a", 2), map[Outcome]int{OutcomeLost: 4})
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 17})
}

func TestTheRouteToASilentTargetEndsAtTheLastRouter(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 3
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 0 || request.HopNumber > 3 }
	computer.run(10 * time.Minute)
	lengths := observationsOf[RouteLength](computer)
	if len(lengths) != 1 || lengths[0].RouterCount != 3 || lengths[0].DestinationHopNumber != 0 {
		t.Errorf("lengths %+v, want one with 3 routers and an unknown target", lengths)
	}
	// The delays after the searches are 10, 20, 40, 80, 160 and 300 seconds. Each search begins with the next
	// sweep.
	if searches := len(computer.pings("a", 30)); searches != 6 {
		t.Errorf("%d searches in 10 minutes, want 6", searches)
	}
	requireOutcomes(t, computer.pings("a", 3), map[Outcome]int{OutcomeAnswered: 120})
	if lost := countOutcomes(computer.pings("a", 4))[OutcomeLost]; lost != 0 {
		t.Errorf("%d pings were lost at a hop that does not exist", lost)
	}
}

func TestAnOutageDoesNotShortenTheRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.run(10 * time.Second)
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 0 || request.HopNumber > 2 }
	computer.run(time.Minute)
	requireOutcomes(t, computer.pings("a", 4), map[Outcome]int{OutcomeAnswered: 3, OutcomeLost: 11})
	if lengths := observationsOf[RouteLength](computer); len(lengths) != 1 {
		t.Errorf("lengths %+v, want the first one alone", lengths)
	}
}

func TestAnOutageAfterALongTimeDoesNotShortenTheRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	for _, outage := range []string{"first", "second"} {
		computer.isSilent = nil
		computer.run(longestEarlyEnd + 12*time.Second)
		// The lost ping to the hop of the target causes a search, and the outage begins before this search.
		computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 5 }
		computer.run(7 * time.Second)
		computer.isSilent = func(PingRequest) bool { return true }
		computer.run(time.Minute)
		lengths := observationsOf[RouteLength](computer)
		if last := lengths[len(lengths)-1]; last.RouterCount != 4 {
			t.Errorf("the route has %d routers in the %s outage, want 4", last.RouterCount, outage)
		}
		pings := computer.pings("a", 3)
		requireOutcomes(t, pings[len(pings)-10:], map[Outcome]int{OutcomeLost: 10})
	}
}

func TestAnOutageDoesNotShortenTheRouteToASilentTarget(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 5
	lastRouter := 5
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 0 || request.HopNumber > lastRouter }
	computer.run(12 * time.Second)
	lastRouter = 2
	computer.run(20 * time.Minute)
	lastRouter = 5
	computer.run(12 * time.Second)
	requireOutcomes(t, computer.pings("a", 5), map[Outcome]int{OutcomeAnswered: 5, OutcomeLost: 240})
	if lengths := observationsOf[RouteLength](computer); len(lengths) != 1 {
		t.Errorf("lengths %+v, want the first one alone", lengths)
	}
	// Different routers indicate a different route, which can be shorter.
	computer.network = "new "
	computer.routers = 2
	lastRouter = 2
	computer.run(6 * time.Minute)
	lengths := observationsOf[RouteLength](computer)
	if len(lengths) != 2 || lengths[1].RouterCount != 2 {
		t.Errorf("lengths %+v, want a second one with 2 routers", lengths)
	}
}

func TestAnOutageDoesNotShortenARouteWithSeveralRoutersAtAHop(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 5
	lastRouter := 5
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 0 || request.HopNumber > lastRouter }
	computer.run(18 * time.Second)
	computer.network = "other "
	computer.run(9 * time.Second)
	computer.network = ""
	lastRouter = 2
	computer.run(time.Minute)
	for _, length := range observationsOf[RouteLength](computer) {
		if length.RouterCount != 5 {
			t.Errorf("the route has %d routers in the outage, want 5", length.RouterCount)
		}
	}
}

func TestTheRouteToASilentTargetGetsShorterAfterALongTime(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 5
	computer.isSilent = func(request PingRequest) bool {
		return request.HopNumber == 0 || request.HopNumber > computer.routers
	}
	computer.run(12 * time.Second)
	// Because of a routing loop between two routers, all hops respond for a minute.
	computer.routers = 30
	computer.run(time.Minute)
	computer.routers = 5
	computer.run(longestEarlyEnd + 10*time.Minute)
	lengths := observationsOf[RouteLength](computer)
	if last := lengths[len(lengths)-1]; last.RouterCount != 5 {
		t.Errorf("the route has %d routers long after the loop, want 5", last.RouterCount)
	}
}

func TestALongerRouteBehindASilentRouter(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.run(10 * time.Second)
	// The router at hop 5, the previous hop of the target, does not respond.
	computer.routers = 7
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 5 }
	computer.run(time.Minute)
	lengths := observationsOf[RouteLength](computer)
	if last := lengths[len(lengths)-1]; last.RouterCount != 7 {
		t.Errorf("the route has %d routers, want 7", last.RouterCount)
	}
}

func TestASweepPingsEachHopOnce(t *testing.T) {
	now := Reading{Wall: testStart}
	sampler := New(planOf(routedTarget("a")), now)
	sampler.LookedUp(sampler.Due(now).Lookups[0], "192.0.2.1", nil, now)
	var hops []PingRequest
	step := func() {
		for _, ping := range sampler.Due(now).Pings {
			if ping.HopNumber > 0 {
				hops = append(hops, ping)
			}
		}
		now = Reading{Wall: now.Wall.Add(searchPingPause), Awake: now.Awake + searchPingPause}
	}
	for range 4 {
		step()
	}
	// The packets take two paths of different lengths. Hop 2 is the target on the shorter path, and hop 3 is a
	// router on the longer one.
	sampler.Answered(hops[1].Number, Answer{From: "target", IsFromTarget: true, ReceivedAt: now.Awake}, now)
	sampler.Answered(hops[2].Number, Answer{From: "router", ReceivedAt: now.Awake}, now)
	step()
	if last := hops[len(hops)-1]; last.HopNumber != 5 {
		t.Errorf("the search goes on with hop %d, want 5", last.HopNumber)
	}
}

func TestABlockedRouteKeepsItsReason(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.sendFailure = &Failure{Reason: ReasonBlocked, Message: "not permitted"}
	computer.run(time.Second)
	pings := computer.pings("a", 1)
	if len(pings) == 0 || pings[0].Reason != ReasonBlocked || pings[0].Message != "not permitted" {
		t.Errorf("pings %+v to the first router, want the reason why they were blocked", pings)
	}
	for _, length := range observationsOf[RouteLength](computer) {
		if length.RouterCount != 0 || length.DestinationHopNumber != 0 {
			t.Errorf("length %+v, although no router was measured", length)
		}
	}
}

// The recorder can still know the length of the route that the previous sampler measured in another network.
func TestASearchWithoutAnyAnswerRecordsAnEmptyRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.isSilent = func(PingRequest) bool { return true }
	computer.run(5 * time.Minute)
	lengths := observationsOf[RouteLength](computer)
	if len(lengths) != 1 || lengths[0].TargetIdentifier != "a" || lengths[0].RouterCount != 0 || lengths[0].DestinationHopNumber != 0 {
		t.Errorf("lengths %+v, want one without a router and with an unknown target", lengths)
	}
}

func TestTheRouteIsSearchedWhenTheTargetAnswersAgain(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	isBroken := true
	computer.isSilent = func(request PingRequest) bool { return isBroken && request.HopNumber != 1 }
	computer.run(8 * time.Minute)
	isBroken = false
	computer.run(7 * time.Second)
	lengths := observationsOf[RouteLength](computer)
	if last := lengths[len(lengths)-1]; last.RouterCount != 4 || last.DestinationHopNumber != 5 {
		t.Errorf("length %+v, want the whole route within seconds after the outage", last)
	}
}

func TestASearchEndsWithoutANetwork(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.sendFailure = &Failure{Reason: ReasonNoRoute}
	computer.run(4 * time.Second)
	sweepPings := 0
	for _, request := range computer.requests {
		if request.HopNumber > 0 {
			sweepPings++
		}
	}
	if sweepPings != 1 {
		t.Errorf("the search sent %d pings without a network, want 1", sweepPings)
	}
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeNotSent: 5})
}

func TestTheSweepsNoticeANewLengthOfTheRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	for _, routers := range []int{4, 7, 2, 0, 3} {
		computer.routers = routers
		computer.run(10 * time.Second)
	}
	var lengths []int
	for _, length := range observationsOf[RouteLength](computer) {
		if length.DestinationHopNumber != length.RouterCount+1 {
			t.Errorf("length %+v, want the target behind the last router", length)
		}
		lengths = append(lengths, length.RouterCount)
	}
	if want := []int{4, 7, 2, 0, 3}; !slices.Equal(lengths, want) {
		t.Errorf("lengths %v, want %v", lengths, want)
	}
}

func TestRoutesTakeTurnsAtTheirCommonRouters(t *testing.T) {
	for _, isSaving := range []bool{false, true} {
		var targets []Target
		for _, identifier := range []string{"a", "b", "c", "d", "e", "f", "g"} {
			targets = append(targets, routedTarget(identifier))
		}
		plan := planOf(targets...)
		plan.IsSaving = isSaving
		computer := newTestComputer(t, plan)
		computer.routers = 4
		computer.run(2 * time.Minute)
		previous := -time.Hour
		for _, request := range computer.requests {
			if request.HopNumber != 1 {
				continue
			}
			if pause := request.sentAt - previous; pause < time.Second {
				t.Fatalf("saving %v: the first router got two pings within %v", isSaving, pause)
			}
			previous = request.sentAt
		}
		requireOutcomes(t, computer.pings("g", 1), map[Outcome]int{OutcomeAnswered: len(computer.pings("g", 1))})
		if len(computer.pings("g", 1)) == 0 {
			t.Errorf("saving %v: the last target did not get its turn", isSaving)
		}
	}
}

// The search for a target that does not respond pings all possible hops.
func TestASearchDoesNotTakeTheTurnOfTheNextTarget(t *testing.T) {
	for _, testCase := range []struct {
		turn        time.Duration
		maximumHops int
	}{
		{20 * time.Millisecond, 30},
		{100 * time.Millisecond, 30},
		{100 * time.Millisecond, 64},
		{time.Second, 64},
		{10 * time.Second, 64},
	} {
		first := routedTarget("a")
		first.MaximumHops = testCase.maximumHops
		second := routedTarget("b")
		plan := planOf(first, second)
		plan.RouteTurn = FixedPace(testCase.turn)
		computer := newTestComputer(t, plan)
		computer.isSilent = func(PingRequest) bool { return true }
		computer.run(testCase.turn)
		var turns []string
		for _, request := range computer.requests {
			if request.HopNumber == 1 {
				turns = append(turns, fmt.Sprintf("%s after %v", request.TargetIdentifier, request.sentAt))
			}
		}
		if want := []string{"a after 0s", fmt.Sprintf("b after %v", testCase.turn)}; !slices.Equal(turns, want) {
			t.Errorf("%+v: got the turns %q, want %q", testCase, turns, want)
		}
	}
}

func TestALateTimerDoesNotMixTheTurns(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a"), routedTarget("b")))
	computer.routers = 10
	computer.run(15 * time.Millisecond)
	computer.pass(time.Second)
	computer.run(time.Second)
	lastPingAt := map[int]time.Duration{}
	for _, request := range computer.requests {
		hop := request.HopNumber
		previous, isKnown := lastPingAt[hop]
		isShared := hop > 0 && hop <= computer.routers
		if isKnown && isShared && request.sentAt-previous < 500*time.Millisecond {
			t.Errorf("router %d gets two pings within %v", hop, request.sentAt-previous)
		}
		lastPingAt[hop] = request.sentAt
	}
}

func TestLateTimersCostEachRouteTheSame(t *testing.T) {
	var targets []Target
	for index := range 5 {
		targets = append(targets, routedTarget(fmt.Sprint(index)))
	}
	computer := newTestComputer(t, planOf(targets...))
	computer.routers = 3
	computer.run(600 * time.Millisecond)
	for range 100 {
		computer.run(6300 * time.Millisecond)
		computer.pass(700 * time.Millisecond)
	}
	first, last := len(computer.pings("0", 1)), len(computer.pings("4", 1))
	if last < first*9/10 {
		t.Errorf("the first target has %d sweeps and the last one %d", first, last)
	}
}

func TestAnotherNetworkHasAnotherRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	computer.run(12 * time.Second)
	computer.routers = 9
	computer.sampler.NetworkChecked(Network{IPv4: "hotspot"}, computer.now)
	computer.run(12 * time.Second)
	lengths := observationsOf[RouteLength](computer)
	if len(lengths) != 2 || lengths[1].RouterCount != 9 {
		t.Errorf("lengths %+v, want a second search with 9 routers", lengths)
	}
}
