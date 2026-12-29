package record

import (
	"slices"
	"testing"
	"time"

	"deriba/internal/sampler"
)

func TestALongSilenceHasTwoRecords(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(5, ".") + seconds(100, "n") + seconds(15, "."))
	story.requireRecords(
		"silence of a from 08:00:05 until now (): 60 no_route",
		"minute 08:00: a 5 sent 0 lost 55 not sent",
		"silence of a from 08:00:05 until 08:01:45 (answer): 100 no_route",
		"minute 08:01: a 15 sent 0 lost 45 not sent",
	)
}

func TestTwoLostPingsAreNotASilence(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(10, ".xx..."))
	story.requireRecords("minute 08:00: a 60 sent 20 lost")
}

func TestASilenceEndsWithItsNetwork(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a ..xxxx")
	// The loss of the IPv6 address alone does not end the silence.
	story.changeNetwork(sampler.Network{IPv4: "home"})
	story.play("a xxxx")
	story.changeNetwork(noNetwork)
	story.play("a nnnn")
	if !slices.Contains(story.builder.Networks(), homeNetwork) {
		t.Errorf("later records can contain the networks %+v, want %+v among them", story.builder.Networks(), homeNetwork)
	}
	story.changeNetwork(homeNetwork)
	story.play("a xxxx.xxx")
	story.requireNetworksOfSilences(homeNetwork, noNetwork, homeNetwork)
	story.requireRecords(
		"network at 08:00:00: home; home",
		"network at 08:00:06: home",
		"network at 08:00:10: without a route to the internet",
		"network at 08:00:14: home; home",
		"silence of a from 08:00:02 until 08:00:10 (network_change): 8 no_answer",
		"silence of a from 08:00:10 until 08:00:14 (network_change): 4 no_route",
		"silence of a from 08:00:14 until 08:00:18 (answer): 4 no_answer",
	)
	story.changeNetwork(officeNetwork)
	story.play("a xx.")
	story.requireRecords(
		"silence of a from 08:00:19 until 08:00:22 (network_change): 3 no_answer",
		"network at 08:00:22: office",
	)
}

func TestEachPartOfALongSilenceHasItsNetwork(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(10, ".") + seconds(70, "x"))
	story.changeNetwork(noNetwork)
	story.play("a " + seconds(70, "n"))
	story.requireNetworksOfSilences(homeNetwork, homeNetwork, noNetwork)
	story.requireRecords(
		"network at 08:00:00: home; home",
		"silence of a from 08:00:10 until now (): 60 no_answer",
		"minute 08:00: a 60 sent 50 lost",
		"silence of a from 08:00:10 until 08:01:20 (network_change): 70 no_answer",
		"network at 08:01:20: without a route to the internet",
		"minute 08:01: a 20 sent 20 lost 40 not sent",
		"silence of a from 08:01:20 until now (): 60 no_route",
	)
	story.changeNetwork(homeNetwork)
	story.play("a ..")
	story.requireRecords(
		"silence of a from 08:01:20 until 08:02:30 (network_change): 70 no_route",
		"network at 08:02:30: home; home",
	)
}

func TestTheFirstPartOfASilenceWaitsForAMinute(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(10, ".") + seconds(20, "x"))
	story.changeNetwork(noNetwork)
	story.play("a " + seconds(39, "n"))
	story.requireRecords(
		"network at 08:00:00: home; home",
		"network at 08:00:30: without a route to the internet",
	)
	story.play("a " + seconds(2, "n"))
	story.requireRecords(
		"silence of a from 08:00:10 until 08:00:30 (network_change): 20 no_answer",
		"minute 08:00: a 30 sent 20 lost 30 not sent",
	)
}

// The sampler checks the network every five seconds, so several pings are lost before it detects the change.
func TestASilenceBelongsToTheChangeThatCausedIt(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a ..nnnnnn")
	story.changeNetwork(noNetwork)
	story.play("a nnnnn")
	story.changeNetwork(homeNetwork)
	story.play("a ..xx")
	story.changeNetwork(noNetwork)
	story.play("a nn")
	story.changeNetwork(homeNetwork)
	story.play("a xx.")
	story.requireNetworksOfSilences(noNetwork, noNetwork)
	story.requireRecords(
		"network at 08:00:00: home; home",
		"network at 08:00:08: without a route to the internet",
		"network at 08:00:13: home; home",
		"silence of a from 08:00:02 until 08:00:13 (network_change): 11 no_route",
		"network at 08:00:17: without a route to the internet",
		"network at 08:00:19: home; home",
		"silence of a from 08:00:15 until 08:00:19 (network_change): 4 no_answer",
	)
}

// On battery, the interval is five seconds. Two lost pings are too few for a separate silence.
func TestTwoLostPingsBelongToTheNextNetwork(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a .____x____x____")
	story.changeNetwork(noNetwork)
	story.play("a n____n____.")
	story.requireNetworksOfSilences(noNetwork)
	story.requireRecords(
		"network at 08:00:00: home; home",
		"network at 08:00:15: without a route to the internet",
		"silence of a from 08:00:05 until 08:00:25 (answer): 4 no_answer",
	)
}

