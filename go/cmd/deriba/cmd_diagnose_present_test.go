package main

// This file tests how `deriba diagnose` describes a connection that failed several times or only recently.

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/sampler"
)

// failAgainAndAgain loses all pings to the targets with this prefix during the first silentSeconds of each
// cycle. since is the number of seconds between the start of the first cycle and the end of the measurements.
func (computer *testComputer) failAgainAndAgain(prefix string, since float64, silentSeconds int, cycleSeconds int) {
	start := computer.lastSeconds(since).start
	computer.changeTargets(prefix, func(ping testPing) testPing {
		return ping.changedIn(computer.lastSeconds(since), func(_ int, ping *sampler.Ping) {
			if int(ping.SentAt.Sub(start).Seconds())%cycleSeconds < silentSeconds {
				ping.Outcome = sampler.OutcomeLost
				ping.Reason = sampler.ReasonNoAnswer
				ping.RoundTripTime = 0
			}
		})
	})
}

// A connection that stalls repeatedly must not be described as working after each stall.
func TestDiagnoseAConnectionThatFailsAgainAndAgain(t *testing.T) {
	for _, testCase := range []struct {
		name          string
		prefix        string
		since         float64
		silentSeconds int
		cycleSeconds  int
		want          diagnosis.Location
	}{
		{"the internet, just after a stall", "Internet.", 286, 5, 20, diagnosis.LocationProvider},
		{"the internet, 14 seconds after a stall", "Internet.", 299, 5, 20, diagnosis.LocationProvider},
		{"the internet, with longer pauses", "Internet.", 290, 8, 50, diagnosis.LocationProvider},
		{"all targets", "", 290, 5, 20, diagnosis.LocationWiFi},
		{"three long stalls", "Internet.", 140, 15, 50, diagnosis.LocationProvider},
		{"only two long stalls", "Internet.", 90, 15, 50, diagnosis.LocationOK},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerUntilNow()
			computer.failAgainAndAgain(testCase.prefix, testCase.since, testCase.silentSeconds, testCase.cycleSeconds)
			document := readDiagnosis(t, computer.install(t))
			if document.Location != testCase.want {
				t.Errorf("the location is %s (%q because of %q), want %s", document.Location, document.Summary, document.Explanation, testCase.want)
			}
		})
	}
}

// The last stall ended more than a minute ago.
func TestDiagnoseLongAfterTheLastStall(t *testing.T) {
	computer := computerUntilNow()
	seconds := computer.end.Sub(computer.start).Seconds()
	for _, secondsAgo := range []float64{230, 180, 130, 80} {
		computer.loseInternet(seconds-secondsAgo, seconds-secondsAgo+15)
	}
	document := readDiagnosis(t, computer.install(t))
	if document.Location != diagnosis.LocationOK || document.Summary != "Your internet connection is working again after an interruption of 1 min." {
		t.Errorf("the location is %s (%q because of %q), want ok after one minute without a connection", document.Location, document.Summary, document.Explanation)
	}
}

// The connection loses six of ten pings for ten minutes. The few responses do not mean that the connection
// works again.
func TestDiagnoseDuringAHeavyPacketLoss(t *testing.T) {
	for _, testCase := range []struct {
		interval time.Duration
		seeds    []int64
	}{
		{time.Second, []int64{1, 2, 3, 4}},
		// Laptops on battery send a ping every five seconds. With these seeds, some targets do not respond for a
		// minute.
		{5 * time.Second, []int64{5, 26}},
	} {
		for _, seed := range testCase.seeds {
			computer := computerUntilNow()
			for index := range computer.targets {
				computer.targets[index].interval = max(computer.targets[index].interval, testCase.interval)
			}
			random := rand.New(rand.NewSource(seed))
			computer.changeInternet(func(ping testPing) testPing {
				return ping.changedIn(computer.lastSeconds(600), func(_ int, ping *sampler.Ping) {
					if random.Intn(10) < 6 {
						ping.Outcome = sampler.OutcomeLost
						ping.Reason = sampler.ReasonNoAnswer
						ping.RoundTripTime = 0
					}
				})
			})
			document := readDiagnosis(t, computer.install(t))
			if document.Location != diagnosis.LocationProvider {
				t.Errorf("a ping each %s, seed %d: the location is %s (%q because of %q), want provider", testCase.interval, seed, document.Location, document.Summary, document.Explanation)
			}
		}
	}
}

