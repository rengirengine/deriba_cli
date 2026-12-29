package main

// This file tests `deriba diagnose` for ongoing problems whose location cannot be determined from the
// measurements.

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"deriba/internal/diagnosis"
)

const unknownPlaceSummary = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."

// momentInText matches a time in a sentence, with or without the date.
var momentInText = regexp.MustCompile(`(\d{4}-\d\d-\d\d )?\d\d:\d\d(:\d\d)?`)

func TestDiagnoseExplainsAPossibleRestart(t *testing.T) {
	const wait = "Wait a few minutes, and restart the router if the problem continues."
	// The arguments are numbers of seconds before the current time.
	loseInternet := func(computer *testComputer, first float64, last float64) {
		seconds := computer.end.Sub(computer.start).Seconds()
		computer.loseEverything(seconds-first, seconds-last)
	}
	loseRouter := func(computer *testComputer, first float64, last float64) {
		seconds := computer.end.Sub(computer.start).Seconds()
		computer.loseRouter(seconds-first, seconds-last)
	}
	for _, testCase := range []struct {
		name            string
		change          func(computer *testComputer)
		wantSummary     string
		wantExplanation string
		wantAdvice      string
		wantRouterState diagnosis.State
	}{
		{
			name: "the router responded again a minute ago",
			change: func(computer *testComputer) {
				loseInternet(computer, 100, 0)
				loseRouter(computer, 100, 60)
			},
			wantSummary: "The problem is in your Wi-Fi connection.",
			wantExplanation: "Internet.A and Internet.B are not responding. The router responded again at TIME. " +
				"If the router restarted, it requires a few minutes to reconnect to the internet.",
			wantAdvice:      wait,
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "the router was silent for a short time",
			change: func(computer *testComputer) {
				loseInternet(computer, 105, 0)
				loseRouter(computer, 105, 100)
			},
			wantSummary: unknownPlaceSummary,
			wantExplanation: "Internet.A and Internet.B are not responding. The router responded again at TIME. " +
				"If the router restarted, it requires a few minutes to reconnect to the internet.",
			wantAdvice:      wait,
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "the computer returned to its network",
			change: func(computer *testComputer) {
				loseInternet(computer, 200, 0)
				computer.disconnectIn(testPeriod{start: computer.end.Add(-200 * time.Second), end: computer.end.Add(-140 * time.Second)})
			},
			wantSummary: unknownPlaceSummary,
			wantExplanation: "Internet.A, Internet.B and Web.Page are not responding. The computer returned to its network at TIME. " +
				"If the router restarted, it requires a few minutes to reconnect to the internet.",
			wantAdvice:      wait,
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "a modem responded again",
			change: func(computer *testComputer) {
				loseInternet(computer, 100, 0)
				seconds := computer.end.Sub(computer.start).Seconds()
				computer.addModem(seconds-100, seconds-70)
			},
			wantSummary: unknownPlaceSummary,
			wantExplanation: "Internet.A and Internet.B are not responding. Home.Modem stopped responding at about the same time " +
				"and responded again at TIME. If this device restarted, it requires a few minutes to reconnect to the internet.",
			wantAdvice:      "Wait a few minutes, and restart the modem and the router if the problem continues.",
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "a VPN connected",
			change: func(computer *testComputer) {
				loseInternet(computer, 50, 0)
				computer.changeNetwork(computer.end.Sub(computer.start).Seconds()-30, vpn())
			},
			wantSummary:     unknownPlaceSummary,
			wantExplanation: "Internet.A and Internet.B are not responding. The computer connected to another network at about the same time (TIME).",
			wantAdvice:      "Wait two minutes. If the problem continues, run `deriba diagnose` again.",
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "the router has never answered",
			change: func(computer *testComputer) {
				loseInternet(computer, 100, 0)
				loseRouter(computer, 3700, 0)
			},
			wantSummary: unknownPlaceSummary,
			wantExplanation: "Internet.A and Internet.B are not responding. The router is not responding, but some routers ignore pings. " +
				"The cause can be the local network or the internet provider.",
			wantAdvice:      "Restart the router. If the problem continues, report it to your internet provider.",
			wantRouterState: diagnosis.StateDown,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerUntilNow()
			testCase.change(&computer)
			document := readDiagnosis(t, computer.install(t))
			explanation := momentInText.ReplaceAllString(strings.Join(document.Explanation, " "), "TIME")
			// The website is requested only once a minute. Therefore, it depends on the current second whether the
			// explanation mentions it.
			explanation = strings.Replace(explanation, "Internet.A, Internet.B and Web.Page are", "Internet.A and Internet.B are", 1)
			want := strings.Replace(testCase.wantExplanation, "Internet.A, Internet.B and Web.Page are", "Internet.A and Internet.B are", 1)
			if document.Summary != testCase.wantSummary || explanation != want {
				t.Errorf("the summary is %q with the explanation %q, want %q with %q", document.Summary, explanation, testCase.wantSummary, want)
			}
			if len(document.Advice) != 1 || document.Advice[0] != testCase.wantAdvice {
				t.Errorf("the advice is %q, want %q", document.Advice, testCase.wantAdvice)
			}
			if document.Targets[0].State != testCase.wantRouterState {
				t.Errorf("the router is %s, want %s", document.Targets[0].State, testCase.wantRouterState)
			}
		})
	}
}

