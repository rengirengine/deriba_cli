package probe

// The tests in this file run in synctest bubbles with a simulated clock. A bubble also fails the test if Run
// leaves a goroutine behind.

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/sampler"
)

// secondsOf returns the send times in seconds since the start of the computer.
func (computer *memoryComputer) secondsOf(pings []sampler.Ping) []float64 {
	var seconds []float64
	for _, ping := range pings {
		seconds = append(seconds, ping.SentAt.Sub(computer.startedAt).Seconds())
	}
	return seconds
}

func TestEachTargetIsPingedAtItsPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		slowTarget := pingedHost("slow", secondAddress)
		slowTarget.Pace = sampler.FixedPace(3 * time.Second)
		observations := computer.measure(t, planOf("ICMP", pingedHost("fast", firstAddress), slowTarget), 9500*time.Millisecond)
		fastPings := pingsTo(observations, "fast", 0)
		requireOutcomes(t, fastPings, map[string]int{"answered": 10})
		if seconds := computer.secondsOf(fastPings); !slices.Equal(seconds, []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}) {
			t.Errorf("the pings to the fast target left at %v", seconds)
		}
		slowPings := pingsTo(observations, "slow", 0)
		requireOutcomes(t, slowPings, map[string]int{"answered": 4})
		if seconds := computer.secondsOf(slowPings); !slices.Equal(seconds, []float64{0, 3, 6, 9}) {
			t.Errorf("the pings to the slow target left at %v", seconds)
		}
		for _, ping := range fastPings {
			if ping.RoundTripTime != 20*time.Millisecond || ping.Address != firstAddress {
				t.Errorf("a ping took %v to %s, want 20 ms to %s", ping.RoundTripTime, ping.Address, firstAddress)
			}
		}
		if len(computer.sockets) != 1 {
			t.Errorf("%d sockets were opened, want 1", len(computer.sockets))
		}
	})
}

// Pings that are due at the same time are sent one after the other. The time of each ping must start with its
// own send.
func TestTheTimeOfAPingStartsWithItsSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.sendDuration = 5 * time.Millisecond
		observations := computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress), pingedHost("b", secondAddress)), 1500*time.Millisecond)
		// The first pings are sent when the lookups of their hosts end. The second pings are due at the same time.
		for identifier, wantSecond := range map[string]float64{"a": 1, "b": 1.005} {
			pings := pingsTo(observations, identifier, 0)
			requireOutcomes(t, pings, map[string]int{"answered": 2})
			if second := computer.secondsOf(pings)[1]; second != wantSecond || pings[1].RoundTripTime != 20*time.Millisecond {
				t.Errorf("the ping to %s left after %v seconds and took %v, want %v seconds and 20 ms", identifier, second, pings[1].RoundTripTime, wantSecond)
			}
		}
	})
}

func TestAPingWithoutAnAnswerIsLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		observations := computer.measure(t, planOf("ICMP", pingedHost("silent", silentAddress), pingedHost("alive", firstAddress)), 4600*time.Millisecond)
		// The last ping is still pending when the sampling stops.
		requireOutcomes(t, pingsTo(observations, "silent", 0), map[string]int{"lost no_answer": 4, "discarded stopped": 1})
		requireOutcomes(t, pingsTo(observations, "alive", 0), map[string]int{"answered": 5})
	})
}

// The recorder finishes the data of a minute after CompleteUntil has passed the end of this minute.
// Therefore, it needs reports even without observations.
func TestASamplingReportsItsProgressWithoutObservations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		target := pingedHost("a", firstAddress)
		target.Pace = sampler.FixedPace(time.Hour)
		ctx, cancel := context.WithTimeout(context.Background(), 61*time.Second)
		defer cancel()
		// CompleteUntil can be up to a second behind the current time.
		completeUntil := computer.startedAt.Add(-time.Second)
		computer.newSampling(t, planOf("ICMP", target)).Run(ctx, func(report SamplingReport) {
			progress := report.CompleteUntil.Sub(completeUntil)
			if progress < 0 || progress > 5*time.Second {
				t.Errorf("CompleteUntil moved by %v between two reports, want at most 5 s", progress)
			}
			completeUntil = report.CompleteUntil
		})
		if duration := completeUntil.Sub(computer.startedAt); duration < 60*time.Second {
			t.Errorf("the last report is complete until %v after the start, want at least 60 s of 61 s", duration)
		}
	})
}

