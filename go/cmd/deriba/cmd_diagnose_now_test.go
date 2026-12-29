package main

// This file tests `deriba diagnose` immediately after an event, when the recorder has not yet written the
// latest seconds to the history.

import (
	"strings"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// computerUntilNow returns a computer at home that has measured for an hour until now. It also requests a
// website once a minute.
func computerUntilNow() testComputer {
	now := time.Now().Truncate(time.Second)
	computer := computerAtHome(now.Add(-time.Hour).Truncate(time.Minute))
	computer.end = now
	computer.loadPage(40 * time.Second)
	return computer
}

func (computer testComputer) lastSeconds(count float64) testPeriod {
	return computer.lastMinutes(count / 60)
}

func TestDiagnoseKnowsTheLastSeconds(t *testing.T) {
	silentFor := func(seconds float64) func(computer *testComputer) {
		return func(computer *testComputer) {
			problem := computer.lastSeconds(seconds)
			computer.changeInternet(func(ping testPing) testPing { return ping.silentIn(problem) })
			computer.changeTargets("Web.", func(ping testPing) testPing { return ping.silentIn(problem) })
		}
	}
	isolatedFor := func(seconds float64) func(computer *testComputer) {
		return func(computer *testComputer) {
			silentFor(seconds)(computer)
			computer.changeTargets("Local.", func(ping testPing) testPing { return ping.silentIn(computer.lastSeconds(seconds)) })
		}
	}
	wokenFor := func(seconds float64, change func(computer *testComputer)) func(computer *testComputer) {
		return func(computer *testComputer) {
			change(computer)
			awake := computer.lastSeconds(seconds)
			computer.sleeps = []testPeriod{{start: awake.start.Add(-20 * time.Minute), end: awake.start}}
		}
	}
	installedFor := func(seconds float64, change func(computer *testComputer)) func(computer *testComputer) {
		return func(computer *testComputer) {
			change(computer)
			computer.start = computer.lastSeconds(seconds).start
		}
	}
	nothing := func(*testComputer) {}
	cases := []struct {
		name     string
		change   func(computer *testComputer)
		location diagnosis.Location
		severity diagnosis.Severity
	}{
		{"the provider has failed for 8 seconds", silentFor(8), diagnosis.LocationProvider, diagnosis.SeverityDown},
		{"the provider has failed for 100 seconds", silentFor(100), diagnosis.LocationProvider, diagnosis.SeverityDown},
		{"the router has been silent for 8 seconds", isolatedFor(8), diagnosis.LocationWiFi, diagnosis.SeverityDown},
		{"the router has been silent for 105 seconds", isolatedFor(105), diagnosis.LocationWiFi, diagnosis.SeverityDown},
		{"the Wi-Fi was turned off 8 seconds ago", func(computer *testComputer) {
			computer.disconnectIn(computer.lastSeconds(8))
		}, diagnosis.LocationNotConnected, diagnosis.SeverityDown},
		{"the Wi-Fi returned two minutes ago", func(computer *testComputer) {
			disconnection := computer.lastMinutes(12)
			disconnection.end = disconnection.end.Add(-2 * time.Minute)
			computer.disconnectIn(disconnection)
		}, diagnosis.LocationOK, diagnosis.SeverityOK},
		{"the Wi-Fi returned two seconds ago without internet", func(computer *testComputer) {
			silentFor(3600)(computer)
			disconnection := computer.lastSeconds(70)
			disconnection.end = disconnection.end.Add(-2 * time.Second)
			computer.disconnectIn(disconnection)
		}, diagnosis.LocationNotMeasured, diagnosis.SeverityUnknown},
		{"the computer woke 30 seconds ago without internet", wokenFor(30, silentFor(3600)), diagnosis.LocationNotMeasured, diagnosis.SeverityUnknown},
		{"the computer woke 106 seconds ago without internet", wokenFor(106, silentFor(3600)), diagnosis.LocationProvider, diagnosis.SeverityDown},
		{"the computer woke 20 seconds ago", wokenFor(20, nothing), diagnosis.LocationOK, diagnosis.SeverityOK},
		{"the recorder started 20 seconds ago", installedFor(20, nothing), diagnosis.LocationOK, diagnosis.SeverityOK},
		{"the recorder started 30 seconds ago without internet", installedFor(30, silentFor(3600)), diagnosis.LocationNotMeasured, diagnosis.SeverityUnknown},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerUntilNow()
			testCase.change(&computer)
			document := readDiagnosis(t, computer.install(t))
			if document.Location != testCase.location || document.Severity != testCase.severity {
				t.Errorf("the location is %s and the severity %s, want %s and %s: %+v",
					document.Location, document.Severity, testCase.location, testCase.severity, document)
			}
			if document.Link.InterfaceName == nil || *document.Link.InterfaceName != "en0" {
				t.Errorf("the link is %+v, want that of the network at home", document.Link)
			}
		})
	}
}

