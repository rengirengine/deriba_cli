package main

// This file tests `deriba outages` for outages that resemble a problem of the internet provider, although the
// cause may be in the local network.

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

// loseEverything loses the pings to the internet targets and the requests to the website.
func (computer *testComputer) loseEverything(first float64, last float64) {
	computer.loseInternet(first, last)
	computer.changeTargets("Web.", func(ping testPing) testPing { return ping.silentIn(computer.secondsAfterStart(first, last)) })
}

// changeNetwork connects the computer to another network after the given number of seconds.
func (computer *testComputer) changeNetwork(afterSeconds float64, network pinglog.NetworkDocument) {
	changedAt := computer.secondsAfterStart(afterSeconds, afterSeconds).start
	computer.networks = append(computer.allNetworks(), testNetwork{since: changedAt, document: network})
}

func hotspot() pinglog.NetworkDocument {
	network := homeWiFi()
	network.GatewayAddresses = []string{"172.20.10.1"}
	network.Description = "IPv4 through en0 with the gateway 172.20.10.1"
	return network
}

// The Wi-Fi loses every twelfth ping for a long time, and the router also restarts.
func TestARestartNextToAWeakWiFi(t *testing.T) {
	weakIn := func(computer *testComputer, first float64, last float64) {
		computer.changeTargets("", func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(first, last), 12) })
	}
	requireOutages(t, []outageCase{
		{
			name: "the Wi-Fi is weak after the restart",
			change: func(computer *testComputer) {
				weakIn(computer, 600, 1380)
				computer.loseInternet(600, 800)
				computer.loseRouter(600, 640)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 940, 200, diagnosis.LocationUnknown},
				{outage.PacketLoss, 940, 1380, 0, diagnosis.LocationWiFi},
			},
		},
		{
			name: "the Wi-Fi is weak before the restart",
			change: func(computer *testComputer) {
				weakIn(computer, 0, 800)
				computer.loseInternet(600, 800)
				computer.loseRouter(600, 640)
			},
			want: []wantedIncident{{outage.Outage, 0, 800, 200, diagnosis.LocationWiFi}},
		},
		{
			// The outage is not divided, because it ends less than two minutes after the restart.
			name: "the Wi-Fi is weak for a long time before a short restart",
			change: func(computer *testComputer) {
				computer.changeTargets("", func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(360, 600), 15) })
				computer.loseInternet(600, 690)
				computer.loseRouter(600, 630)
			},
			want: []wantedIncident{{outage.Outage, 360, 690, 90, diagnosis.LocationWiFi}},
		},
		{
			// Packet loss is known only for whole minutes. Therefore, the outage ends at 960 instead of 920.
			name: "the connection loses pings until the router has had its time",
			change: func(computer *testComputer) {
				computer.loseInternet(590, 610)
				computer.loseRouter(590, 595)
				computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(610, 920), 3) })
			},
			want: []wantedIncident{{outage.Outage, 590, 960, 20, diagnosis.LocationUnknown}},
		},
	})
}

// The internet targets respond four seconds after the router. After a restart, the router would need more
// time to connect to the internet.
func TestAPacketLossAfterAFailureOfTheWiFi(t *testing.T) {
	requireOutages(t, []outageCase{{
		name: "the provider loses pings two minutes later",
		change: func(computer *testComputer) {
			computer.loseInternet(600, 634)
			computer.loseRouter(600, 630)
			computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(720, 900), 4) })
		},
		want: []wantedIncident{
			{outage.Outage, 600, 634, 34, diagnosis.LocationWiFi},
			{outage.PacketLoss, 720, 900, 0, diagnosis.LocationProvider},
		},
	}})
}

// addModem adds a modem behind the router. It does not respond in the given period.
func (computer *testComputer) addModem(first float64, last float64) {
	computer.targets = append(computer.targets, testTarget{
		identifier: "Home.Modem",
		host:       "192.168.100.1",
		ping:       answersAfter(4).silentIn(computer.secondsAfterStart(first, last)),
	})
}

