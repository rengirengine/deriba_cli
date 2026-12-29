package main

import (
	"maps"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/outage"
	"deriba/internal/probe"
	"deriba/internal/sampler"
)

// computerWithProblems returns a computer that measured several problems in the last two hours: an outage of
// the provider with two parts, packet loss over Wi-Fi, a period without a network, and an ongoing outage
// behind a VPN.
func computerWithProblems() testComputer {
	computer := computerAtHome(time.Now().Truncate(time.Minute).Add(-2 * time.Hour))
	start := computer.start
	computer.end = start.Add(2 * time.Hour)
	withVPN := homeWiFi()
	withVPN.TunnelInterfaceNames = []string{"utun4"}
	withVPN.Description += " and the VPN utun4"
	computer.networks = []testNetwork{
		{since: start, document: homeWiFi()},
		{since: start.Add(80 * time.Minute), document: noNetwork()},
		{since: start.Add(85 * time.Minute), document: withVPN},
	}
	computer.readLink = func(minuteStartedAt time.Time) link.Sample {
		sample := link.Sample{
			InterfaceName: "en0",
			Throughput:    link.Throughput{ReceivedBitsPerSecond: 100_000, SentBitsPerSecond: 50_000},
			WiFi: &link.WiFi{
				Channel:                       36,
				SignalDBm:                     -79,
				NoiseDBm:                      -92,
				TransmitRateMegabitsPerSecond: 200,
			},
		}
		if minuteStartedAt.After(start.Add(84 * time.Minute)) {
			sample.TunnelInterfaceNames = []string{"utun4"}
		}
		return sample
	}
	computer.changeInternet(func(ping testPing) testPing {
		return ping.silentIn(minutesAfter(start, 20, 25)).silentIn(minutesAfter(start, 25.5, 27)).silentIn(minutesAfter(start, 115, 120))
	})
	for index := range computer.targets {
		computer.targets[index].ping = computer.targets[index].ping.
			losingIn(minutesAfter(start, 50, 55), 5).
			notSentIn(minutesAfter(start, 80, 85), sampler.ReasonNoRoute, "no route to host")
	}
	return computer
}

// wordsOf replaces line breaks and other white space with single spaces, so that a test does not depend on
// the line breaks.
func wordsOf(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func TestOutagesPrintsATable(t *testing.T) {
	computer := computerWithProblems()
	home := computer.install(t)
	writeEvents(t, home, loggedEvent(10*60, "vpn_connected", "The computer now sends its internet traffic through the point-to-point interface utun4, which usually belongs to a VPN.", nil),
		loggedEvent(2*60, "wifi_roamed", "The computer moved to another access point.", nil))
	r := runCLI(t, home, "outages", "--last", "2h")
	requireSuccess(t, r)
	timeAfter := func(minutes float64) string {
		return minutesAfter(computer.start, minutes, minutes).start.Local().Format("2006-01-02 15:04:05")
	}
	requireContains(t, wordsOf(r.stdout),
		"Last 2 hours (", "): 2 outages, 1 period of packet loss and 1 period without a network connection.",
		"start end duration interrupted kind loss % location",
		timeAfter(20)+" "+timeAfter(27)+" 7 min 6 min 30 s outage 92.9 internet provider",
		timeAfter(50)+" "+timeAfter(55)+" 5 min - packet loss 20.0 Wi-Fi",
		timeAfter(80)+" "+timeAfter(85)+" 5 min - not connected 100.0 this computer",
		timeAfter(115)+" in progress ", " outage 100.0 VPN or provider",
		"Events during these periods:", " The computer moved to another access point.",
		"Deriba measured the targets on the internet for 2 hours of the time window. None of these targets responded for ", " of the measured time. ",
		"The start and the end of packet loss are accurate to one minute.",
		"Run `deriba outages --report` to create a report that you can send to your internet provider (ISP).")
	if strings.Contains(r.stdout, "utun4") {
		t.Errorf("the output contains an event from outside of the periods:\n%s", r.stdout)
	}
}

// The end of the first period is the start of the second one, so both contain the events of this moment.
func TestOutagesPrintsTheEventsOfTwoPeriodsOnce(t *testing.T) {
	computer := computerAtHome(startOfMeasurements())
	period := minutesAfter(computer.start, 10, 15)
	computer.disconnectIn(period)
	computer.loseInternet(900, 1200)
	home := computer.install(t)
	descriptions := []string{"The computer joined HomeWiFi.", "The traffic now leaves through en0."}
	writeEvents(t, home,
		loggedEventAt(period.end, "network_changed", descriptions[0], nil),
		loggedEventAt(period.end, "network_changed", descriptions[1], nil))
	r := runInWindow(t, home, minutesAfter(computer.start, 0, 60), "outages")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "1 outage and 1 period without a network connection.")
	for _, description := range descriptions {
		if count := strings.Count(r.stdout, description); count != 1 {
			t.Errorf("%q is printed %d times, want 1:\n%s", description, count, r.stdout)
		}
	}
}

