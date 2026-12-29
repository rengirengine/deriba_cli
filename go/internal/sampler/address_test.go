package sampler

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestAddressesAreLookedUpAgain(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	var lookedUpAt []time.Duration
	computer.lookUp = func(Lookup) (string, *Failure) {
		lookedUpAt = append(lookedUpAt, computer.now.Awake)
		isBroken := len(lookedUpAt) > 1 && len(lookedUpAt) < 9
		if isBroken {
			return "", &Failure{Reason: ReasonNoAddress, Message: "the DNS server is not responding"}
		}
		return fmt.Sprintf("address %d", len(lookedUpAt)), nil
	}
	computer.run(30 * time.Minute)
	seconds := []int{0, 300, 310, 330, 370, 430, 490, 550, 610, 910}
	for index, second := range seconds {
		if lookedUpAt[index] != time.Duration(second)*time.Second {
			t.Fatalf("lookup %d at %v, want it at second %d", index, lookedUpAt[index], second)
		}
	}
	// The address from the first lookup remains in use while the DNS server fails.
	if counts := countOutcomes(computer.pings("a", 0)); counts[OutcomeNotSent] != 0 || counts[OutcomeLost] != 0 {
		t.Errorf("outcomes %v, want answered pings alone", counts)
	}
}

func TestPingsToAHostWithoutAnAddressAreNotSent(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.lookUp = func(Lookup) (string, *Failure) {
		return "", &Failure{Reason: ReasonNoAddress, Message: "unknown host"}
	}
	computer.run(5*time.Second - time.Millisecond)
	pings := computer.pings("a", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeNotSent: 5})
	if pings[0].Reason != ReasonNoAddress || pings[0].Message != "unknown host" {
		t.Errorf("ping %+v: want the reason and the message of the lookup", pings[0])
	}
	if len(computer.requests) != 0 {
		t.Errorf("%d pings left the computer", len(computer.requests))
	}
}

func TestPingsWaitForTheFirstLookup(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	work := computer.sampler.Due(computer.now)
	computer.pass(2300 * time.Millisecond)
	if early := computer.sampler.Due(computer.now); len(early.Pings) != 0 {
		t.Fatalf("pings %v before the address is known", early.Pings)
	}
	computer.sampler.LookedUp(work.Lookups[0], "192.0.2.1", nil, computer.now)
	computer.run(1800 * time.Millisecond)
	var sentAt []time.Duration
	for _, request := range computer.requests {
		sentAt = append(sentAt, request.sentAt)
	}
	want := []time.Duration{2300 * time.Millisecond, 3 * time.Second, 4 * time.Second}
	if !slices.Equal(sentAt, want) {
		t.Errorf("the pings left at %v, want %v", sentAt, want)
	}
}

func TestAPublicAddressIsKeptInAnotherNetwork(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	failuresLeft := 0
	computer.lookUp = func(Lookup) (string, *Failure) {
		failuresLeft--
		if failuresLeft >= 0 {
			return "", &Failure{Reason: ReasonNoAddress}
		}
		return "192.0.2.1", nil
	}
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	computer.run(3 * time.Second)
	// The first lookup in the office network fails.
	failuresLeft = 1
	computer.sampler.NetworkChecked(Network{IPv4: "office"}, computer.now)
	computer.run(20 * time.Second)
	if notSent := countOutcomes(computer.pings("a", 0))[OutcomeNotSent]; notSent > 0 {
		t.Errorf("%d pings did not have an address, although it is the same one everywhere", notSent)
	}
}

func TestAShortVisitToAnotherNetworkKeepsTheAddress(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("router")))
	computer.lookUp = func(Lookup) (string, *Failure) { return "192.168.1.1", nil }
	home := Network{IPv4: "home"}
	computer.sampler.NetworkChecked(home, computer.now)
	computer.run(1500 * time.Millisecond)
	computer.sampler.NetworkChecked(Network{IPv4: "office"}, computer.now)
	computer.sampler.NetworkChecked(home, computer.now)
	computer.lookUp = func(Lookup) (string, *Failure) { return "", &Failure{Reason: ReasonNoAddress} }
	computer.run(time.Second)
	pings := computer.pings("router", 0)
	if last := pings[len(pings)-1]; last.Reason == ReasonNoAddress {
		t.Error("a failed lookup at home dropped an address that was looked up at home")
	}
}

func TestANewSamplerGoesOnWithTheKnownAddresses(t *testing.T) {
	first := newTestComputer(t, planOf(pingTarget("a"), pingTarget("b")))
	first.lookUp = func(lookup Lookup) (string, *Failure) {
		if lookup.TargetIdentifier == "b" {
			return "", &Failure{Reason: ReasonNoAddress}
		}
		return "192.0.2.1", nil
	}
	first.run(time.Second)
	known := first.sampler.KnownAddresses()
	if len(known) != 1 || known["a"] != "192.0.2.1" {
		t.Fatalf("known addresses %v, want only the one of a", known)
	}

	target := pingTarget("a")
	target.KnownAddress = known["a"]
	second := newTestComputer(t, planOf(target))
	second.lookUp = func(Lookup) (string, *Failure) {
		return "", &Failure{Reason: ReasonNoAddress}
	}
	second.run(3 * time.Second)
	for _, ping := range second.pings("a", 0) {
		if ping.Outcome != OutcomeAnswered || ping.Address != known["a"] {
			t.Errorf("ping %+v: want an answer from the known address", ping)
		}
	}
}

