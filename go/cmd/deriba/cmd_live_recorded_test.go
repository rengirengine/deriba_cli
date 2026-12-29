package main

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/probe"
)

// recordedStart is the start of the simulated recordings.
var recordedStart = time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)

// recordedComputer returns a computer that measured for 20 minutes. The route to its first target contains
// two routers, the second of which never responds.
func recordedComputer() testComputer {
	return testComputer{
		start: recordedStart,
		end:   recordedStart.Add(20 * time.Minute),
		targets: []testTarget{
			{
				identifier: "Internet.A",
				host:       "192.0.2.1",
				probeType:  "Traceroute",
				ping:       answersAfter(12).silentIn(minutesAfter(recordedStart, 17, 17.5)),
				routers: []testRouter{
					{address: "192.168.1.1", ping: answersAfter(2)},
					{address: "", ping: answersAfter(9).silentIn(minutesAfter(recordedStart, 0, 20))},
				},
			},
			{identifier: "Internet.B", host: "192.0.2.2", ping: answersAfter(50)},
		},
	}
}

// planOfRecording returns the plan for the last minutes of the recording and the first target.
func planOfRecording(t *testing.T, home string, computer testComputer, minutes int) livePlan {
	t.Helper()
	return planOfTargets(t, home, computer, minutes, computer.targets[0].identifier)
}

func planOfTargets(t *testing.T, home string, computer testComputer, minutes int, targetQueries ...string) livePlan {
	t.Helper()
	invocation := newTestInvocation(home)
	var stderr bytes.Buffer
	invocation.stderr = &stderr
	options := liveOptions{
		targetQueries:     targetQueries,
		configurationPath: invocation.paths.ConfigurationFile.Path,
		lastSpan:          time.Duration(minutes) * time.Minute,
	}
	plan, status := newRecordedPlan(invocation, options, computer.end)
	if status != exitSuccess {
		t.Fatalf("got the status %d and the errors %s", status, stderr.String())
	}
	return plan
}

// showEarlier returns the events and the state that the plan shows before run is called.
func showEarlier(plan livePlan) ([]liveEventLine, liveTargetDocument) {
	measurement := newLiveMeasurement(plan)
	for _, observation := range plan.earlier {
		measurement.observe(observation)
	}
	events := measurement.takeEvents()
	return events, measurement.takeLine(liveLineUpdate, recordedStart).Targets[0]
}

func TestTheRecordedPingsOfTheLastMinutes(t *testing.T) {
	computer := recordedComputer()
	plan := planOfRecording(t, computer.install(t), computer, 5)
	line := newLiveStartLine(plan)
	if line.StartedUnixSeconds != pinglog.UnixSeconds(recordedStart.Add(15*time.Minute)) {
		t.Errorf("got the start %v, want 12:15", line.StartedUnixSeconds)
	}
	routeResolutionSeconds := 5.0
	want := []liveTargetDescription{{
		TargetIdentifier:       "Internet.A",
		Host:                   "192.0.2.1",
		ProbeType:              "Traceroute",
		IntervalSeconds:        1,
		ResolutionSeconds:      1,
		RouteResolutionSeconds: &routeResolutionSeconds,
	}}
	if !reflect.DeepEqual(line.Targets, want) {
		t.Errorf("got the targets %+v, want %+v", line.Targets, want)
	}
	events, target := showEarlier(plan)
	if len(events) > 0 {
		t.Errorf("got the events %+v", events)
	}
	summary := target.Summary
	if len(target.Rows) != 300 || summary.Sent != 300 || summary.Lost != 30 || *summary.MedianMilliseconds != 12 {
		t.Errorf("got %d rows and the summary %+v, want 300 pings with 30 lost ones", len(target.Rows), summary)
	}
	if len(target.Hops) != 2 || len(target.Hops[0].Rows) != 60 || target.Hops[1].Address != nil || target.Hops[1].Summary.Lost != 60 {
		t.Errorf("got the hops %+v, want a router and a silent one with 60 pings each", target.Hops)
	}
	if first := target.Rows[0].EndUnixSeconds; first != pinglog.UnixSeconds(recordedStart.Add(15*time.Minute)) {
		t.Errorf("the first row ends at %v, want 12:15", first)
	}
}

