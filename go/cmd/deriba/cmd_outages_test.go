package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/sampler"
)

// startOfMeasurements returns a whole hour of yesterday. The history of that time still has one row per
// minute.
func startOfMeasurements() time.Time {
	return time.Now().Truncate(time.Hour).Add(-24 * time.Hour)
}

// computerAtHome returns a computer that measures its router and two targets on the internet for an hour
// without losses.
func computerAtHome(start time.Time) testComputer {
	return testComputer{
		start: start,
		end:   start.Add(time.Hour),
		targets: []testTarget{
			{identifier: "Local.Router", host: "_gateway", address: "192.168.1.1", ping: answersAfter(3)},
			{identifier: "Internet.A", host: "192.0.2.1", ping: answersAfter(12)},
			{identifier: "Internet.B", host: "b.example.com", address: "192.0.2.2", ping: answersAfter(20)},
		},
	}
}

func (computer *testComputer) target(identifier string) *testTarget {
	for index := range computer.targets {
		if computer.targets[index].identifier == identifier {
			return &computer.targets[index]
		}
	}
	panic("the invented computer does not measure " + identifier)
}

// changeTargets applies change to the pings of all targets whose identifiers begin with prefix.
func (computer *testComputer) changeTargets(prefix string, change func(testPing) testPing) {
	for index := range computer.targets {
		if strings.HasPrefix(computer.targets[index].identifier, prefix) {
			computer.targets[index].ping = change(computer.targets[index].ping)
		}
	}
}

func (computer *testComputer) changeInternet(change func(testPing) testPing) {
	computer.changeTargets("Internet.", change)
}

// disconnectIn simulates a period without a network.
func (computer *testComputer) disconnectIn(period testPeriod) {
	computer.networks = append(computer.allNetworks(),
		testNetwork{since: period.start, document: noNetwork()}, testNetwork{since: period.end, document: homeWiFi()})
	computer.changeTargets("", func(ping testPing) testPing {
		return ping.notSentIn(period, sampler.ReasonNoRoute, "no route to host")
	})
}

// loseInternet loses all pings to the internet between two offsets from the start in seconds.
func (computer *testComputer) loseInternet(first float64, last float64) {
	computer.changeInternet(func(ping testPing) testPing {
		return ping.silentIn(minutesAfter(computer.start, first/60, last/60))
	})
}

// readOutages returns the document of `deriba outages --json` for a window.
func readOutages(t *testing.T, home string, start time.Time, end time.Time, otherArguments ...string) analysis.OutagesDocument {
	t.Helper()
	arguments := []string{"outages", "--since", start.Format(time.RFC3339), "--until", end.Format(time.RFC3339), "--json"}
	r := runCLI(t, home, append(arguments, otherArguments...)...)
	requireSuccess(t, r)
	var document analysis.OutagesDocument
	err := json.Unmarshal([]byte(r.stdout), &document)
	if err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	return document
}

// wantedIncident is an expected incident. The times are in seconds after the start of the measurements.
type wantedIncident struct {
	kind     outage.Kind
	start    float64
	end      float64
	down     float64
	location diagnosis.Location
}

func requireIncidents(t *testing.T, document analysis.OutagesDocument, start time.Time, wanted []wantedIncident) {
	t.Helper()
	var got []wantedIncident
	downSeconds := 0.0
	for _, incident := range document.Incidents {
		got = append(got, wantedIncident{
			kind:     incident.Kind,
			start:    incident.StartUnixSeconds - float64(start.Unix()),
			end:      incident.EndUnixSeconds - float64(start.Unix()),
			down:     incident.DownSeconds,
			location: incident.Location,
		})
		downSeconds += incident.DownSeconds
	}
	if !slices.Equal(got, wanted) {
		t.Errorf("the incidents are\n%+v\nwant\n%+v", got, wanted)
	}
	if document.DownSeconds != downSeconds {
		t.Errorf("the connection was down for %v seconds, and the outages last for %v", document.DownSeconds, downSeconds)
	}
}

