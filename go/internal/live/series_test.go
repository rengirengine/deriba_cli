package live

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"deriba/internal/sampler"
)

var startedAt = time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)

func after(milliseconds int) time.Time {
	return startedAt.Add(time.Duration(milliseconds) * time.Millisecond)
}

// answered returns an answered ping of a series with one ping per second.
func answered(sentAt time.Time, roundTripTimeMilliseconds int) sampler.Ping {
	return sampler.Ping{
		SentAt:        sentAt,
		Interval:      time.Second,
		Outcome:       sampler.OutcomeAnswered,
		RoundTripTime: time.Duration(roundTripTimeMilliseconds) * time.Millisecond,
		Address:       "192.0.2.1",
	}
}

func failed(sentAt time.Time, outcome sampler.Outcome, reason sampler.Reason, message string) sampler.Ping {
	return sampler.Ping{
		SentAt:   sentAt,
		Interval: time.Second,
		Outcome:  outcome,
		Reason:   reason,
		Message:  message,
	}
}

func lost(sentAt time.Time) sampler.Ping {
	return failed(sentAt, sampler.OutcomeLost, sampler.ReasonNoAnswer, "")
}

// sendAndEnd adds pings with their results in sequence. It sets their interval to that of the series.
func (series *Series) sendAndEnd(pings ...sampler.Ping) {
	for _, ping := range pings {
		ping.Interval = series.interval
		series.PingSent(ping.SentAt)
		series.PingEnded(ping)
	}
}

// requireRows checks three values of each row: the end in milliseconds after startedAt, the number of
// answered pings and the number of failed pings.
func requireRows(t *testing.T, rows []Row, want ...[3]int) {
	t.Helper()
	var got [][3]int
	for _, row := range rows {
		endedAfterMilliseconds := int(row.StartedAt.Add(row.Length).Sub(startedAt).Milliseconds())
		got = append(got, [3]int{endedAfterMilliseconds, row.Sent - row.Lost, row.Lost + row.NotSent})
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got the rows %v, want %v", got, want)
	}
}

// requireSummary compares two summaries and treats NaN as equal to NaN.
func requireSummary(t *testing.T, got Summary, want Summary) {
	t.Helper()
	isEqual := got.Sent == want.Sent && got.Lost == want.Lost && got.NotSent == want.NotSent && got.Waiting == want.Waiting
	for _, times := range [][2]float64{
		{got.LastMilliseconds, want.LastMilliseconds},
		{got.MedianMilliseconds, want.MedianMilliseconds},
		{got.FastestMilliseconds, want.FastestMilliseconds},
		{got.SlowestMilliseconds, want.SlowestMilliseconds},
		{got.JitterMilliseconds, want.JitterMilliseconds},
	} {
		areUnknown := math.IsNaN(times[0]) && math.IsNaN(times[1])
		isEqual = isEqual && (areUnknown || math.Abs(times[0]-times[1]) < 1e-6)
	}
	if !isEqual {
		t.Errorf("got the summary %+v, want %+v", got, want)
	}
}

func TestASeriesWithoutPings(t *testing.T) {
	series := NewSeries(time.Second)
	unknown := math.NaN()
	requireSummary(t, series.Summary(), Summary{
		LastMilliseconds:    unknown,
		MedianMilliseconds:  unknown,
		FastestMilliseconds: unknown,
		SlowestMilliseconds: unknown,
		JitterMilliseconds:  unknown,
	})
	if lossPercent := series.Summary().LossPercent(); !math.IsNaN(lossPercent) {
		t.Errorf("the loss is %v, want an unknown one", lossPercent)
	}
	requireRows(t, series.TakeRows())
}

