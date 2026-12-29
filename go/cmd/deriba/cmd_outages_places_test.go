package main

// This file tests `deriba outages` with problems whose causes are difficult to distinguish. The recorder
// itself writes the measurements.

import (
	"math/rand/v2"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/link"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

// loseRouter loses all pings to the router in this period. first and last are seconds after the start of the
// measurement.
func (computer *testComputer) loseRouter(first float64, last float64) {
	router := computer.target("Local.Router")
	router.ping = router.ping.silentIn(minutesAfter(computer.start, first/60, last/60))
}

// loadPage adds a website that is requested once per minute.
func (computer *testComputer) loadPage(firstPingAfter time.Duration) {
	computer.targets = append(computer.targets, testTarget{
		identifier:     "Web.Page",
		host:           "192.0.2.80",
		probeType:      "Curl",
		interval:       time.Minute,
		firstPingAfter: firstPingAfter,
		ping:           answersAfter(80),
	})
}

// vpn returns the network at home while a VPN is connected.
func vpn() pinglog.NetworkDocument {
	network := homeWiFi()
	network.TunnelInterfaceNames = []string{"utun4"}
	network.Description = "IPv4 through en0 with the gateway 192.168.1.1 and a VPN"
	return network
}

func TestEachPartOfAnOutageHasItsPlace(t *testing.T) {
	start := startOfMeasurements()
	seconds := func(first float64, last float64) testPeriod {
		return minutesAfter(start, first/60, last/60)
	}
	cases := []struct {
		name   string
		change func(computer *testComputer)
		want   []wantedIncident
	}{
		{
			name: "the Wi-Fi is off, and the provider fails afterwards",
			change: func(computer *testComputer) {
				computer.loseInternet(900, 1800)
				computer.disconnectIn(seconds(600, 900))
			},
			want: []wantedIncident{
				{outage.NotConnected, 600, 900, 0, diagnosis.LocationNotConnected},
				{outage.Outage, 900, 1200, 300, diagnosis.LocationUnknown},
				{outage.Outage, 1200, 1800, 600, diagnosis.LocationProvider},
			},
		},
		{
			name: "the provider fails, and the owner turns the Wi-Fi off",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				computer.disconnectIn(seconds(900, 1200))
			},
			want: []wantedIncident{
				{outage.Outage, 600, 900, 300, diagnosis.LocationProvider},
				{outage.NotConnected, 900, 1200, 0, diagnosis.LocationNotConnected},
			},
		},
		{
			name: "the Wi-Fi is off for a while during an outage of the provider",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1500)
				computer.disconnectIn(seconds(900, 960))
			},
			want: []wantedIncident{
				{outage.Outage, 600, 900, 300, diagnosis.LocationProvider},
				{outage.NotConnected, 900, 960, 0, diagnosis.LocationNotConnected},
				{outage.Outage, 960, 1500, 540, diagnosis.LocationProvider},
			},
		},
		{
			name: "a router restarts, and the computer loses its Wi-Fi",
			change: func(computer *testComputer) {
				computer.loseInternet(690, 840)
				computer.disconnectIn(seconds(600, 690))
			},
			want: []wantedIncident{
				{outage.NotConnected, 600, 690, 0, diagnosis.LocationNotConnected},
				{outage.Outage, 690, 840, 150, diagnosis.LocationUnknown},
			},
		},
		{
			name: "a router restarts, and the computer keeps its Wi-Fi",
			change: func(computer *testComputer) {
				computer.loseRouter(600, 690)
				computer.loseInternet(600, 900)
			},
			want: []wantedIncident{{outage.Outage, 600, 900, 300, diagnosis.LocationWiFi}},
		},
		{
			name: "a router restarts, and the provider fails for twenty minutes",
			change: func(computer *testComputer) {
				computer.loseRouter(600, 690)
				computer.loseInternet(600, 1890)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 990, 390, diagnosis.LocationWiFi},
				{outage.Outage, 990, 1890, 900, diagnosis.LocationProvider},
			},
		},
		{
			name: "the owner restarts the router during an outage of the provider",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1500)
				computer.loseRouter(900, 990)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 900, 300, diagnosis.LocationProvider},
				{outage.Outage, 900, 990, 90, diagnosis.LocationWiFi},
				{outage.Outage, 990, 1500, 510, diagnosis.LocationProvider},
			},
		},
		{
			name: "the owner restarts a router that loses pings",
			change: func(computer *testComputer) {
				computer.loseInternet(630, 900)
				router := computer.target("Local.Router")
				router.ping = router.ping.losingIn(seconds(600, 669), 3)
				computer.loseRouter(670, 760)
			},
			want: []wantedIncident{
				{outage.Outage, 630, 670, 40, diagnosis.LocationUnknown},
				{outage.Outage, 670, 900, 230, diagnosis.LocationWiFi},
			},
		},
		{
			name: "the Wi-Fi fails 36 seconds after an outage of the provider",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 780)
				computer.loseInternet(816, 936)
				computer.loseRouter(816, 936)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 780, 180, diagnosis.LocationProvider},
				{outage.Outage, 816, 936, 120, diagnosis.LocationWiFi},
			},
		},
		{
			name: "a VPN has hidden the router for half an hour",
			change: func(computer *testComputer) {
				computer.loseRouter(600, 3600)
				computer.loseInternet(2400, 3000)
			},
			want: []wantedIncident{{outage.Outage, 2400, 3000, 600, diagnosis.LocationUnknown}},
		},
		{
			name: "a VPN connects during a short outage",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1208)
				computer.networks = append(computer.allNetworks(), testNetwork{since: start.Add(1204 * time.Second), document: vpn()})
			},
			want: []wantedIncident{{outage.Outage, 1200, 1208, 8, diagnosis.LocationUnknown}},
		},
		{
			name: "the router loses pings in the minute of a short outage",
			change: func(computer *testComputer) {
				computer.loseInternet(1200, 1204)
				router := computer.target("Local.Router")
				router.ping = router.ping.losingIn(seconds(1200, 1260), 12)
			},
			want: []wantedIncident{{outage.Outage, 1200, 1204, 4, diagnosis.LocationUnknown}},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(start)
			testCase.change(&computer)
			home := computer.install(t)
			requireIncidents(t, readOutages(t, home, computer.start, computer.end), start, testCase.want)
		})
	}
}