// The connection loses pings only in a part of the window. The diagnosis must report this packet loss and explain
// why its location is unknown, despite the intact minutes and an outage.
func TestDiagnosePacketLossOfAnUnknownPlace(t *testing.T) {
	losing := func(computer *testComputer, prefix string, seconds float64, count int) {
		computer.changeTargets(prefix, func(ping testPing) testPing { return ping.losingIn(computer.lastSeconds(seconds), count) })
	}
	for _, testCase := range []struct {
		name       string
		change     func(computer *testComputer)
		wantReason string
	}{
		{
			name: "after a possible restart",
			change: func(computer *testComputer) {
				seconds := computer.end.Sub(computer.start).Seconds()
				computer.loseEverything(seconds-290, seconds-270)
				computer.loseRouter(seconds-290, seconds-286)
				losing(computer, "Internet.", 230, 3)
			},
			wantReason: "If the router restarted, it requires a few minutes to reconnect to the internet.",
		},
		{
			name: "after a possible restart, and the loss is over",
			change: func(computer *testComputer) {
				seconds := computer.end.Sub(computer.start).Seconds()
				computer.loseEverything(seconds-410, seconds-390)
				computer.loseRouter(seconds-410, seconds-406)
				computer.changeInternet(func(ping testPing) testPing {
					return ping.losingIn(computer.secondsAfterStart(seconds-350, seconds-120), 3)
				})
			},
			wantReason: "If the router restarted, it requires a few minutes to reconnect to the internet.",
		},
		{
			name: "the connection stalls again and again after a possible restart",
			change: func(computer *testComputer) {
				seconds := computer.end.Sub(computer.start).Seconds()
				computer.loseRouter(seconds-290, seconds-286)
				computer.loseEverything(seconds-290, seconds-270)
				for secondsAgo := 250.0; secondsAgo > 10; secondsAgo -= 40 {
					computer.loseEverything(seconds-secondsAgo, seconds-secondsAgo+10)
				}
			},
			wantReason: "If the router restarted, it requires a few minutes to reconnect to the internet.",
		},
		{
			name: "the router ignores pings",
			change: func(computer *testComputer) {
				computer.changeTargets("Local.", func(ping testPing) testPing { return ping.silentIn(computer.lastMinutes(61)) })
				losing(computer, "Internet.", 230, 4)
			},
			wantReason: "some routers ignore pings",
		},
		{
			name: "the router always loses pings",
			change: func(computer *testComputer) {
				losing(computer, "Local.", 3700, 2)
				losing(computer, "Internet.", 600, 4)
			},
			wantReason: "it also lost 50% before the problem",
		},
		{
			name: "a modem loses as many pings",
			change: func(computer *testComputer) {
				computer.addModem(0, 0)
				losing(computer, "Home.", 600, 4)
				losing(computer, "Internet.", 600, 4)
			},
			wantReason: "Home.Modem also loses pings at this time.",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerUntilNow()
			testCase.change(&computer)
			home := computer.install(t)
			document := readDiagnosis(t, home)
			if document.Location != diagnosis.LocationUnknown || document.Severity != diagnosis.SeverityDegraded ||
				!strings.Contains(strings.Join(document.Explanation, " "), testCase.wantReason) {
				t.Errorf("the location is %s (%s) because of %q, want an unknown place with %q", document.Location, document.Severity, document.Explanation, testCase.wantReason)
			}
			incidents := readOutages(t, home, computer.start, computer.end).Incidents
			if len(incidents) == 0 || incidents[len(incidents)-1].Location != document.Location {
				t.Errorf("the incidents are %+v, want the place %s for the last one", incidents, document.Location)
			}
		})
	}
}

