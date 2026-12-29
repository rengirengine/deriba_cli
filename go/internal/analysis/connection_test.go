package analysis

import (
	"math"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// twoSilentTargets returns the facts about a router and two targets on the internet. The internet targets
// lost the given percentages of pings, and their silences do not have an end.
func twoSilentTargets(silenceStart float64, lossPercents ...float64) Facts {
	home := network("en0", true, "192.168.1.1")
	return Facts{
		Window: windowOfMinutes(len(lossPercents)),
		Now:    now,
		Targets: []Target{
			newTarget("Local.Router", "192.168.1.1", 3, make([]float64, len(lossPercents))...),
			newTarget("Internet.A", "192.0.2.1", 12, lossPercents...),
			newTarget("Internet.B", "192.0.2.2", 20, lossPercents...),
		},
		Records: pinglog.SilenceHistory{
			Networks: []*pinglog.NetworkRecord{networkSince(secondsAgo(10_000), home)},
			Silences: []*pinglog.SilenceRecord{
				newSilenceRecord("Internet.A", "192.0.2.1", silenceStart, 0, home),
				newSilenceRecord("Internet.B", "192.0.2.2", silenceStart, 0, home),
			},
		},
	}
}

// requireOneOutage checks that the document contains one incident with this period.
func requireOneOutage(t *testing.T, document OutagesDocument, start float64, end float64, isOngoing bool) {
	t.Helper()
	if len(document.Incidents) != 1 {
		t.Fatalf("the incidents are %+v, want one", document.Incidents)
	}
	incident := document.Incidents[0]
	if incident.StartUnixSeconds != start || incident.EndUnixSeconds != end || incident.IsOngoing != isOngoing {
		t.Errorf("the outage lasts from %v to %v (ongoing: %v), want %v to %v (ongoing: %v)",
			incident.StartUnixSeconds, incident.EndUnixSeconds, incident.IsOngoing, start, end, isOngoing)
	}
}

func TestASilenceEndsWithALaterAnswer(t *testing.T) {
	// The records with the ends of the silences are missing.
	facts := twoSilentTargets(secondsAgo(300), 0, 100, 100, 50, 0, 0)
	document := Outages(facts)
	requireOneOutage(t, document, secondsAgo(300), secondsAgo(150), false)
	// The targets have not responded again.
	facts = twoSilentTargets(secondsAgo(300), 0, 100, 100, 100, 100, 100)
	requireOneOutage(t, Outages(facts), secondsAgo(300), secondsAgo(0), true)
}

func TestTheTimeAfterTheLastMinuteIsMeasured(t *testing.T) {
	// Internet.B is dead. The latest minute of all targets ended 70 seconds ago.
	facts := twoSilentTargets(secondsAgo(300), 0, 0, 0, 0, 0, 0)
	facts.Targets[2] = newTarget("Internet.B", "192.0.2.2", 20, 0, 100, 100, 100, 100, 100)
	facts.Records.Silences = facts.Records.Silences[1:]
	facts.Now = now.Add(70 * time.Second)
	facts.Window = Window{Start: facts.Now.Add(-time.Minute), End: facts.Now}
	document := Outages(facts)
	if len(document.Incidents) != 0 {
		t.Errorf("the incidents are %+v, want none, because the recorder would have written a silence of Internet.A", document.Incidents)
	}
}

func TestTheWindowHasWholeSeconds(t *testing.T) {
	facts := twoSilentTargets(secondsAgo(120), 0, 0, 0, 100, 100)
	facts.Now = now.Add(20*time.Second + 900*time.Millisecond)
	facts.Window.End = facts.Now
	document := Outages(facts)
	requireOneOutage(t, document, secondsAgo(120), secondsAgo(-20), true)
	if document.WindowEndUnixSeconds != now.Unix()+20 || document.MeasuredSeconds != 5*60+20 {
		t.Errorf("the window ends at %d and has %v measured seconds, want its whole seconds", document.WindowEndUnixSeconds, document.MeasuredSeconds)
	}
}

func TestTheUsualMeasurementsComeFromTheSameNetwork(t *testing.T) {
	home, hotspot := network("en0", true, "192.168.1.1"), network("en0", true, "172.20.10.1")
	vpnAtHome := network("en0", true, "192.168.1.1")
	vpnAtHome.TunnelInterfaceNames = []string{"utun4"}
	const hour = 3600
	target := newTarget("Internet.A", "192.0.2.1", 70, 0)
	var linkRows []LinkRow
	for number := range 20 {
		start := secondsAgo(float64(21-number) * hour)
		medianMilliseconds := 12.0
		sentBitsPerSecond := 50_000_000.0
		if number >= 10 {
			medianMilliseconds = 70
			sentBitsPerSecond = 2_000_000
		}
		period := outage.Period{StartUnixSeconds: start, EndUnixSeconds: start + hour}
		target.Hours = append(target.Hours, Row{Row: outage.Row{
			Period:             period,
			Pings:              60,
			MeasuredSeconds:    hour,
			MedianMilliseconds: medianMilliseconds,
		}})
		linkRows = append(linkRows, LinkRow{Period: period, KnownMinutes: 60, SentBitsPerSecond: sentBitsPerSecond})
	}
	connection := newConnection(Facts{
		Window:   windowOfMinutes(1),
		Now:      now,
		Targets:  []Target{target},
		LinkRows: linkRows,
		Records: pinglog.SilenceHistory{Networks: []*pinglog.NetworkRecord{
			networkSince(secondsAgo(50*hour), home),
			networkSince(secondsAgo(15*hour), vpnAtHome),
			networkSince(secondsAgo(11.5*hour), hotspot),
		}},
	})
	for _, testCase := range []struct {
		name        string
		network     pinglog.NetworkDocument
		wantMedian  float64
		wantHighest float64
	}{
		// The hour of the network change is excluded, because it does not belong to one network completely.
		{name: "at home", network: home, wantMedian: 12, wantHighest: 50_000_000},
		{name: "at the hotspot", network: hotspot, wantMedian: 70, wantHighest: 2_000_000},
		{name: "in a new network", network: network("en0", true, "10.0.0.1"), wantMedian: math.NaN(), wantHighest: math.NaN()},
	} {
		median := connection.targets[0].usualMedianBefore(secondsAgo(0), connection.timeIn(testCase.network))
		highest := connection.linkDuring(connection.window, testCase.network).HighestSentBitsPerSecond
		if !isSameNumber(median, testCase.wantMedian) || !isSameNumber(highest, testCase.wantHighest) {
			t.Errorf("%s: the usual median is %v and the highest rate %v, want %v and %v", testCase.name, median, highest, testCase.wantMedian, testCase.wantHighest)
		}
	}
}

func isSameNumber(first float64, second float64) bool {
	return first == second || math.IsNaN(first) && math.IsNaN(second)
}

func TestDiagnoseReadsTheTimeOfAnOutageThatGoesOn(t *testing.T) {
	// The outage began 100 seconds ago. A website responded before it, and the next request to the website is
	// still pending.
	facts := twoSilentTargets(secondsAgo(100), 0, 0, 0, 200/3.0, 100)
	page := newTarget("Internet.Page", "192.0.2.80", 80, 0, 0, 0)
	page.IntervalSeconds = 60
	for index := range page.Rows {
		page.Rows[index].Pings = 1
		page.Rows[index].StartUnixSeconds -= 120
		page.Rows[index].EndUnixSeconds -= 120
	}
	facts.Targets = append(facts.Targets, page)
	for index := range facts.Targets {
		facts.Targets[index].Statistics = record.Statistics{Sent: 300, MeasuredSeconds: 300, MedianMilliseconds: 12}
	}
	document := Diagnose(facts)
	if document.Location != diagnosis.LocationProvider || document.Severity != diagnosis.SeverityDown {
		t.Errorf("the location is %s with the severity %s, want a provider that is down: %q", document.Location, document.Severity, document.Explanation)
	}
	var states []diagnosis.State
	for _, target := range document.Targets {
		states = append(states, target.State)
	}
	if states[0] != diagnosis.StateOK || states[1] != diagnosis.StateDown || states[2] != diagnosis.StateDown || states[3] != diagnosis.StateUnknown {
		t.Errorf("the states are %v, want a router that answers, two targets that are down and one without an answer since the start", states)
	}
}

func TestAnOutageInANewNetworkNeedsTimeToShowItsPlace(t *testing.T) {
	for _, testCase := range []struct {
		seconds      float64
		lossPercents []float64
		age          time.Duration
		want         diagnosis.Location
	}{
		// The network may block pings, and the website has not been requested yet.
		{seconds: 90, lossPercents: []float64{0, 0, 0, 50, 100}, want: diagnosis.LocationUnknown},
		{seconds: 150, lossPercents: []float64{0, 0, 50, 100, 100}, want: diagnosis.LocationProvider},
		// The outage ended together with the window, one hour ago.
		{seconds: 90, lossPercents: []float64{0, 0, 0, 50, 100}, age: time.Hour, want: diagnosis.LocationProvider},
	} {
		facts := twoSilentTargets(secondsAgo(testCase.seconds), testCase.lossPercents...)
		work := network("en5", false, "192.168.1.1")
		facts.Records.Networks = append(facts.Records.Networks, networkSince(secondsAgo(testCase.seconds), work))
		// Now has a fraction of a second, unlike the end of the window.
		facts.Now = now.Add(testCase.age + 450*time.Millisecond)
		facts.Window.End = facts.Now.Add(-testCase.age)
		end := secondsAgo(0)
		if testCase.age > 0 {
			facts.Records.Silences[0].EndedUnixSeconds = &end
			facts.Records.Silences[1].EndedUnixSeconds = &end
		}
		document := Diagnose(facts)
		if document.Location != testCase.want || document.Severity != diagnosis.SeverityDown {
			t.Errorf("%v after an outage that lasted %v s since the change, the location is %s with the severity %s, want %s: %q",
				testCase.age, testCase.seconds, document.Location, document.Severity, testCase.want, document.Explanation)
		}
	}
}

func TestMeasurementsAfterThePresentTimeDoNotCount(t *testing.T) {
	// The clock was fast when the targets lost the pings of the last three minutes. The corrected time is 20
	// seconds after the start of the first of these minutes.
	facts := twoSilentTargets(secondsAgo(150), 0, 0, 0, 0, 0, 100, 100, 100)
	facts.Now = now.Add(-160 * time.Second)
	facts.Window = Window{Start: facts.Now.Add(-5 * time.Minute), End: facts.Now}
	document := Outages(facts)
	if len(document.Incidents) != 0 {
		t.Errorf("the incidents are %+v, want none before the present time", document.Incidents)
	}
	// A silence that began before the current time ends at the current time.
	for _, silence := range facts.Records.Silences {
		end := secondsAgo(0)
		silence.StartedUnixSeconds = secondsAgo(180)
		silence.EndedUnixSeconds = &end
	}
	requireOneOutage(t, Outages(facts), secondsAgo(180), secondsAgo(160), true)
}

func TestThePlaceOfAPacketLossNeedsTheWholePeriod(t *testing.T) {
	for _, testCase := range []struct {
		name               string
		routerLossPercents []float64
		want               diagnosis.Location
	}{
		{name: "the router answers", routerLossPercents: []float64{0, 0, 0, 0, 0}, want: diagnosis.LocationProvider},
		{name: "the router loses a few pings", routerLossPercents: []float64{0, 5, 0, 0, 0}, want: diagnosis.LocationProvider},
		{name: "the router loses pings in the same minutes", routerLossPercents: []float64{20, 0, 20, 0, 20}, want: diagnosis.LocationWiFi},
		{name: "the router loses pings in the other minutes", routerLossPercents: []float64{0, 20, 0, 20, 0}, want: diagnosis.LocationUnknown},
	} {
		home := network("en0", true, "192.168.1.1")
		document := Outages(Facts{
			Window: windowOfMinutes(5),
			Now:    now,
			Targets: []Target{
				newTarget("Local.Router", "192.168.1.1", 3, testCase.routerLossPercents...),
				newTarget("Internet.A", "192.0.2.1", 12, 20, 0, 20, 0, 20),
				newTarget("Internet.B", "192.0.2.2", 20, 20, 0, 20, 0, 20),
			},
			Records: pinglog.SilenceHistory{Networks: []*pinglog.NetworkRecord{networkSince(secondsAgo(10_000), home)}},
		})
		if len(document.Incidents) != 1 || document.Incidents[0].Location != testCase.want {
			t.Errorf("%s: the incidents are %+v, want one with the location %s", testCase.name, document.Incidents, testCase.want)
		}
	}
}

// If a weak Wi-Fi connection loses most pings, all targets can be silent simultaneously by chance. Such
// seconds alone do not reveal the location of the problem.
func TestTheMinutesWithLossShowThePlaceIfTheyLastTwiceAsLong(t *testing.T) {
	incident := outage.Incident{SilentTime: outage.Periods{{StartUnixSeconds: 0, EndUnixSeconds: 60}}}
	for lossySeconds, want := range map[float64]bool{119: false, 120: true} {
		incident.LossyTime = outage.Periods{{StartUnixSeconds: 60, EndUnixSeconds: 60 + lossySeconds}}
		if isMostlyLossy(incident) != want {
			t.Errorf("the loss lasts for %v seconds next to a minute of silence, and isMostlyLossy returned %v", lossySeconds, !want)
		}
	}
}

// The first silence shows that the network was lost. An earlier version of the recorder did not set
// FollowsNetworkLoss in the second one.
func TestALossOfTheNetworkIsAPossibleRestart(t *testing.T) {
	facts := twoSilentTargets(secondsAgo(120), 0, 0, 100, 100, 100)
	for _, target := range facts.Targets[1:] {
		silence := newSilenceRecord(target.TargetIdentifier, target.Rows[0].Address, secondsAgo(180), 60, pinglog.NetworkDocument{})
		facts.Records.Silences = append(facts.Records.Silences, silence)
	}
	incidents := Outages(facts).Incidents
	if len(incidents) != 2 || incidents[0].Location != diagnosis.LocationNotConnected || incidents[1].Location != diagnosis.LocationUnknown {
		t.Errorf("the incidents are %+v, want a time without a network and an outage with an unknown place", incidents)
	}
}

func TestTheHarmlessLossOfTheRouter(t *testing.T) {
	lossPercents := func(lossPercent float64) []float64 {
		return []float64{0, lossPercent, lossPercent, lossPercent, lossPercent, 0}
	}
	for _, testCase := range []struct {
		name                string
		routerLossPercent   float64
		internetLossPercent float64
		want                float64
	}{
		{name: "the internet answers", routerLossPercent: 50, internetLossPercent: 0, want: 40},
		{name: "the internet loses a few pings", routerLossPercent: 50, internetLossPercent: 6, want: 40},
		{name: "the internet loses pings as well", routerLossPercent: 50, internetLossPercent: 7, want: 0},
		{name: "the router loses a few pings", routerLossPercent: 6, internetLossPercent: 0, want: 0},
	} {
		connection := newConnection(Facts{
			Window: windowOfMinutes(6),
			Now:    now,
			Targets: []Target{
				newTarget("Local.Router", "192.168.1.1", 3, lossPercents(testCase.routerLossPercent)...),
				newTarget("Internet.A", "192.0.2.1", 12, lossPercents(testCase.internetLossPercent)...),
				newTarget("Internet.Dead", "192.0.2.2", 20, 100, 100, 100, 100, 100, 100),
			},
		})
		got := connection.harmlessLoss(connection.targets[0].all, secondsAgo(0))
		if math.Abs(got-testCase.want) > 0.001 {
			t.Errorf("%s: the harmless loss is %v%%, want %v%%", testCase.name, got, testCase.want)
		}
	}
}

// A router that has never responded from an address may ignore pings, although the same target responded in
// another network.
func TestARouterThatHasNotAnsweredFromItsAddress(t *testing.T) {
	home, hotel := "192.168.1.1", "10.0.0.1"
	target := measuredTarget{answeredAddresses: map[string]bool{home: true}}
	for _, testCase := range []struct {
		name    string
		address string
		layer   diagnosis.Layer
		want    bool
	}{
		{name: "the router at home", address: home, layer: diagnosis.LayerRouter, want: false},
		{name: "the router of a hotel", address: hotel, layer: diagnosis.LayerRouter, want: true},
		{name: "a router whose address is unknown", address: "", layer: diagnosis.LayerRouter, want: false},
		{name: "a server with several addresses", address: hotel, layer: diagnosis.LayerInternet, want: false},
	} {
		if got := target.wasSilentBefore(secondsAgo(0), testCase.address, testCase.layer); got != testCase.want {
			t.Errorf("%s: wasSilentBefore returned %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

// The longer part determines the diagnosis and the reason of the joined problem.
func TestTheReasonOfAProblemThatGoesOn(t *testing.T) {
	const restart = "The router responded again."
	newPart := func(start float64, end float64, reason string) problem {
		return problem{
			Incident:     outage.Incident{Period: outage.Period{StartUnixSeconds: start, EndUnixSeconds: end}},
			shownSeconds: end - start,
			diagnosis:    diagnosis.Diagnosis{Location: diagnosis.LocationUnknown},
			isExplained:  reason != "",
			reason:       reason,
		}
	}
	for _, test := range []struct {
		name  string
		parts []problem
		want  string
	}{
		{"a long loss after the minutes of a restart", []problem{newPart(0, 60, restart), newPart(60, 900, "")}, ""},
		{"a short loss after the minutes of a restart", []problem{newPart(0, 300, restart), newPart(300, 400, "")}, restart},
	} {
		joined := joinProblems(test.parts)
		if len(joined) != 1 || joined[0].reason != test.want || joined[0].isExplained != (test.want != "") {
			t.Errorf("%s: got %+v, want one problem with the reason %q", test.name, joined, test.want)
		}
	}
}
