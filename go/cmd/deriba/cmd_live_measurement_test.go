package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
)

// inventedMoment returns a time relative to the start of the simulated measurement.
func inventedMoment(milliseconds int) time.Time {
	return time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC).Add(time.Duration(milliseconds) * time.Millisecond)
}

// inventedAnswer returns a successful ping to a host (hop 0) or to a router, with the intervals of
// inventedPlan.
func inventedAnswer(
	identifier string,
	hopNumber int,
	sentAfterMilliseconds int,
	address string,
	roundTripTime time.Duration,
) sampler.Ping {
	return sampler.Ping{
		TargetIdentifier: identifier,
		HopNumber:        hopNumber,
		SentAt:           inventedMoment(sentAfterMilliseconds),
		Interval:         inventedInterval(hopNumber),
		Outcome:          sampler.OutcomeAnswered,
		RoundTripTime:    roundTripTime,
		Address:          address,
	}
}

func inventedInterval(hopNumber int) time.Duration {
	if hopNumber == sampler.DirectPing {
		return time.Second
	}
	return liveRouteInterval
}

func inventedFailure(
	identifier string,
	hopNumber int,
	sentAfterMilliseconds int,
	reason sampler.Reason,
	message string,
) sampler.Ping {
	outcome := sampler.OutcomeLost
	switch reason {
	case sampler.ReasonNoAddress:
		outcome = sampler.OutcomeNotSent
	case sampler.ReasonBeyondRoute, sampler.ReasonSlept, sampler.ReasonBlocked:
		outcome = sampler.OutcomeDiscarded
	}
	return sampler.Ping{
		TargetIdentifier: identifier,
		HopNumber:        hopNumber,
		SentAt:           inventedMoment(sentAfterMilliseconds),
		Interval:         inventedInterval(hopNumber),
		Outcome:          outcome,
		Reason:           reason,
		Message:          message,
	}
}

// inventedReport returns a report with these observations. It lists all pings as sent, except those without
// an address.
func inventedReport(observations ...sampler.Observation) probe.SamplingReport {
	report := probe.SamplingReport{Observations: observations}
	for _, observation := range observations {
		ping, isPing := observation.(sampler.Ping)
		if isPing && ping.Outcome != sampler.OutcomeNotSent {
			report.SentPings = append(report.SentPings, probe.SentPing{
				TargetIdentifier: ping.TargetIdentifier,
				HopNumber:        ping.HopNumber,
				SentAt:           ping.SentAt,
			})
		}
	}
	return report
}

// inventedPlan returns a plan for two hosts. The route to the first host contains two routers. The second
// host does not exist.
func inventedPlan(t *testing.T) livePlan {
	t.Helper()
	return planOf(t, liveOptions{
		hosts:          []string{"far.example", "unknown.example"},
		interval:       time.Second,
		measuresRoutes: true,
		probeTypeName:  "ICMP",
	})
}

func planOf(t *testing.T, options liveOptions) livePlan {
	t.Helper()
	plan, problem := newHostPlan(options, inventedMoment(0))
	if problem != nil {
		t.Fatal(problem)
	}
	plan.notes = []string{"a note"}
	return plan
}

// receiveInventedReports adds the first second of the measurement in inventedPlan. The second router does not
// respond, and the last ping is still pending.
func receiveInventedReports(measurement *liveMeasurement) {
	measurement.receive(inventedReport(
		inventedFailure("unknown.example", 0, 0, sampler.ReasonNoAddress, "cannot resolve host"),
		inventedAnswer("far.example", 0, 0, "192.0.2.9", 20*time.Millisecond),
		inventedAnswer("far.example", 1, 0, "10.0.0.1", 2*time.Millisecond),
		inventedFailure("far.example", 2, 10, sampler.ReasonNoAnswer, ""),
		inventedFailure("far.example", 3, 20, sampler.ReasonBeyondRoute, ""),
		inventedFailure("far.example", 4, 30, sampler.ReasonBeyondRoute, ""),
		sampler.RouteLength{
			TargetIdentifier:     "far.example",
			At:                   inventedMoment(1510),
			RouterCount:          2,
			DestinationHopNumber: 3,
		},
	))
	measurement.receive(reportOfSend("far.example", 1000))
}

