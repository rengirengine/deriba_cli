package outage

import (
	"slices"
	"testing"
)

// requireLosses checks that the incidents are exactly these periods of packet loss.
func requireLosses(t *testing.T, name string, incidents []Incident, want ...Period) {
	t.Helper()
	var got []Period
	for _, incident := range incidents {
		if incident.Kind != PacketLoss || len(incident.SilentTime) > 0 {
			t.Errorf("%s: Find returned %+v, want only packet loss", name, incident)
		}
		got = append(got, incident.Period)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the periods are %v, want %v", name, got, want)
	}
}

func TestPacketLossNeedsTwoMinutes(t *testing.T) {
	lossy := testTarget{lossPercents: lossIn(10, 12, 10)}
	requireLosses(t, "three minutes", find(lossy, lossy), at(600, 780))
	short := testTarget{lossPercents: lossIn(10, 10, 10)}
	requireLosses(t, "one minute", find(short, short))
	low := testTarget{lossPercents: lossIn(10, 40, 4)}
	requireLosses(t, "a low loss", find(low, low))
	// 33% of one ping per minute is less than one lost ping.
	page := testTarget{interval: 60, lossPercents: lossIn(10, 30, 33)}
	requireLosses(t, "less than two lost pings", find(page))
}

func TestPacketLossAtMostOfTheTargets(t *testing.T) {
	lossy := testTarget{lossPercents: lossIn(10, 12, 10)}
	requireLosses(t, "two of three targets", find(lossy, lossy, testTarget{}), at(600, 780))
	requireLosses(t, "one of two targets", find(lossy, testTarget{}))
	requireLosses(t, "one target alone", find(lossy), at(600, 780))
	// The page loads despite the packet loss, because the computer retransmits lost packets.
	page := testTarget{interval: 60}
	requireLosses(t, "both fast targets", find(lossy, lossy, page, page, page), at(600, 780))
	unmeasured := testTarget{measured: []Period{}}
	requireLosses(t, "the only measured target", find(lossy, unmeasured, unmeasured), at(600, 780))
	// The servers of the two dead targets no longer exist, but slower targets respond.
	dead := testTarget{silences: []Period{at(0, 3600)}}
	nameServer := testTarget{interval: 10}
	requireLosses(t, "dead targets", find(dead, dead, nameServer, page))
	nameServer.lossPercents = lossIn(10, 12, 50)
	requireLosses(t, "a slower target next to dead ones", find(dead, dead, nameServer, page), at(600, 780))
}

func TestPacketLossWithPauses(t *testing.T) {
	withLoss := func(minutes ...int) testTarget {
		target := testTarget{lossPercents: map[int]float64{}}
		for _, minute := range minutes {
			target.lossPercents[minute] = 10
		}
		return target
	}
	target := withLoss(10, 11, 17, 18)
	requireLosses(t, "five minutes without loss", find(target, target), at(600, 1140))
	target = withLoss(10, 11, 18, 19)
	requireLosses(t, "six minutes without loss", find(target, target), at(600, 720), at(1080, 1200))
	// The computer sleeps between the lossy minutes.
	target = withLoss(10, 12)
	target.measured = []Period{at(0, 660), at(720, 3600)}
	requireLosses(t, "a sleep", find(target, target))
	target.measured = nil
	requireLosses(t, "one minute without loss", find(target, target), at(600, 780))
}