// endedPings returns the sent pings that have a result. It reports an error for sent pings without a result
// and for results without a sent ping, except for pings that could not be sent.
func endedPings(t *testing.T, reports []SamplingReport) []SentPing {
	t.Helper()
	var waiting []SentPing
	var ended []SentPing
	for _, report := range reports {
		waiting = append(waiting, report.SentPings...)
		for _, ping := range observationsOf[sampler.Ping](report.Observations) {
			index := slices.IndexFunc(waiting, func(sentPing SentPing) bool {
				isSamePlace := sentPing.TargetIdentifier == ping.TargetIdentifier && sentPing.HopNumber == ping.HopNumber
				return isSamePlace && sentPing.SentAt.Equal(ping.SentAt)
			})
			if index >= 0 {
				ended = append(ended, waiting[index])
				waiting = slices.Delete(waiting, index, index+1)
			} else if ping.Outcome != sampler.OutcomeNotSent {
				t.Errorf("the reports do not contain the send of the ping %+v", ping)
			}
		}
	}
	if len(waiting) > 0 {
		t.Errorf("the reports do not contain the results of the pings %+v", waiting)
	}
	return ended
}

// The live display shows pending pings, so the reports must contain each ping immediately after it was sent.
func TestTheReportsContainThePingsThatLeave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 2
		computer.sendErrors[secondAddress] = syscall.ENOBUFS
		computer.after(2200*time.Millisecond, func() { computer.sleptFor = 8 * time.Hour })
		target := pingedHost("a", firstAddress)
		target.RoutePace = everySecond
		plan := planOf("ICMP", target, pingedHost("silent", silentAddress), pingedHost("failing", secondAddress))
		ctx, cancel := context.WithTimeout(context.Background(), 5500*time.Millisecond)
		defer cancel()
		var reports []SamplingReport
		computer.newSampling(t, plan).Run(ctx, func(report SamplingReport) {
			reports = append(reports, report)
			for _, ping := range report.SentPings {
				if now := computer.readClock().Wall; !ping.SentAt.Equal(now) {
					t.Errorf("the ping %+v was reported at %v", ping, now)
				}
			}
		})
		pingCounts := map[string]int{}
		for _, ping := range endedPings(t, reports) {
			pingCounts[fmt.Sprintf("%s at hop %d", ping.TargetIdentifier, ping.HopNumber)]++
		}
		want := map[string]int{"a at hop 0": 6, "a at hop 1": 6, "a at hop 2": 6, "silent at hop 0": 6}
		for place, count := range want {
			if pingCounts[place] != count {
				t.Errorf("%d pings left to %s, want %d", pingCounts[place], place, count)
			}
		}
		if count := pingCounts["failing at hop 0"]; count != 0 {
			t.Errorf("%d pings left to the failing target, want none", count)
		}
	})
}

// The computer goes to sleep while a ping is waiting for its reply.
func TestASleepDiscardsThePingInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[firstAddress] = 400 * time.Millisecond
		computer.after(4200*time.Millisecond, func() { computer.sleptFor = 8 * time.Hour })
		observations := computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 9500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 9, "discarded slept": 1})
		sleeps := observationsOf[sampler.Pause](observations)
		if len(sleeps) != 1 || sleeps[0].EndedAt.Sub(sleeps[0].StartedAt) != 8*time.Hour {
			t.Errorf("got the sleeps %+v, want one of 8 hours", sleeps)
		}
	})
}

// observeWithStop corresponds to observe, but the process is stopped for a while, as with Control-Z in a
// terminal. The stop begins with the third response of the target "early".
func (computer *memoryComputer) observeWithStop(sampling *Sampling, stop time.Duration, duration time.Duration) []sampler.Observation {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()
	var observations []sampler.Observation
	wasStopped := false
	sampling.Run(ctx, func(report SamplingReport) {
		observations = append(observations, report.Observations...)
		hasThirdAnswer := len(pingsTo(observations, "early", 0)) == 3
		if hasThirdAnswer && !wasStopped {
			wasStopped = true
			computer.stopProcess(stop)
		}
	})
	return observations
}