func TestOutagesFindsTheProblemsOfAnHour(t *testing.T) {
	start := startOfMeasurements()
	seconds := func(first float64, last float64) testPeriod {
		return minutesAfter(start, first/60, last/60)
	}
	cases := []struct {
		name   string
		change func(computer *testComputer)
		want   []wantedIncident
	}{
		{name: "everything answers", change: func(*testComputer) {}},
		{
			name: "an outage of the provider while the router loses 5 % of its pings",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				router := computer.target("Local.Router")
				router.ping = router.ping.losingIn(seconds(0, 3600), 20)
			},
			want: []wantedIncident{{outage.Outage, 600, 1200, 600, diagnosis.LocationProvider}},
		},
		{
			name: "an outage while the router never answers",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				router := computer.target("Local.Router")
				router.ping = router.ping.silentIn(seconds(0, 3600))
			},
			want: []wantedIncident{{outage.Outage, 600, 1200, 600, diagnosis.LocationUnknown}},
		},
		{
			name: "an outage while the computer blocks the pings to the router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				router := computer.target("Local.Router")
				router.ping = router.ping.notSentIn(seconds(0, 3600), sampler.ReasonBlocked, "operation not permitted")
			},
			want: []wantedIncident{{outage.Outage, 600, 1200, 600, diagnosis.LocationUnknown}},
		},
		{
			name: "an outage of the router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 1200)
				router := computer.target("Local.Router")
				router.ping = router.ping.silentIn(seconds(600, 1200))
			},
			want: []wantedIncident{{outage.Outage, 600, 1200, 600, diagnosis.LocationWiFi}},
		},
		{
			name: "a router with a name and a target on the internet with the name of a router",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 660)
				computer.target("Local.Router").host = "fritz.box"
				computer.target("Internet.B").host = "router"
			},
			want: []wantedIncident{{outage.Outage, 600, 660, 60, diagnosis.LocationProvider}},
		},
		{
			name:   "an outage of ten seconds",
			change: func(computer *testComputer) { computer.loseInternet(605, 615) },
			want:   []wantedIncident{{outage.Outage, 605, 615, 10, diagnosis.LocationProvider}},
		},
		{
			name: "an outage across the end of an hour",
			change: func(computer *testComputer) {
				computer.end = start.Add(90 * time.Minute)
				computer.loseInternet(3590, 3700)
			},
			want: []wantedIncident{{outage.Outage, 3590, 3700, 110, diagnosis.LocationProvider}},
		},
		{
			name: "two outages 40 seconds apart, and one 90 seconds later",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 630)
				computer.loseInternet(670, 700)
				computer.loseInternet(790, 800)
			},
			want: []wantedIncident{
				{outage.Outage, 600, 700, 60, diagnosis.LocationProvider},
				{outage.Outage, 790, 800, 10, diagnosis.LocationProvider},
			},
		},
		{
			name: "one silent target of three",
			change: func(computer *testComputer) {
				computer.targets = append(computer.targets, testTarget{identifier: "Internet.C", host: "192.0.2.3", ping: answersAfter(30).silentIn(seconds(600, 1800))})
			},
		},
		{
			name: "a server for names that answers during the first two silences of the pings",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 660)
				computer.loseInternet(900, 920)
				computer.loseInternet(1200, 1220)
				computer.targets = append(computer.targets, testTarget{
					identifier: "Names.Server",
					host:       "192.0.2.53",
					interval:   10 * time.Second,
					ping:       answersAfter(15).silentIn(seconds(1200, 1220)),
				})
			},
			want: []wantedIncident{{outage.Outage, 1200, 1220, 20, diagnosis.LocationProvider}},
		},
		{
			name:   "the Wi-Fi is off",
			change: func(computer *testComputer) { computer.disconnectIn(seconds(600, 900)) },
			want:   []wantedIncident{{outage.NotConnected, 600, 900, 0, diagnosis.LocationNotConnected}},
		},
		{
			name: "packet loss over three minutes, and over one minute",
			change: func(computer *testComputer) {
				computer.changeInternet(func(ping testPing) testPing {
					return ping.losingIn(seconds(600, 780), 10).losingIn(seconds(1800, 1860), 10)
				})
			},
			want: []wantedIncident{{outage.PacketLoss, 600, 780, 0, diagnosis.LocationProvider}},
		},
		{
			name: "a sleep between two lossy minutes",
			change: func(computer *testComputer) {
				computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(seconds(600, 900), 10) })
				computer.sleeps = []testPeriod{seconds(660, 840)}
			},
		},
		{
			name: "a sleep during an outage",
			change: func(computer *testComputer) {
				computer.loseInternet(540, 1080)
				computer.sleeps = []testPeriod{seconds(600, 900)}
			},
			want: []wantedIncident{
				{outage.Outage, 540, 600, 60, diagnosis.LocationProvider},
				{outage.Outage, 960, 1080, 120, diagnosis.LocationProvider},
			},
		},
		{
			name: "a VPN",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 660)
				network := homeWiFi()
				network.TunnelInterfaceNames = []string{"utun4"}
				computer.networks = []testNetwork{{since: start, document: network}}
			},
			want: []wantedIncident{{outage.Outage, 600, 660, 60, diagnosis.LocationVPNOrProvider}},
		},
		{
			name: "one target alone",
			change: func(computer *testComputer) {
				computer.loseInternet(600, 660)
				computer.targets = computer.targets[1:2]
			},
			want: []wantedIncident{{outage.Outage, 600, 660, 60, diagnosis.LocationUnknown}},
		},
		{
			name: "targets in the local network alone",
			change: func(computer *testComputer) {
				router := computer.target("Local.Router")
				router.ping = router.ping.silentIn(seconds(600, 660))
				computer.targets = computer.targets[:1]
			},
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

func TestOutagesOfASlowTarget(t *testing.T) {
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.loseInternet(600, 620)
	computer.targets = append(computer.targets, testTarget{
		identifier: "Names.Server",
		host:       "192.0.2.53",
		interval:   10 * time.Second,
		ping:       answersAfter(15).silentIn(minutesAfter(start, 10, 10+1.0/3)),
	})
	home := computer.install(t)
	document := readOutages(t, home, start, computer.end)
	requireIncidents(t, document, start, []wantedIncident{{outage.Outage, 600, 620, 20, diagnosis.LocationProvider}})
	if t.Failed() {
		return
	}
	states := map[string]diagnosis.State{}
	for _, target := range document.Incidents[0].Targets {
		states[target.TargetIdentifier] = target.State
	}
	want := map[string]diagnosis.State{
		"Local.Router": diagnosis.StateOK,
		"Internet.A":   diagnosis.StateDown,
		"Internet.B":   diagnosis.StateDown,
		// Two lost pings are not a silence.
		"Names.Server": diagnosis.StateUnknown,
	}
	if !maps.Equal(states, want) {
		t.Errorf("the states of the targets are %v, want %v", states, want)
	}
}

func TestOutagesWithATargetThatWasAddedOrRemoved(t *testing.T) {
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.end = start.Add(30 * time.Minute)
	// Internet.B is measured only in the first half, and Internet.C only in the second half. The other targets
	// on the internet are silent twice.
	other := computer.target("Internet.A")
	other.ping = other.ping.silentIn(minutesAfter(start, 10, 11)).silentIn(minutesAfter(start, 40, 41))
	computer.targets = append(computer.targets, testTarget{identifier: "Internet.D", host: "192.0.2.4", ping: other.ping})
	home := computer.install(t)
	later := computer
	later.start, later.end = computer.end, start.Add(time.Hour)
	later.targets = slices.Clone(computer.targets)
	*later.target("Internet.B") = testTarget{
		identifier: "Internet.C",
		host:       "192.0.2.3",
		ping:       answersAfter(30).silentIn(minutesAfter(start, 40, 41)),
	}
	later.record(t, dataDirectoryIn(home))
	writeConfig(t, home, later.configuration())

	document := readOutages(t, home, start, later.end)
	requireIncidents(t, document, start, []wantedIncident{{outage.Outage, 2400, 2460, 60, diagnosis.LocationProvider}})
	var targetIdentifiers []string
	for _, target := range document.Targets {
		targetIdentifiers = append(targetIdentifiers, target.TargetIdentifier)
	}
	want := []string{"Local.Router", "Internet.A", "Internet.C", "Internet.D", "Internet.B"}
	if !slices.Equal(targetIdentifiers, want) {
		t.Errorf("the targets are %v, want those of the configuration and the removed one: %v", targetIdentifiers, want)
	}
}

func TestOutagesWhileTheRecorderDoesNotRun(t *testing.T) {
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.end = start.Add(20 * time.Minute)
	computer.loseInternet(900, 2100)
	home := computer.install(t)
	later := computer
	later.start, later.end = start.Add(30*time.Minute), start.Add(time.Hour)
	later.record(t, dataDirectoryIn(home))
	requireIncidents(t, readOutages(t, home, start, later.end), start, []wantedIncident{
		{outage.Outage, 900, 1200, 300, diagnosis.LocationProvider},
		// The lost pings of the first minute after the restart are not counted.
		{outage.Outage, 1860, 2100, 240, diagnosis.LocationProvider},
	})
}

func TestOutagesAtTheEdgesOfAWindow(t *testing.T) {
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.loseInternet(600, 1200)
	home := computer.install(t)
	document := readOutages(t, home, start.Add(15*time.Minute), start.Add(40*time.Minute))
	requireIncidents(t, document, start, []wantedIncident{{outage.Outage, 900, 1200, 300, diagnosis.LocationProvider}})
	document = readOutages(t, home, start.Add(5*time.Minute), start.Add(12*time.Minute))
	requireIncidents(t, document, start, []wantedIncident{{outage.Outage, 600, 720, 120, diagnosis.LocationProvider}})
	if document.Incidents[0].IsOngoing {
		t.Error("the outage goes on, although it ended after the window")
	}
}

func TestOutagesThatGoOn(t *testing.T) {
	computer := computerAtHome(time.Now().Truncate(time.Minute).Add(-time.Hour))
	computer.loseInternet(3000, 3600)
	home := computer.install(t)
	document := readOutages(t, home, computer.start, time.Now())
	if len(document.Incidents) != 1 || !document.Incidents[0].IsOngoing || document.Incidents[0].EndUnixSeconds < float64(computer.end.Unix()) {
		t.Errorf("the incidents are %+v, want an outage that lasts until now", document.Incidents)
	}

	// The recorder stopped ten minutes ago.
	computer = computerAtHome(time.Now().Truncate(time.Minute).Add(-70 * time.Minute))
	computer.loseInternet(3000, 3600)
	home = computer.install(t)
	document = readOutages(t, home, computer.start, time.Now())
	requireIncidents(t, document, computer.start, []wantedIncident{{outage.Outage, 3000, 3600, 600, diagnosis.LocationProvider}})
	if len(document.Incidents) == 1 && document.Incidents[0].IsOngoing {
		t.Error("the outage goes on, although the recorder does not run")
	}
}

func TestOutagesBeforeTheLastNinetyDays(t *testing.T) {
	start := time.Now().Truncate(time.Hour).Add(-100 * 24 * time.Hour)
	computer := computerAtHome(start)
	computer.end = start.Add(3 * time.Hour)
	computer.loseInternet(600, 720)
	computer.changeInternet(func(ping testPing) testPing { return ping.losingIn(minutesAfter(start, 60, 120), 10) })
	home := computer.install(t)
	document := readOutages(t, home, start, computer.end)
	requireIncidents(t, document, start, []wantedIncident{
		{outage.Outage, 600, 720, 120, diagnosis.LocationProvider},
		{outage.PacketLoss, 3600, 7200, 0, diagnosis.LocationProvider},
	})
	if document.OnlyHoursUntilUnixSeconds == nil || *document.OnlyHoursUntilUnixSeconds < computer.end.Unix() {
		t.Errorf("the minutes begin at %v, want a time after the window", document.OnlyHoursUntilUnixSeconds)
	}
	// The outage is in the same hour as the start of the window, but before it.
	document = readOutages(t, home, start.Add(30*time.Minute), start.Add(time.Hour))
	requireIncidents(t, document, start, nil)
}
