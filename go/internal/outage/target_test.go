package outage

import (
	"math"
	"slices"
	"testing"

	"deriba/internal/sampler"
)

func TestARowWithoutASilentTime(t *testing.T) {
	// Ten of the 15 lost pings are in the silent time.
	row := Row{
		Period:          at(60, 120),
		Pings:           60,
		LostPings:       15,
		MeasuredSeconds: 60,
		LossPercent:     25,
	}
	rest := row.Without(Periods{at(0, 20), at(110, 200)})
	want := Row{
		Period:          at(60, 120),
		Pings:           50,
		LostPings:       5,
		MeasuredSeconds: 50,
		LossPercent:     10,
	}
	if rest != want {
		t.Errorf("Without = %+v, want %+v", rest, want)
	}
	if got := row.Without(Periods{at(0, 200)}); got != (Row{Period: at(60, 120)}) {
		t.Errorf("Without all of its time = %+v, want a row without pings", got)
	}
}

func TestAPeriodThatBeginsWithinARow(t *testing.T) {
	target := testTarget{silences: []Period{at(570, 615)}}.target()
	part := target.Within(at(630, 720))
	want := []Row{
		{Period: at(630, 660), Pings: 30, MeasuredSeconds: 30},
		{Period: at(660, 720), Pings: 60, MeasuredSeconds: 60},
	}
	if !slices.Equal(part.Rows, want) || len(part.Silences) != 0 {
		t.Errorf("the part after the silence is %+v, want the rows %+v", part, want)
	}
	part = target.Within(at(605, 635))
	want = []Row{{Period: at(605, 635), Pings: 30, LostPings: 10, MeasuredSeconds: 30, LossPercent: 100.0 / 3}}
	if !slices.Equal(part.Rows, want) || len(part.Silences) != 1 {
		t.Errorf("the part with ten seconds of the silence is %+v, want the rows %+v", part, want)
	}
}

func TestMeasure(t *testing.T) {
	// The target is silent for the first 30 seconds of the eleventh minute. It also loses a tenth of the other
	// pings in the eleventh and the twelfth minute.
	target := testTarget{silences: []Period{at(600, 630)}, lossPercents: lossIn(10, 11, 10)}.target()
	target.Silences[0].Reason = sampler.ReasonNoRoute
	for index := range target.Rows {
		target.Rows[index].MedianMilliseconds = 12
		target.Rows[index].Reason = sampler.ReasonNoAnswer
	}
	requireMeasurements := func(name string, periods Periods, wantPings float64, wantLostPings float64, wantMedians int) {
		t.Helper()
		got := target.Measure(periods)
		isNear := func(value float64, want float64) bool { return math.Abs(value-want) < 0.001 }
		if !isNear(got.Pings, wantPings) || !isNear(got.LostPings, wantLostPings) || len(got.MediansMilliseconds) != wantMedians ||
			(wantPings > 0 && !isNear(got.LossPercent, 100*wantLostPings/wantPings)) {
			t.Errorf("%s: %+v, want %v lost pings of %v and %d medians", name, got, wantLostPings, wantPings, wantMedians)
		}
	}
	requireMeasurements("the silence", Periods{at(600, 630)}, 30, 30, 0)
	if got := target.Measure(Periods{at(600, 630)}).LossPercent; got != 100 {
		t.Errorf("the loss in the silence is %v, want exactly 100", got)
	}
	requireMeasurements("the rest of its minute", Periods{at(630, 660)}, 30, 3, 1)
	requireMeasurements("a part of the silence and of the rest", Periods{at(620, 640)}, 20, 11, 1)
	requireMeasurements("both minutes", Periods{at(600, 720)}, 120, 30+3+6, 2)
	requireMeasurements("two periods", Periods{at(0, 60), at(600, 610)}, 70, 10, 1)
	requireMeasurements("a time without measurements", Periods{at(3600, 3700)}, 0, 0, 0)
	if got := target.Measure(Periods{at(3600, 3700)}).LossPercent; !math.IsNaN(got) {
		t.Errorf("the loss without measurements is %v, want NaN", got)
	}
	for _, testCase := range []struct {
		period Period
		want   float64
	}{
		// The rest of the minute contains three single lost pings.
		{at(630, 635), 3},
		{at(630, 632), 2},
		{at(620, 640), 10 + 3},
		{at(600, 720), 30 + 3 + 6},
	} {
		if got := target.Measure(Periods{testCase.period}).MostLostPings; math.Abs(got-testCase.want) > 0.001 {
			t.Errorf("the period %v contains at most %v lost pings, want %v", testCase.period, got, testCase.want)
		}
	}
	byReason := target.Measure(Periods{at(600, 720)}).LostPingsByReason
	if math.Round(byReason[sampler.ReasonNoRoute]) != 30 || math.Round(byReason[sampler.ReasonNoAnswer]) != 9 {
		t.Errorf("the reasons are %v, want 30 pings without a route and 9 without an answer", byReason)
	}
}