// After a restart, a modem responds to pings before it is connected to the internet.
func TestAMeasuredModemRestarts(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "it is silent for a short part of the outage",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 760)
				computer.addModem(600, 640)
			},
			want: []wantedIncident{{outage.Outage, 600, 760, 160, diagnosis.LocationUnknown}},
		},
		{
			name: "the outage goes on for a long time after its return",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1500)
				computer.addModem(600, 640)
			},
			want: []wantedIncident{{outage.Outage, 600, 1500, 900, diagnosis.LocationProvider}},
		},
		{
			name: "it was silent long before the outage",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 760)
				computer.addModem(480, 530)
			},
			want: []wantedIncident{{outage.Outage, 600, 760, 160, diagnosis.LocationProvider}},
		},
	})
}

// Responses over a mobile hotspot do not show that the router at home is connected to the internet.
func TestAHotspotDuringARestart(t *testing.T) {
	withHotspot := func(computer *testComputer) {
		computer.loadPage(40 * time.Second)
		computer.loseEverything(600, 630)
		computer.loseEverything(690, 840)
		computer.changeNetwork(630, hotspot())
		computer.changeNetwork(690, homeWiFi())
	}
	want := []wantedIncident{
		{outage.Outage, 600, 630, 30, diagnosis.LocationUnknown},
		{outage.Outage, 690, 840, 150, diagnosis.LocationUnknown},
	}
	requireOutages(t, []outageCase{
		{
			name: "the phone answers pings",
			change: func(computer *testComputer) {
				withHotspot(computer)
				computer.loseRouter(600, 630)
			},
			want: want,
		},
		{
			name: "the phone ignores pings",
			change: func(computer *testComputer) {
				withHotspot(computer)
				computer.loseRouter(600, 690)
			},
			want: want,
		},
	})
}

// The computer changes from a hotspot to the network at home, where the internet targets respond immediately.
// Therefore, a later outage is not the consequence of a router restart.
func TestAnotherRouterAfterALossOfTheNetwork(t *testing.T) {
	requireOutages(t, []outageCase{{
		name: "the internet fails after a minute",
		change: func(computer *testComputer) {
			computer.networks = []testNetwork{
				{since: computer.start, document: hotspot()},
				{since: computer.secondsAfterStart(600, 600).start, document: noNetwork()},
				{since: computer.secondsAfterStart(640, 640).start, document: homeWiFi()},
			}
			computer.changeTargets("", func(ping testPing) testPing {
				return ping.notSentIn(computer.secondsAfterStart(600, 640), sampler.ReasonNoRoute, "no route to host")
			})
			computer.loseInternet(720, 900)
		},
		want: []wantedIncident{
			{outage.NotConnected, 600, 640, 0, diagnosis.LocationNotConnected},
			{outage.Outage, 720, 900, 180, diagnosis.LocationProvider},
		},
	}})
}