// reportOfSend returns a report of a ping that was sent but has no result yet.
func reportOfSend(identifier string, sentAfterMilliseconds int) probe.SamplingReport {
	sentPing := probe.SentPing{TargetIdentifier: identifier, SentAt: inventedMoment(sentAfterMilliseconds)}
	return probe.SamplingReport{SentPings: []probe.SentPing{sentPing}}
}

// requireJSONLine compares a line with formatted JSON.
func requireJSONLine(t *testing.T, line string, want string) {
	t.Helper()
	var compactWant bytes.Buffer
	err := json.Compact(&compactWant, []byte(want))
	if err != nil {
		t.Fatal(err)
	}
	if line != compactWant.String() {
		t.Errorf("got the line\n%s\nwant\n%s", line, compactWant.String())
	}
}

func TestLiveJSONLines(t *testing.T) {
	var stdout, stderr bytes.Buffer
	output := liveJSONOutput{invocation: &invocation{stdout: &stdout, stderr: &stderr}}
	plan := inventedPlan(t)
	output.start(newLiveStartLine(plan))
	measurement := newLiveMeasurement(plan)
	receiveInventedReports(measurement)
	output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, inventedMoment(1600)))
	measurement.receive(inventedReport(sampler.Pause{StartedAt: inventedMoment(2000), EndedAt: inventedMoment(7_202_000)}))
	output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, inventedMoment(7_202_500)))
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 4 || stderr.Len() > 0 {
		t.Fatalf("got %d lines and the errors %q, want 4 lines:\n%s", len(lines), stderr.String(), stdout.String())
	}
	requireJSONLine(t, lines[0], `{
		"kind": "start", "started_unix_seconds": 1797969600, "notes": ["a note"],
		"targets": [
			{
				"target_identifier": "far.example", "host": "far.example", "probe_type": "ICMP",
				"interval_seconds": 1, "resolution_seconds": 1, "route_resolution_seconds": 5
			},
			{
				"target_identifier": "unknown.example", "host": "unknown.example", "probe_type": "ICMP",
				"interval_seconds": 1, "resolution_seconds": 1, "route_resolution_seconds": 5
			}
		]
	}`)
	requireJSONLine(t, lines[1], updateAfterTheFirstSecond)
	requireJSONLine(t, lines[2], `{
		"kind": "event", "unix_seconds": 1797976802, "start_unix_seconds": 1797969602, "event_kind": "computer_woke",
		"message": "The computer was asleep for about 2 hours, unless its clock was set forward."
	}`)
	// The previous update already contained the rows.
	requireContains(t, lines[3], `"kind":"update","unix_seconds":1797976802.5`, `"message":null,"rows":[]`)
}

// updateAfterTheFirstSecond is the expected update after receiveInventedReports.
const updateAfterTheFirstSecond = `{
	"kind": "update",
	"unix_seconds": 1797969601.6,
	"targets": [
		{
			"target_identifier": "far.example", "address": "192.0.2.9", "message": null,
			"rows": [{
				"end_unix_seconds": 1797969600, "end_time_iso8601": "2026-12-22T20:00:00Z", "address": "192.0.2.9",
				"sent": 1, "lost": 0, "not_sent": 0, "measured_seconds": 1, "loss_percent": 0, "reason": null,
				"median_milliseconds": 20, "jitter_milliseconds": null,
				"fastest_milliseconds": 20, "slowest_milliseconds": 20, "distribution_milliseconds": [20]
			}],
			"summary": {
				"sent": 2, "lost": 0, "not_sent": 0, "waiting": 1, "loss_percent": 0, "last_milliseconds": 20,
				"median_milliseconds": 20, "fastest_milliseconds": 20, "slowest_milliseconds": 20,
				"jitter_milliseconds": null
			},
			"hops": [
				{
					"hop_number": 1, "address": "10.0.0.1",
					"rows": [{
						"end_unix_seconds": 1797969600, "end_time_iso8601": "2026-12-22T20:00:00Z", "address": "10.0.0.1",
						"sent": 1, "lost": 0, "not_sent": 0, "measured_seconds": 5, "loss_percent": 0, "reason": null,
						"median_milliseconds": 2, "jitter_milliseconds": null,
						"fastest_milliseconds": 2, "slowest_milliseconds": 2, "distribution_milliseconds": [2]
					}],
					"summary": {
						"sent": 1, "lost": 0, "not_sent": 0, "waiting": 0, "loss_percent": 0, "last_milliseconds": 2,
						"median_milliseconds": 2, "fastest_milliseconds": 2, "slowest_milliseconds": 2,
						"jitter_milliseconds": null
					}
				},
				{
					"hop_number": 2, "address": null,
					"rows": [{
						"end_unix_seconds": 1797969600.01, "end_time_iso8601": "2026-12-22T20:00:00Z", "address": null,
						"sent": 1, "lost": 1, "not_sent": 0, "measured_seconds": 5, "loss_percent": 100, "reason": "no_answer",
						"median_milliseconds": null, "jitter_milliseconds": null,
						"fastest_milliseconds": null, "slowest_milliseconds": null, "distribution_milliseconds": []
					}],
					"summary": {
						"sent": 1, "lost": 1, "not_sent": 0, "waiting": 0, "loss_percent": 100, "last_milliseconds": null,
						"median_milliseconds": null, "fastest_milliseconds": null, "slowest_milliseconds": null,
						"jitter_milliseconds": null
					}
				}
			]
		},
		{
			"target_identifier": "unknown.example", "address": null, "message": "cannot resolve host",
			"rows": [{
				"end_unix_seconds": 1797969600, "end_time_iso8601": "2026-12-22T20:00:00Z", "address": null,
				"sent": 0, "lost": 0, "not_sent": 1, "measured_seconds": 1, "loss_percent": 100, "reason": "no_address",
				"median_milliseconds": null, "jitter_milliseconds": null,
				"fastest_milliseconds": null, "slowest_milliseconds": null, "distribution_milliseconds": []
			}],
			"summary": {
				"sent": 0, "lost": 0, "not_sent": 1, "waiting": 0, "loss_percent": 100, "last_milliseconds": null,
				"median_milliseconds": null, "fastest_milliseconds": null, "slowest_milliseconds": null,
				"jitter_milliseconds": null
			},
			"hops": []
		}
	]
}`

