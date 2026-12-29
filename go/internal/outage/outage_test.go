package outage

import (
	"slices"
	"testing"
	"time"
)

// startSeconds is the Unix time at which the test data begins. It is a whole hour.
const startSeconds = 499_368 * 3600.0

// at returns the period between two offsets from startSeconds.
func at(first float64, last float64) Period {
	return Period{StartUnixSeconds: startSeconds + first, EndUnixSeconds: startSeconds + last}
}

// testTarget describes the simulated measurements of a target.
type testTarget struct {
	// interval is the time between two pings in seconds. 0 means one second.
	interval float64
	// measured contains the whole minutes with measurements. nil means the first hour.
	measured []Period
	silences []Period
	// isWithoutNetwork is true if the computer was not connected during the silences.
	isWithoutNetwork bool
	// lossPercents maps the number of a minute to the loss outside the silences.
	lossPercents map[int]float64
	// unwritten is the time after the last row in which the target was measured.
	unwritten Period
}

func lossIn(first int, last int, lossPercent float64) map[int]float64 {
	lossPercents := map[int]float64{}
	for number := first; number <= last; number++ {
		lossPercents[number] = lossPercent
	}
	return lossPercents
}

// target returns the measurements in rows of one minute.
func (test testTarget) target() Target {
	interval := max(test.interval, 1)
	measured := test.measured
	if measured == nil {
		measured = []Period{at(0, 3600)}
	}
	target := Target{IntervalSeconds: interval, UnwrittenTime: test.unwritten}
	for _, silence := range test.silences {
		target.Silences = append(target.Silences, Silence{
			Period:     silence,
			HasNetwork: !test.isWithoutNetwork,
			LostPings:  silence.Seconds() / interval,
		})
	}
	for _, period := range measured {
		for minute := period.StartUnixSeconds; minute < period.EndUnixSeconds; minute += 60 {
			row := Row{
				Period:          Period{StartUnixSeconds: minute, EndUnixSeconds: minute + 60},
				Pings:           60 / interval,
				MeasuredSeconds: 60,
			}
			silentSeconds := NewPeriods(test.silences...).Within(row.Period).Seconds()
			lostSeconds := silentSeconds + (60-silentSeconds)*test.lossPercents[int(minute-startSeconds)/60]/100
			row.LostPings = lostSeconds / interval
			row.LossPercent = 100 * lostSeconds / 60
			target.Rows = append(target.Rows, row)
		}
	}
	return target
}

func targetsOf(tests ...testTarget) []Target {
	var targets []Target
	for _, test := range tests {
		targets = append(targets, test.target())
	}
	return targets
}

func find(tests ...testTarget) []Incident {
	return Find(targetsOf(tests...))
}

// requireOutages checks that the incidents are exactly these outages without packet loss.
func requireOutages(t *testing.T, name string, incidents []Incident, want ...Period) {
	t.Helper()
	var got []Period
	for _, incident := range incidents {
		if incident.Kind != Outage || !slices.Equal(incident.SilentTime, Periods{incident.Period}) || len(incident.LossyTime) > 0 {
			t.Errorf("%s: Find returned %+v, want only outages", name, incident)
		}
		got = append(got, incident.Period)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the outages are %v, want %v", name, got, want)
	}
}

func TestAnOutageIsTheTimeInWhichNoTargetAnswers(t *testing.T) {
	requireOutages(t, "ten seconds",
		find(testTarget{silences: []Period{at(600, 610.5)}}, testTarget{silences: []Period{at(600.25, 610)}}), at(600.25, 610))
	twoHours := []Period{at(0, 7200)}
	silent := testTarget{measured: twoHours, silences: []Period{at(3590, 3700)}}
	requireOutages(t, "across the end of an hour", find(silent, silent), at(3590, 3700))
	requireOutages(t, "one target alone", find(testTarget{silences: []Period{at(600, 604)}}), at(600, 604))
	requireOutages(t, "silences that overlap for a moment",
		find(testTarget{silences: []Period{at(600, 604)}}, testTarget{silences: []Period{at(602.5, 606)}}))
	requireOutages(t, "one silent target of three",
		find(testTarget{silences: []Period{at(600, 1200)}}, testTarget{}, testTarget{}))
	requireOutages(t, "no targets", find())
	requireOutages(t, "no measurements", find(testTarget{measured: []Period{}}))
	silent = testTarget{silences: []Period{at(-7200, 300)}}
	requireOutages(t, "an outage that is older than the rows", find(silent, silent), at(-7200, 300))
}