func TestOutagesExplainsAPossibleRestart(t *testing.T) {
	const connects = "If the router restarted, it requires a few minutes to reconnect to the internet."
	start := startOfMeasurements()
	at := func(seconds float64) string {
		return start.Add(time.Duration(seconds) * time.Second).Local().Format("15:04")
	}
	for _, testCase := range []struct {
		name            string
		change          func(computer *testComputer)
		wantExplanation string
		wantRouterState diagnosis.State
	}{
		{
			name: "the router stops a short time after the internet and does not return",
			change: func(computer *testComputer) {
				computer.loseInternet(540, 3600)
				computer.loseRouter(590, 3600)
			},
			wantExplanation: "The router stopped responding at DATE " + at(590) + ". The problem may have begun in the local network.",
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "the router was silent for most of the outage",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 750)
				computer.loseRouter(600, 700)
			},
			wantExplanation: "The router responded again at DATE " + at(700) + ". " + connects,
			wantRouterState: diagnosis.StateOK,
		},
		{
			name: "the router restarts twice",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1080)
				computer.loseRouter(600, 610)
				computer.loseRouter(840, 850)
			},
			wantExplanation: "The router responded again at DATE " + at(850) + ". " + connects,
			wantRouterState: diagnosis.StateOK,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(start)
			testCase.change(&computer)
			first := readOutages(t, computer.install(t), computer.start, computer.end).Incidents[0]
			explanation := regexp.MustCompile(`\d{4}-\d\d-\d\d`).ReplaceAllString(strings.Join(first.Explanation, " "), "DATE")
			if want := "Internet.A and Internet.B are not responding. " + testCase.wantExplanation; explanation != want {
				t.Errorf("the explanation is %q, want %q", explanation, want)
			}
			if first.Targets[0].State != testCase.wantRouterState {
				t.Errorf("the router is %s, want %s", first.Targets[0].State, testCase.wantRouterState)
			}
		})
	}
}

// The website is not requested between the return of the computer and the outage. However, the other targets
// responded in this period.
func TestAPageAfterALossOfTheNetwork(t *testing.T) {
	requireOutages(t, []outageCase{{
		name: "the connection worked for 17 seconds",
		change: func(computer *testComputer) {
			computer.loadPage(50 * time.Second)
			computer.loseEverything(620, 900)
			computer.disconnectIn(computer.secondsAfterStart(600, 603))
		},
		want: []wantedIncident{
			{outage.NotConnected, 600, 603, 0, diagnosis.LocationNotConnected},
			{outage.Outage, 620, 900, 280, diagnosis.LocationProvider},
		},
	}})
}

// The internet targets respond while the router is silent. Therefore, the router did not restart.
func TestARouterWhosePingsAreBlocked(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "a VPN blocks the pings until it disconnects",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				computer.loseRouter(300, 660)
				computer.changeNetwork(300, vpn())
				computer.changeNetwork(660, homeWiFi())
			},
			want: []wantedIncident{
				{outage.Outage, 600, 660, 60, diagnosis.LocationUnknown},
				{outage.Outage, 660, 900, 240, diagnosis.LocationProvider},
			},
		},
		{
			name: "the internet answers for 14 seconds without the router",
			change: func(computer *testComputer) {
				computer.loseInternet(614, 900)
				computer.loseRouter(600, 615)
			},
			want: []wantedIncident{{outage.Outage, 614, 900, 286, diagnosis.LocationProvider}},
		},
		{
			name: "the internet answers for 11 seconds without the router",
			change: func(computer *testComputer) {
				computer.loseInternet(611, 900)
				computer.loseRouter(600, 615)
			},
			want: []wantedIncident{{outage.Outage, 611, 900, 289, diagnosis.LocationUnknown}},
		},
	})
}

// The outage began long before the network of the computer changed. Therefore, the change is not the cause.
func TestAChangeOfTheNetworkLongAfterTheStartOfAnOutage(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "a VPN disconnects 60 seconds after the start",
			change: func(computer *testComputer) {
				computer.changeNetwork(1, vpn())
				computer.loseInternet(600, 700)
				computer.changeNetwork(660, homeWiFi())
			},
			want: []wantedIncident{
				{outage.Outage, 600, 660, 60, diagnosis.LocationVPNOrProvider},
				{outage.Outage, 660, 700, 40, diagnosis.LocationProvider},
			},
		},
		{
			name: "a VPN disconnects 59 seconds after the start",
			change: func(computer *testComputer) {
				computer.changeNetwork(1, vpn())
				computer.loseInternet(600, 690)
				computer.changeNetwork(659, homeWiFi())
			},
			want: []wantedIncident{{outage.Outage, 600, 690, 90, diagnosis.LocationUnknown}},
		},
		{
			name: "the computer changes to another router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 740)
				computer.changeNetwork(700, hotspot())
			},
			want: []wantedIncident{
				{outage.Outage, 600, 700, 100, diagnosis.LocationProvider},
				{outage.Outage, 700, 740, 40, diagnosis.LocationUnknown},
			},
		},
		{
			name: "the computer loses its network for five seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				computer.disconnectIn(computer.secondsAfterStart(700, 705))
			},
			want: []wantedIncident{
				{outage.Outage, 600, 700, 100, diagnosis.LocationProvider},
				{outage.NotConnected, 700, 705, 0, diagnosis.LocationNotConnected},
				{outage.Outage, 705, 900, 195, diagnosis.LocationProvider},
			},
		},
	})
}

