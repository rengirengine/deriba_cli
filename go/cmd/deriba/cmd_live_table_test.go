package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"deriba/internal/sampler"
)

func TestLiveTable(t *testing.T) {
	var stdout, stderr bytes.Buffer
	plan := inventedPlan(t)
	output := &liveTableOutput{invocation: &invocation{stdout: &stdout, stderr: &stderr}, plan: plan}
	output.start(newLiveStartLine(plan))
	measurement := newLiveMeasurement(plan)
	receiveInventedReports(measurement)
	measurement.receive(inventedReport(sampler.Pause{StartedAt: inventedMoment(2000), EndedAt: inventedMoment(62_000)}))
	output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, inventedMoment(62_500)))
	output.end(measurement.takeLine(liveLineEnd, inventedMoment(62_500)))
	want := `Deriba is measuring 2 hosts with the probe ICMP at intervals of 1 s and the routers along the path
at intervals of 5 s. Press Ctrl-C to end the measurement.

host                 pings  lost  loss %    last  median  fastest  slowest  jitter
far.example              2     0     0.0    20.0    20.0     20.0     20.0       -
   1  10.0.0.1           1     0     0.0    2.00    2.00     2.00     2.00       -
   2  (no response)      1     1   100.0       -       -        -        -       -
unknown.example          1     1   100.0  cannot resolve host

The round-trip times are in milliseconds, as is the jitter, the mean difference between two
consecutive round-trip times.
Many routers do not reply to all pings, although they forward your packets. Lost pings at a router
indicate a problem only if the routers behind it or the host also lose pings.
`
	if stdout.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", stdout.String(), want)
	}
	wantNotices := "deriba: note: a note\n" + inventedMoment(62_000).Local().Format("15:04:05") +
		"  The computer was asleep for about 1 minute, unless its clock was set forward.\n"
	if stderr.String() != wantNotices {
		t.Errorf("got the notices:\n%s\nwant:\n%s", stderr.String(), wantNotices)
	}
}

// If a host has responded, the message follows its round-trip times. Pings that the firewall blocked are not
// counted.
func TestLiveTableWithMessages(t *testing.T) {
	options := liveOptions{hosts: []string{"a", "b"}, interval: time.Second, probeTypeName: "ICMP"}
	measurement := newLiveMeasurement(planOf(t, options))
	measurement.receive(inventedReport(
		inventedAnswer("a", 0, 0, "192.0.2.1", 8*time.Millisecond),
		inventedAnswer("a", 0, 1000, "192.0.2.1", 12*time.Millisecond),
		inventedFailure("a", 0, 2000, sampler.ReasonFailed, "connection reset\n by peer"),
		inventedFailure("b", 0, 0, sampler.ReasonBlocked, "the firewall refuses it"),
	))
	want := []string{
		"host  pings  lost  loss %    last  median  fastest  slowest  jitter",
		"a         3     1    33.3       -    12.0     8.00     12.0    4.00  connection reset  by peer",
		"b         0     0       -  the firewall refuses it",
	}
	lines := liveTableLines(measurement.takeLine(liveLineEnd, inventedMoment(3000)))
	if got := strings.Join(lines, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// The JSON document rounds the percentage to three decimals. One lost ping out of 500,000 is thus reported as
// 0.
func TestTheLossInATableDependsOnTheNumberOfLostPings(t *testing.T) {
	zero, hundred := 0.0, 100.0
	for want, summary := range map[string]liveSummaryDocument{
		"0.0":   {Sent: 500_000, LossPercent: &zero},
		"<0.1":  {Sent: 500_000, Lost: 1, LossPercent: &zero},
		">99.9": {Sent: 1, NotSent: 500_000, LossPercent: &hundred},
		"100.0": {NotSent: 500_000, LossPercent: &hundred},
		"-":     {},
	} {
		// A pending ping is neither lost nor answered.
		summary.Sent++
		summary.Waiting++
		if got := liveSummaryCells(summary)[2]; got != want {
			t.Errorf("the loss of %+v is %q, want %q", summary, got, want)
		}
	}
}

// Until the measurement ends, the lines are truncated to one column less than the width of the window. The
// events remain above the table.
func TestLiveTableInATerminal(t *testing.T) {
	terminal := newEmulatedTerminal(windowSize{lines: 20, columns: 60})
	plan := planOf(t, liveOptions{
		hosts:         []string{"far.example", "unknown.example"},
		interval:      time.Second,
		probeTypeName: "ICMP",
	})
	plan.notes = nil
	output := &liveTableOutput{
		invocation: &invocation{stdout: terminal, stderr: terminal},
		plan:       plan,
		screen:     terminal.screen(),
	}
	output.start(newLiveStartLine(plan))
	measurement := newLiveMeasurement(plan)
	measurement.receive(inventedReport(
		inventedAnswer("far.example", 0, 0, "192.0.2.9", 20*time.Millisecond),
		inventedFailure("unknown.example", 0, 0, sampler.ReasonNoAddress, "cannot resolve host"),
	))
	output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, inventedMoment(500)))
	heading := "Deriba is measuring 2 hosts with the probe ICMP at intervals\n of 1 s. Press Ctrl-C to end the\nmeasurement.\n\n"
	terminal.requireText(t, heading+
		"host             pings  lost  loss %    last  median  faste\n"+
		"far.example          1     0     0.0    20.0    20.0     20\n"+
		"unknown.example      1     1   100.0  cannot resolve host")
	measurement.receive(inventedReport(
		inventedAnswer("far.example", 0, 1000, "192.0.2.9", 10*time.Millisecond),
		sampler.ClockSetBack{From: inventedMoment(1200), To: inventedMoment(1100)},
	))
	output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, inventedMoment(1500)))
	heading += inventedMoment(1100).Local().Format("15:04:05") + "  The clock of the computer was set back by about 1\nsecond.\n"
	terminal.requireText(t, heading+
		"host             pings  lost  loss %    last  median  faste\n"+
		"far.example          2     0     0.0    10.0    20.0     10\n"+
		"unknown.example      1     1   100.0  cannot resolve host")
	output.end(measurement.takeLine(liveLineEnd, inventedMoment(2000)))
	terminal.requireText(t, heading+
		"host             pings  lost  loss %    last  median  fastes\nt  slowest  jitter\n"+
		"far.example          2     0     0.0    10.0    20.0     10.\n0     20.0    10.0\n"+
		"unknown.example      1     1   100.0  cannot resolve host\n\n"+
		"The round-trip times are in milliseconds, as is the jitter,\nthe mean difference between two\nconsecutive round-trip times.")
}