func TestTheSummaryOfASeries(t *testing.T) {
	series := NewSeries(time.Second)
	series.sendAndEnd(answered(after(0), 10), answered(after(1000), 14), lost(after(2000)), answered(after(3000), 11))
	series.PingEnded(failed(after(4000), sampler.OutcomeNotSent, sampler.ReasonNoRoute, "no route to host"))
	series.sendAndEnd(answered(after(5000), 30))
	series.PingSent(after(6000))
	summary := series.Summary()
	// With four responses, the median is the third one in ascending order. The jitter is the average of the
	// differences 4, 3 and 19 ms.
	requireSummary(t, summary, Summary{
		Sent:                6,
		Lost:                1,
		NotSent:             1,
		Waiting:             1,
		LastMilliseconds:    30,
		MedianMilliseconds:  14,
		FastestMilliseconds: 10,
		SlowestMilliseconds: 30,
		JitterMilliseconds:  26.0 / 3,
	})
	if lossPercent := summary.LossPercent(); math.Abs(lossPercent-100.0/3) > 1e-9 {
		t.Errorf("the loss is %v %%, want a third of the six pings that have ended", lossPercent)
	}
}

// A response can arrive before the response to an earlier ping.
func TestAnswersInAnotherOrder(t *testing.T) {
	series := NewSeries(100 * time.Millisecond)
	for position := range 3 {
		series.PingSent(after(100 * position))
	}
	series.PingEnded(answered(after(200), 20))
	series.PingEnded(answered(after(0), 240))
	series.PingEnded(answered(after(100), 160))
	requireSummary(t, series.Summary(), Summary{
		Sent:                3,
		LastMilliseconds:    20,
		MedianMilliseconds:  160,
		FastestMilliseconds: 20,
		SlowestMilliseconds: 240,
		JitterMilliseconds:  110,
	})
}

// With one ping per second, the median and the jitter cover the latest hour. The other values cover the whole
// measurement.
func TestTheMemoryOfASeries(t *testing.T) {
	series := NewSeries(time.Second)
	series.sendAndEnd(answered(after(0), 500))
	for position := 1; position <= rememberedAnswerCount; position++ {
		roundTripTimeMilliseconds := 10 + 2*(position%2)
		series.sendAndEnd(answered(after(1000*position), roundTripTimeMilliseconds))
		series.TakeRows()
	}
	requireSummary(t, series.Summary(), Summary{
		Sent:                rememberedAnswerCount + 1,
		LastMilliseconds:    10,
		MedianMilliseconds:  12,
		FastestMilliseconds: 10,
		SlowestMilliseconds: 500,
		JitterMilliseconds:  2,
	})
	if len(series.latestAnswers) != rememberedAnswerCount {
		t.Errorf("the series remembers %d answers, want %d", len(series.latestAnswers), rememberedAnswerCount)
	}
}

// Discarded pings do not change the message unless they were blocked.
func TestTheMessageOfASeries(t *testing.T) {
	series := NewSeries(time.Second)
	steps := []struct {
		ping sampler.Ping
		want string
	}{
		{failed(after(0), sampler.OutcomeNotSent, sampler.ReasonNoAddress, "cannot resolve host"), "cannot resolve host"},
		{answered(after(1000), 10), ""},
		{failed(after(2000), sampler.OutcomeDiscarded, sampler.ReasonBlocked, "the firewall refuses it"), "the firewall refuses it"},
		{failed(after(3000), sampler.OutcomeDiscarded, sampler.ReasonSlept, ""), "the firewall refuses it"},
		{failed(after(4000), sampler.OutcomeLost, sampler.ReasonRefused, "connection refused"), "connection refused"},
		{lost(after(5000)), ""},
	}
	for _, step := range steps {
		series.sendAndEnd(step.ping)
		if message := series.Message(); message != step.want {
			t.Errorf("got the message %q after %+v, want %q", message, step.ping, step.want)
		}
	}
	if address := series.Address(); address != "192.0.2.1" {
		t.Errorf("got the address %q, want the latest known one", address)
	}
	summary := series.Summary()
	if summary.Sent != 3 || summary.Lost != 2 || summary.NotSent != 1 || !math.IsNaN(summary.LastMilliseconds) {
		t.Errorf("got %+v, want an answered, two lost and one unsent ping, and an unknown time of the last one", summary)
	}
}

// Late results of an earlier ping must not replace those of a later one.
func TestTheLatestPingOfASeries(t *testing.T) {
	series := NewSeries(time.Second)
	series.PingSent(after(0))
	series.PingSent(after(1000))
	series.PingEnded(answered(after(1000), 10))
	series.PingEnded(failed(after(0), sampler.OutcomeLost, sampler.ReasonNoAnswer, "host is down"))
	if summary := series.Summary(); summary.LastMilliseconds != 10 || series.Message() != "" {
		t.Errorf("got the last time %v ms and the message %q, want those of the second ping",
			summary.LastMilliseconds, series.Message())
	}
}