func TestOutagesInANetworkThatBlocksPings(t *testing.T) {
	start := startOfMeasurements()
	seconds := func(first float64, last float64) testPeriod {
		return minutesAfter(start, first/60, last/60)
	}
	computer := computerAtHome(start)
	computer.loseInternet(0, 3600)
	computer.loadPage(50 * time.Second)
	// The last minute before each sleep does not contain a request to the website.
	computer.sleeps = []testPeriod{seconds(1240, 1500), seconds(2425, 3000)}
	home := computer.install(t)
	requireIncidents(t, readOutages(t, home, start, computer.end), start, nil)

	page := computer.target("Web.Page")
	page.ping = page.ping.silentIn(seconds(1800, 2400))
	home = computer.install(t)
	requireIncidents(t, readOutages(t, home, start, computer.end), start, []wantedIncident{
		{outage.Outage, 1850, 2425, 575, diagnosis.LocationUnknown},
	})
}

func TestOutagesNextToADeadTarget(t *testing.T) {
	start := startOfMeasurements()
	seconds := func(first float64, last float64) testPeriod {
		return minutesAfter(start, first/60, last/60)
	}
	computer := computerAtHome(start)
	dead := testTarget{identifier: "Internet.Dead", host: "192.0.2.66", ping: answersAfter(1).silentIn(seconds(0, 3600))}
	computer.targets = append(computer.targets, dead)
	computer.sleeps = []testPeriod{seconds(1240, 1500), seconds(2425, 3000)}
	// The Wi-Fi connection ends some seconds before the computer sleeps.
	computer.changeTargets("", func(ping testPing) testPing {
		return ping.silentIn(seconds(1200, 1240)).silentIn(seconds(2415, 2425))
	})
	home := computer.install(t)
	requireIncidents(t, readOutages(t, home, start, computer.end), start, nil)

	// The other targets are pinged less frequently than the one that never responds.
	computer = computerAtHome(start)
	computer.changeInternet(func(ping testPing) testPing { return ping.silentIn(seconds(1800, 1860)) })
	computer.target("Internet.A").interval = 10 * time.Second
	computer.target("Internet.B").interval = 10 * time.Second
	computer.targets = append(computer.targets, dead)
	home = computer.install(t)
	requireIncidents(t, readOutages(t, home, start, computer.end), start, []wantedIncident{
		{outage.Outage, 1800, 1860, 60, diagnosis.LocationProvider},
	})
}

