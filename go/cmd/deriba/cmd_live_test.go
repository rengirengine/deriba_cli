package main

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/paths"
)

func TestLiveOptionProblems(t *testing.T) {
	tenHosts := strings.Fields("a b c d e f g h i j")
	for _, testCase := range []struct {
		arguments []string
		want      string // empty if the options are valid
	}{
		{nil, "live requires at least one HOST"},
		{[]string{"a", ""}, "HOST must not be empty"},
		{[]string{"a", "b", "a"}, "the host a appears twice. Remove one of the two"},
		{[]string{"--count", "0", "a"}, "deriba: 0 is not a valid value for --count. Use at least 1 ping per host"},
		{[]string{"--count", "-3", "a"}, "deriba: -3 is not a valid value for --count. Use at least 1 ping per host"},
		{[]string{"--interval", "0.09", "a"}, "0.09 is not a valid value for --interval. Use a number of seconds from 0.1 to 60"},
		{[]string{"--interval", "61", "a"}, "61 is not a valid value for --interval. Use a number of seconds from 0.1 to 60"},
		{[]string{"--interval", "nan", "a"}, "NaN is not a valid value for --interval. Use a number of seconds from 0.1 to 60"},
		{append([]string{"--interval", "0.1"}, tenHosts...), ""},
		{append([]string{"--interval", "0.1", "k"}, tenHosts...), "the interval of 0.1 s is too short for more than 10 hosts. Use --interval 0.2 or a longer interval"},
		{append([]string{"--interval", "0.2", "k"}, tenHosts...), ""},
		{[]string{"--probe", "smtp", "a"}, `unknown probe type "smtp"`},
		{[]string{"--route", "--probe", "curl", "a"}, "the probe type Curl cannot measure the routers along the path. " +
			"Remove --route or use the probe type ICMP, ICMPv6, Traceroute or Traceroute6"},
		{[]string{"--route", "--probe", "icmpv6", "a"}, ""},
		{[]string{"--set", "port", "a"}, `"port" is not a valid value for --set. Use the form NAME=VALUE`},
		{[]string{"--set", "prot=443", "--probe", "tcpping", "a"}, "prot"},
		{[]string{"--timeout", "soon", "a"}, "timeout"},
		{[]string{"--last", "5m", "a"}, "--last applies only to the pings of the recorder. Add --target TARGET or remove --last"},
		{[]string{"--config", "file", "a"}, "--config applies only to the pings of the recorder. Add --target TARGET or remove --config"},
	} {
		options, problem := parseLiveOptions(newTestInvocation(t.TempDir()), testCase.arguments)
		if problem == nil {
			_, problem = newHostPlan(options, inventedMoment(0))
		}
		switch {
		case testCase.want == "" && problem != nil:
			t.Errorf("%v: got the problem %q", testCase.arguments, problem.firstLine)
		case testCase.want != "" && (problem == nil || !strings.Contains(problem.firstLine, testCase.want)):
			t.Errorf("%v: got the problem %v, want %q", testCase.arguments, problem, testCase.want)
		}
	}
	r := runCLI(t, t.TempDir(), "live")
	if r.exitCode != exitUsage || r.stdout != "" {
		t.Errorf("got the status %d and the output %q, want %d and nothing", r.exitCode, r.stdout, exitUsage)
	}
}

func TestLiveOptionProblemsWithATarget(t *testing.T) {
	for _, testCase := range []struct {
		arguments []string
		want      string // empty if the options are valid
	}{
		{nil, ""},
		{[]string{"--last", "1h", "--config", "file", "--json"}, ""},
		{[]string{"--last", "61m"}, "--last 61m is longer than 1 hour, the maximum for deriba live"},
		{[]string{"--last", "soon"}, "soon"},
		{[]string{"a"}, `Remove --target or "a"`},
		{[]string{"--interval", "2"}, "--interval does not have an effect on the pings of the recorder. Remove --interval or --target"},
		{[]string{"--count", "2"}, "--count does not have an effect"},
		{[]string{"--set", "port=443"}, "--set does not have an effect"},
	} {
		_, problem := parseLiveOptions(newTestInvocation(t.TempDir()), append([]string{"--target", "Internet.A"}, testCase.arguments...))
		switch {
		case testCase.want == "" && problem != nil:
			t.Errorf("%v: got the problem %q", testCase.arguments, problem.firstLine)
		case testCase.want != "" && (problem == nil || !strings.Contains(problem.firstLine, testCase.want)):
			t.Errorf("%v: got the problem %v, want %q", testCase.arguments, problem, testCase.want)
		}
	}
}

// newTestInvocation returns an invocation that discards its output.
func newTestInvocation(home string) *invocation {
	environment := func(string) string { return "" }
	return &invocation{
		environment: environment,
		stdout:      io.Discard,
		stderr:      io.Discard,
		paths:       paths.Resolve(environment, home, ""),
	}
}

func TestLiveRouteTiming(t *testing.T) {
	for _, testCase := range []struct {
		options      liveOptions
		wantInterval time.Duration
		wantTurn     time.Duration
	}{
		{liveOptions{hosts: make([]string, 3), interval: time.Second}, 0, 0},
		{liveOptions{hosts: make([]string, 3), interval: time.Second, measuresRoutes: true}, 5 * time.Second, time.Second},
		{liveOptions{hosts: make([]string, 3), interval: time.Minute, measuresRoutes: true}, time.Minute, time.Second},
		// All routes share the first router, which receives one ping per second.
		{liveOptions{hosts: make([]string, 9), interval: time.Second, measuresRoutes: true}, 9 * time.Second, time.Second},
		{liveOptions{hosts: make([]string, 4), interval: time.Second, measuresRoutes: true, pingCount: 5}, time.Second, time.Second / 4},
	} {
		interval, turn := testCase.options.routeTiming()
		if interval != testCase.wantInterval || turn != testCase.wantTurn {
			t.Errorf("%+v: got the interval %v and the turn %v, want %v and %v",
				testCase.options, interval, turn, testCase.wantInterval, testCase.wantTurn)
		}
	}
}

