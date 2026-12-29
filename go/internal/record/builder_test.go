package record

import (
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/sampler"
)

func TestAMinuteCountsItsPings(t *testing.T) {
	story := newStory(t, "a", "b")
	story.play("a "+seconds(30, ".")+"x"+seconds(29, "."), "b "+seconds(60, "."))
	story.requireRecords("minute 08:00: a 60 sent 1 lost, b 60 sent 0 lost")
}

func TestAMinuteWaitsForTheDecisionAboutItsLastPings(t *testing.T) {
	story := newStory(t, "a", "b")
	story.play("a "+seconds(58, ".")+"xx", "b "+seconds(60, "."))
	story.requireRecords()
	story.play("a x.", "b ..")
	story.requireRecords(
		"silence of a from 08:00:58 until 08:01:01 (answer): 3 no_answer",
		"minute 08:00: a 60 sent 2 lost, b 60 sent 0 lost",
	)
}

func TestTheLossImmediatelyBeforeASleepDoesNotCount(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(20, ".") + seconds(30, "n") + "s")
	story.sleep(time.Hour)
	story.play("a " + seconds(10, "."))
	story.requireRecords(
		"minute 08:00: a 20 sent 0 lost",
		"sleep from 08:00:51 until 09:00:51",
		"minute 09:00: a 9 sent 0 lost",
	)
}

func TestAnOutageThatEndsWithASleepCountsAfterAMinute(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(10, ".") + seconds(70, "x"))
	story.requireRecords(
		"silence of a from 08:00:10 until now (): 60 no_answer",
		"minute 08:00: a 60 sent 50 lost",
	)
	story.sleep(time.Hour)
	story.requireRecords(
		"silence of a from 08:00:10 until 08:01:20 (sleep): 70 no_answer",
		"minute 08:01: a 20 sent 20 lost",
	)
}

func TestTheWiFiHasAMinuteToReturnAfterASleep(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(10, "."))
	story.sleep(time.Hour)
	story.play("a " + seconds(40, "x") + seconds(10, "."))
	story.requireRecords(
		"minute 08:00: a 10 sent 0 lost",
		"sleep from 08:00:10 until 09:00:10",
		"minute 09:00: a 10 sent 0 lost",
	)
}

func TestAnOutageThatBeginsDuringASleepCountsAfterAMinute(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(10, "."))
	story.sleep(time.Hour)
	story.play("a " + seconds(65, "x") + seconds(45, "."))
	story.requireRecords(
		"minute 08:00: a 10 sent 0 lost",
		"minute 09:00: a 0 sent 0 lost",
		"sleep from 08:00:10 until 09:00:10",
		"silence of a from 09:01:10 until 09:01:15 (answer): 5 no_answer",
		"minute 09:01: a 50 sent 5 lost",
	)
}

func TestAShortWakeWithoutWiFiIsNotAnOutage(t *testing.T) {
	// If the computer soon sleeps again, the Wi-Fi may not reconnect at all. The pings after the first minute
	// are then still undecided and do not count.
	story := newStory(t, "a")
	story.play("a ..........")
	story.sleep(time.Hour)
	story.play("a " + seconds(64, "n"))
	story.sleep(time.Hour)
	story.play("a .")
	story.requireRecords(
		"minute 08:00: a 10 sent 0 lost",
		"minute 09:00: a 0 sent 0 lost",
		"minute 09:01: a 0 sent 0 lost",
		"sleep from 08:00:10 until 10:01:14",
	)
}

func TestTheRoutersShareTheFateOfTheirTarget(t *testing.T) {
	story := newStory(t, "a")
	story.play("a "+seconds(50, "."), "a/1 "+seconds(50, "."), "a/2 "+seconds(20, "x")+seconds(30, "."))
	story.play("a xxxxx", "a/1 .....", "a/2 xxxxx")
	story.sleep(time.Hour)
	story.play("a "+seconds(10, "x")+seconds(50, "."), "a/1 "+seconds(60, "."), "a/2 "+seconds(20, "x")+seconds(40, "."))
	story.requireRecords(
		"minute 08:00: a 50 sent 0 lost, a/1 55 sent 0 lost, a/2 50 sent 20 lost",
		"sleep from 08:00:55 until 09:00:55",
		"minute 09:00: a 0 sent 0 lost, a/1 5 sent 0 lost",
	)
	story.play("a .....", "a/1 .....", "a/2 .....")
	story.requireRecords(
		"minute 09:01: a 55 sent 0 lost, a/1 60 sent 0 lost, a/2 55 sent 10 lost",
	)
}