// After the clock was set back, new pings have earlier times than the previous ones.
func TestASeriesWhoseClockWasSetBack(t *testing.T) {
	series := NewSeries(500 * time.Millisecond)
	series.sendAndEnd(answered(after(0), 10), failed(after(500), sampler.OutcomeLost, sampler.ReasonRefused, "connection refused"))
	series.ClockSetBack(time.Hour)
	series.sendAndEnd(answered(after(-3_599_000), 14), answered(after(-3_598_500), 20))
	requireRows(t, series.TakeRows(), [3]int{500, 1, 1}, [3]int{-3_598_500, 2, 0})
	requireSummary(t, series.Summary(), Summary{
		Sent:                4,
		Lost:                1,
		LastMilliseconds:    20,
		MedianMilliseconds:  14,
		FastestMilliseconds: 10,
		SlowestMilliseconds: 20,
		JitterMilliseconds:  5,
	})
	if message := series.Message(); message != "" {
		t.Errorf("got the message %q of an earlier ping", message)
	}
}

func TestRowLength(t *testing.T) {
	for interval, want := range map[time.Duration]time.Duration{
		100 * time.Millisecond: time.Second,
		300 * time.Millisecond: 1200 * time.Millisecond,
		700 * time.Millisecond: 1400 * time.Millisecond,
		time.Second:            time.Second,
		time.Minute:            time.Minute,
	} {
		if got := RowLength(interval); got != want {
			t.Errorf("RowLength(%v) = %v, want %v", interval, got, want)
		}
	}
}

func TestEachPingHasItsRow(t *testing.T) {
	series := NewSeries(2 * time.Second)
	series.sendAndEnd(answered(after(0), 10), lost(after(2030)))
	series.PingSent(after(4000))
	rows := series.TakeRows()
	requireRows(t, rows, [3]int{0, 1, 0}, [3]int{2030, 0, 1})
	requireRows(t, series.TakeRows())
	first := rows[0]
	if first.Address != "192.0.2.1" || first.MeasuredSeconds != 2 || !slices.Equal(first.DistributionMilliseconds, []float64{10}) {
		t.Errorf("got the first row %+v, want 2 measured seconds and the round-trip time alone", first)
	}
	series.PingEnded(answered(after(4000), 10))
	requireRows(t, series.TakeRows(), [3]int{4000, 1, 0})
}

func TestTheDistributionOfARow(t *testing.T) {
	series := NewSeries(200 * time.Millisecond)
	series.sendAndEnd(answered(after(0), 30), answered(after(200), 10), lost(after(400)), answered(after(600), 20),
		answered(after(800), 10))
	if got := series.TakeRows()[0].DistributionMilliseconds; !slices.Equal(got, []float64{10, 10, 20, 30}) {
		t.Errorf("got the distribution %v, want the round-trip times in their order", got)
	}
	// The row has more responses than a distribution has values.
	series = NewSeries(25 * time.Millisecond)
	for position := range 40 {
		series.sendAndEnd(answered(after(25*position), position))
	}
	got := series.TakeRows()[0].DistributionMilliseconds
	if len(got) != 20 || got[0] != 1 || got[19] != 39 {
		t.Errorf("got the distribution %v, want 20 values from 1 to 39", got)
	}
}

// The recorder pings less often on battery power. Its log contains only completed pings.
func TestTheRowsOfAnIntervalThatChanges(t *testing.T) {
	series := NewSeries(time.Second)
	for _, ping := range []sampler.Ping{
		answered(after(0), 10),
		answered(after(2000), 10),
		lost(after(1000)),
		{SentAt: after(6000), Interval: 5 * time.Second, Outcome: sampler.OutcomeAnswered, RoundTripTime: 10 * time.Millisecond},
		answered(after(7000), 10),
	} {
		series.PingEnded(ping)
	}
	rows := series.TakeRows()
	requireRows(t, rows, [3]int{0, 1, 0}, [3]int{2000, 1, 0}, [3]int{1000, 0, 1}, [3]int{6000, 1, 0}, [3]int{7000, 1, 0})
	var lengths []time.Duration
	for _, row := range rows {
		lengths = append(lengths, row.Length)
	}
	if !slices.Equal(lengths, []time.Duration{time.Second, time.Second, time.Second, 5 * time.Second, time.Second}) {
		t.Errorf("got the lengths %v of the rows, want 5 s for the ping on battery power", lengths)
	}
	if rows[3].MeasuredSeconds != 5 {
		t.Errorf("got %v measured seconds for the ping on battery power, want 5", rows[3].MeasuredSeconds)
	}
	if summary := series.Summary(); summary.Sent != 5 || summary.Lost != 1 || summary.LastMilliseconds != 10 {
		t.Errorf("got the summary %+v, want 5 pings with a lost one", summary)
	}
}