// The results of the targets do not include the time without a network. Therefore, the output must mention
// the interruption separately.
func TestDiagnoseMentionsTheTimeWithoutANetwork(t *testing.T) {
	computer := computerUntilNow()
	disconnection := computer.lastMinutes(12)
	disconnection.end = disconnection.end.Add(-2 * time.Minute)
	computer.disconnectIn(disconnection)
	computer.targets = append(computer.targets, testTarget{
		identifier: "Old.Server",
		host:       "192.0.2.66",
		ping:       answersAfter(1).silentIn(computer.lastMinutes(60)),
	})
	r := runCLIWithShortState(t, computer.install(t), "diagnose")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Your internet connection is working, but Old.Server has a problem.", " Your internet connection was interrupted for ",
		". Deriba did not include this time in the results of the targets. Run `deriba outages` to list the outages with their times and locations.")
}

func TestDiagnoseInANetworkThatBlocksPings(t *testing.T) {
	computer := computerUntilNow()
	computer.start = computer.lastMinutes(3).start
	computer.changeInternet(func(ping testPing) testPing { return ping.silentIn(computer.lastMinutes(3)) })
	document := readDiagnosis(t, computer.install(t))
	if document.Location == diagnosis.LocationProvider || document.Severity == diagnosis.SeverityDown {
		t.Errorf("the document is %+v, but the web page answers", document)
	}
}

func TestDiagnoseAShortWindow(t *testing.T) {
	computer := computerUntilNow()
	computer.targets = append(computer.targets, testTarget{
		identifier: "Old.Server",
		host:       "192.0.2.66",
		ping:       answersAfter(1).silentIn(computer.lastMinutes(60)),
	})
	document := readDiagnosis(t, computer.install(t), "--last", "10s")
	if document.Location != diagnosis.LocationDestination || document.Severity != diagnosis.SeverityDegraded {
		t.Errorf("the document is %+v, want a problem of the dead target alone", document)
	}
}

// A printer responds, although the computer does not have a route to the internet.
func TestDiagnoseWithoutARouteToTheInternet(t *testing.T) {
	computer := computerUntilNow()
	computer.disconnectIn(computer.lastMinutes(10))
	computer.targets = append(computer.targets, testTarget{identifier: "Office.Printer", host: "192.168.1.30", ping: answersAfter(4)})
	document := readDiagnosis(t, computer.install(t))
	if document.Location != diagnosis.LocationNotConnected || document.Link.IsConnected {
		t.Errorf("the document is %+v, want a computer without a route to the internet", document)
	}
}

func TestDiagnoseCountsThePingsOfTheMinuteThatIsNotOver(t *testing.T) {
	computer := computerUntilNow()
	router := computer.target("Local.Router")
	router.ping = router.ping.notSentIn(computer.lastMinutes(60), sampler.ReasonBlocked, "operation not permitted")
	document := readDiagnosis(t, computer.install(t))
	window := time.Duration(document.WindowEndUnixSeconds-document.WindowStartUnixSeconds) * time.Second
	sent := time.Duration(document.Targets[1].Sent) * time.Second
	if document.WindowStartUnixSeconds%60 != 0 || (window-sent).Abs() > 10*time.Second {
		t.Errorf("the window of %v contains %v pings", window, document.Targets[1].Sent)
	}
	if document.Targets[0].Reason == nil || *document.Targets[0].Reason != sampler.ReasonBlocked {
		t.Errorf("the router is %+v, want blocked pings", document.Targets[0])
	}
}

func TestDiagnoseMentionsThatTheDaemonPossiblyDoesNotRun(t *testing.T) {
	for _, testCase := range []struct {
		age         time.Duration
		isMentioned bool
		// hasAdvice is false if the output already contains the advice to start the recorder.
		hasAdvice   bool
		wantSummary string
	}{
		{65 * time.Second, false, false, "Your internet connection is working."},
		{90 * time.Second, true, true, "Your internet connection is working."},
		{10 * time.Minute, true, false, "Your internet connection was not measured in this time window. Run `deriba start` to start the recorder"},
	} {
		computer := computerUntilNow()
		computer.end = computer.end.Add(-testCase.age)
		r := runCLIWithShortState(t, computer.install(t), "diagnose")
		requireSuccess(t, r)
		words := wordsOf(r.stdout)
		requireContains(t, words, testCase.wantSummary)
		for sentence, isExpected := range map[string]bool{
			"The recorder sent its latest pings at " + textfmt.ClockTime(computer.end, time.Now()) + ".": testCase.isMentioned,
			"Run `deriba status` to check whether it is still running.":                                  testCase.hasAdvice,
		} {
			if strings.Contains(words, sentence) != isExpected {
				t.Errorf("the latest pings are %v old, and the output contains %q: %v\n%s", testCase.age, sentence, !isExpected, r.stdout)
			}
		}
	}
}