func TestOutagesHasTheDocumentedForm(t *testing.T) {
	home := computerWithProblems().install(t)
	writeEvents(t, home, loggedEvent(2*60, "wifi_roamed", "The computer moved to another access point.", nil))
	r := runCLI(t, home, "outages", "--last", "2h", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba outages`", 0)
}

func TestOutagesPrintsAReportForTheProvider(t *testing.T) {
	home := computerWithProblems().install(t)
	replaceLocalTimeZone(t, time.FixedZone("CET", 3600))
	r := runCLI(t, home, "outages", "--last", "2h", "--report")
	requireSuccess(t, r)
	words := wordsOf(r.stdout)
	requireContains(t, words,
		"Report on outages and packet loss of an internet connection Time window: ",
		"All times are local times (UTC+01:00).",
		"Summary: The program Deriba measured this connection from a computer in the local network for 2 hours of the time window. "+
			"It detected 1 outage between the router of this network and the internet. The connection was interrupted for 6 min 30 s in total.",
		"Outages and periods of packet loss: 1. Outage from ", " (7 min). During this period, 92.9% of the pings to the targets on the internet were lost, "+
			"while the router of the local network responded to all pings. "+
			"Neither of the 2 targets on the internet responded during the following times (6 min 30 s in total): - ",
		" (5 min) - ", " (1 min 30 s) Method: Deriba sent requests (pings) to the following targets and recorded the number of lost pings per minute. ",
		"Targets on the internet: 192.0.2.1 (ICMP echo requests at intervals of 1 second) and b.example.com (ICMP echo requests at intervals of 1 second).",
		"Router: the default gateway of the computer (ICMP echo requests at intervals of 1 second).",
		"During the listed periods, this router responded normally or had less than half of the packet loss of the targets on the internet. "+
			"Therefore, the problem occurred between the router and the internet, either in a separate modem or in the network of the internet provider.",
		"The report omits 3 other periods in which the problem occurred in another part of the connection or could not be located.")
	if strings.Contains(words, " 2. ") {
		t.Errorf("the report lists a period that is not behind the router:\n%s", r.stdout)
	}

	r = runCLI(t, home, "outages", "--last", "1h", "--report")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout),
		"): Deriba did not create a report, because it did not locate any problems in the network of your internet provider.",
		"Run `deriba outages` to see 2 periods in which the problem occurred in another part of the connection or could not be located.")
}

// The computer was in the office from minute 30 to minute 60. The provider of the office failed during this
// time, and the provider at home failed later.
func TestTheReportDescribesOneNetwork(t *testing.T) {
	computer := computerAtHome(noonOfYesterday(t))
	start := computer.start
	computer.end = start.Add(2 * time.Hour)
	computer.networks = []testNetwork{
		{since: start, document: homeWiFi()},
		{since: start.Add(30 * time.Minute), document: officeNetwork()},
		{since: start.Add(60 * time.Minute), document: homeWiFi()},
	}
	computer.changeInternet(func(ping testPing) testPing {
		return ping.silentIn(minutesAfter(start, 40, 50)).silentIn(minutesAfter(start, 90, 94))
	})
	home := computer.install(t)
	reportOf := func(startMinute float64, endMinute float64) string {
		t.Helper()
		r := runInWindow(t, home, minutesAfter(start, startMinute, endMinute), "outages", "--report")
		requireSuccess(t, r)
		return wordsOf(r.stdout)
	}
	const note = "During the time window, the computer was also connected to other networks."
	requireContains(t, reportOf(0, 120),
		"Summary: The program Deriba measured this connection from a computer in the local network for 1.5 hours of the time window. "+
			"It detected 1 outage between the router of this network and the internet. The connection was interrupted for 4 min in total. "+note)
	requireContains(t, reportOf(0, 55), "The connection was interrupted for 10 min in total.", note)
	requireContains(t, reportOf(0, 35), "because it did not locate any problems in the network of your internet provider. "+note)
	if report := reportOf(62, 120); strings.Contains(report, note) {
		t.Errorf("the report mentions other networks: %s", report)
	}
}

func TestTheReportDescribesTheMeasuredTargets(t *testing.T) {
	cases := []struct {
		name  string
		layer diagnosis.Layer
		want  string
	}{
		{"a router that ignores pings over IPv6", diagnosis.LayerRouter,
			"Neither of the 2 targets on the internet responded, while the router of the local network lost 8.3% of the pings."},
		{"a device that is switched off", diagnosis.LayerLocalNetwork,
			"Neither of the 2 targets on the internet responded, while another device in the local network lost 8.3% of the pings."},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			description := describeProviderIncident(analysis.OutageIncidentDocument{
				OutagePeriodDocument: analysis.OutagePeriodDocument{DurationSeconds: 3600},
				DownSeconds:          3600,
				Kind:                 outage.Outage,
				Targets: []analysis.OutageIncidentTargetDocument{
					{Layer: testCase.layer, LossPercent: jsonvalue.NullWhenNotFinite(100)},
					{Layer: testCase.layer, LossPercent: jsonvalue.NullWhenNotFinite(8.3)},
					{Layer: diagnosis.LayerInternet, LossPercent: jsonvalue.NullWhenNotFinite(100)},
					{Layer: diagnosis.LayerInternet, LossPercent: jsonvalue.NullWhenNotFinite(100)},
					// This target was not measured during the outage.
					{Layer: diagnosis.LayerInternet},
				},
			}, secondLayout)
			requireContains(t, description, testCase.want)
		})
	}
}

func TestTheReportDescribesASingleTarget(t *testing.T) {
	incident := analysis.OutageIncidentDocument{
		OutagePeriodDocument: analysis.OutagePeriodDocument{DurationSeconds: 420},
		DownSeconds:          420,
		LossPercent:          jsonvalue.NullWhenNotFinite(92.9),
		Kind:                 outage.Outage,
		Targets:              []analysis.OutageIncidentTargetDocument{{Layer: diagnosis.LayerInternet, LossPercent: jsonvalue.NullWhenNotFinite(92.9)}},
	}
	requireContains(t, describeProviderIncident(incident, secondLayout), " (7 min). The target on the internet did not respond.")
	incident.DownSeconds = 390
	requireContains(t, describeProviderIncident(incident, secondLayout),
		"During this period, 92.9% of the pings to the target on the internet were lost. "+
			"The target on the internet did not respond during the following times (6 min 30 s in total):")
}

func TestTheReportCountsTheSilentTargets(t *testing.T) {
	for targetCount, want := range map[int]string{
		1: "The target on the internet did not respond",
		2: "Neither of the 2 targets on the internet responded",
		4: "None of the 4 targets on the internet responded",
	} {
		if got := describeSilence(targetCount); got != want {
			t.Errorf("the silence of %d targets is %q, want %q", targetCount, got, want)
		}
	}
}

func TestTheReportNamesTheRequestsOfAllProbes(t *testing.T) {
	requests := map[string]string{}
	for _, typeName := range probe.TypeNames() {
		requests[typeName] = requestsOfProbe(typeName)
	}
	want := map[string]string{
		"ICMP":        "ICMP echo requests",
		"ICMPv6":      "ICMPv6 echo requests",
		"Traceroute":  "ICMP echo requests",
		"Traceroute6": "ICMPv6 echo requests",
		"TCPPing":     "TCP connections",
		"DNS":         "DNS queries",
		"Curl":        "HTTP requests",
	}
	if !maps.Equal(requests, want) {
		t.Errorf("got %q, want %q", requests, want)
	}
}

// Without a target for the router, another device in the local network shows that the problem is behind the
// router.
func TestTheReportExplainsTheLocationWithoutARouter(t *testing.T) {
	paragraphs := describeMethod(measurementWays{}, timeWindow{}, analysis.OutagesDocument{}, 0)
	requireContains(t, strings.Join(paragraphs, "\n"),
		"During the listed periods, at least one other device in the local network responded normally or had less than half of the packet loss")
}

func TestTheReportStatesTheExactInterval(t *testing.T) {
	for seconds, want := range map[float64]string{0.5: "0.5 seconds", 1: "1 second", 1.5: "1.5 seconds", 5: "5 seconds", 300: "5 minutes"} {
		if got := intervalInWords(seconds); got != want {
			t.Errorf("an interval of %v seconds becomes %q, want %q", seconds, got, want)
		}
	}
}

// In Berlin, the clocks were set back on 2026-10-25 at 01:00 UTC. The offset from UTC is +02:00 in summer and
// +01:00 in winter.
func TestTheReportContainsTheOffsetsOfItsTimes(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("the time zone database is not available:", err)
	}
	replaceLocalTimeZone(t, berlin)
	cases := []struct {
		name        string
		windowStart time.Time
		outageStart time.Time
		windowEnd   time.Time
		want        []string
	}{
		{
			name:        "the clocks are set back during the outage",
			windowStart: time.Date(2026, time.October, 20, 10, 0, 0, 0, time.UTC),
			outageStart: time.Date(2026, time.October, 25, 0, 50, 7, 0, time.UTC),
			windowEnd:   time.Date(2026, time.October, 27, 11, 0, 0, 0, time.UTC),
			want: []string{
				"Time window: 2026-10-20 12:00:00 +02:00 to 2026-10-27 12:00:00 +01:00. " +
					"All times are local times with their offsets from UTC, because this offset changed during the time window. Summary:",
				"1. Outage from 2026-10-25 02:50:07 +02:00 to 2026-10-25 02:10:07 +01:00 (20 min).",
				"Before 2026-10-20 13:00:00 +02:00, the times of packet loss are accurate to one hour, because",
			},
		},
		{
			name:        "an outage in summer between two winters",
			windowStart: time.Date(2025, time.December, 20, 11, 0, 0, 0, time.UTC),
			outageStart: time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC),
			windowEnd:   time.Date(2026, time.December, 20, 11, 0, 0, 0, time.UTC),
			want: []string{
				"Time window: 2025-12-20 12:00:00 +01:00 to 2026-12-20 12:00:00 +01:00. ",
				"1. Outage from 2026-07-01 12:00:00 +02:00 to 2026-07-01 12:20:00 +02:00 (20 min).",
			},
		},
		{
			name:        "a window without a change of the clocks",
			windowStart: time.Date(2026, time.October, 20, 10, 0, 0, 0, time.UTC),
			outageStart: time.Date(2026, time.October, 22, 8, 0, 0, 0, time.UTC),
			windowEnd:   time.Date(2026, time.October, 24, 10, 0, 0, 0, time.UTC),
			want: []string{
				"Time window: 2026-10-20 12:00:00 to 2026-10-24 12:00:00. All times are local times (UTC+02:00). Summary:",
				"1. Outage from 2026-10-22 10:00:00 to 2026-10-22 10:20:00 (20 min).",
				"Before 2026-10-20 13:00:00, the times of packet loss are accurate to one hour, because",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			onlyHoursUntil := testCase.windowStart.Add(time.Hour).Unix()
			document := analysis.OutagesDocument{
				Incidents: []analysis.OutageIncidentDocument{{
					OutagePeriodDocument: analysis.OutagePeriodDocument{
						StartUnixSeconds: float64(testCase.outageStart.Unix()),
						EndUnixSeconds:   float64(testCase.outageStart.Add(20 * time.Minute).Unix()),
						DurationSeconds:  1200,
					},
					DownSeconds: 1200,
					Kind:        outage.Outage,
					Location:    diagnosis.LocationProvider,
				}},
				OnlyHoursUntilUnixSeconds: &onlyHoursUntil,
			}
			var stdout strings.Builder
			window := timeWindow{start: testCase.windowStart, end: testCase.windowEnd}
			printProviderReport(&invocation{stdout: &stdout}, measurementWays{}, window, document, false)
			requireContains(t, wordsOf(stdout.String()), testCase.want...)
		})
	}
}

func TestOutagesWithoutPeriodsAndWithoutMeasurements(t *testing.T) {
	computer := computerAtHome(time.Now().Truncate(time.Minute).Add(-time.Hour))
	home := computer.install(t)
	r := runCLI(t, home, "outages", "--last", "30m")
	requireSuccess(t, r)
	words := wordsOf(r.stdout)
	requireContains(t, words, "): Deriba did not detect any outages or periods of packet loss.",
		"Deriba measured the targets on the internet for ", " minutes of the time window.")
	if strings.Contains(words, "of packet loss are accurate") {
		t.Errorf("the output explains packet loss that it does not contain:\n%s", r.stdout)
	}

	// These targets have never been measured.
	empty := t.TempDir()
	writeConfig(t, empty, computer.configuration())
	r = runCLI(t, empty, "outages")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout),
		"): Deriba did not measure any target on the internet during this time window. "+
			"Run `deriba start` to start the recorder, which measures your connection in the background.")
	r = runCLI(t, empty, "outages", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba outages`", 0)
	requireContains(t, r.stdout, `"incidents": []`, `"measured_seconds": 0`, `"problem": "Internet.A has not been measured yet"`)

	// This configuration contains only a target in the local network.
	local := t.TempDir()
	writeConfig(t, local, "*** Targets ***\nprobe = TCPPing\nport = 9\n+ NAS\nhost = nas.local\n")
	r = runCLI(t, local, "outages")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Deriba can detect outages only if it measures a server on the internet.")
}

func TestOutagesChecksItsArguments(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, computerAtHome(time.Now()).configuration())
	r := runCLI(t, home, "outages", "--report", "--json")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "outages cannot print the report and the JSON document at the same time. Remove --report or --json") {
		t.Errorf("--report with --json: %+v", r)
	}
	r = runCLI(t, home, "outages", "Internet.A")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "outages does not take positional arguments") {
		t.Errorf("a positional argument: %+v", r)
	}
	r = runCLI(t, t.TempDir(), "outages")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "deriba config init") {
		t.Errorf("without a configuration: %+v", r)
	}
}

func TestAReportNeedsMeasurements(t *testing.T) {
	home := computerWithProblems().install(t)
	result := runCLI(t, home, "outages", "--report", "--since", "2020-01-01", "--until", "2020-01-02")
	requireContains(t, wordsOf(result.stdout), "Deriba did not measure any target on the internet during this time window.")
	if strings.Contains(wordsOf(result.stdout), "did not locate any problems") {
		t.Errorf("the report describes a time without measurements: %s", result.stdout)
	}
}