func TestTheKnownAddressBelongsToTheFirstNetwork(t *testing.T) {
	// A private address can belong to another computer in another network. Here, the recorder was restarted
	// while the computer remained in the same network.
	target := pingTarget("router")
	target.KnownAddress = "192.168.1.1"
	computer := newTestComputer(t, planOf(target))
	computer.lookUp = func(Lookup) (string, *Failure) {
		return "", &Failure{Reason: ReasonNoAddress}
	}
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	computer.run(3 * time.Second)
	requireOutcomes(t, computer.pings("router", 0), map[Outcome]int{OutcomeAnswered: 3, OutcomeDiscarded: 0})
}

func TestTheAddressOfAnotherNetworkIsNotKept(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("router")))
	isAtHome := true
	computer.lookUp = func(Lookup) (string, *Failure) {
		if isAtHome {
			return "192.168.1.1", nil
		}
		return "", &Failure{Reason: ReasonNoAddress}
	}
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	computer.run(3 * time.Second)
	// The sampler keeps the addresses while the computer is disconnected, because the computer often returns to
	// the same network.
	isAtHome = false
	computer.sampler.NetworkChecked(Network{}, computer.now)
	computer.run(3 * time.Second)
	requireOutcomes(t, computer.pings("router", 0), map[Outcome]int{OutcomeAnswered: 5, OutcomeDiscarded: 1})
	computer.sampler.NetworkChecked(Network{IPv4: "office"}, computer.now)
	computer.run(2 * time.Second)
	last := computer.pings("router", 0)
	if ping := last[len(last)-1]; ping.Outcome != OutcomeNotSent || ping.Reason != ReasonNoAddress {
		t.Errorf("ping %+v: want a ping without an address", ping)
	}
	if changes := observationsOf[NetworkChange](computer); len(changes) != 3 {
		t.Errorf("changes %v, want the first network and two changes", changes)
	}
}

func TestANetworkThatLosesOneIPVersionStaysTheSame(t *testing.T) {
	both := Network{IPv4: "through en0", IPv6: "through en0 with fe80::1"}
	cases := []struct {
		name  string
		other Network
		want  bool
	}{
		{"both versions", both, true},
		{"IPv4 alone", Network{IPv4: "through en0"}, true},
		{"IPv6 alone", Network{IPv6: "through en0 with fe80::1"}, true},
		{"another network", Network{IPv4: "through en1"}, false},
		{"without a network", Network{}, false},
	}
	for _, testCase := range cases {
		if got := testCase.other.IsSameAs(both); got != testCase.want {
			t.Errorf("%s: IsSameAs returns %v, want %v", testCase.name, got, testCase.want)
		}
	}
	if !(Network{}).IsSameAs(Network{}) {
		t.Error("a computer that stays without a network has two of them")
	}
}

func TestAnOutageThatTakesIPv6AwayKeepsTheRoute(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	computer.sampler.NetworkChecked(Network{IPv4: "home", IPv6: "home"}, computer.now)
	computer.run(12 * time.Second)
	computer.isSilent = func(request PingRequest) bool { return request.HopNumber == 0 || request.HopNumber > 1 }
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	computer.run(30 * time.Second)
	if lost := countOutcomes(computer.pings("a", 4))[OutcomeLost]; lost < 5 {
		t.Errorf("%d pings were lost at the last router, want one per sweep", lost)
	}
}

func TestARouteOfTheSameLengthIsReportedInEachNetwork(t *testing.T) {
	computer := newTestComputer(t, planOf(routedTarget("a")))
	computer.routers = 4
	for number, network := range []Network{{IPv4: "home"}, {IPv4: "office"}} {
		computer.sampler.NetworkChecked(network, computer.now)
		computer.run(30 * time.Second)
		if lengths := observationsOf[RouteLength](computer); len(lengths) != number+1 || lengths[number].DestinationHopNumber != 5 {
			t.Errorf("after the network %q, the lengths are %+v", network, lengths)
		}
	}
}

func TestAnOldLookupDoesNotReplaceANewerOne(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("router")))
	computer.sampler.NetworkChecked(Network{IPv4: "home"}, computer.now)
	oldLookup := computer.sampler.Due(computer.now).Lookups[0]
	computer.sampler.NetworkChecked(Network{IPv4: "office"}, computer.now)
	computer.sampler.LookedUp(oldLookup, "192.168.1.1", nil, computer.now)
	newLookup := computer.sampler.Due(computer.now).Lookups[0]
	computer.sampler.LookedUp(newLookup, "10.0.0.1", nil, computer.now)
	computer.sampler.LookedUp(oldLookup, "192.168.1.1", nil, computer.now)
	computer.run(time.Second)
	if pings := computer.pings("router", 0); pings[0].Address != "10.0.0.1" {
		t.Errorf("address %s, want the one of the newer lookup", pings[0].Address)
	}
}