// The reply of the target "late" remains in the socket during the stop.
func TestAnAnswerThatArrivedWhileTheProcessWasStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[secondAddress] = 100 * time.Millisecond
		sampling := computer.newSampling(t, planOf("ICMP", pingedHost("early", firstAddress), pingedHost("late", secondAddress)))
		observations := computer.observeWithStop(sampling, 10*time.Second, 20500*time.Millisecond)
		latePings := pingsTo(observations, "late", 0)
		if seconds := computer.secondsOf(latePings); !slices.Equal(seconds, []float64{0, 1, 2, 12.04, 13, 14, 15, 16, 17, 18, 19, 20}) {
			t.Errorf("the pings left at %v", seconds)
		}
		requireOutcomes(t, latePings, map[string]int{"answered": 12})
		for _, ping := range latePings {
			if ping.RoundTripTime != 100*time.Millisecond {
				t.Errorf("the ping at %v took %v, want 100 ms", ping.SentAt, ping.RoundTripTime)
			}
		}
		if sleeps := observationsOf[sampler.Pause](observations); len(sleeps) > 0 {
			t.Errorf("got the sleeps %+v, want none", sleeps)
		}
	})
}

// The target "missing" causes the sampling to replace its sockets immediately before the stop. The reply of
// the target "late" is in the old socket.
func TestAnAnswerInReplacedSocketsWhileTheProcessWasStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[secondAddress] = 100 * time.Millisecond
		computer.sendErrors[silentAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(silentAddress)}, syscall.EADDRNOTAVAIL)
		plan := planOf("ICMP", pingedHost("early", firstAddress), pingedHost("late", secondAddress), pingedHost("missing", silentAddress))
		observations := computer.observeWithStop(computer.newSampling(t, plan), 10*time.Second, 14500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "late", 0), map[string]int{"answered": 6})
	})
}

// The clock is set back between the arrival of the third reply of the target "late" and its read. The reply
// then appears to arrive after the read.
func TestAnAnswerFromAfterItsReadUsesTheTimeOfTheRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[secondAddress] = 100 * time.Millisecond
		computer.after(2150*time.Millisecond, func() { computer.sleptFor = -400 * time.Millisecond })
		sampling := computer.newSampling(t, planOf("ICMP", pingedHost("early", firstAddress), pingedHost("late", secondAddress)))
		observations := computer.observeWithStop(sampling, 180*time.Millisecond, 2500*time.Millisecond)
		latePings := pingsTo(observations, "late", 0)
		requireOutcomes(t, latePings, map[string]int{"answered": 3})
		if roundTripTime := latePings[2].RoundTripTime; roundTripTime != 205*time.Millisecond {
			t.Errorf("round-trip time %v, want the 205 ms until the read", roundTripTime)
		}
	})
}

// The process continues 120 ms after the timeout of the ping whose reply is in the socket. The next turn was
// due at that timeout, because pings are sent every five seconds.
func TestAnAnswerThatArrivedDuringAShortStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[secondAddress] = 100 * time.Millisecond
		plan := planOf("ICMP", pingedHost("early", firstAddress), pingedHost("late", secondAddress))
		plan.IsSaving = true
		observations := computer.observeWithStop(computer.newSampling(t, plan), 1600*time.Millisecond, 14500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "late", 0), map[string]int{"answered": 3})
	})
}

func TestAChangeOfTheNetworkReplacesTheSockets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[firstAddress] = 400 * time.Millisecond
		// Each network check ends while a ping is waiting for its reply.
		computer.networkDelay = 100 * time.Millisecond
		computer.after(7500*time.Millisecond, func() { computer.network = officeNetwork })
		// The change is detected after 10.1 seconds. The timeout of the last ping from the first socket ends after
		// 11.5 seconds.
		wasFirstSocketClosed := false
		computer.after(12500*time.Millisecond, func() { wasFirstSocketClosed = computer.sockets[0].isClosed() })
		observations := computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 14500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 14, "discarded network_changed": 1})
		changes := observationsOf[sampler.NetworkChange](observations)
		if len(changes) != 2 || changes[0].Network.String() != homeNetwork.Summary() || changes[1].Network.String() != officeNetwork.Summary() {
			t.Errorf("got the changes %+v, want the first network and the change", changes)
		}
		if len(computer.sockets) != 2 || !wasFirstSocketClosed {
			t.Errorf("%d sockets were opened, want 2, of which the first is closed soon after the change", len(computer.sockets))
		}
	})
}

func TestAComputerWithoutARoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.network = NetworkDescription{}
		changes := observationsOf[sampler.NetworkChange](computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), time.Second))
		want := sampler.Network{}
		if len(changes) != 1 || changes[0].Network != want {
			t.Errorf("got the changes %+v, want %+v", changes, want)
		}
	})
}