// Scripts use the exit status to detect unreachable hosts, as with `deriba ping`.
func TestLiveExitStatus(t *testing.T) {
	for _, testCase := range []struct {
		summaries []liveSummaryDocument
		want      int
	}{
		{[]liveSummaryDocument{{Sent: 5, Lost: 4, NotSent: 1}, {Sent: 5}}, exitSuccess},
		{[]liveSummaryDocument{{Sent: 5}, {Sent: 5, Lost: 5}}, exitFailure},
		{[]liveSummaryDocument{{Sent: 0, NotSent: 5}}, exitFailure},
	} {
		var line liveUpdateLine
		for _, summary := range testCase.summaries {
			line.Targets = append(line.Targets, liveTargetDocument{Summary: summary})
		}
		if status := liveExitStatus(line); status != testCase.want {
			t.Errorf("%+v: got the status %d, want %d", testCase.summaries, status, testCase.want)
		}
	}
}

// decodeLiveLines returns the kinds of all lines and the decoded lines about the state of the measurement.
func decodeLiveLines(t *testing.T, output string) ([]string, []liveUpdateLine) {
	t.Helper()
	var kinds []string
	var updates []liveUpdateLine
	for text := range strings.Lines(output) {
		var line liveUpdateLine
		err := json.Unmarshal([]byte(text), &line)
		if err != nil {
			t.Fatalf("%v in the line %s", err, text)
		}
		kinds = append(kinds, string(line.Kind))
		if line.Kind == liveLineUpdate || line.Kind == liveLineEnd {
			updates = append(updates, line)
		}
	}
	return kinds, updates
}

func TestLiveJSONWithTCPPing(t *testing.T) {
	port := localTCPListener(t)
	r := runCLI(t, t.TempDir(), "live", "--probe", "tcpping", "--set", "port="+strconv.Itoa(port),
		"--count", "4", "--interval", "0.25", "--json", "127.0.0.1")
	requireSuccess(t, r)
	kinds, updates := decodeLiveLines(t, r.stdout)
	if got := strings.Join(kinds, " "); !strings.HasPrefix(got, "start update") || !strings.HasSuffix(got, "update end") {
		t.Fatalf("got the lines %q, want updates between the start and the end", got)
	}
	answerCount := 0
	for _, update := range updates {
		for _, row := range update.Targets[0].Rows {
			answerCount += len(row.DistributionMilliseconds)
			if *row.LossPercent != 0 {
				t.Errorf("the row %+v contains lost pings", row)
			}
		}
	}
	summary := updates[len(updates)-1].Targets[0].Summary
	hasTimes := summary.LastMilliseconds != nil && summary.MedianMilliseconds != nil && summary.JitterMilliseconds != nil
	if answerCount != 4 || summary.Sent != 4 || summary.Lost != 0 || summary.Waiting != 0 || !hasTimes {
		t.Errorf("got %d answers in the rows and the summary %+v, want 4 answers", answerCount, summary)
	}
}

func TestLiveWithRouteOnLoopback(t *testing.T) {
	skipWithoutRouterReplies(t)
	r := runCLI(t, t.TempDir(), "live", "--route", "--count", "3", "--interval", "0.1", "--set", "ipversion=4",
		"127.0.0.1", "::1")
	// One of the hosts does not have an IPv4 address.
	if r.exitCode != exitFailure || r.stderr != "" {
		t.Errorf("got the status %d and the errors %q, want %d and nothing", r.exitCode, r.stderr, exitFailure)
	}
	requireContains(t, r.stdout,
		"127.0.0.1      3     0     0.0",
		"::1            3     3   100.0  ::1 is not an IPv4 address, which this probe requires")
	requireContains(t, wordsOf(r.stdout),
		"Deriba is measuring 2 hosts with the probe ICMP at intervals of 0.1 s and the routers along the path at intervals of 0.1 s. "+
			"The measurement ends after 3 pings per host.",
		routerLossNote)
}

func TestInterruptedLiveMeasurement(t *testing.T) {
	port := localTCPListener(t)
	arguments := []string{"--probe", "tcpping", "--set", "port=" + strconv.Itoa(port), "--interval", "0.1", "--json", "127.0.0.1"}
	liveInvocation := newTestInvocation(t.TempDir())
	options, problem := parseLiveOptions(liveInvocation, arguments)
	if problem != nil {
		t.Fatal(problem)
	}
	plan, problem := newHostPlan(options, time.Now())
	if problem != nil {
		t.Fatal(problem)
	}
	output := &synchronizedBuffer{}
	liveInvocation.stdout = output
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	statuses := make(chan int)
	go func() {
		statuses <- measureLive(ctx, liveInvocation, newLiveOutput(liveInvocation, options, plan), plan)
	}()
	waitForOutput(t, output, `"kind":"update"`)
	interrupt()
	if status := <-statuses; status != exitSuccess {
		t.Errorf("got the status %d, want %d", status, exitSuccess)
	}
	_, updates := decodeLiveLines(t, output.String())
	last := updates[len(updates)-1]
	if last.Kind != liveLineEnd || last.Targets[0].Summary.Sent == 0 || last.Targets[0].Summary.Waiting != 0 {
		t.Errorf("got %+v at the end, want a summary without waiting pings", last)
	}
}