// `deriba outages` does not list any outages if only the router is measured.
func TestDiagnoseMentionsAnOutageWithoutATargetOnTheInternet(t *testing.T) {
	computer := computerUntilNow()
	computer.targets = computer.targets[:1]
	seconds := computer.end.Sub(computer.start).Seconds()
	computer.loseRouter(seconds-120, seconds-60)
	document := readDiagnosis(t, computer.install(t))
	want := "Your internet connection is working again after an interruption of 1 min."
	if document.Summary != want || len(document.Explanation) != 1 || document.Explanation[0] != "The router responds normally." {
		t.Errorf("the summary is %q with the explanation %q, want %q", document.Summary, document.Explanation, want)
	}
}

// On battery, the targets are pinged every five seconds. Some of the few pings after an outage are lost as
// well.
func TestDiagnoseAfterAnOutageOnBattery(t *testing.T) {
	for _, testCase := range []struct {
		name string
		// lossySeconds is the length of a period in which every second ping to the internet is lost. It begins 10
		// seconds after the end of the outage.
		lossySeconds float64
		wantLocation diagnosis.Location
	}{
		{"all later pings are answered", 0, diagnosis.LocationOK},
		{"two later pings are lost", 20, diagnosis.LocationOK},
		{"four later pings are lost", 40, diagnosis.LocationProvider},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerUntilNow()
			computer.targets = computer.targets[:3]
			for index := range computer.targets {
				computer.targets[index].interval = 5 * time.Second
			}
			seconds := computer.end.Sub(computer.start).Seconds()
			computer.loseInternet(seconds-180, seconds-60)
			computer.changeInternet(func(ping testPing) testPing {
				return ping.losingIn(computer.secondsAfterStart(seconds-50, seconds-50+testCase.lossySeconds), 2)
			})
			document := readDiagnosis(t, computer.install(t))
			if document.Location != testCase.wantLocation {
				t.Errorf("the location is %s (%q), want %s", document.Location, document.Explanation, testCase.wantLocation)
			}
		})
	}
}

// The window contains only the end of a packet loss after a possible restart. It is 300 to 360 seconds long,
// because it begins with a whole minute.
func TestDiagnoseLongAfterAPacketLoss(t *testing.T) {
	computer := computerUntilNow()
	seconds := computer.end.Sub(computer.start).Seconds()
	computer.loseEverything(seconds-600, seconds-580)
	computer.loseRouter(seconds-600, seconds-596)
	computer.changeInternet(func(ping testPing) testPing {
		return ping.losingIn(computer.secondsAfterStart(seconds-540, seconds-280), 10)
	})
	document := readDiagnosis(t, computer.install(t))
	if document.Location != diagnosis.LocationOK {
		t.Errorf("the location is %s because of %q, want ok", document.Location, document.Explanation)
	}
}