func TestTheRecordedPingsToSeveralTargets(t *testing.T) {
	computer := recordedComputer()
	computer.targets = append(computer.targets,
		testTarget{
			identifier: "Internet.Page",
			host:       "192.0.2.3",
			probeType:  "TCPPing",
			interval:   10 * time.Second,
			ping:       answersAfter(70),
		})
	home := computer.install(t)
	plan := planOfTargets(t, home, computer, 5, "Internet.Page", "a")
	requireContains(t, plan.heading, "Deriba is displaying the pings that the recorder has sent to 2 targets since ")
	descriptions := newLiveStartLine(plan).Targets
	if len(descriptions) != 2 || descriptions[0].IntervalSeconds != 10 || descriptions[1].IntervalSeconds != 1 {
		t.Errorf("got the targets %+v, want the page every 10 s and Internet.A every second", descriptions)
	}
	if descriptions[0].RouteResolutionSeconds != nil || descriptions[1].RouteResolutionSeconds == nil {
		t.Errorf("got the targets %+v, want a route only for Internet.A", descriptions)
	}
	measurement := newLiveMeasurement(plan)
	measurement.receive(probe.SamplingReport{Observations: plan.earlier})
	targets := measurement.takeLine(liveLineUpdate, recordedStart).Targets
	if len(targets) != 2 || targets[0].Summary.Sent != 30 || targets[1].Summary.Sent != 300 {
		t.Errorf("got %+v, want 30 pings to the page and 300 to Internet.A", targets)
	}
}

// The network at the start of the displayed time was logged earlier. After a restart, the recorder logs the
// same network again, which is not a change.
func TestTheRecordedEventsOfTheLastMinutes(t *testing.T) {
	computer := recordedComputer()
	computer.networks = []testNetwork{
		{since: recordedStart, document: homeWiFi()},
		{since: recordedStart.Add(5 * time.Minute), document: noNetwork()},
		{since: recordedStart.Add(6 * time.Minute), document: homeWiFi()},
		{since: recordedStart.Add(18 * time.Minute), document: noNetwork()},
	}
	computer.sleeps = []testPeriod{
		minutesAfter(recordedStart, 2, 3),
		minutesAfter(recordedStart, 11, 16),
	}
	home := computer.install(t)
	later := computer
	later.start = computer.end
	later.end = computer.end.Add(5 * time.Minute)
	later.networks = []testNetwork{{since: later.start, document: noNetwork()}}
	later.sleeps = nil
	later.record(t, dataDirectoryIn(home))
	events, target := showEarlier(planOfRecording(t, home, later, 15))
	var texts []string
	for _, event := range events {
		texts = append(texts, time.Unix(int64(event.UnixSeconds), 0).UTC().Format("15:04 ")+event.Message)
	}
	want := []string{
		"12:16 The computer was asleep for about 5 minutes, unless its clock was set forward.",
		"12:18 The computer lost its connection to the internet over IPv4 through en0 with the gateway 192.168.1.1.",
	}
	if strings.Join(texts, "\n") != strings.Join(want, "\n") {
		t.Errorf("got the events\n%s\nwant\n%s", strings.Join(texts, "\n"), strings.Join(want, "\n"))
	}
	if target.Summary.Sent != (15-6)*60+60 {
		t.Errorf("got %+v, want the pings of 10 minutes", target.Summary)
	}
}

// The recorder begins a new log file every hour. The first line of each file contains the network.
func TestTheRecordedNetworkAroundTheStartOfAFile(t *testing.T) {
	computer := recordedComputer()
	computer.end = recordedStart.Add(80 * time.Minute)
	computer.networks = []testNetwork{
		{since: recordedStart, document: homeWiFi()},
		{since: recordedStart.Add(55 * time.Minute), document: noNetwork()},
		{since: recordedStart.Add(70 * time.Minute), document: homeWiFi()},
	}
	home := computer.install(t)
	const isNowUnconnected = "The computer lost its connection to the internet over IPv4 through en0 with the gateway 192.168.1.1."
	const isNowConnected = "The computer is now connected to the internet over IPv4 through en0 with the gateway 192.168.1.1."
	for minutes, want := range map[int][]string{
		15: {isNowConnected},
		30: {isNowUnconnected, isNowConnected},
	} {
		events, _ := showEarlier(planOfRecording(t, home, computer, minutes))
		if len(events) != len(want) {
			t.Errorf("got the events %+v of the last %d minutes, want %d", events, minutes, len(want))
			continue
		}
		for index, event := range events {
			if !strings.Contains(event.Message, want[index]) {
				t.Errorf("got the event %q of the last %d minutes, want %q", event.Message, minutes, want[index])
			}
		}
	}
}

// Pings to an earlier host of the target are not displayed.
func TestTheRecordedPingsToAnotherHost(t *testing.T) {
	computer := recordedComputer()
	home := computer.install(t)
	later := computer
	later.start = computer.end
	later.end = computer.end.Add(time.Minute)
	later.targets = []testTarget{{identifier: "Internet.A", host: "192.0.2.77", ping: answersAfter(30)}}
	later.record(t, dataDirectoryIn(home))
	writeConfig(t, home, later.configuration())
	_, target := showEarlier(planOfRecording(t, home, later, 10))
	if target.Summary.Sent != 60 || *target.Address != "192.0.2.77" || len(target.Hops) > 0 {
		t.Errorf("got %+v, want the 60 pings to the new host", target)
	}
	writeConfig(t, home, computer.configuration())
	plan := planOfRecording(t, home, later, 10)
	_, target = showEarlier(plan)
	if target.Summary.Sent != 9*60 || *target.Address != "192.0.2.1" {
		t.Errorf("got %+v, want the pings to the earlier host", target)
	}
}