func TestTheNetworkThatLeavesBeforeASleepIsNotASilence(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(10, ".") + seconds(10, "x"))
	story.changeNetwork(noNetwork)
	story.play("a nnnn")
	story.sleep(time.Hour)
	story.play("a nnnn")
	story.changeNetwork(homeNetwork)
	story.play("a xx.")
	story.requireRecords(
		"network at 08:00:00: home; home",
		"network at 08:00:20: without a route to the internet",
		"minute 08:00: a 10 sent 0 lost",
		"network at 09:00:28: home; home",
		"sleep from 08:00:24 until 09:00:24",
	)
}

// The first part of the silence is an outage. The second part is attributed to the sleep, unless it lasts for
// a minute.
func TestTheNetworkThatLeavesInAnOutageBeforeASleepIsNotASilence(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(10, ".") + seconds(65, "x"))
	story.changeNetwork(noNetwork)
	story.play("a " + seconds(59, "n"))
	story.sleep(time.Hour)
	story.requireSilences("silence of a from 08:00:10 until 08:01:15 (network_change): 65 no_answer")
}

func TestAMinuteWithoutANetworkBeforeASleepIsASilence(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(10, ".") + seconds(65, "x"))
	story.changeNetwork(noNetwork)
	story.play("a " + seconds(61, "n"))
	story.sleep(time.Hour)
	story.requireSilences(
		"silence of a from 08:00:10 until 08:01:15 (network_change): 65 no_answer",
		"silence of a from 08:01:15 until 08:02:16 (sleep): 61 no_route",
	)
}

// The user denies Deriba access to the network during an outage, so the end of the outage is unknown.
func TestASilenceEndsWhenTheComputerBlocksThePings(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .." + seconds(20, "x") + seconds(59, "b"))
	story.requireRecords(
		"silence of a from 08:00:02 until now (): 20 no_answer",
		"minute 08:00: a 22 sent 20 lost",
	)
	story.play("a " + seconds(60, "b") + "xxx.")
	story.requireRecords(
		"silence of a from 08:00:02 until 08:00:22 (blocked): 20 no_answer",
		"minute 08:01: a 0 sent 0 lost",
		"silence of a from 08:02:21 until 08:02:24 (answer): 3 no_answer",
	)
}

func TestASilenceContinuesAfterAShortBlock(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .xx" + seconds(30, "b") + "xx" + seconds(30, "b") + "x..")
	story.requireRecords(
		"silence of a from 08:00:01 until now (): 4 no_answer",
		"minute 08:00: a 5 sent 4 lost",
		"silence of a from 08:00:01 until 08:01:06 (answer): 5 no_answer",
	)
}

func TestANewConfigurationDoesNotEndASilence(t *testing.T) {
	story := newStory(t, "a", "b")
	story.play("a ..xx", "b ..xx")
	story.startAgain(2*time.Second, "a", "c")
	story.play("a xx..", "c nn..")
	story.play("a "+seconds(50, "."), "c "+seconds(50, "."))
	story.requireRecords(
		"silence of a from 08:00:02 until 08:00:08 (answer): 4 no_answer",
		"minute 08:00: a 58 sent 4 lost, c 52 sent 0 lost, b 4 sent 2 lost",
	)
}

// The order of the records must be reproducible. After a restart, the recorder uses it to determine which
// records it has already written.
func TestTheSilencesOfRemovedTargetsHaveTheirOrder(t *testing.T) {
	story := newStory(t, "c", "a", "d", "b")
	story.play("c .xxx", "a .xxx", "d ....", "b .xxx")
	story.startAgain(0, "d")
	story.requireRecords(
		"silence of c from 08:00:01 until 08:00:04 (stop): 3 no_answer",
		"silence of a from 08:00:01 until 08:00:04 (stop): 3 no_answer",
		"silence of b from 08:00:01 until 08:00:04 (stop): 3 no_answer",
	)
}

func TestTheOpenSilencesHaveARecord(t *testing.T) {
	story := newStory(t, "a", "b", "c")
	story.play("a ."+seconds(61, "x"), "b ..."+seconds(59, "x"), "c "+seconds(62, "."))
	want := []OpenSilence{{TargetIdentifier: "a", StartedAt: storyStart.Add(time.Second)}}
	got := story.builder.OpenSilences()
	if !slices.EqualFunc(got, want, func(first OpenSilence, second OpenSilence) bool {
		return first.TargetIdentifier == second.TargetIdentifier && first.StartedAt.Equal(second.StartedAt)
	}) {
		t.Errorf("the silences %+v go on, want %+v", got, want)
	}
}

// The two lost pings without a network are too few for a silence. The next silence must have
// FollowsNetworkLoss = true.
func TestASilenceThatFollowsALossOfTheNetwork(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(homeNetwork)
	story.play("a ..xxx.nn")
	story.changeNetwork(noNetwork)
	story.changeNetwork(homeNetwork)
	story.play("a xxx.xxx.")
	// The network disconnects shortly before a sleep.
	story.changeNetwork(noNetwork)
	story.play("a n")
	story.sleep(time.Hour)
	story.changeNetwork(homeNetwork)
	story.play("a " + seconds(60, "x") + "xxx.")

	var got []bool
	for _, entry := range story.records {
		silence, isSilence := entry.(Silence)
		if isSilence && silence.EndedBy != EndedByNothing {
			got = append(got, silence.FollowsNetworkLoss)
		}
	}
	want := []bool{false, true, false, false}
	if !slices.Equal(got, want) {
		t.Errorf("the silences follow a loss of the network: %v, want %v", got, want)
	}
}