// The lines must match the examples in wiki/json.md.
func TestDocumentedLiveLines(t *testing.T) {
	start, err := json.Marshal(newLiveStartLine(inventedPlan(t)))
	if err != nil {
		t.Fatal(err)
	}
	event, err := json.Marshal(liveEventLine{Kind: liveLineEvent, EventKind: liveEventComputerWoke})
	if err != nil {
		t.Fatal(err)
	}
	for exampleIndex, line := range []string{string(start), updateAfterTheFirstSecond, string(event)} {
		requireDocumentedForm(t, line, "json.md", "`deriba live`", exampleIndex)
	}
}

func TestLiveRouteThatChanges(t *testing.T) {
	measurement := newLiveMeasurement(inventedPlan(t))
	steps := []struct {
		observations []sampler.Observation
		wantHops     int
		wantRows     int // the number of rows of the last hop
	}{
		// The search for the end of the route found one router. The hops beyond it do not exist.
		{[]sampler.Observation{
			inventedAnswer("far.example", 1, 0, "10.0.0.1", time.Millisecond),
			inventedFailure("far.example", 2, 10, sampler.ReasonBeyondRoute, ""),
			inventedFailure("far.example", 3, 20, sampler.ReasonBeyondRoute, ""),
		}, 1, 1},
		{[]sampler.Observation{
			sampler.RouteLength{TargetIdentifier: "far.example", RouterCount: 1, DestinationHopNumber: 2},
		}, 1, 0},
		// The route has become longer. The new hops have no rows for the time before. The last router does not
		// respond.
		{[]sampler.Observation{
			inventedAnswer("far.example", 1, 5000, "10.0.0.1", time.Millisecond),
			inventedFailure("far.example", 2, 5000, sampler.ReasonNoAnswer, ""),
			inventedAnswer("far.example", 3, 5010, "10.0.3.1", time.Millisecond),
			inventedFailure("far.example", 4, 5020, sampler.ReasonNoAnswer, ""),
		}, 4, 1},
		{[]sampler.Observation{
			sampler.RouteLength{TargetIdentifier: "far.example", RouterCount: 0, DestinationHopNumber: 1},
		}, 0, 0},
	}
	for stepIndex, step := range steps {
		measurement.receive(inventedReport(step.observations...))
		hops := measurement.takeLine(liveLineUpdate, inventedMoment(0)).Targets[0].Hops
		if len(hops) != step.wantHops {
			t.Fatalf("step %d: got the hops %+v, want %d", stepIndex, hops, step.wantHops)
		}
		if len(hops) > 0 && len(hops[len(hops)-1].Rows) != step.wantRows {
			t.Errorf("step %d: the last hop is %+v, want %d rows", stepIndex, hops[len(hops)-1], step.wantRows)
		}
	}
}