func TestPacketLossInHours(t *testing.T) {
	hours := func(lossPercents ...float64) Target {
		target := Target{IntervalSeconds: 1}
		for number, lossPercent := range lossPercents {
			target.Rows = append(target.Rows, Row{
				Period:          at(float64(number)*3600, float64(number+1)*3600),
				Pings:           3600,
				LostPings:       36 * lossPercent,
				MeasuredSeconds: 3600,
				LossPercent:     lossPercent,
			})
		}
		return target
	}
	target := hours(0, 10, 0, 0, 10, 10)
	requireLosses(t, "lossy hours", Find([]Target{target, target}), at(3600, 7200), at(4*3600, 6*3600))
	// An outage of ten minutes is a sixth of the hour.
	target = hours(0, 100.0/6, 0)
	target.Silences = []Silence{{Period: at(4000, 4600), HasNetwork: true}}
	requireOutages(t, "an outage in an hour", Find([]Target{target, target}), at(4000, 4600))
	// The computer does not have a network for four minutes of a lossy hour.
	target = hours(0, 25, 0)
	target.Silences = []Silence{{Period: at(4000, 4240)}}
	incidents := Find([]Target{target, target})
	if len(incidents) != 3 || incidents[0].Kind != PacketLoss || incidents[0].Period != at(3600, 4000) ||
		incidents[1].Kind != NotConnected || incidents[1].Period != at(4000, 4240) ||
		incidents[2].Kind != PacketLoss || incidents[2].Period != at(4240, 7200) {
		t.Errorf("without a network in a lossy hour, Find returned %+v, want packet loss before and after it", incidents)
	}
}

func TestThePingsOfAnOutageAreNotPacketLoss(t *testing.T) {
	// The second target is pinged every five seconds, so its silence is slightly longer than the outage.
	fast := testTarget{silences: []Period{at(600, 720)}}
	slow := testTarget{interval: 5, silences: []Period{at(597, 724)}}
	requireOutages(t, "targets with other intervals", find(fast, slow), at(600, 720))
	// The 30 seconds of packet loss before and after the time without a network are too short to be reported.
	offline := testTarget{silences: []Period{at(630, 990)}, isWithoutNetwork: true, lossPercents: lossIn(10, 16, 10)}
	requireDisconnected(t, "loss around it", find(offline, offline), at(630, 990))
	// A slower target responds during these silences.
	blocked := testTarget{silences: []Period{at(630, 690), at(900, 960)}}
	requireOutages(t, "silences that a slower target refutes", find(blocked, blocked, testTarget{interval: 10}))
	// Two of three servers fail for ten minutes.
	silent := testTarget{silences: []Period{at(630, 1230)}}
	requireOutages(t, "two silent targets of three", find(silent, silent, testTarget{}))
}

func TestAnOutageDuringPacketLoss(t *testing.T) {
	target := testTarget{silences: []Period{at(600, 660)}, lossPercents: lossIn(8, 14, 10)}
	incidents := find(target, target)
	if len(incidents) != 1 {
		t.Fatalf("Find returned %+v, want one incident", incidents)
	}
	incident := incidents[0]
	if incident.Kind != Outage || incident.Period != at(480, 900) || !slices.Equal(incident.SilentTime, Periods{at(600, 660)}) {
		t.Errorf("the incident is %+v, want an outage within seven minutes with packet loss", incident)
	}
}

func TestFastTargets(t *testing.T) {
	ping := testTarget{}
	nameServer := testTarget{interval: 5}
	page := testTarget{interval: 60}
	unmeasured := testTarget{measured: []Period{}}
	for _, testCase := range []struct {
		name          string
		targets       []testTarget
		wantIntervals []float64
	}{
		{"a web page next to pings", []testTarget{ping, nameServer, page}, []float64{1, 5}},
		{"a web page without a measured ping", []testTarget{unmeasured, page}, []float64{60}},
		{"nothing was measured", []testTarget{unmeasured}, nil},
	} {
		var targets []Target
		for _, target := range testCase.targets {
			targets = append(targets, target.target())
		}
		var intervals []float64
		for _, target := range FastTargets(targets, Periods{at(600, 900)}) {
			intervals = append(intervals, target.IntervalSeconds)
		}
		if !slices.Equal(intervals, testCase.wantIntervals) {
			t.Errorf("%s: the intervals of the fast targets are %v, want %v", testCase.name, intervals, testCase.wantIntervals)
		}
	}
}
