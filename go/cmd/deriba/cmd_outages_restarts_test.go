package main

// This file tests how `deriba outages` shows a restart of the router. After a restart, routers respond to
// pings before they are connected to the internet. This phase resembles an outage of the provider.

import (
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/sampler"
)

// outageCase changes the measurements of computerAtHome. want contains the expected incidents, with times in
// seconds after the start.
type outageCase struct {
	name   string
	change func(computer *testComputer)
	want   []wantedIncident
}

func requireOutages(t *testing.T, cases []outageCase) {
	t.Helper()
	start := startOfMeasurements()
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(start)
			testCase.change(&computer)
			home := computer.install(t)
			requireIncidents(t, readOutages(t, home, computer.start, computer.end), start, testCase.want)
		})
	}
}

// secondsAfterStart returns the period between two times in seconds after the start.
func (computer *testComputer) secondsAfterStart(first float64, last float64) testPeriod {
	return minutesAfter(computer.start, first/60, last/60)
}

func TestTheInternetFailsBeforeTheRouterRestarts(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "6 seconds before it",
			change: func(computer *testComputer) {
				computer.loseInternet(594, 900)
				computer.loseRouter(600, 690)
			},
			want: []wantedIncident{{outage.Outage, 594, 900, 306, diagnosis.LocationWiFi}},
		},
		{
			name: "59 seconds before it",
			change: func(computer *testComputer) {
				computer.loseInternet(541, 900)
				computer.loseRouter(600, 690)
			},
			want: []wantedIncident{
				{outage.Outage, 541, 600, 59, diagnosis.LocationUnknown},
				{outage.Outage, 600, 900, 300, diagnosis.LocationWiFi},
			},
		},
		{
			name: "60 seconds before it",
			change: func(computer *testComputer) {
				computer.loseInternet(540, 900)
				computer.loseRouter(600, 690)
			},
			want: []wantedIncident{
				{outage.Outage, 540, 600, 60, diagnosis.LocationProvider},
				{outage.Outage, 600, 690, 90, diagnosis.LocationWiFi},
				{outage.Outage, 690, 900, 210, diagnosis.LocationProvider},
			},
		},
	})
}

func TestAShortSilenceOfTheRouterIsAPossibleRestart(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "two lost pings",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 840)
				computer.loseRouter(600, 602)
			},
			want: []wantedIncident{{outage.Outage, 600, 840, 240, diagnosis.LocationProvider}},
		},
		{
			name: "three lost pings",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 840)
				computer.loseRouter(600, 603)
			},
			want: []wantedIncident{{outage.Outage, 600, 840, 240, diagnosis.LocationUnknown}},
		},
		{
			name: "the computer loses its network for two seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(602, 840)
				computer.disconnectIn(computer.secondsAfterStart(600, 602))
			},
			want: []wantedIncident{{outage.Outage, 600, 840, 240, diagnosis.LocationUnknown}},
		},
	})
}

func TestTheRouterConnectsForFiveMinutes(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "the rest is shorter than a part of an outage",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1019)
				computer.loseRouter(600, 690)
			},
			want: []wantedIncident{{outage.Outage, 600, 1019, 419, diagnosis.LocationWiFi}},
		},
		{
			name: "the rest is as long as a part of an outage",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1020)
				computer.loseRouter(600, 690)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 990, 390, diagnosis.LocationWiFi},
				{outage.Outage, 990, 1020, 30, diagnosis.LocationProvider},
			},
		},
		{
			name: "the connection works in between, and most of the next outage is in this time",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 720)
				computer.loseRouter(600, 690)
				computer.loseInternet(969, 1010)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 720, 120, diagnosis.LocationWiFi},
				{outage.Outage, 969, 1010, 41, diagnosis.LocationUnknown},
			},
		},
		{
			name: "the connection works in between, and half of the next outage is after this time",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 720)
				computer.loseRouter(600, 690)
				computer.loseInternet(970, 1010)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 720, 120, diagnosis.LocationWiFi},
				{outage.Outage, 970, 1010, 40, diagnosis.LocationProvider},
			},
		},
		{
			name: "the internet answers 10 seconds after the router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 700)
				computer.loseRouter(600, 690)
				computer.loseInternet(780, 840)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 700, 100, diagnosis.LocationWiFi},
				{outage.Outage, 780, 840, 60, diagnosis.LocationProvider},
			},
		},
		{
			name: "the internet answers 11 seconds after the router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 701)
				computer.loseRouter(600, 690)
				computer.loseInternet(780, 840)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 701, 101, diagnosis.LocationWiFi},
				{outage.Outage, 780, 840, 60, diagnosis.LocationUnknown},
			},
		},
		{
			name: "the computer sleeps during the restart",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				computer.loseRouter(600, 690)
				computer.sleeps = []testPeriod{computer.secondsAfterStart(670, 750)}
			},
			// Losses in the first minute after a sleep do not count.
			want: []wantedIncident{
				{outage.Outage, 600, 670, 70, diagnosis.LocationWiFi},
				{outage.Outage, 810, 900, 90, diagnosis.LocationUnknown},
			},
		},
		{
			name: "the router returns after a long sleep",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1500)
				computer.loseRouter(600, 1290)
				computer.sleeps = []testPeriod{computer.secondsAfterStart(670, 1250)}
			},
			want: []wantedIncident{
				{outage.Outage, 600, 670, 70, diagnosis.LocationWiFi},
				{outage.Outage, 1310, 1500, 190, diagnosis.LocationUnknown},
			},
		},
		{
			name: "the router restarts twice",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1030)
				computer.loseRouter(600, 660)
				computer.loseRouter(720, 750)
			},
			want: []wantedIncident{{outage.Outage, 600, 1030, 430, diagnosis.LocationWiFi}},
		},
	})
}