func TestTheRowsOfAShortInterval(t *testing.T) {
	series := NewSeries(100 * time.Millisecond)
	// The first ping was delayed by the DNS lookup of the host. The ping at 1000 ms is late, and the one at 1100
	// ms was omitted.
	for position, sentAfterMilliseconds := range []int{40, 100, 200, 300, 400, 500, 600, 700, 800, 900, 1030, 1200} {
		requireRows(t, series.TakeRows())
		series.sendAndEnd(answered(after(sentAfterMilliseconds), 10))
		if position == 9 {
			requireRows(t, series.TakeRows(), [3]int{940, 10, 0})
		}
	}
	requireRows(t, series.TakeRows())
	series.End()
	requireRows(t, series.TakeRows(), [3]int{1930, 2, 0})
}

// Rows must not wait for a lost ping in an earlier row. Otherwise, the graph would pause until its timeout.
func TestALostPingDelaysItsRowOnly(t *testing.T) {
	series := NewSeries(time.Second)
	series.PingSent(after(0))
	series.sendAndEnd(answered(after(1000), 10))
	requireRows(t, series.TakeRows(), [3]int{1000, 1, 0})
	series.PingSent(after(2000))
	series.PingEnded(lost(after(0)))
	series.PingEnded(answered(after(2000), 10))
	requireRows(t, series.TakeRows(), [3]int{0, 0, 1}, [3]int{2000, 1, 0})
}

// The computer sleeps for eight hours while three pings are waiting for their responses.
func TestTheRowsAroundASleep(t *testing.T) {
	series := NewSeries(500 * time.Millisecond)
	eightHours := int((8 * time.Hour).Milliseconds())
	for position := range 3 {
		series.PingSent(after(500 * position))
	}
	for position := range 3 {
		series.PingEnded(failed(after(500*position), sampler.OutcomeDiscarded, sampler.ReasonSlept, ""))
	}
	series.sendAndEnd(answered(after(eightHours), 10), answered(after(eightHours+500), 10))
	// The rows of the discarded pings are empty.
	requireRows(t, series.TakeRows(), [3]int{500, 0, 0}, [3]int{1500, 0, 0}, [3]int{eightHours + 500, 2, 0})
	if summary := series.Summary(); summary.Sent != 2 || summary.Waiting != 0 {
		t.Errorf("got %+v, want 2 pings", summary)
	}
}

// Pings to a host without an address fail before they are sent. With --count, all of them can fail at the
// same time.
func TestTheRowsOfPingsThatNeverLeft(t *testing.T) {
	series := NewSeries(time.Second)
	for range 3 {
		series.PingEnded(failed(after(0), sampler.OutcomeNotSent, sampler.ReasonNoAddress, "cannot resolve host"))
	}
	requireRows(t, series.TakeRows(), [3]int{0, 0, 3})
	if summary := series.Summary(); summary.Sent != 0 || summary.NotSent != 3 || summary.LossPercent() != 100 {
		t.Errorf("got %+v, want 3 pings that were not sent", summary)
	}
}

func TestDiscardPingsBefore(t *testing.T) {
	series := NewSeries(time.Second)
	series.PingSent(after(0))
	series.PingSent(after(1000))
	series.DiscardPingsBefore(after(1000))
	requireRows(t, series.TakeRows(), [3]int{0, 0, 0})
	if summary := series.Summary(); summary.Sent != 1 || summary.Waiting != 1 {
		t.Errorf("got %+v, want one waiting ping", summary)
	}
}