// losingAtRandom loses this share of the pings in a period. With sharedChance, the pings of a second are
// either all lost or all successful.
func (behavior testPing) losingAtRandom(period testPeriod, share float64, random func(sentAt time.Time) float64) testPing {
	return behavior.changedIn(period, func(number int, ping *sampler.Ping) {
		if random(ping.SentAt) < share {
			answersAfter(0).silentIn(period)(number, ping)
		}
	})
}

// sharedChance returns a function with the same random number for all pings of a second.
func sharedChance(seed uint64) func(sentAt time.Time) float64 {
	return func(sentAt time.Time) float64 {
		return rand.New(rand.NewPCG(seed, uint64(sentAt.Unix()))).Float64()
	}
}

// chanceOfEachPing returns a function with a new random number for each ping.
func chanceOfEachPing(seed uint64) func(sentAt time.Time) float64 {
	random := rand.New(rand.NewPCG(seed, 0))
	return func(time.Time) float64 { return random.Float64() }
}

func TestOutagesWhileManyPingsAreLostByChance(t *testing.T) {
	start := startOfMeasurements()
	problem := minutesAfter(start, 20, 35)
	requireLocation := func(description string, computer testComputer, location diagnosis.Location) {
		t.Helper()
		document := readOutages(t, computer.install(t), start, computer.end)
		if len(document.Incidents) == 0 {
			t.Errorf("%s: the document does not contain the problem", description)
		}
		for _, incident := range document.Incidents {
			if incident.Location != location {
				t.Errorf("%s: the location of the incident is %s, want %s: %+v", description, incident.Location, location, incident)
			}
		}
	}
	for seed := range uint64(3) {
		weakWiFi := computerAtHome(start)
		chance := chanceOfEachPing(seed)
		weakWiFi.changeTargets("", func(ping testPing) testPing { return ping.losingAtRandom(problem, 0.45, chance) })
		requireLocation("a weak Wi-Fi loses single pings", weakWiFi, diagnosis.LocationWiFi)

		weakWiFi = computerAtHome(start)
		weakWiFi.changeTargets("", func(ping testPing) testPing { return ping.losingAtRandom(problem, 0.45, sharedChance(seed)) })
		requireLocation("a weak Wi-Fi loses all pings of a second", weakWiFi, diagnosis.LocationWiFi)

		upload := computerAtHome(start)
		upload.changeInternet(func(ping testPing) testPing { return ping.losingAtRandom(problem, 0.2, sharedChance(seed)) })
		upload.readLink = func(minuteStartedAt time.Time) link.Sample {
			throughput := link.Throughput{ReceivedBitsPerSecond: 200_000, SentBitsPerSecond: 100_000}
			if problem.contains(minuteStartedAt) {
				throughput.SentBitsPerSecond = 8_000_000
			}
			return link.Sample{InterfaceName: "en0", Throughput: throughput}
		}
		requireLocation("an upload fills the connection", upload, diagnosis.LocationLoad)
	}
}