func TestTheRouterIsSilentDuringAnOutageOfTheProvider(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "for 29 seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				computer.loseRouter(900, 929)
			},
			want: []wantedIncident{{outage.Outage, 600, 1200, 600, diagnosis.LocationProvider}},
		},
		{
			name: "for 30 seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				computer.loseRouter(900, 930)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 900, 300, diagnosis.LocationProvider},
				{outage.Outage, 900, 930, 30, diagnosis.LocationWiFi},
				{outage.Outage, 930, 1200, 270, diagnosis.LocationProvider},
			},
		},
	})
}

// The router responds to only one of ten pings. With a ping every five seconds, as on battery, it is
// repeatedly silent for 45 seconds.
func TestARouterThatAlwaysLosesPingsDoesNotDivideAnOutage(t *testing.T) {
	requireOutages(t, []outageCase{{
		name: "a ping each five seconds",
		change: func(computer *testComputer) {
			computer.loseInternet(560, 840)
			router := computer.target("Local.Router")
			router.interval = 5 * time.Second
			answered := router.ping
			router.ping = func(number int, ping *sampler.Ping) {
				answered(number, ping)
				if number%10 != 0 {
					ping.Outcome = sampler.OutcomeLost
					ping.Reason = sampler.ReasonNoAnswer
				}
			}
		},
		want: []wantedIncident{{outage.Outage, 560, 840, 280, diagnosis.LocationUnknown}},
	}})
}

// The router usually loses every third ping. A longer silence is attributed to this loss if fewer than five
// responses are missing. In 8 seconds, five responses are missing.
func TestARouterThatAlwaysLosesPingsIsSilentByChance(t *testing.T) {
	losePings := func(computer *testComputer) {
		router := computer.target("Local.Router")
		router.ping = router.ping.losingIn(testPeriod{start: computer.start, end: computer.end}, 3)
	}
	requireOutages(t, []outageCase{
		{
			name: "7 seconds",
			change: func(computer *testComputer) {
				losePings(computer)
				computer.loseInternet(600, 840)
				computer.loseRouter(600, 607)
			},
			want: []wantedIncident{{outage.Outage, 600, 840, 240, diagnosis.LocationProvider}},
		},
		{
			name: "8 seconds",
			change: func(computer *testComputer) {
				losePings(computer)
				computer.loseInternet(600, 840)
				computer.loseRouter(600, 608)
			},
			want: []wantedIncident{{outage.Outage, 600, 840, 240, diagnosis.LocationUnknown}},
		},
	})
}

// Another router is connected between the router of the computer and the provider.
func TestAnotherDeviceFailsWithTheInternet(t *testing.T) {
	addBox := func(computer *testComputer, first float64) {
		ping := answersAfter(4).silentIn(computer.secondsAfterStart(first, 900))
		computer.targets = append(computer.targets, testTarget{identifier: "Home.Box", host: "192.168.100.1", ping: ping})
	}
	requireOutages(t, []outageCase{
		{
			name: "59 seconds after it",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				addBox(computer, 659)
			},
			want: []wantedIncident{{outage.Outage, 600, 900, 300, diagnosis.LocationUnknown}},
		},
		{
			name: "61 seconds after it",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				addBox(computer, 661)
			},
			want: []wantedIncident{{outage.Outage, 600, 900, 300, diagnosis.LocationProvider}},
		},
		{
			name: "59 seconds before it",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				addBox(computer, 541)
			},
			want: []wantedIncident{{outage.Outage, 600, 900, 300, diagnosis.LocationUnknown}},
		},
		{
			name: "61 seconds before it",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 900)
				addBox(computer, 539)
			},
			want: []wantedIncident{{outage.Outage, 600, 900, 300, diagnosis.LocationProvider}},
		},
	})
}

// connectVPN adds a VPN connection that starts at this time.
func (computer *testComputer) connectVPN(afterSeconds float64) {
	connectedAt := computer.secondsAfterStart(afterSeconds, afterSeconds).start
	computer.networks = append(computer.allNetworks(), testNetwork{since: connectedAt, document: vpn()})
}

func TestAChangeOfTheNetworkDuringAnOutage(t *testing.T) {
	requireOutages(t, []outageCase{
		{
			name: "the outage lasts for 59 seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1259)
				computer.connectVPN(1210)
			},
			want: []wantedIncident{{outage.Outage, 1200, 1259, 59, diagnosis.LocationUnknown}},
		},
		{
			name: "the outage lasts for 60 seconds",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1260)
				computer.connectVPN(1210)
			},
			want: []wantedIncident{{outage.Outage, 1200, 1260, 60, diagnosis.LocationVPNOrProvider}},
		},
		{
			name: "each part of a long outage has its network",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1800)
				computer.connectVPN(1500)
			},
			want: []wantedIncident{
				{outage.Outage, 1200, 1500, 300, diagnosis.LocationProvider},
				{outage.Outage, 1500, 1800, 300, diagnosis.LocationVPNOrProvider},
			},
		},
		{
			name: "the network changes 6 seconds after the outage",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1208)
				computer.connectVPN(1214)
			},
			want: []wantedIncident{{outage.Outage, 1200, 1208, 8, diagnosis.LocationUnknown}},
		},
		{
			name: "the network changes 7 seconds after the outage",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1208)
				computer.connectVPN(1215)
			},
			want: []wantedIncident{{outage.Outage, 1200, 1208, 8, diagnosis.LocationProvider}},
		},
	})
}