// The router may have restarted, and the connection lost some pings after the outage. It has been working
// since then.
func TestDiagnoseAfterTheLossThatFollowedARestart(t *testing.T) {
	computer := computerUntilNow()
	seconds := computer.end.Sub(computer.start).Seconds()
	computer.loseEverything(seconds-390, seconds-210)
	computer.loseRouter(seconds-390, seconds-330)
	computer.changeTargets("", func(ping testPing) testPing {
		return ping.losingIn(computer.secondsAfterStart(seconds-210, seconds-60), 5)
	})
	document := readDiagnosis(t, computer.install(t))
	explanation := strings.Join(document.Explanation, " ")
	if document.Location != diagnosis.LocationWiFi || document.Severity != diagnosis.SeverityDegraded {
		t.Errorf("the location is %s (%s), want wifi (degraded)", document.Location, document.Severity)
	}
	if strings.Contains(explanation, "are not responding") || !strings.Contains(explanation, "If the router restarted, it requires a few minutes") {
		t.Errorf("the explanation is %q, want the possible restart and targets that answer", explanation)
	}
	if !slices.ContainsFunc(document.Observations, func(sentence string) bool {
		return strings.HasPrefix(sentence, "Your internet connection was interrupted for ")
	}) {
		t.Errorf("the observations are %q, want the time without a connection", document.Observations)
	}
	for _, target := range document.Targets {
		if target.State == diagnosis.StateDown {
			t.Errorf("%s is down, but it answers", target.TargetIdentifier)
		}
	}
}

// The router has only just returned, so the targets on the internet have not had enough time to respond.
func TestDiagnoseSomeSecondsAfterTheReturnOfTheRouter(t *testing.T) {
	for _, secondsAgo := range []float64{3, 5, 8} {
		computer := computerUntilNow()
		seconds := computer.end.Sub(computer.start).Seconds()
		computer.loseEverything(seconds-secondsAgo-4, seconds)
		computer.loseRouter(seconds-secondsAgo-4, seconds-secondsAgo)
		document := readDiagnosis(t, computer.install(t))
		if document.Location == diagnosis.LocationProvider {
			t.Errorf("%g seconds after the return of the router, the location is %s because of %q", secondsAgo, document.Location, document.Explanation)
		}
	}
	for _, secondsAgo := range []float64{4, 8, 12, 16} {
		computer := computerUntilNow()
		seconds := computer.end.Sub(computer.start).Seconds()
		computer.disconnectIn(testPeriod{start: computer.lastSeconds(secondsAgo + 70).start, end: computer.lastSeconds(secondsAgo).start})
		computer.loseEverything(seconds-secondsAgo, seconds)
		document := readDiagnosis(t, computer.install(t))
		if document.Location == diagnosis.LocationProvider {
			t.Errorf("%g seconds after the return of the network, the location is %s because of %q", secondsAgo, document.Location, document.Explanation)
		}
	}
}

// If only the router is measured, `deriba outages` does not list any outages, so the output must not suggest
// this command.
func TestDiagnoseALossAfterAnOutageOfTheOnlyTarget(t *testing.T) {
	computer := computerUntilNow()
	computer.targets = computer.targets[:1]
	seconds := computer.end.Sub(computer.start).Seconds()
	computer.loseRouter(seconds-200, seconds-140)
	computer.changeTargets("Local.", func(ping testPing) testPing { return ping.losingIn(computer.lastSeconds(135), 5) })
	document := readDiagnosis(t, computer.install(t))
	observations := strings.Join(document.Observations, " ")
	if document.Location != diagnosis.LocationWiFi || !strings.Contains(observations, "Your internet connection was interrupted for 1 min.") || strings.Contains(observations, "deriba outages") {
		t.Errorf("the location is %s with the observations %q, want wifi without `deriba outages`", document.Location, document.Observations)
	}
}

// computerAfter returns a computer at home that has measured for this number of seconds until now. It also
// loads a web page.
func computerAfter(seconds float64) testComputer {
	computer := computerAtHome(time.Now().Truncate(time.Second).Add(-time.Duration(seconds) * time.Second))
	computer.end = computer.secondsAfterStart(seconds, seconds).end
	computer.loadPage(40 * time.Second)
	return computer
}

// diagnoseWithoutDelay diagnoses a computer that has measured for this number of seconds. The diagnosis uses
// the present time, so a busy computer can be too late for the moment. The function then tries again.
func diagnoseWithoutDelay(t *testing.T, seconds float64, change func(computer *testComputer)) analysis.DiagnoseDocument {
	t.Helper()
	for range 20 {
		startedAt := time.Now()
		computer := computerAfter(seconds)
		change(&computer)
		document := readDiagnosis(t, computer.install(t))
		if time.Since(startedAt) < time.Second {
			return document
		}
	}
	t.Fatal("this computer is too busy for the test")
	return analysis.DiagnoseDocument{}
}