func TestOutagesThatFollowEachOtherAreOneIncident(t *testing.T) {
	silences := []Period{at(600, 610), at(650, 660)}
	incidents := find(testTarget{silences: silences}, testTarget{silences: silences})
	if len(incidents) != 1 || incidents[0].Period != at(600, 660) || !slices.Equal(incidents[0].SilentTime, silences) {
		t.Errorf("40 seconds apart: %+v, want one incident with two outages", incidents)
	}
	silences = []Period{at(600, 610), at(700, 710)}
	requireOutages(t, "90 seconds apart", find(testTarget{silences: silences}, testTarget{silences: silences}), silences...)
}

func TestASlowerTargetRefutesASilence(t *testing.T) {
	silentIn := func(first float64, last float64) testTarget {
		return testTarget{silences: []Period{at(first, last)}}
	}
	nameServer := testTarget{interval: 10}
	requireOutages(t, "it answers for a minute", find(silentIn(600, 660), silentIn(600, 660), nameServer))
	nameServer.silences = []Period{at(605, 655)}
	requireOutages(t, "it is silent as well", find(silentIn(600, 660), silentIn(600, 660), nameServer), at(600, 660))
	nameServer = testTarget{interval: 10, lossPercents: lossIn(10, 10, 100.0/3)}
	requireOutages(t, "it lost two pings", find(silentIn(600, 620), silentIn(600, 620), nameServer), at(600, 620))
	nameServer = testTarget{interval: 10, silences: []Period{at(600, 660)}}
	requireOutages(t, "it is alone", find(nameServer), at(600, 660))
	nameServer = testTarget{interval: 10, measured: []Period{at(0, 600)}, unwritten: at(600, 700)}
	requireOutages(t, "its latest minute is not written", find(silentIn(600, 700), nameServer), at(600, 700))
	nameServer = testTarget{interval: 10, silences: []Period{at(605, 645)}}
	requireOutages(t, "it answers before the others", find(silentIn(600, 720), silentIn(600, 720), nameServer), at(605, 645))

	// An answer in the last ten seconds of a silence may belong to an earlier request.
	page := testTarget{interval: 60}
	requireOutages(t, "a page answers", find(silentIn(590, 670), page))
	requireOutages(t, "a page possibly answered after the silence", find(silentIn(590, 669), page), at(590, 669))
}

// The network blocks pings to the internet, for example in an office. Only the web page shows whether the
// connection works.
func TestANetworkThatBlocksPings(t *testing.T) {
	page := testTarget{interval: 60, silences: []Period{at(1210, 2410)}}
	blocked := testTarget{silences: []Period{at(0, 3600)}}
	requireOutages(t, "the page fails for twenty minutes", find(blocked, blocked, page), at(1210, 2410))
	// The page is not loaded in the last seconds before the computer sleeps.
	page = testTarget{interval: 60, measured: []Period{at(0, 900)}}
	blocked = testTarget{measured: []Period{at(0, 960)}, silences: []Period{at(60, 940)}}
	requireOutages(t, "the computer falls asleep", find(blocked, blocked, page))
	// The recorder does not count pings that are lost in the first minute after a sleep.
	page = testTarget{interval: 60, measured: []Period{at(1800, 1860)}}
	blocked = testTarget{measured: []Period{at(1860, 1920)}, silences: []Period{at(1860, 1980)}}
	requireOutages(t, "the computer is awake since three minutes", find(blocked, blocked, page))
	page.measured = []Period{at(1680, 1740)}
	requireOutages(t, "the page answered long before", find(blocked, blocked, page), at(1860, 1980))
}