func TestKnownTime(t *testing.T) {
	cases := []struct {
		name   string
		target testTarget
		period Period
		want   bool
	}{
		{"three pings", testTarget{}, at(600, 603), true},
		{"three pings in a minute with loss", testTarget{lossPercents: lossIn(10, 10, 20)}, at(600, 603), true},
		{"two pings in a minute without loss", testTarget{}, at(600, 602), true},
		{"two pings in a minute with loss", testTarget{lossPercents: lossIn(10, 10, 20)}, at(600, 602), false},
		{"less than one ping", testTarget{interval: 10}, at(600, 605), false},
		{"a silence", testTarget{interval: 10, silences: []Period{at(590, 625)}}, at(600, 605), true},
		{"a time without measurements", testTarget{}, at(3600, 3700), false},
		// Two seconds of the period are in a measured minute.
		{"the end of the measurements", testTarget{interval: 2}, at(3598, 3700), true},
	}
	for _, testCase := range cases {
		known := testCase.target.target().KnownTime(Periods{testCase.period})
		if got := slices.Equal(known, Periods{testCase.period}); got != testCase.want {
			t.Errorf("%s: KnownTime contains %v, want %v", testCase.name, known, testCase.want)
		}
	}
}

func TestAnAnswerInAPeriodWithoutAPing(t *testing.T) {
	// The pings were sent 5 and 55 seconds after the start of the minute.
	row := Row{
		Period:          at(0, 60),
		Pings:           2,
		MeasuredSeconds: 100,
	}
	target := Target{IntervalSeconds: 50, Rows: []Row{row}}
	if target.hasAnswerIn(at(20, 42)) {
		t.Error("the target answered in a period without a ping")
	}
	if !target.hasAnswerIn(at(4, 60)) {
		t.Error("the target did not respond in the period with both pings")
	}
}

// History older than 90 days has one row per hour, which does not show when the computer slept.
func TestKnownTimeInAnHourWithASleep(t *testing.T) {
	target := Target{
		IntervalSeconds: 1,
		Rows:            []Row{{Period: at(0, 3600), MeasuredSeconds: 1920, Pings: 1920}},
	}
	if len(target.KnownTime(Periods{at(600, 1200)})) == 0 {
		t.Error("the state of the target in ten minutes of the hour is unknown, want a known state")
	}
}

// The computer went to sleep 20 seconds after the start of the minute. The row does not contain this time.
func TestKnownTimeInAMinuteWithASleep(t *testing.T) {
	target := Target{
		IntervalSeconds: 1,
		Rows:            []Row{{Period: at(600, 660), MeasuredSeconds: 20, Pings: 20}},
	}
	for _, testCase := range []struct {
		name   string
		period Period
		want   bool
	}{
		{"a part that was possibly not measured", at(630, 660), false},
		{"a part that was measured for at least three seconds", at(618, 660), true},
		{"the whole minute", at(600, 660), true},
	} {
		if got := len(target.KnownTime(Periods{testCase.period})) > 0; got != testCase.want {
			t.Errorf("%s: the state of the target is known: %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestTheSilencesThatBelongToAnOutage(t *testing.T) {
	// The target is pinged every second.
	target := testTarget{silences: []Period{at(598, 700), at(800, 1190), at(1300, 1390), at(1400, 1410)}}.target()
	outages := Periods{at(600, 630), at(1170, 1180), at(1300, 1320)}
	// The second silence began long before its outage. The third silence ended after settledAt. The last one is
	// not part of an outage.
	got := target.SilencesDuring(outages, at(1350, 1350).StartUnixSeconds)
	want := Periods{at(598, 700), at(1169, 1190), at(1300, 1321)}
	if !slices.Equal(got, want) {
		t.Errorf("SilencesDuring = %v, want %v", got, want)
	}
}