func TestLiveEvents(t *testing.T) {
	measurement := newLiveMeasurement(inventedPlan(t))
	home := sampler.Network{IPv4: "IPv4 through en0"}
	office := sampler.Network{IPv4: "IPv4 through en5"}
	measurement.receive(inventedReport(
		sampler.NetworkChange{At: inventedMoment(0), Network: home},
		sampler.Pause{StartedAt: inventedMoment(1000), EndedAt: inventedMoment(13_400)},
		sampler.NetworkChange{At: inventedMoment(14_000), Network: sampler.Network{}},
		sampler.NetworkChange{At: inventedMoment(18_000), Network: home},
		sampler.NetworkChange{At: inventedMoment(19_000), Network: office},
		sampler.ClockSetBack{From: inventedMoment(20_000), To: inventedMoment(-3_600_000)},
		sampler.Pause{StartedAt: inventedMoment(-3_599_000), EndedAt: inventedMoment(-3_539_000), Cause: sampler.PausedByStop},
	))
	want := []liveEventLine{
		{"event", 1797969613.4, 1797969601, "computer_woke",
			"The computer was asleep for about 12 seconds, unless its clock was set forward."},
		{"event", 1797969614, 1797969614, "network_changed",
			"The computer lost its connection to the internet over IPv4 through en0."},
		{"event", 1797969618, 1797969618, "network_changed",
			"The computer is now connected to the internet over IPv4 through en0. " +
				"The round-trip times in different networks are not comparable."},
		{"event", 1797969619, 1797969619, "network_changed",
			"The computer was previously connected to the internet over IPv4 through en0 and is now connected over IPv4 through en5. " +
				"The round-trip times before and after the change are not comparable."},
		{"event", 1797966000, 1797966000, "clock_set_back", "The clock of the computer was set back by about 1 hour."},
		{"event", 1797966061, 1797966001, "retro_continued",
			"Deriba could not send any pings for about 1 minute, because the program was suspended while the computer was awake."},
	}
	if events := measurement.takeEvents(); !slices.Equal(events, want) {
		t.Errorf("got the events %+v, want %+v", events, want)
	}
	if events := measurement.takeEvents(); len(events) > 0 {
		t.Errorf("got the events %+v again", events)
	}
}

// After the clock was set back, later pings have earlier timestamps.
func TestLiveSummaryAfterTheClockWasSetBack(t *testing.T) {
	measurement := newLiveMeasurement(inventedPlan(t))
	measurement.receive(inventedReport(
		inventedAnswer("far.example", 0, 0, "192.0.2.9", 20*time.Millisecond),
		inventedAnswer("far.example", 1, 0, "10.0.0.1", 2*time.Millisecond),
		sampler.ClockSetBack{From: inventedMoment(500), To: inventedMoment(-3_599_500)},
		inventedAnswer("far.example", 0, -3_599_000, "192.0.2.9", 30*time.Millisecond),
		inventedAnswer("far.example", 1, -3_595_000, "10.0.0.1", 3*time.Millisecond),
	))
	target := measurement.takeLine(liveLineUpdate, inventedMoment(-3_594_500)).Targets[0]
	if last, lastOfHop := *target.Summary.LastMilliseconds, *target.Hops[0].Summary.LastMilliseconds; last != 30 || lastOfHop != 3 {
		t.Errorf("the last times are %v and %v ms, want 30 and 3 ms", last, lastOfHop)
	}
}

// The sampler can end a ping without a result. CompleteUntil then shows that no result will follow.
func TestLivePingWithoutAResult(t *testing.T) {
	measurement := newLiveMeasurement(inventedPlan(t))
	measurement.receive(reportOfSend("far.example", 0))
	if waiting := measurement.takeLine(liveLineUpdate, inventedMoment(500)).Targets[0].Summary.Waiting; waiting != 1 {
		t.Errorf("got %d waiting pings, want 1", waiting)
	}
	measurement.receive(probe.SamplingReport{CompleteUntil: inventedMoment(1000)})
	target := measurement.takeLine(liveLineUpdate, inventedMoment(1500)).Targets[0]
	if target.Summary.Waiting != 0 || target.Summary.Sent != 0 || len(target.Rows) != 1 || target.Rows[0].LossPercent != nil {
		t.Errorf("got %+v, want a row without values and a summary without the ping", target)
	}
}
