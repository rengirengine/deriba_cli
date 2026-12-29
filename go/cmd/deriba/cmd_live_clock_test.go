package main

// These tests set the clock back while `deriba live --target` displays the pings of the recorder.

import (
	"context"
	"slices"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/recorder"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// testRecording writes one ping per second to the first target of recordedComputer. Each round-trip time is
// one millisecond longer than the previous one, which identifies every ping.
type testRecording struct {
	t        *testing.T
	home     string
	recorder *recorder.Recorder
	clock    time.Time
	// pingCount is the number of all pings and the round-trip time of the latest one in milliseconds.
	pingCount int
}

func newTestRecording(t *testing.T) *testRecording {
	t.Helper()
	home := t.TempDir()
	writeConfig(t, home, recordedComputer().configuration())
	recording := &testRecording{t: t, home: home, clock: recordedStart.Add(20 * time.Minute)}
	recording.startRecorder()
	return recording
}

func (recording *testRecording) require(err error) {
	recording.t.Helper()
	if err != nil {
		recording.t.Fatal(err)
	}
}

func (recording *testRecording) startRecorder() {
	recording.t.Helper()
	options := recorder.Options{DataDirectory: dataDirectoryIn(recording.home), Sync: safefile.Skip}
	opened, err := recorder.Open(options, recording.clock)
	recording.require(err)
	recording.recorder = opened
	target := recordedComputer().targets[0]
	recording.require(opened.Start([]pinglog.TargetDocument{target.document()}, recording.clock))
}

func (recording *testRecording) stopRecorder() {
	recording.t.Helper()
	recording.require(recording.recorder.Close())
}

func (recording *testRecording) receive(observations ...sampler.Observation) {
	recording.t.Helper()
	batch := pinglog.Batch{Observations: observations, CompleteUntil: recording.clock.Add(-sampler.ClockTolerance)}
	recording.require(recording.recorder.Receive(batch, recording.clock))
}

func (recording *testRecording) sendPings(count int) {
	recording.t.Helper()
	for range count {
		recording.pingCount++
		ping := sampler.Ping{
			TargetIdentifier: "Internet.A",
			SentAt:           recording.clock,
			Interval:         time.Second,
			Outcome:          sampler.OutcomeAnswered,
			RoundTripTime:    time.Duration(recording.pingCount) * time.Millisecond,
			Address:          "192.0.2.1",
		}
		recording.clock = recording.clock.Add(time.Second)
		recording.receive(ping)
	}
}

func (recording *testRecording) setClockBack(by time.Duration) {
	recording.t.Helper()
	earlier := recording.clock
	recording.clock = earlier.Add(-by)
	recording.receive(sampler.ClockSetBack{From: earlier, To: recording.clock})
}

func (recording *testRecording) changeNetwork(name string) {
	recording.t.Helper()
	recording.receive(sampler.NetworkChange{At: recording.clock, Network: sampler.Network{IPv4: name}})
}

func (recording *testRecording) planOfLastMinutes(minutes int) livePlan {
	recording.t.Helper()
	now := recordedComputer()
	now.end = recording.clock
	return planOfRecording(recording.t, recording.home, now, minutes)
}

// requireShown checks that the command displays exactly these events and the pings from firstPing to the
// latest one.
func (recording *testRecording) requireShown(plan livePlan, firstPing int, wantedEvents ...liveEventKind) {
	recording.t.Helper()
	wantedCount := recording.pingCount - firstPing + 1
	measurement := newLiveMeasurement(plan)
	measurement.receive(probe.SamplingReport{Observations: plan.earlier})
	ctx, stop := context.WithTimeout(recording.t.Context(), 10*time.Second)
	defer stop()
	recording.require(plan.run(ctx, func(report probe.SamplingReport) {
		measurement.receive(report)
		stop()
	}))
	var events []liveEventKind
	for _, event := range measurement.takeEvents() {
		events = append(events, event.EventKind)
	}
	if !slices.Equal(events, wantedEvents) {
		recording.t.Errorf("got the events %v, want %v", events, wantedEvents)
	}
	target := measurement.takeLine(liveLineUpdate, recording.clock).Targets[0]
	summary := target.Summary
	if summary.Sent != wantedCount || *summary.FastestMilliseconds != float64(firstPing) || *summary.LastMilliseconds != float64(recording.pingCount) {
		recording.t.Errorf("got %d pings from %g to %g, want those from %d to %d", summary.Sent,
			*summary.FastestMilliseconds, *summary.LastMilliseconds, firstPing, recording.pingCount)
	}
	if len(target.Rows) != wantedCount {
		recording.t.Errorf("got %d rows, want one for each of the %d pings", len(target.Rows), wantedCount)
	}
}

// Pings from before the change can have later times than the current time. The command must not display them,
// even if it starts long after the change.
func TestLiveStartsAfterTheClockWasSetBack(t *testing.T) {
	for _, test := range []struct {
		name            string
		secondsLater    int
		wantedFirstPing int
		wantedEvents    []liveEventKind
	}{
		{"two minutes later", 120, 601, []liveEventKind{liveEventClockSetBack}},
		{"seven minutes later", 420, 721, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			recording := newTestRecording(t)
			recording.sendPings(600)
			recording.setClockBack(10 * time.Minute)
			recording.sendPings(test.secondsLater)
			recording.requireShown(recording.planOfLastMinutes(5), test.wantedFirstPing, test.wantedEvents...)
			recording.stopRecorder()
		})
	}
}