// The sampler requests a network check every five seconds.
func TestTheNetworkIsNotCheckedTwiceAtTheSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		sampling := computer.newSampling(t, planOf("ICMP", pingedHost("a", firstAddress)))
		var runningChecks atomic.Int64
		var startedChecks atomic.Int64
		sampling.describeNetwork = func() NetworkDescription {
			startedChecks.Add(1)
			if runningChecks.Add(1) > 1 {
				t.Error("two checks of the network run at the same time")
			}
			time.Sleep(12 * time.Second)
			runningChecks.Add(-1)
			return homeNetwork
		}
		observe(sampling, 29500*time.Millisecond)
		if startedChecks.Load() != 2 {
			t.Errorf("%d checks of the network were started, want 2", startedChecks.Load())
		}
	})
}

func requireNoNetworkCheck(t *testing.T, sampling *Sampling) {
	t.Helper()
	sampling.describeNetwork = func() NetworkDescription {
		t.Error("the sampling checked the network")
		return NetworkDescription{}
	}
}

func TestALimitedSamplingEndsWithItsLastAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		target := pingedHost("a", firstAddress)
		target.PingCount = 3
		sampling := computer.newSampling(t, planOf("ICMP", target))
		requireNoNetworkCheck(t, sampling)
		observations := observe(sampling, time.Hour)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 3})
		if duration := time.Since(computer.startedAt); duration != 2020*time.Millisecond {
			t.Errorf("the sampling took %v, want 2.02 s", duration)
		}
	})
}

// The sampling must not wait for a reply to a ping that was not sent.
func TestALimitedSamplingEndsWithAPingThatCannotBeSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.sendErrors[firstAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, syscall.ENOBUFS)
		target := pingedHost("a", firstAddress)
		target.PingCount = 2
		pings := pingsTo(computer.measure(t, planOf("ICMP", target), time.Hour), "a", 0)
		requireOutcomes(t, pings, map[string]int{"not_sent send_failed": 2})
		hasMessage := strings.HasPrefix(pings[0].Message, "cannot send an echo request: write udp 192.0.2.1") &&
			strings.HasSuffix(pings[0].Message, ". "+busyInterfaceHint)
		if !hasMessage {
			t.Errorf("the message of the ping is %q", pings[0].Message)
		}
		if duration := time.Since(computer.startedAt); duration != 1010*time.Millisecond {
			t.Errorf("the sampling took %v, want 1.01 s", duration)
		}
	})
}

// Replies that have already arrived must count, even if the sampling ends before it processes them.
func TestTheAnswersAtTheEndOfASampling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[secondAddress] = 30 * time.Millisecond
		plan := planOf("ICMP", pingedHost("early", firstAddress),
			pingedHost("a", secondAddress), pingedHost("b", secondAddress), pingedHost("c", secondAddress))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var observations []sampler.Observation
		computer.newSampling(t, plan).Run(ctx, func(report SamplingReport) {
			observations = append(observations, report.Observations...)
			if len(pingsTo(observations, "early", 0)) > 0 && ctx.Err() == nil {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}
		})
		for _, identifier := range []string{"a", "b", "c"} {
			requireOutcomes(t, pingsTo(observations, identifier, 0), map[string]int{"answered": 1})
		}
	})
}

func TestASamplingWithoutTargetsEndsImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		observations := computer.measure(t, SamplingPlan{}, time.Hour)
		if len(observations) > 0 || time.Since(computer.startedAt) > 0 {
			t.Errorf("the sampling took %v and observed %+v", time.Since(computer.startedAt), observations)
		}
	})
}

func TestSetSavingChangesThePace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		sampling := computer.newSampling(t, planOf("ICMP", pingedHost("a", firstAddress)))
		time.AfterFunc(3500*time.Millisecond, func() { sampling.SetSaving(true) })
		time.AfterFunc(16500*time.Millisecond, func() { sampling.SetSaving(false) })
		pings := pingsTo(observe(sampling, 19500*time.Millisecond), "a", 0)
		if seconds := computer.secondsOf(pings); !slices.Equal(seconds, []float64{0, 1, 2, 3, 10, 15, 17, 18, 19}) {
			t.Errorf("the pings left at %v", seconds)
		}
	})
}

func TestASamplingThatStartsWhileTheComputerSavesEnergy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		plan := planOf("ICMP", pingedHost("a", firstAddress))
		plan.IsSaving = true
		pings := pingsTo(computer.measure(t, plan, 14500*time.Millisecond), "a", 0)
		if seconds := computer.secondsOf(pings); !slices.Equal(seconds, []float64{0, 5, 10}) {
			t.Errorf("the pings left at %v", seconds)
		}
	})
}
