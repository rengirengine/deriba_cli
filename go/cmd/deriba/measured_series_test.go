package main

// This file tests the common behavior of `deriba show` and `deriba export`. It also contains helpers for the
// tests of other commands.

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/sampler"
)

// noonOfYesterday returns 12:00 of the previous day in UTC, which is the local time zone of the tests.
func noonOfYesterday(t *testing.T) time.Time {
	t.Helper()
	return time.Now().Truncate(24 * time.Hour).Add(-12 * time.Hour)
}

func runInWindow(t *testing.T, home string, window testPeriod, arguments ...string) cliResult {
	t.Helper()
	windowOptions := []string{"--since", window.start.Format(time.RFC3339), "--until", window.end.Format(time.RFC3339)}
	return runCLI(t, home, slices.Concat(arguments, windowOptions)...)
}

// withoutLineBreaks replaces line breaks and repeated spaces with single spaces.
func withoutLineBreaks(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// answersInTurn cycles through these round-trip times.
func answersInTurn(milliseconds ...float64) testPing {
	return func(number int, ping *sampler.Ping) {
		answersAfter(milliseconds[number%len(milliseconds)])(number, ping)
	}
}

// computerWithLosses returns a computer that measured two targets for three hours, starting at noon. It slept
// from 12:30 to 12:45. Cloudflare lost a quarter of its pings from 13:00 to 13:06 and all of them from 14:00
// to 14:06. The pings to Quad9 could not be sent from 13:30 to 13:40.
func computerWithLosses(noon time.Time) testComputer {
	return testComputer{
		start: noon,
		end:   noon.Add(3 * time.Hour),
		targets: []testTarget{
			{
				identifier: "Internet.Cloudflare",
				host:       "192.0.2.1",
				interval:   5 * time.Second,
				ping:       answersAfter(12).losingIn(minutesAfter(noon, 60, 66), 4).silentIn(minutesAfter(noon, 120, 126)),
			},
			{
				identifier: "Internet.Quad9",
				host:       "192.0.2.9",
				interval:   5 * time.Second,
				ping:       answersInTurn(20, 24, 30).notSentIn(minutesAfter(noon, 90, 100), sampler.ReasonNoRoute, "no route to host"),
			},
		},
		sleeps: []testPeriod{minutesAfter(noon, 30, 45)},
	}
}

// computerWithRoute returns a computer that measured one target and the routers on the route to it for one
// hour.
func computerWithRoute(start time.Time, ping testPing, routers ...testRouter) testComputer {
	return testComputer{
		start: start,
		end:   start.Add(time.Hour),
		targets: []testTarget{{
			identifier: "Internet.Cloudflare",
			host:       "192.0.2.1",
			probeType:  "Traceroute",
			interval:   5 * time.Second,
			ping:       ping,
			routers:    routers,
		}},
	}
}

// damageHistory overwrites a history file with invalid content.
func damageHistory(t *testing.T, path string) {
	t.Helper()
	err := os.WriteFile(path, []byte("this is not a history"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}

func TestShowAndExportExplainMissingMeasurements(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	computer := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{ping: answersAfter(8).silentIn(hour)},
	)
	computer.targets = append(computer.targets,
		testTarget{
			identifier: "Internet.Damaged",
			host:       "192.0.2.2",
			interval:   5 * time.Second,
			ping:       answersAfter(20),
		})
	home := computer.install(t)
	writeConfig(t, home, computer.configuration()+"\n++ New\nhost = 192.0.2.3\n")
	damagedPath := history.NewStore(dataDirectoryIn(home), nil).TargetPath("Internet.Damaged")
	damageHistory(t, damagedPath)
	cases := []struct {
		name      string
		arguments []string
		window    testPeriod
		want      string
	}{
		{
			name:      "an unknown target",
			arguments: []string{"Nope"},
			window:    hour,
			want:      `unknown target "Nope" (Deriba measures the targets Internet.Cloudflare, Internet.Damaged and Internet.New)`,
		},
		{
			name:      "a misspelled target",
			arguments: []string{"Cloudflair"},
			window:    hour,
			want:      `unknown target "Cloudflair" (did you mean "Cloudflare"?)`,
		},
		{
			name:      "a group of targets",
			arguments: []string{"Internet"},
			window:    hour,
			want:      "Internet is a group of targets and does not have measurements of its own. Select a target in this group instead",
		},
		{
			name:      "a target that has never been measured",
			arguments: []string{"New"},
			window:    hour,
			want:      "Internet.New has not been measured yet. Run `deriba start` to start the recorder, which measures your connection in the background",
		},
		{
			name:      "a file that cannot be read",
			arguments: []string{"Damaged"},
			window:    hour,
			want: "Deriba cannot use the file " + damagedPath + " with stored measurements, because its header cannot be read: EOF. " +
				"Deriba has not changed the file. If you move the file to another folder, the recorder creates a new one",
		},
		{
			name:      "a window that is shorter than the shortest row",
			arguments: []string{"Cloudflare"},
			window:    minutesAfter(noon, 10.25, 11.5),
			want:      "this time window is too short, because the stored results cover periods of 1 minute. Select a time window of at least 2 minutes",
		},
		{
			name:      "a window before the first measurement",
			arguments: []string{"Cloudflare"},
			window:    minutesAfter(noon, -10.75, -9.5),
			want: "the first stored measurement of Internet.Cloudflare took place at " + noon.Format(time.DateOnly) + " 12:00, " +
				"after the end of this time window. Select a later time window",
		},
		{
			name:      "a router that has never answered",
			arguments: []string{"Cloudflare", "--hop", "2"},
			window:    hour,
			want: "the router at hop 2 along the path to Internet.Cloudflare has never responded. " +
				"Run `deriba hops Internet.Cloudflare` to list the routers that respond",
		},
		{
			name:      "a hop of a target without a route",
			arguments: []string{"Damaged", "--hop", "1"},
			window:    hour,
			want: "the probe ICMP of Internet.Damaged does not measure the routers along the path to the target. " +
				"To measure the routers, set `probe = Traceroute` in the section of this target (see `deriba probes Traceroute`)",
		},
	}
	for _, testCase := range cases {
		for _, command := range [][]string{{"show"}, {"export", "--format", "json"}} {
			t.Run(command[0]+" of "+testCase.name, func(t *testing.T) {
				r := runInWindow(t, home, testCase.window, slices.Concat(command, testCase.arguments)...)
				if r.exitCode != exitFailure || r.stdout != "" || r.stderr != "deriba: "+testCase.want+"\n" {
					t.Errorf("got the exit status %d and %q%q, want the error %q", r.exitCode, r.stdout, r.stderr, testCase.want)
				}
			})
		}
	}
}

// The error message must suggest --last only if the window ends now.
func TestShowExplainsAWindowWithoutACompleteRow(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	longAgo := noonOfYesterday(t).AddDate(0, 0, -100)
	for _, c := range []struct {
		start  time.Time
		window testPeriod
		want   string
	}{
		{
			start:  now.Add(-time.Hour),
			window: minutesAfter(now, -1.75, -0.5),
			want: "this time window does not contain a complete period of 1 minute yet, " +
				"because the recorder finishes the results of a period up to three minutes after its end. " +
				"Use a longer time window, such as `--last 10m`",
		},
		// The history contains only the hours of this time.
		{
			start:  longAgo,
			window: minutesAfter(longAgo, 5, 55),
			want:   "this time window is too short, because the stored results cover periods of 1 hour. Select a time window of at least 2 hours",
		},
	} {
		computer := testComputer{
			start:   c.start,
			end:     c.start.Add(time.Hour),
			targets: []testTarget{{identifier: "Internet.Cloudflare", host: "192.0.2.1", interval: 5 * time.Second, ping: answersAfter(14)}},
		}
		r := runInWindow(t, computer.install(t), c.window, "show", "Cloudflare")
		if r.exitCode != exitFailure || r.stderr != "deriba: "+c.want+"\n" {
			t.Errorf("got the exit status %d and %q, want the error %q", r.exitCode, r.stderr, c.want)
		}
	}
}

func TestHopNumbersEndAtTheLastHopThatAProbeSearches(t *testing.T) {
	home := t.TempDir()
	for _, hopNumber := range []string{"0", "65", "first", "-1"} {
		for _, command := range [][]string{{"show"}, {"export", "--format", "json"}} {
			r := runCLI(t, home, slices.Concat(command, []string{"Cloudflare", "--hop", hopNumber})...)
			if r.exitCode != exitUsage || !strings.HasPrefix(r.stderr, "deriba: \""+hopNumber+"\" is not a valid value for --hop. Use a hop number from 1 to 64\n") {
				t.Errorf("%s --hop %s: got the exit status %d and %q", command[0], hopNumber, r.exitCode, r.stderr)
			}
		}
	}
}
