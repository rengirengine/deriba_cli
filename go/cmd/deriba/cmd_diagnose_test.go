package main

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/link"
	"deriba/internal/paths"
	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

// computerNow returns a computer that has measured its router and two targets on the internet for the last
// eight hours.
func computerNow() testComputer {
	computer := computerAtHome(time.Now().Truncate(time.Minute).Add(-8 * time.Hour))
	computer.end = computer.start.Add(8 * time.Hour)
	return computer
}

func (computer testComputer) lastMinutes(count float64) testPeriod {
	return minutesAfter(computer.end, -count, 0)
}

func readDiagnosis(t *testing.T, home string, arguments ...string) analysis.DiagnoseDocument {
	t.Helper()
	r := runCLIWithShortState(t, home, append([]string{"diagnose", "--json"}, arguments...)...)
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba diagnose`", 0)
	var document analysis.DiagnoseDocument
	err := json.Unmarshal([]byte(r.stdout), &document)
	if err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	return document
}

func TestDiagnoseBlamesTheWiFiForASlowRouter(t *testing.T) {
	computer := computerNow()
	problem := computer.lastMinutes(8)
	router := computer.target("Local.Router")
	router.ping = router.ping.slowerIn(problem, 85)
	computer.changeInternet(func(ping testPing) testPing { return ping.slowerIn(problem, 150) })
	computer.readLink = func(minuteStartedAt time.Time) link.Sample {
		signalDBm := -52.0
		if problem.contains(minuteStartedAt) {
			signalDBm = -78
		}
		return link.Sample{
			InterfaceName: "en0",
			Throughput:    link.Throughput{ReceivedBitsPerSecond: 100_000, SentBitsPerSecond: 50_000},
			WiFi: &link.WiFi{
				Channel:                       36,
				SignalDBm:                     signalDBm,
				NoiseDBm:                      -94,
				TransmitRateMegabitsPerSecond: 200,
			},
		}
	}
	home := computer.install(t)
	window := []string{"--since", problem.start.Format(time.RFC3339), "--until", problem.end.Format(time.RFC3339)}

	r := runCLIWithShortState(t, home, append([]string{"diagnose"}, window...)...)
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout),
		"The problem is in your Wi-Fi connection.",
		"The router responds slowly (85.0 ms instead of the usual 3.00 ms).",
		"The computer is connected to the router over Wi-Fi (en0). The signal is weak (-78 dBm).",
		"The targets on the internet have the same problem, because their pings also pass through the router.",
		" Move the computer closer to the router or Wi-Fi access point, or remove obstacles between them.",
		"Results of the pings from ", "target location state pings loss % median ms usual ms",
		"Local.Router router slow 480 0.0 85.0 3.00", "Internet.A internet slow 480 0.0 150.0 12.0")

	document := readDiagnosis(t, home, window...)
	if document.Location != diagnosis.LocationWiFi || document.Severity != diagnosis.SeverityDegraded || !document.Link.IsConnected ||
		*document.Link.InterfaceName != "en0" || *document.Link.SignalDBm != -78 || *document.Link.ReceivedBitsPerSecond != 100_000 {
		t.Errorf("the document is %+v", document)
	}
	measured := document.Targets[0]
	if measured.Layer != diagnosis.LayerRouter || *measured.Address != "192.168.1.1" || *measured.IPVersion != 4 || measured.State != diagnosis.StateSlow ||
		measured.Sent != 480 || *measured.MedianMilliseconds != 85 || *measured.UsualMedianMilliseconds != 3 {
		t.Errorf("the router is %+v", measured)
	}
}

func TestDiagnoseCountsASilenceWhoseMinuteIsNotWrittenYet(t *testing.T) {
	computer := computerNow()
	computer.changeInternet(func(ping testPing) testPing { return ping.silentIn(computer.lastMinutes(1.5)) })
	home := computer.install(t)
	r := runCLIWithShortState(t, home, "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "The problem is in the network of your internet provider (ISP).", "Your local network is working, because the router responds normally.",
		"Internet.A and Internet.B are not responding.", "Run `deriba outages --report` to create a report that you can send to the provider.",
		"Internet.A internet down ", "Internet.B internet down ")
	document := readDiagnosis(t, home)
	unanswered := document.Targets[1]
	if document.Severity != diagnosis.SeverityDown || unanswered.State != diagnosis.StateDown || unanswered.Lost < 90 || *unanswered.LossPercent > 70 {
		t.Errorf("the document is %+v, want a target that is down although it answered earlier in the window", document)
	}

	// The notifications must contain the same summary.
	environment := func(name string) string { return map[string]string{"HOME": home}[name] }
	invocation := &invocation{environment: environment, stdout: io.Discard, stderr: io.Discard, paths: paths.Resolve(environment, home, "")}
	configuration, err := loadConfiguration(invocation, invocation.paths.ConfigurationFile.Path)
	if err != nil {
		t.Fatal(err)
	}
	place, err := describePlace(invocation, configuration)
	if err != nil || place != document.Summary {
		t.Errorf("the place is %q with the error %v, want %q", place, err, document.Summary)
	}
}

func TestDiagnoseWithoutANetwork(t *testing.T) {
	computer := computerNow()
	disconnection := computer.lastMinutes(3)
	computer.networks = []testNetwork{{since: computer.start, document: homeWiFi()}, {since: disconnection.start, document: noNetwork()}}
	for index := range computer.targets {
		computer.targets[index].ping = computer.targets[index].ping.notSentIn(disconnection, sampler.ReasonNoRoute, "no route to host")
	}
	home := computer.install(t)
	r := runCLIWithShortState(t, home, "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "This computer is not connected to a network.",
		"The computer could not send pings to any of your targets.",
		" Turn on Wi-Fi and connect this computer to your network.")
	document := readDiagnosis(t, home)
	if document.Location != diagnosis.LocationNotConnected || document.Severity != diagnosis.SeverityDown || document.Link.IsConnected ||
		document.Targets[1].NotSent < 180 || document.Targets[1].Lost != 0 {
		t.Errorf("the document is %+v, want a computer without a network", document)
	}

	// At the end of this window, the computer was still connected.
	document = readDiagnosis(t, home, "--since", "20m", "--until", disconnection.start.Format(time.RFC3339))
	if document.Location != diagnosis.LocationOK || !document.Link.IsConnected {
		t.Errorf("the document before the disconnection is %+v", document)
	}
}

// At the end of these windows, the connection works again, so the command must mention the earlier
// interruption.
func TestDiagnoseMentionsAnEarlierOutage(t *testing.T) {
	start := startOfMeasurements()
	for _, testCase := range []struct {
		name          string
		change        func(computer *testComputer)
		since, until  float64
		wantDowntime  string
		wantRouterRow string
	}{
		{
			name:          "the network was off for 26 of 30 minutes",
			change:        func(computer *testComputer) { computer.disconnectIn(minutesAfter(start, 12, 38)) },
			since:         10,
			until:         40,
			wantDowntime:  "26 min",
			wantRouterRow: "Local.Router router ok 1800 86.7",
		},
		{
			name: "a router with Wi-Fi restarted",
			change: func(computer *testComputer) {
				computer.disconnectIn(minutesAfter(start, 20.1, 21.4))
				computer.loseInternet(21.4*60, 21.4*60+200)
			},
			since:         20,
			until:         25,
			wantDowntime:  "4 min 38 s",
			wantRouterRow: "Local.Router router ok 300 26.0",
		},
		{
			name:          "the provider failed for a short time",
			change:        func(computer *testComputer) { computer.loseInternet(1210, 1220) },
			since:         20,
			until:         25,
			wantDowntime:  "10 s",
			wantRouterRow: "Local.Router router ok 300 0.0",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(start)
			testCase.change(&computer)
			window := minutesAfter(start, testCase.since, testCase.until)
			r := runCLI(t, computer.install(t), "diagnose", "--since", window.start.Format(time.RFC3339), "--until", window.end.Format(time.RFC3339))
			requireSuccess(t, r)
			requireContains(t, wordsOf(r.stdout), "Your internet connection is working again after an interruption of "+testCase.wantDowntime+".",
				"Run `deriba outages` to list the outages with their times and locations.", testCase.wantRouterRow)
		})
	}
}

// The connection works at the end of the window. The web page has responded since the outage, so it must not
// count as a target that no longer exists.
func TestDiagnoseAWindowThatBeginsDuringAnOutage(t *testing.T) {
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.loadPage(40 * time.Second)
	computer.loseInternet(600, 780)
	computer.changeTargets("Web.", func(ping testPing) testPing { return ping.silentIn(minutesAfter(start, 10, 13)) })
	home := computer.install(t)
	document := readDiagnosis(t, home, "--since", start.Add(11*time.Minute).Format(time.RFC3339), "--until", start.Add(16*time.Minute).Format(time.RFC3339))
	want := "Your internet connection is working again after an interruption of 2 min."
	if document.Location != diagnosis.LocationOK || document.Summary != want {
		t.Errorf("the location is %s with the summary %q, want %q", document.Location, document.Summary, want)
	}
}

func TestDiagnoseAfterTheMoveToASlowerNetwork(t *testing.T) {
	hotspot := homeWiFi()
	hotspot.GatewayAddresses = []string{"172.20.10.1"}
	hotspot.Description = "IPv4 through en0 with the gateway 172.20.10.1"
	computer := computerNow()
	move := computer.lastMinutes(30)
	computer.networks = append(computer.allNetworks(), testNetwork{since: move.start, document: hotspot})
	computer.changeInternet(func(ping testPing) testPing { return ping.slowerIn(move, 70) })
	document := readDiagnosis(t, computer.install(t))
	if document.Location != diagnosis.LocationOK || document.Targets[1].UsualMedianMilliseconds != nil {
		t.Errorf("the document is %+v, want a connection that works, because the hours at home do not count", document)
	}

	// The computer has returned home, where the connection is now slow.
	back := computer.lastMinutes(10)
	computer.networks = append(computer.networks, testNetwork{since: back.start, document: homeWiFi()})
	document = readDiagnosis(t, computer.install(t))
	if document.Location != diagnosis.LocationProvider || document.Targets[1].UsualMedianMilliseconds == nil || *document.Targets[1].UsualMedianMilliseconds != 12 {
		t.Errorf("the document is %+v, want a slow connection at home", document)
	}
}

// macOS blocks pings to the local network until the user permits them.
func TestDiagnoseNamesATargetWhosePingsTheComputerBlocks(t *testing.T) {
	computer := computerNow()
	router := computer.target("Local.Router")
	router.ping = router.ping.notSentIn(computer.lastMinutes(60), sampler.ReasonBlocked, "operation not permitted")
	home := computer.install(t)
	r := runCLIWithShortState(t, home, "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Your internet connection is working.", "2 targets on the internet respond normally.",
		" This computer blocked the pings to Local.Router.", "Local.Router router unknown 0 - - 3.00")
	blocked := readDiagnosis(t, home).Targets[0]
	if blocked.State != diagnosis.StateUnknown || blocked.LossPercent != nil || *blocked.Reason != sampler.ReasonBlocked {
		t.Errorf("the router is %+v, want blocked pings", blocked)
	}
}

// The host name of the web page is resolved for each request, but the DNS server does not respond.
func TestDiagnoseNamesThatCannotBeResolved(t *testing.T) {
	computer := computerNow()
	computer.targets = append(computer.targets, testTarget{
		identifier: "Web.Page",
		host:       "www.example.com",
		address:    "192.0.2.3",
		probeType:  "Curl",
		interval:   10 * time.Second,
		ping:       answersAfter(80).notSentIn(computer.lastMinutes(20), sampler.ReasonNoAddress, "the DNS server did not respond"),
	})
	home := computer.install(t)
	r := runCLIWithShortState(t, home, "diagnose")
	requireSuccess(t, r)
	words := wordsOf(r.stdout)
	requireContains(t, words, "Your DNS server does not return an IP address for the host name of Web.Page.", "The DNS server translates host names into IP addresses, which the computer requires to reach websites.",
		" Restart the router, or select another DNS server in the network settings of this computer.")
	if strings.Contains(words, "Your internet connection is working") {
		t.Errorf("the diagnosis denies a problem of the connection:\n%s", r.stdout)
	}
	document := readDiagnosis(t, home)
	if document.Location != diagnosis.LocationNameResolution || document.Severity != diagnosis.SeverityDegraded {
		t.Errorf("the document is %+v, want names that cannot be resolved", document)
	}
}

func TestDiagnoseAdvisesWhatToMeasure(t *testing.T) {
	computer := computerNow()
	computer.targets = []testTarget{{identifier: "Local.Self", host: "127.0.0.1", ping: answersAfter(0.1)}}
	r := runCLIWithShortState(t, computer.install(t), "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Your internet connection was not measured in this time window.",
		"The recorder measured only targets on this computer, whose results do not describe your internet connection.",
		" Add a target with the host _gateway, which stands for your router, and at least two targets on the internet to the configuration.")

	// A firewall blocks the pings to the internet.
	computer = computerNow()
	computer.changeInternet(func(ping testPing) testPing {
		return ping.notSentIn(computer.lastMinutes(60), sampler.ReasonBlocked, "operation not permitted")
	})
	r = runCLIWithShortState(t, computer.install(t), "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "The router responds, but this computer blocks the pings to the internet.",
		" Allow Deriba to send pings in the settings of the firewall and of other security programs on this computer.",
		" This computer blocked the pings to Internet.A and Internet.B.")
}

func TestDiagnoseAWorkingConnectionAndItsObservations(t *testing.T) {
	computer := computerNow()
	storage := testTarget{
		identifier: "Local.NAS",
		host:       "nas.local",
		address:    "192.168.1.20",
		ping:       answersAfter(2),
	}
	computer.targets = slices.Insert(computer.targets, 1, storage)
	home := computer.install(t)
	writeEvents(t, home, loggedEvent(100, "network_changed", "The network changed from IPv4 through en5 to IPv4 through en0.", nil))
	r := runCLI(t, home, "diagnose")
	requireSuccess(t, r)
	words := wordsOf(r.stdout)
	requireContains(t, words, "Your internet connection is working.", "The router, 1 target in the local network and 2 targets on the internet respond normally. "+
		"Events in this time window: ", " The network changed from IPv4 through en5 to IPv4 through en0. Results of the pings from ",
		"Local.NAS local network ok ")
}

func TestDiagnoseExplainsAWindowWithoutMeasurements(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, computerNow().configuration())
	writeEvents(t, home, loggedEvent(60, "computer_woke", "The computer woke after 20 min of sleep.", map[string]any{"slept_seconds": 1200}))
	r := runCLI(t, home, "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Your internet connection was not measured in this time window.",
		" Run `deriba start` to start the recorder, which measures your connection in the background.",
		"The computer was asleep from ", "Events in this time window: ", " The computer was asleep. Results of the pings from ", "Local.Router router unknown 0 - - -")

	r = runCLI(t, home, "diagnose", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba diagnose`", 0)
	requireContains(t, r.stdout, `"location": "not_measured"`, `"severity": "unknown"`, `"kind": "asleep"`, `"address": null`,
		`"problem": "Local.Router has not been measured yet"`)

	// The configuration does not contain a target.
	empty := t.TempDir()
	writeConfig(t, empty, "*** Targets ***\nprobe = ICMP\n")
	r = runCLI(t, empty, "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Your internet connection was not measured in this time window.",
		" The configuration file does not contain any targets, which are the servers and routers that Deriba measures.")
}