// The target can have another distance in another network, and perhaps it does not exist there.
func TestTheLengthOfARouteBelongsToItsNetwork(t *testing.T) {
	story := newStory(t, "a")
	home := sampler.Network{IPv4: "home"}
	measure := func(network sampler.Network, wantRouterCount int, wantDestinationHopNumber int) {
		t.Helper()
		story.changeNetwork(network)
		story.records = nil
		story.play("a "+seconds(120, "n"), "a/1 "+seconds(120, "_"))
		var last Minute
		for _, record := range story.records {
			minute, isMinute := record.(Minute)
			if isMinute {
				last = minute
			}
		}
		target := last.Targets[0]
		if target.RouterCount != wantRouterCount || target.DestinationHopNumber != wantDestinationHopNumber {
			t.Errorf("in the network %q, the route has %d routers and the target is at hop %d, want %d and %d",
				network, target.RouterCount, target.DestinationHopNumber, wantRouterCount, wantDestinationHopNumber)
		}
	}
	story.changeNetwork(home)
	story.builder.Add(sampler.RouteLength{TargetIdentifier: "a", At: story.now, RouterCount: 3, DestinationHopNumber: 4})
	measure(home, 3, 4)
	measure(sampler.Network{}, 3, 4)
	measure(home, 3, 4)
	measure(sampler.Network{IPv4: "office"}, 0, 0)
}

func TestAnAnswerCountsOnlyForEarlierLosses(t *testing.T) {
	// The response to the fourth ping arrives before the timeout of the earlier pings.
	story := newStory(t, "a")
	story.play("a .")
	story.addPing("a", story.now.Add(3*time.Second), '.')
	story.builder.Advance(story.now)
	for second := range 3 {
		story.addPing("a", story.now.Add(time.Duration(second)*time.Second), 'x')
	}
	story.now = story.now.Add(4 * time.Second)
	story.builder.Advance(story.now)
	story.collect()
	story.requireRecords("silence of a from 08:00:01 until 08:00:04 (answer): 3 no_answer")
}

func TestTheSameNetworkIsReportedOnce(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(sampler.Network{IPv4: "home"})
	story.play("a ..")
	story.startAgain(time.Second, "a")
	story.changeNetwork(sampler.Network{IPv4: "home"})
	story.play("a ..")
	story.requireRecords("network at 08:00:00: home")
}

func TestABlockedPingIsNotALoss(t *testing.T) {
	story := newStory(t, "a", "b")
	story.play("a "+seconds(60, "b"), "b "+seconds(10, "b")+seconds(20, "x")+seconds(30, "."))
	story.requireRecords("minute 08:00: a 0 sent 0 lost, b 30 sent 0 lost")
	story.play("a "+seconds(60, "b"), "b "+seconds(10, "b")+seconds(20, "x")+seconds(30, "."))
	minute := story.records[len(story.records)-1].(Minute)
	first := minute.Targets[0].Statistics
	if first.Reason != sampler.ReasonBlocked || first.Message != "not permitted" {
		t.Errorf("statistics %+v: want the reason %s with its message", first, sampler.ReasonBlocked)
	}
	second := minute.Targets[1].Statistics
	if second.Sent != 50 || second.Lost != 20 || second.Reason != sampler.ReasonNoAnswer {
		t.Errorf("statistics %+v: want 20 lost pings of 50 and their reason", second)
	}
}

func TestATimeWithoutPingsStillHasItsMinutes(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .")
	story.now = story.now.Add(3 * time.Minute)
	story.builder.Advance(story.now)
	story.collect()
	story.requireRecords(
		"minute 08:00: a 1 sent 0 lost",
		"minute 08:01: a 0 sent 0 lost",
		"minute 08:02: a 0 sent 0 lost",
	)
}

func TestAMinuteContainsTheReadingOfItsLink(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(50, "."))
	sample := link.Sample{InterfaceName: "en0", Throughput: link.Throughput{ReceivedBitsPerSecond: 8000, SentBitsPerSecond: 1000}}
	story.builder.AddLink(storyStart, sample)
	story.play("a " + seconds(70, "."))
	// This sample arrives after the end of its minute.
	story.builder.AddLink(storyStart, link.Sample{Throughput: link.UnknownThroughput()})
	if len(story.records) != 2 {
		t.Fatalf("there are %d records, want two minutes", len(story.records))
	}
	first, second := story.records[0].(Minute), story.records[1].(Minute)
	if first.Link == nil || first.Link.InterfaceName != "en0" || first.Link.Throughput != sample.Throughput {
		t.Errorf("the link of the first minute is %+v, want %+v", first.Link, sample)
	}
	if second.Link != nil {
		t.Errorf("the link of the second minute is %+v, want none", second.Link)
	}
}