// saveEnergy simulates a laptop on battery, which sends a ping to each target every five seconds and never to
// two targets at the same time.
func (computer *testComputer) saveEnergy() {
	for index := range computer.targets {
		target := &computer.targets[index]
		if target.probeType == "" {
			target.interval = 5 * time.Second
			target.firstPingAfter = time.Duration(index) * 1300 * time.Millisecond
		}
	}
}

// restart simulates a restart of the router. The router responds again before its internet connection is
// restored.
func (computer *testComputer) restart(first float64, routerAnswersAt float64, last float64) {
	computer.loseRouter(first, routerAnswersAt)
	computer.loseEverything(first, last)
}

// Each case contains several problems in succession. The location must match the state at the end.
func TestDiagnoseAtTheEndOfAStory(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		change func(computer *testComputer)
		// moments are the lengths of the measurement in seconds. The test runs once for each of them.
		moments []float64
		want    diagnosis.Location
	}{
		{"a short failure of the Wi-Fi after a restart", func(computer *testComputer) {
			computer.restart(600, 640, 800)
			for start := 810.0; start < 910; start += 50 {
				computer.loseEverything(start, start+45)
			}
			computer.restart(945, 985, 985)
		}, []float64{990, 1010, 1040}, diagnosis.LocationWiFi},
		{"three losses of the network", func(computer *testComputer) {
			for _, start := range []float64{600, 640, 680} {
				computer.disconnectIn(computer.secondsAfterStart(start, start+15))
			}
		}, []float64{705, 730, 750}, diagnosis.LocationOK},
		{"failures of the internet after a restart", func(computer *testComputer) {
			computer.restart(660, 680, 680)
			for start := 680.0; start < 1030; start += 90 {
				computer.loseEverything(start, min(start+88, 1030))
			}
		}, []float64{1034, 1036, 1038}, diagnosis.LocationUnknown},
		{"the first minutes of a packet loss after a restart", func(computer *testComputer) {
			computer.restart(600, 640, 760)
			computer.changeInternet(func(ping testPing) testPing {
				return ping.losingAtRandom(computer.secondsAfterStart(760, 960), 0.2, chanceOfEachPing(3))
			})
		}, []float64{825, 835, 845}, diagnosis.LocationWiFi},
		{"short failures of the internet on battery", func(computer *testComputer) {
			computer.saveEnergy()
			for start := 602.0; start < 760; start += 20 {
				computer.loseEverything(start, start+15)
			}
		}, []float64{830, 850, 900, 950}, diagnosis.LocationOK},
		{"single lost pings on battery beside a server that does not exist anymore", func(computer *testComputer) {
			forever := computer.secondsAfterStart(0, 3600)
			dead := testTarget{identifier: "Old.Server", host: "192.0.2.66", ping: answersAfter(1).silentIn(forever)}
			computer.targets = append(computer.targets, dead)
			computer.saveEnergy()
			for _, start := range []float64{500, 640} {
				computer.loseEverything(start, start+100)
				// After the first response, the targets on the internet lose one more ping.
				computer.loseInternet(start+105, start+110)
			}
		}, []float64{825, 830, 835}, diagnosis.LocationDestination},
		{"an outage behind a network that returned, long after a packet loss", func(computer *testComputer) {
			computer.saveEnergy()
			computer.changeInternet(func(ping testPing) testPing {
				return ping.losingAtRandom(computer.secondsAfterStart(600, 780), 0.3, chanceOfEachPing(1))
			})
			computer.loseEverything(930, 1200)
			computer.disconnectIn(computer.secondsAfterStart(930, 1030))
		}, []float64{1033, 1036, 1040}, diagnosis.LocationNotMeasured},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, moment := range testCase.moments {
				document := diagnoseWithoutDelay(t, moment, testCase.change)
				if document.Location != testCase.want {
					t.Errorf("after %g seconds: the location is %s (%q because of %q), want %s", moment, document.Location, document.Summary, document.Explanation, testCase.want)
				}
				if slices.Contains(document.Explanation, "") {
					t.Errorf("after %g seconds: the explanation %q contains an empty sentence", moment, document.Explanation)
				}
			}
		})
	}
}