// `deriba diagnose` must name the same location as `deriba outages` if it receives the start and the end of
// the outage.
func TestBothCommandsNameTheSamePlace(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		change func(computer *testComputer)
	}{
		{"the provider fails", func(computer *testComputer) { computer.loseInternet(600, 780) }},
		{"the router restarts", func(computer *testComputer) {
			computer.loseInternet(600, 780)
			computer.loseRouter(600, 660)
		}},
		{"the router restarts while the provider fails", func(computer *testComputer) {
			computer.loseInternet(600, 2400)
			computer.loseRouter(1200, 1260)
		}},
		{"a modem restarts", func(computer *testComputer) {
			computer.loseInternet(600, 760)
			computer.addModem(600, 640)
		}},
		{"the router loses pings before and during an outage", func(computer *testComputer) {
			computer.changeTargets("Local.", func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(0, 3600), 2) })
			computer.loseInternet(600, 700)
		}},
		{"the router loses pings before and during a packet loss", func(computer *testComputer) {
			computer.changeTargets("Local.", func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(0, 3600), 2) })
			computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(600, 900), 4) })
		}},
		{"the connection loses pings after a restart", func(computer *testComputer) {
			computer.loseInternet(600, 650)
			computer.loseRouter(600, 630)
			computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(720, 900), 3) })
		}},
		{"a VPN connects during an outage", func(computer *testComputer) {
			computer.loseInternet(600, 1200)
			computer.changeNetwork(720, vpn())
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(startOfMeasurements())
			testCase.change(&computer)
			home := computer.install(t)
			incidents := readOutages(t, home, computer.start, computer.end).Incidents
			if len(incidents) == 0 {
				t.Error("deriba outages does not list a period")
			}
			for _, incident := range incidents {
				document := readDiagnosis(t, home, "--since", rfc3339(incident.StartUnixSeconds), "--until", rfc3339(incident.EndUnixSeconds))
				if document.Location != incident.Location || document.Summary != incident.Summary {
					t.Errorf("deriba diagnose names %s (%q), and deriba outages lists %s (%q)",
						document.Location, document.Summary, incident.Location, incident.Summary)
				}
			}
		})
	}
}

func rfc3339(unixSeconds float64) string {
	return time.Unix(int64(unixSeconds), 0).UTC().Format(time.RFC3339)
}

// The website loads normally while every fourth ping is lost. Its requests must not reduce the percentage.
func TestTheLossOfAPeriodDoesNotCountAWebPage(t *testing.T) {
	computer := computerAtHome(startOfMeasurements())
	computer.loadPage(40 * time.Second)
	computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(computer.secondsAfterStart(600, 1200), 4) })
	home := computer.install(t)
	incidents := readOutages(t, home, computer.start, computer.end).Incidents
	if len(incidents) != 1 || incidents[0].Kind != outage.PacketLoss || *incidents[0].LossPercent != 25 {
		t.Errorf("the incidents are %+v, want one with a loss of 25 %%", incidents)
	}
	r := runCLI(t, home, "outages", "--since", computer.start.Format(time.RFC3339), "--until", computer.end.Format(time.RFC3339), "--report")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "1. Packet loss from ",
		" During this period, 25.0% of the pings to the targets on the internet were lost, while the router of the local network responded to all pings.")
}