func TestTheNoteAboutTheRecorder(t *testing.T) {
	computer := recordedComputer()
	home := computer.install(t)
	plan := planOfRecording(t, home, computer, 5)
	if got := strings.Join(plan.notes, "\n"); !strings.Contains(got, "the recorder is not running") {
		t.Errorf("got the notes %q without a recorder", got)
	}
	daemon := startFakeDaemon(t)
	pings := &recordedPings{targets: []*recordedTarget{
		{plan: liveTargetPlan{identifier: "Internet.A"}},
		{plan: liveTargetPlan{identifier: "Internet.B"}},
		{plan: liveTargetPlan{identifier: "Internet.C"}, isMeasured: true},
	}}
	invocation := newTestInvocation(home)
	invocation.paths.DaemonSocket.Path = daemon.socket
	if got := strings.Join(pings.notes(invocation), "\n"); !strings.Contains(got, "does not measure Internet.A or Internet.B yet") {
		t.Errorf("got the notes %q for two targets that the recorder does not know", got)
	}
	pings.targets = pings.targets[2:]
	if notes := pings.notes(invocation); len(notes) > 0 {
		t.Errorf("got the notes %q for a target that the recorder measures", notes)
	}
}

func TestLiveFollowsTheRecorder(t *testing.T) {
	computer := recordedComputer()
	computer.end = time.Now().Truncate(time.Minute)
	computer.start = computer.end.Add(-3 * time.Minute)
	home := computer.install(t)
	invocation := newTestInvocation(home)
	output := &synchronizedBuffer{}
	invocation.stdout = output
	options := liveOptions{
		targetQueries:     []string{"a"},
		configurationPath: invocation.paths.ConfigurationFile.Path,
		lastSpan:          10 * time.Minute,
		outputJSON:        true,
	}
	plan, status := newRecordedPlan(invocation, options, time.Now())
	if status != exitSuccess {
		t.Fatalf("got the status %d", status)
	}
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	statuses := make(chan int)
	go func() {
		statuses <- measureLive(ctx, invocation, newLiveOutput(invocation, options, plan), plan)
	}()
	waitForOutput(t, output, `"kind":"update"`)
	later := computer
	later.start = computer.end
	later.end = computer.end.Add(time.Minute)
	later.record(t, dataDirectoryIn(home))
	_, updates := decodeLiveLines(t, output.String())
	if rows := len(updates[0].Targets[0].Rows); rows != 180 {
		t.Errorf("the first update has %d rows, want those of 3 minutes", rows)
	}
	waitForOutput(t, output, `"summary":{"sent":240,`)
	interrupt()
	if status := <-statuses; status != exitSuccess {
		t.Errorf("got the status %d, want %d", status, exitSuccess)
	}
	kinds, _ := decodeLiveLines(t, output.String())
	if got := strings.Join(kinds, " "); !strings.HasPrefix(got, "start update") || !strings.HasSuffix(got, "update end") {
		t.Errorf("got the lines %q", got)
	}
}

func TestLiveReportsATargetThatItCannotShow(t *testing.T) {
	home := recordedComputer().install(t)
	for query, want := range map[string]string{
		"Internet.Z": `unknown target "Internet.Z"`,
		"Internet":   "Internet is a group of targets and does not have measurements of its own",
		"b":          "the target Internet.B appears twice. Remove one of the two --target options",
	} {
		r := runCLI(t, home, "live", "--target", "Internet.B", "--target", query)
		if r.exitCode != exitFailure || !strings.Contains(r.stderr, want) || r.stdout != "" {
			t.Errorf("%s: got %+v, want the problem %q", query, r, want)
		}
	}
}

func TestLiveEndsWhenItCannotReadTheLog(t *testing.T) {
	computer := recordedComputer()
	home := computer.install(t)
	plan := planOfRecording(t, home, computer, 5)
	plan.run = func(context.Context, func(probe.SamplingReport)) error {
		return errors.New("reading the ping log: input/output error")
	}
	invocation := newTestInvocation(home)
	var stdout, stderr bytes.Buffer
	invocation.stdout = &stdout
	invocation.stderr = &stderr
	status := measureLive(context.Background(), invocation, newLiveOutput(invocation, liveOptions{}, plan), plan)
	if status != exitFailure || !strings.HasSuffix(stderr.String(), "deriba: reading the ping log: input/output error\n") {
		t.Errorf("got the status %d and the errors %q", status, stderr.String())
	}
	requireContains(t, stdout.String(), "Deriba is displaying the pings that the recorder has sent to Internet.A (192.0.2.1) since ",
		"Internet.A             300    30    10.0")
	requireContains(t, wordsOf(stdout.String()), routerLossNote)
}