func TestATargetThatWasSilentLongBefore(t *testing.T) {
	dead := testTarget{silences: []Period{at(-900_000, 890)}}
	requireOutages(t, "the other target falls silent", find(dead, testTarget{silences: []Period{at(600, 700)}}), at(600, 700))
	// The computer goes to sleep, and the recorder discards the last pings of the other targets.
	asleep := testTarget{measured: []Period{at(0, 840)}}
	requireOutages(t, "the others are not measured anymore", find(dead, asleep, asleep))
	asleep.unwritten = at(840, 900)
	requireOutages(t, "the latest minute is not written", find(dead, asleep, asleep))
	// The dead target responds again before the others.
	dead.silences = []Period{at(-900_000, 650)}
	requireOutages(t, "it responds again", find(dead, testTarget{silences: []Period{at(600, 700)}}), at(600, 650))
	// The page was not measured for a minute, but it responded before that.
	page := testTarget{interval: 60, measured: []Period{at(0, 600), at(660, 3600)}}
	deadPage := testTarget{interval: 60, silences: []Period{at(120, 3600)}}
	requireOutages(t, "the other page is not measured for a minute",
		find(testTarget{silences: []Period{at(610, 3600)}}, page, deadPage))
	// The network begins to block pings, but another page still loads.
	blocked := testTarget{silences: []Period{at(1200, 3600)}}
	deadPage.silences = []Period{at(120, 3600)}
	page = testTarget{interval: 60, measured: []Period{at(1800, 3600)}}
	requireOutages(t, "the pings answered in the meantime", find(blocked, deadPage, page))
	// A target with a tenth of the pings still responds.
	dead.silences = []Period{at(0, 3600)}
	nameServer := testTarget{interval: 10, silences: []Period{at(600, 640)}}
	requireOutages(t, "slower targets work", find(dead, nameServer, testTarget{interval: 10}))
}

func TestOutagesOnBattery(t *testing.T) {
	// The configured interval is one second, but the recorder pings every five seconds on battery power.
	onBattery := func(silence Period) Target {
		target := testTarget{interval: 5, silences: []Period{silence}}.target()
		target.IntervalSeconds = 1
		return target
	}
	first := onBattery(at(600, 615))
	requireOutages(t, "three lost pings", Find([]Target{first, onBattery(at(602.5, 617.5))}), at(602.5, 615))
	second := onBattery(at(607, 622))
	requireOutages(t, "less than two intervals", Find([]Target{first, second}))
	// The computer goes to sleep before the recorder writes the minute.
	first.Rows = nil
	second.Rows = nil
	requireOutages(t, "less than two intervals without a row", Find([]Target{first, second}))
}

// requireDisconnected checks that the incidents are exactly these times without a network.
func requireDisconnected(t *testing.T, name string, incidents []Incident, want ...Period) {
	t.Helper()
	var got []Period
	for _, incident := range incidents {
		if incident.Kind != NotConnected {
			t.Errorf("%s: Find returned %+v, want only times without a network", name, incident)
		}
		got = append(got, incident.Period)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the times without a network are %v, want %v", name, got, want)
	}
}

func TestATimeWithoutANetworkIsNotAnOutage(t *testing.T) {
	silences := []Period{at(610, 1000)}
	disconnected := testTarget{silences: silences, isWithoutNetwork: true}
	requireDisconnected(t, "two targets", find(disconnected, disconnected), silences...)
	dead := testTarget{silences: []Period{at(-900_000, 3600)}}
	requireDisconnected(t, "with a dead server", find(disconnected, dead), silences...)
	disconnected.silences = []Period{at(-7200, 1000)}
	requireDisconnected(t, "older than the rows", find(disconnected, dead), at(-7200, 1000))
	// A target that stopped responding up to 60 seconds earlier has the same problem.
	disconnected.silences = silences
	silentBefore := testTarget{silences: []Period{at(549, 1000)}}
	requireDisconnected(t, "61 seconds after another target", find(disconnected, silentBefore), silences...)
	silentBefore.silences = []Period{at(551, 1000)}
	requireOutages(t, "59 seconds after another target", find(disconnected, silentBefore), silences...)
	disconnected.silences = []Period{at(610, 640), at(690, 1000)}
	requireDisconnected(t, "50 seconds apart", find(disconnected, disconnected), at(610, 1000))
	// The second target requires IPv6, which is not available.
	incidents := find(testTarget{silences: silences}, testTarget{silences: []Period{at(611, 3600)}, isWithoutNetwork: true})
	requireOutages(t, "one target has a network", incidents, at(611, 1000))
}

