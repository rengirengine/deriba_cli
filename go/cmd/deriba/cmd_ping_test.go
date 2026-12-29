package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// pingsTo returns pings to the address, one per second. Each word is either the round-trip time in
// milliseconds or the outcome of a ping without a response, as in "20 lost 30".
func pingsTo(t *testing.T, address string, words string) []sampler.Ping {
	t.Helper()
	reasons := map[sampler.Outcome]sampler.Reason{
		sampler.OutcomeLost:      sampler.ReasonNoAnswer,
		sampler.OutcomeNotSent:   sampler.ReasonNoRoute,
		sampler.OutcomeDiscarded: sampler.ReasonStopped,
	}
	var pings []sampler.Ping
	for index, word := range strings.Fields(words) {
		ping := sampler.Ping{
			SentAt:   time.Unix(int64(1797780000+index), 0),
			Interval: time.Second,
			Address:  address,
			Outcome:  sampler.OutcomeAnswered,
		}
		reason, isOutcome := reasons[sampler.Outcome(word)]
		if isOutcome {
			ping.Outcome = sampler.Outcome(word)
			ping.Reason = reason
		} else {
			milliseconds, err := strconv.Atoi(word)
			if err != nil {
				t.Fatal(err)
			}
			ping.RoundTripTime = time.Duration(milliseconds) * time.Millisecond
		}
		pings = append(pings, ping)
	}
	return pings
}

// pingRowOf returns the cells in the row of a host, with the column titles as keys. The columns must be
// separated by at least two spaces, except within the last one.
func pingRowOf(t *testing.T, output string, host string) map[string]string {
	t.Helper()
	var titles []string
	for line := range strings.SplitSeq(output, "\n") {
		cells := regexp.MustCompile(`\s{2,}`).Split(strings.TrimSpace(line), -1)
		if cells[0] == "host" {
			titles = cells
		}
		if cells[0] != host || titles == nil {
			continue
		}
		row := map[string]string{}
		for index, cell := range cells {
			row[titles[index]] = cell
		}
		return row
	}
	t.Fatalf("no row about %s:\n%s", host, output)
	return nil
}

func TestPingWithTCPPing(t *testing.T) {
	port := localTCPListener(t)
	r := runCLI(t, t.TempDir(), "ping", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port), "--count", "3", "--interval", "0.01", "127.0.0.1")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba is measuring 1 host with the probe TCPPing, sending 3 pings per host at intervals of 0.01 s.")
	row := pingRowOf(t, r.stdout, "127.0.0.1")
	if row["address"] != "127.0.0.1" || row["lost"] != "0/3" {
		t.Errorf("got the row %v, want 3 answered pings to 127.0.0.1", row)
	}
	// Round-trip times on the local computer are below 1 ms. textfmt.Milliseconds formats them with three
	// decimals. With one decimal, they would appear as 0.0.
	for _, title := range []string{"fastest", "median", "average", "slowest", "jitter"} {
		value, err := strconv.ParseFloat(row[title], 64)
		if err != nil || row[title] != textfmt.Milliseconds(value) {
			t.Errorf("the cell %q of the column %q is not a time as in the other tables", row[title], title)
		}
	}
}

func TestTheStatisticsOfPing(t *testing.T) {
	for _, testCase := range []struct {
		name           string
		pings          string
		want           string
		wantExitStatus int
	}{
		{"answers", "30 10 20 40", "0/4 10.0 30.0 25.0 40.0 16.7 30.0 10.0 20.0 40.0", exitSuccess},
		{"one answer", "lost lost lost lost 20", "4/5 20.0 20.0 20.0 20.0 - - - - - 20.0", exitSuccess},
		{"no answer", "lost lost", "2/2 - - - - - - -", exitFailure},
		// Pings that could not be sent are displayed as lost.
		{"pings that could not leave", "10 not_sent lost", "2/3 10.0 10.0 10.0 10.0 - 10.0 - -", exitSuccess},
		{"no ping could leave", "not_sent", "1/1 - - - - - -", exitFailure},
		{"an interrupted measurement", "10 lost 30 discarded", "1/3 10.0 30.0 20.0 30.0 20.0 10.0 - 30.0", exitSuccess},
		{"an interruption before the first ping", "", "0/0 - - - - - ", exitFailure},
	} {
		measurement := probe.Measurement{Targets: []probe.TargetMeasurement{{Pings: pingsTo(t, "192.0.2.1", testCase.pings)}}}
		results := newPingResults([]string{"host.example"}, measurement)
		if cells := strings.Join(pingStatisticsCells(results[0].pingStatistics), " "); cells != testCase.want {
			t.Errorf("%s: got the cells %q, want %q", testCase.name, cells, testCase.want)
		}
		if status := pingExitStatus(results); status != testCase.wantExitStatus {
			t.Errorf("%s: got the exit status %d, want %d", testCase.name, status, testCase.wantExitStatus)
		}
	}
}

