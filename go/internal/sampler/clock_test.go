package sampler

import (
	"strings"
	"testing"
	"time"
)

func TestASleepDiscardsTheOpenPings(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(1010 * time.Millisecond)
	computer.sleep(time.Hour)
	computer.run(time.Second)
	pings := computer.pings("a", 0)
	requireOutcomes(t, pings, map[Outcome]int{OutcomeAnswered: 1, OutcomeDiscarded: 1})
	if pings[1].Reason != ReasonSlept {
		t.Errorf("reason %q, want %q", pings[1].Reason, ReasonSlept)
	}
	sleeps := observationsOf[Pause](computer)
	if len(sleeps) != 1 || sleeps[0].EndedAt.Sub(sleeps[0].StartedAt) != time.Hour {
		t.Fatalf("sleeps %v, want one of an hour", sleeps)
	}
	if len(computer.lookups) != 2 {
		t.Errorf("%d lookups, want a second one after the sleep", len(computer.lookups))
	}
}

func TestASleepBeforeAPingLeaves(t *testing.T) {
	// The computer sleeps after Due has returned the ping and before Sent reports it.
	now := Reading{Wall: testStart}
	sampler := New(planOf(pingTarget("a")), now)
	sampler.LookedUp(sampler.Due(now).Lookups[0], "192.0.2.1", nil, now)
	ping := sampler.Due(now).Pings[0]
	now.Wall = now.Wall.Add(time.Hour)
	sampler.Sent(ping.Number, now)
	sampler.Due(now)
	observations := sampler.Take()
	discarded, pause := observations[0].(Ping), observations[1].(Pause)
	if discarded.SentAt.After(pause.StartedAt) || discarded.Reason != ReasonSlept {
		t.Errorf("the ping %+v stands before the pause %+v", discarded, pause)
	}
}

func TestAProgramThatWasStoppedReportsAPause(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(5 * time.Second)
	computer.pass(time.Hour)
	computer.run(5 * time.Second)
	want := Pause{StartedAt: testStart.Add(5 * time.Second), EndedAt: testStart.Add(time.Hour + 5*time.Second), Cause: PausedByStop}
	if pauses := observationsOf[Pause](computer); len(pauses) != 1 || pauses[0] != want {
		t.Errorf("pauses %+v, want %+v", pauses, want)
	}
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 10, OutcomeDiscarded: 1})
}

func TestShortDifferencesOfTheClocksAreNotSleeps(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	for range 20 {
		computer.run(time.Second)
		computer.sleep(400 * time.Millisecond)
	}
	if sleeps := observationsOf[Pause](computer); len(sleeps) != 0 {
		t.Errorf("sleeps %v, want none", sleeps)
	}
}

func TestAClockThatWasSetBackIsReported(t *testing.T) {
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(1010 * time.Millisecond)
	computer.sleep(-time.Hour)
	computer.run(time.Second)
	changes := observationsOf[ClockSetBack](computer)
	if len(changes) != 1 || changes[0].From.Sub(changes[0].To) != time.Hour {
		t.Fatalf("changes %v, want one of an hour", changes)
	}
	requireOutcomes(t, computer.pings("a", 0), map[Outcome]int{OutcomeAnswered: 1, OutcomeDiscarded: 1})
}

func TestTheAmountOfAClockThatWasSetBack(t *testing.T) {
	// 800 ms pass between the latest reading and the clock change.
	computer := newTestComputer(t, planOf(pingTarget("a")))
	computer.run(100 * time.Millisecond)
	computer.pass(800 * time.Millisecond)
	computer.sleep(-600 * time.Millisecond)
	computer.run(0)
	back := observationsOf[ClockSetBack](computer)[0]
	if amount := back.From.Sub(back.To); amount != 600*time.Millisecond {
		t.Errorf("the clock was set back by %v, want 600ms", amount)
	}
}

func TestAReadingSeparatesTheTwoClocks(t *testing.T) {
	programStart := time.Now()
	reading := NewReading(programStart.Add(3*time.Second), programStart)
	if reading.Awake != 3*time.Second || strings.Contains(reading.Wall.String(), "m=") {
		t.Errorf("reading %v: want 3s awake and a time of day without the second clock", reading)
	}
}