func TestTheListOfTargetsChanges(t *testing.T) {
	twoHours := []Period{at(0, 7200)}
	silent := testTarget{measured: twoHours, silences: []Period{at(3000, 4200)}}
	requireOutages(t, "a target that was added answers", find(silent, testTarget{measured: []Period{at(3600, 7200)}}), at(3000, 3600))
	requireOutages(t, "a target that was removed answered", find(silent, testTarget{measured: []Period{at(0, 3600)}}))
	added := silent.target().Within(at(3600, 7200))
	requireOutages(t, "all of them are silent", Find([]Target{silent.target(), added}), at(3000, 4200))
	requireOutages(t, "a target is not measured", find(silent, testTarget{measured: []Period{}}), at(3000, 4200))
}

func TestAnIncidentInAWindow(t *testing.T) {
	incident := Incident{
		Period:     at(600, 1000),
		Kind:       Outage,
		SilentTime: Periods{at(620, 640), at(900, 930)},
		LossyTime:  Periods{at(600, 720), at(840, 1000)},
	}
	requirePart := func(name string, window Period, want Incident) {
		t.Helper()
		got, hasProblem := incident.Within(window)
		if !hasProblem || got.Period != want.Period || got.Kind != want.Kind ||
			!slices.Equal(got.SilentTime, want.SilentTime) || !slices.Equal(got.LossyTime, want.LossyTime) {
			t.Errorf("%s: Within = %+v, %v, want %+v", name, got, hasProblem, want)
		}
	}
	requirePart("all of it", at(0, 3600), incident)
	requirePart("the second outage", at(730, 910), Incident{
		Period:     at(840, 910),
		Kind:       Outage,
		SilentTime: Periods{at(900, 910)},
		LossyTime:  Periods{at(840, 910)},
	})
	requirePart("packet loss", at(700, 850), Incident{
		Period:    at(700, 850),
		Kind:      PacketLoss,
		LossyTime: Periods{at(700, 720), at(840, 850)},
	})
	if part, hasProblem := incident.Within(at(720, 840)); hasProblem {
		t.Errorf("between the losses, Within = %+v, want nothing", part)
	}
}

func TestTheMeasuredTime(t *testing.T) {
	requireSeconds := func(name string, targets []Target, silentTime Periods, window Period, want float64) {
		t.Helper()
		if got := MeasuredSeconds(targets, silentTime, window); got != want {
			t.Errorf("%s: the targets were measured for %v seconds, want %v", name, got, want)
		}
	}
	requireSeconds("two targets", targetsOf(testTarget{}, testTarget{}), nil, at(0, 7200), 3600)
	awake := testTarget{measured: []Period{at(0, 900), at(1800, 3600)}}
	requireSeconds("a sleep", targetsOf(awake, awake), nil, at(0, 3600), 2700)
	requireSeconds("a window that begins in a minute", targetsOf(awake), nil, at(870, 1860), 90)
	written := testTarget{measured: []Period{at(0, 1200)}}
	requireSeconds("an outage that goes on", targetsOf(written), Periods{at(1100, 1330)}, at(0, 3600), 1330)
	// To save energy, the recorder sends one ping per minute, which represents 50 seconds.
	slow := testTarget{interval: 50}.target()
	for index := range slow.Rows {
		slow.Rows[index].MeasuredSeconds = 50
	}
	requireSeconds("one ping in a minute", []Target{slow}, Periods{at(0, 1800)}, at(0, 3600), 1800+30*50)
}

// The running time must increase linearly with the input. Comparing every silence with all other silences or
// with all rows would take minutes.
func TestThousandsOfOutages(t *testing.T) {
	const minutes = 90 * 24 * 60
	busy := testTarget{measured: []Period{at(0, minutes*60)}}
	for number := range 10_000 {
		start := float64(number) * minutes * 60 / 10_000
		busy.silences = append(busy.silences, at(start+100, start+110))
	}
	target := Target{IntervalSeconds: 1}
	for _, silence := range busy.silences {
		target.Silences = append(target.Silences, Silence{Period: silence, HasNetwork: true})
	}
	for number := range minutes {
		row := Row{Period: at(float64(number)*60, float64(number+1)*60), Pings: 60, MeasuredSeconds: 60}
		target.Rows = append(target.Rows, row)
	}
	started := time.Now()
	incidents := Find([]Target{target, target, target, target})
	if len(incidents) != 10_000 {
		t.Errorf("Find returned %d incidents, want 10000", len(incidents))
	}
	if duration := time.Since(started); duration > 10*time.Second {
		t.Errorf("Find took %v", duration)
	}
	t.Logf("Find took %v", time.Since(started))
}