func TestPingJSON(t *testing.T) {
	port := localTCPListener(t)
	r := runCLI(t, t.TempDir(), "ping", "--json", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port),
		"--count", "4", "--interval", "0.01", "127.0.0.1", "no-such-host.invalid")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d for a host that did not respond\n%s", r.exitCode, exitFailure, r.stderr)
	}
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba ping`", 0)
	var document pingDocument
	decodeDocument(t, r, &document)
	reachable, unknown := document.Targets[0], document.Targets[1]
	if reachable.Sent != 4 || reachable.Lost != 0 || *reachable.Address != "127.0.0.1" || len(reachable.RoundTripTimesMilliseconds) != 4 {
		t.Errorf("got %+v, want 4 answered pings to 127.0.0.1", reachable)
	}
	if unknown.Sent != 0 || unknown.NotSent != 4 || *unknown.LossPercent != 100 || unknown.Address != nil || !strings.Contains(*unknown.Message, "cannot find the IP address of") {
		t.Errorf("got %+v, want 4 pings that could not leave without an address", unknown)
	}
	// Nothing was measured without an address, but the list of notes must be empty instead of null.
	r = runCLI(t, t.TempDir(), "ping", "--json", "--count", "1", "no-such-host.invalid")
	requireContains(t, r.stdout, `"notes": []`)
}

// A host that is specified twice becomes two targets with separate rows.
func TestPingMeasuresARepeatedHostTwice(t *testing.T) {
	port := localTCPListener(t)
	result := runCLI(t, t.TempDir(), "ping", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port), "--count", "1", "127.0.0.1", "127.0.0.1")
	requireSuccess(t, result)
	if rowCount := strings.Count(result.stdout, "\n127.0.0.1  127.0.0.1"); rowCount != 2 {
		t.Errorf("%d rows, want 2:\n%s", rowCount, result.stdout)
	}
}

func TestTheOptionsOfPing(t *testing.T) {
	for _, testCase := range []struct {
		arguments []string
		want      string // the start of the problem, or empty
	}{
		{[]string{"--count", "1000", "a"}, ""},
		{[]string{"--count", "1001", "a"}, "deriba: 1001 is not a valid value for --count. Use a number of pings from 1 to 1000"},
		{[]string{"--count", "0", "a"}, "deriba: 0 is not a valid value for --count. Use a number of pings from 1 to 1000"},
		{[]string{"--interval", "0.001", "a"}, ""},
		{[]string{"--interval", "3600", "a"}, ""},
		{[]string{"--interval", "0", "a"}, "deriba: 0 is not a valid value for --interval. Use a number of seconds from 0.001 to 3600"},
		{[]string{"--interval", "nan", "a"}, "deriba: NaN is not a valid value for --interval. Use a number of seconds from 0.001 to 3600"},
		{[]string{"--probe", "Nope", "a"}, `deriba: unknown probe type "Nope"`},
		{nil, "deriba: ping requires at least one HOST"},
	} {
		_, problem := parsePingOptions(testCase.arguments)
		got := ""
		if problem != nil {
			got = problem.firstLine
		}
		if (testCase.want == "") != (got == "") || !strings.HasPrefix(got, testCase.want) {
			t.Errorf("%v: got the problem %q, want %q", testCase.arguments, got, testCase.want)
		}
	}
}

// If routes are measured, the hosts are pinged in turn, because their routes share the first routers.
func TestTheIntervalBetweenThePingsToOneHost(t *testing.T) {
	for probeTypeName, want := range map[string]time.Duration{"ICMP": time.Second, "Traceroute": 3 * time.Second} {
		options := pingOptions{hosts: []string{"a", "b", "c"}, interval: time.Second, probeTypeName: probeTypeName}
		if got := options.intervalPerHost(); got != want {
			t.Errorf("%s: got %s, want %s", probeTypeName, got, want)
		}
	}
}

func TestTheRequestOfPing(t *testing.T) {
	options, problem := parsePingOptions([]string{"--count", "7", "--interval", "0.25", "--timeout", "2", "192.0.2.1", "192.0.2.2"})
	if problem != nil {
		t.Fatal(problem)
	}
	request, problem := newPingRequest(options)
	if problem != nil {
		t.Fatal(problem)
	}
	var hosts []string
	for _, target := range request.Targets {
		hosts = append(hosts, target.Host)
	}
	isExpected := request.ProbeType == "ICMP" && request.PingCount == 7 && request.Interval == 250*time.Millisecond &&
		request.ProbeSettings["timeout"] == "2" && slices.Equal(hosts, []string{"192.0.2.1", "192.0.2.2"})
	if !isExpected {
		t.Errorf("got the request %+v", request)
	}
}