// All pings that are recorded after the start of the command are new, regardless of their times.
func TestLiveFollowsTheClock(t *testing.T) {
	for _, test := range []struct {
		name string
		// change is called after ten pings while the command is running. Five more pings follow.
		change       func(recording *testRecording)
		wantedEvents []liveEventKind
	}{
		{"by less than the shown time", func(recording *testRecording) {
			recording.setClockBack(4 * time.Minute)
		}, []liveEventKind{liveEventClockSetBack}},
		{"by an hour", func(recording *testRecording) {
			recording.setClockBack(time.Hour)
		}, []liveEventKind{liveEventClockSetBack}},
		{"together with a new network", func(recording *testRecording) {
			recording.setClockBack(time.Hour)
			recording.changeNetwork("en7")
		}, []liveEventKind{liveEventClockSetBack, liveEventNetworkChanged}},
		{"while the recorder does not run", func(recording *testRecording) {
			recording.stopRecorder()
			recording.clock = recording.clock.Add(-15 * time.Minute)
			recording.startRecorder()
		}, []liveEventKind{liveEventClockSetBack}},
		{"a recorder that starts again without a change", func(recording *testRecording) {
			recording.stopRecorder()
			recording.startRecorder()
		}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			recording := newTestRecording(t)
			recording.changeNetwork("en0")
			recording.sendPings(10)
			plan := recording.planOfLastMinutes(5)
			test.change(recording)
			recording.sendPings(5)
			recording.requireShown(plan, 1, test.wantedEvents...)
			recording.stopRecorder()
		})
	}
}

// The network changed before the clock was set back. After a restart, the recorder logs the same network
// again.
func TestLiveKnowsTheNetworkFromBeforeTheClockWasSetBack(t *testing.T) {
	recording := newTestRecording(t)
	recording.changeNetwork("en0")
	recording.sendPings(600)
	recording.changeNetwork("en7")
	recording.sendPings(60)
	recording.setClockBack(5 * time.Minute)
	recording.sendPings(60)
	plan := recording.planOfLastMinutes(5)
	recording.stopRecorder()
	recording.startRecorder()
	recording.changeNetwork("en7")
	recording.sendPings(3)
	recording.requireShown(plan, 661, liveEventClockSetBack)
	recording.stopRecorder()
}