func TestDiagnoseChecksItsArguments(t *testing.T) {
	home := t.TempDir()
	r := runCLIWithShortState(t, home, "diagnose", "Cloudflare")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "diagnose does not take positional arguments") {
		t.Errorf("a positional argument: %+v", r)
	}
	r = runCLIWithShortState(t, home, "diagnose")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "deriba config init") {
		t.Errorf("without a configuration: %+v", r)
	}
}

// The round-trip times of all targets increase at the same time. The VPN is the probable cause only if it
// connected at that time.
func TestDiagnoseBlamesTheVPNForTheDelayThatItBrought(t *testing.T) {
	const slowVPN = "Your VPN is probably slowing your internet connection."
	const vpnOrProvider = "The problem is in your VPN or in the network of your internet provider (ISP)."
	const slowProvider = "The problem is in the network of your internet provider (ISP)."
	hotspot := homeWiFi()
	hotspot.GatewayAddresses = []string{"172.20.10.1"}
	for _, testCase := range []struct {
		name string
		// The targets became slower slowMinutes before the end, and the VPN connected vpnMinutes before the end. If
		// vpnMinutes is 0, there is no VPN.
		slowMinutes float64
		vpnMinutes  float64
		// before is the network before the VPN connects.
		before      pinglog.NetworkDocument
		wantSummary string
	}{
		{"with the VPN a few minutes ago", 20, 20, homeWiFi(), slowVPN},
		{"with the VPN some hours ago", 160, 160, homeWiFi(), slowVPN},
		{"long after the VPN", 20, 230, homeWiFi(), vpnOrProvider},
		{"before the VPN", 150, 20, homeWiFi(), vpnOrProvider},
		{"in a new network with the VPN", 20, 20, hotspot, "Your internet connection is working."},
		{"without a VPN", 20, 0, homeWiFi(), slowProvider},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerNow()
			computer.networks = []testNetwork{{since: computer.start, document: testCase.before}}
			if testCase.vpnMinutes > 0 {
				computer.connectVPN((computer.end.Sub(computer.start).Minutes() - testCase.vpnMinutes) * 60)
			}
			computer.changeInternet(func(ping testPing) testPing { return ping.slowerIn(computer.lastMinutes(testCase.slowMinutes), 130) })
			document := readDiagnosis(t, computer.install(t))
			if document.Summary != testCase.wantSummary {
				t.Errorf("the summary is %q with the explanation %q, want %q", document.Summary, document.Explanation, testCase.wantSummary)
			}
			explainsTime := strings.Contains(strings.Join(document.Explanation, " "), "when the VPN connected (")
			if explainsTime != (testCase.wantSummary == slowVPN) {
				t.Errorf("the explanation is %q", document.Explanation)
			}
		})
	}
}
