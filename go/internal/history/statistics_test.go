package history

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

type pingsOfMinute struct {
	startedAt                  time.Time
	roundTripTimesMilliseconds []float64
}

// pingSums contains sums of individual pings, for comparison with the combined rows.
type pingSums struct {
	sent                int
	lost                int
	notSent             int
	measuredSeconds     float64
	lostSeconds         float64
	answersMilliseconds []float64
	sumOfDifferences    float64
	differences         int
}

func (sums *pingSums) add(minute pingsOfMinute) {
	intervalSeconds := minuteLength.Seconds() / float64(len(minute.roundTripTimesMilliseconds))
	previous := math.NaN()
	for _, milliseconds := range minute.roundTripTimesMilliseconds {
		sums.measuredSeconds += intervalSeconds
		switch milliseconds {
		case notSent:
			sums.notSent++
			sums.lostSeconds += intervalSeconds
		case lost:
			sums.sent++
			sums.lost++
			sums.lostSeconds += intervalSeconds
		default:
			sums.sent++
			sums.answersMilliseconds = append(sums.answersMilliseconds, milliseconds)
			if !math.IsNaN(previous) {
				sums.sumOfDifferences += math.Abs(milliseconds - previous)
				sums.differences++
			}
			previous = milliseconds
		}
	}
}

func sumPings(pings []pingsOfMinute, startedAt time.Time, length time.Duration) pingSums {
	var sums pingSums
	for _, minute := range pings {
		if !minute.startedAt.Before(startedAt) && minute.startedAt.Before(startedAt.Add(length)) {
			sums.add(minute)
		}
	}
	return sums
}

// jitter returns NaN if there are no differences.
func (sums *pingSums) jitter() float64 {
	return sums.sumOfDifferences / float64(sums.differences)
}

// jitterOfHours calculates the jitter of several hours in the same way as combineAnswers.
func jitterOfHours(pings []pingsOfMinute, startedAt time.Time, length time.Duration) float64 {
	sum := 0.0
	weight := 0
	for offset := time.Duration(0); offset < length; offset += hourLength {
		hour := sumPings(pings, startedAt.Add(offset), hourLength)
		if hour.differences > 0 {
			sum += hour.jitter() * float64(len(hour.answersMilliseconds)-1)
			weight += len(hour.answersMilliseconds) - 1
		}
	}
	return sum / float64(weight)
}

// checkAgainstSinglePings compares a row with values that are calculated from the individual pings. The
// median and the distribution may differ from the exact position by toleratedFortieths fortieths of all
// responses.
func checkAgainstSinglePings(t *testing.T, row Row, rowLength time.Duration, pings []pingsOfMinute, toleratedFortieths int) {
	t.Helper()
	sums := sumPings(pings, row.StartedAt, rowLength)
	check := func(name string, got float64, lowest float64, highest float64) {
		t.Helper()
		if (got < lowest || got > highest) || math.IsNaN(got) != math.IsNaN(lowest) {
			t.Errorf("the %s of %v from %v is %v, want between %v and %v", name, rowLength, row.StartedAt, got, lowest, highest)
		}
	}
	// The sums and averages are calculated from rounded numbers.
	checkAbout := func(name string, got float64, want float64) {
		t.Helper()
		check(name, got, want-0.0015, want+0.0015)
	}
	if row.Sent != sums.sent || row.Lost != sums.lost || row.NotSent != sums.notSent {
		t.Errorf("the counts of %v from %v are %d, %d and %d, want %d, %d and %d", rowLength, row.StartedAt,
			row.Sent, row.Lost, row.NotSent, sums.sent, sums.lost, sums.notSent)
	}
	checkAbout("measured time", row.MeasuredSeconds, sums.measuredSeconds)
	checkAbout("loss", row.LossPercent, 100*sums.lostSeconds/sums.measuredSeconds)
	if rowLength <= hourLength {
		checkAbout("jitter", row.JitterMilliseconds, sums.jitter())
	} else {
		checkAbout("jitter", row.JitterMilliseconds, jitterOfHours(pings, row.StartedAt, rowLength))
	}
	answers := sums.answersMilliseconds
	if len(answers) == 0 {
		check("median", row.MedianMilliseconds, math.NaN(), math.NaN())
		check("fastest time", row.FastestMilliseconds, math.NaN(), math.NaN())
		check("slowest time", row.SlowestMilliseconds, math.NaN(), math.NaN())
		check("length of the distribution", float64(len(row.DistributionMilliseconds)), 0, 0)
		return
	}
	slices.Sort(answers)
	check("fastest time", row.FastestMilliseconds, answers[0], answers[0])
	check("slowest time", row.SlowestMilliseconds, answers[len(answers)-1], answers[len(answers)-1])
	checkFortieth := func(name string, got float64, fortieth int) {
		t.Helper()
		lowest := max(fortieth-toleratedFortieths, 0) * len(answers) / 40
		highest := min((fortieth+toleratedFortieths)*len(answers)/40, len(answers)-1)
		check(name, got, answers[lowest], answers[highest])
	}
	check("length of the distribution", float64(len(row.DistributionMilliseconds)), 20, 20)
	checkFortieth("median", row.MedianMilliseconds, 20)
	for index, value := range row.DistributionMilliseconds {
		checkFortieth("distribution", value, 2*index+1)
	}
}

// writeRandomMinutes writes minutes with random pings to quad9. The number of responses in a minute is a
// random element of the list for its hour. The hours cycle through the lists.
func writeRandomMinutes(t *testing.T, store *Store, count int, answersByHour ...[]int) []pingsOfMinute {
	t.Helper()
	random := rand.New(rand.NewPCG(4, 90))
	var written []pingsOfMinute
	for index := range count {
		// The base latency varies between the minutes, as on a busy connection.
		level := 5 + 60*random.Float64()
		var roundTripTimes []float64
		answers := answersByHour[index/minutesPerHour%len(answersByHour)]
		for range answers[random.IntN(len(answers))] {
			roundTripTimes = append(roundTripTimes, jsonvalue.Rounded(level+20*random.ExpFloat64()))
		}
		for range random.IntN(4) {
			failure := []float64{lost, notSent}[random.IntN(2)]
			roundTripTimes = slices.Insert(roundTripTimes, random.IntN(len(roundTripTimes)+1), failure)
		}
		if len(roundTripTimes) == 0 {
			roundTripTimes = []float64{lost}
		}
		minute := pingsOfMinute{startedAt: start.Add(minutes(index)), roundTripTimesMilliseconds: roundTripTimes}
		writeAnswers(t, store, minute.startedAt, roundTripTimes...)
		written = append(written, minute)
	}
	return written
}

func TestLongerRowsMatchTheSinglePings(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	// In every third hour, the minutes have at most one response, as if the computer were asleep and woke
	// briefly. The jitter of such an hour is unknown. In the other hours, this applies to about a third of the
	// minutes.
	fewAnswers := []int{0, 1}
	manyAnswers := slices.Repeat(fewAnswers, 10)
	for count := range 40 {
		manyAnswers = append(manyAnswers, 21+count)
	}
	pings := writeRandomMinutes(t, store, 24*60, manyAnswers, fewAnswers, manyAnswers)
	end := start.Add(24 * hourLength)
	for _, isFinished := range []bool{false, true} {
		if isFinished {
			finishHours(t, store, end)
		}
		for _, rowLength := range []time.Duration{minutes(2), minutes(5), minutes(30), hourLength} {
			for _, row := range read(t, store, start, end, rowLength).Rows {
				checkAgainstSinglePings(t, row, rowLength, pings, 1)
			}
		}
		for _, rowLength := range []time.Duration{2 * hourLength, 8 * hourLength, 24 * hourLength} {
			for _, row := range read(t, store, start, end, rowLength).Rows {
				checkAgainstSinglePings(t, row, rowLength, pings, 2)
			}
		}
	}
}

// If the number of responses in a minute divides 20, each response has the same number of values in the
// distribution. Combined rows are then exact.
func TestLongerRowsAreExactForSomeNumbersOfAnswers(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	pings := writeRandomMinutes(t, store, 120, []int{0, 1, 2, 4, 5, 10, 20})
	for _, rowLength := range []time.Duration{minuteLength, minutes(3), minutes(20), hourLength} {
		rows := read(t, store, start, start.Add(2*hourLength), rowLength).Rows
		if len(rows) != int(2*hourLength/rowLength) {
			t.Errorf("%d rows of %v, want them to fill two hours", len(rows), rowLength)
		}
		for _, row := range rows {
			checkAgainstSinglePings(t, row, rowLength, pings, 0)
		}
	}
}

func TestAMinuteAloneKeepsItsNumbers(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	var roundTripTimes []float64
	for index := range 60 {
		roundTripTimes = append(roundTripTimes, float64(index))
	}
	writeAnswers(t, store, start.Add(minutes(2)), roundTripTimes...)
	minute := read(t, store, start.Add(minutes(2)), start.Add(minutes(3)), minuteLength).Rows[0]
	if minute.MedianMilliseconds != 30 {
		t.Errorf("the median is %v, want 30", minute.MedianMilliseconds)
	}
	minute.StartedAt = start
	for _, rowLength := range []time.Duration{minutes(5), hourLength, 2 * hourLength} {
		row := read(t, store, start, start.Add(rowLength), rowLength).Rows[0]
		if text(row) != text(minute) {
			t.Errorf("the row of %v is %+v, want the numbers of the minute", rowLength, row)
		}
	}
}

func TestAMinuteKeepsThreeDecimalsOfItsNumbers(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	random := rand.New(rand.NewPCG(3, 7))
	addresses := []string{"", "9.9.9.9", "2620:fe::fe", "0.0.0.1", "255.255.255.255"}
	for attempt := range 400 {
		number := func() float64 {
			if attempt < 200 {
				return float64(random.IntN(16_384_000)) / 1000
			}
			return 16_383 * random.Float64()
		}
		written := Row{
			StartedAt: start,
			Address:   addresses[random.IntN(len(addresses))],
			Statistics: record.Statistics{
				Sent:                1000 + random.IntN(1_000_000),
				Lost:                random.IntN(1000),
				NotSent:             random.IntN(1_000_000),
				MeasuredSeconds:     number(),
				LossPercent:         number(),
				Reason:              storedReasons[random.IntN(len(storedReasons))],
				MedianMilliseconds:  number(),
				JitterMilliseconds:  number(),
				FastestMilliseconds: number(),
				SlowestMilliseconds: number(),
			},
		}
		for range 20 {
			written.DistributionMilliseconds = append(written.DistributionMilliseconds, number())
		}
		target := record.TargetMinute{TargetIdentifier: quad9, Address: written.Address, Statistics: written.Statistics}
		write(t, store, record.Minute{StartedAt: start, Targets: []record.TargetMinute{target}})
		want := written
		if attempt >= 200 {
			want.MeasuredSeconds = jsonvalue.Rounded(want.MeasuredSeconds)
			want.LossPercent = jsonvalue.Rounded(want.LossPercent)
			want.MedianMilliseconds = jsonvalue.Rounded(want.MedianMilliseconds)
			want.JitterMilliseconds = jsonvalue.Rounded(want.JitterMilliseconds)
			want.FastestMilliseconds = jsonvalue.Rounded(want.FastestMilliseconds)
			want.SlowestMilliseconds = jsonvalue.Rounded(want.SlowestMilliseconds)
			for index, value := range want.DistributionMilliseconds {
				want.DistributionMilliseconds[index] = jsonvalue.Rounded(value)
			}
		}
		if row := read(t, store, start, start.Add(minuteLength), minuteLength).Rows[0]; text(row) != text(want) {
			t.Fatalf("the row is %+v, want %+v", row, want)
		}
	}
}

func TestReasonsAndAddressesWithoutAPlace(t *testing.T) {
	statistics := statisticsOf(t, lost)
	statistics.Reason = "a_reason_of_the_future"
	for address, want := range map[string]string{"fe80::1%en0": "fe80::1", "quad9.net": "", "::ffff:9.9.9.9": "9.9.9.9"} {
		row := decodeStatistics(storedRow{values: encodeStatistics(Row{Address: address, Statistics: statistics})})
		if row.Address != want || row.Reason != sampler.ReasonFailed {
			t.Errorf("the address %q is %q with the reason %q, want %q with failed", address, row.Address, row.Reason, want)
		}
	}
	values := encodeStatistics(Row{Statistics: statistics})
	values[len(values)-4] = 200
	if row := decodeStatistics(storedRow{values: values}); row.Reason != sampler.ReasonFailed {
		t.Errorf("the reason with an unknown number is %q, want failed", row.Reason)
	}
}

func TestAMinuteCountsByItsAnswers(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 100)
	writeAnswers(t, store, start.Add(minutes(1)), slices.Repeat([]float64{10}, 59)...)
	row := read(t, store, start, start.Add(minutes(2)), minutes(2)).Rows[0]
	if row.MedianMilliseconds != 10 || row.DistributionMilliseconds[19] != 10 || row.SlowestMilliseconds != 100 {
		t.Errorf("the row is %+v, want one slow answer among 60", row)
	}
}

func TestTheLossOfALongerRowFollowsTheTime(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	// The second minute has fewer pings, as on battery power, so each of them has a higher weight.
	writeAnswers(t, store, start, slices.Concat(slices.Repeat([]float64{10}, 54), slices.Repeat([]float64{lost}, 6))...)
	writeAnswers(t, store, start.Add(minutes(1)), 10, 10, 10, 10, 10, 10, lost, lost, lost, lost, lost, lost)
	row := read(t, store, start, start.Add(minutes(2)), minutes(2)).Rows[0]
	if row.LossPercent != 30 || row.Sent != 72 || row.Lost != 12 || row.MeasuredSeconds != 2*minuteLength.Seconds() {
		t.Errorf("the row is %+v, want a loss of 30 percent", row)
	}
}

func TestTheReasonOfMostFailuresAndTheLatestAddress(t *testing.T) {
	const first, second = "192.0.2.1", "192.0.2.2"
	cases := []struct {
		name        string
		rows        []Row
		wantAddress string
		wantReason  sampler.Reason
	}{
		{
			name: "one minute with many pings and two with few",
			rows: []Row{
				{Address: first, Statistics: record.Statistics{Sent: 10, Lost: 1, Reason: sampler.ReasonNoAnswer}},
				{Address: first, Statistics: record.Statistics{Sent: 10, Lost: 1, Reason: sampler.ReasonNoAnswer}},
				{Address: second, Statistics: record.Statistics{Sent: 60, Lost: 9, Reason: sampler.ReasonRefused}},
			},
			wantAddress: second,
			wantReason:  sampler.ReasonRefused,
		},
		{
			name: "few losses among many pings",
			rows: []Row{
				{Address: first, Statistics: record.Statistics{Sent: 60, Lost: 1, Reason: sampler.ReasonNoAnswer}},
				{Address: second, Statistics: record.Statistics{Sent: 10, Lost: 5, Reason: sampler.ReasonRefused}},
			},
			wantAddress: second,
			wantReason:  sampler.ReasonRefused,
		},
		{
			name: "pings that were not sent",
			rows: []Row{
				{Address: first, Statistics: record.Statistics{Sent: 50, Lost: 9, Reason: sampler.ReasonNoAnswer}},
				{Address: second, Statistics: record.Statistics{Sent: 45, NotSent: 10, Reason: sampler.ReasonNoRoute}},
			},
			wantAddress: second,
			wantReason:  sampler.ReasonNoRoute,
		},
		{
			name: "equal numbers, for which the alphabetical order decides",
			rows: []Row{
				{Address: second, Statistics: record.Statistics{Sent: 60, Lost: 5, Reason: sampler.ReasonRefused}},
				{Address: first, Statistics: record.Statistics{Sent: 60, Lost: 5, Reason: sampler.ReasonNoAnswer}},
			},
			wantAddress: first,
			wantReason:  sampler.ReasonNoAnswer,
		},
		{
			name: "minutes without an address and without a loss",
			rows: []Row{
				{Statistics: record.Statistics{Sent: 60}},
				{Address: first, Statistics: record.Statistics{Sent: 60, Lost: 1, Reason: sampler.ReasonFailed}},
				{Statistics: record.Statistics{Sent: 60}},
			},
			wantAddress: first,
			wantReason:  sampler.ReasonFailed,
		},
	}
	for _, testCase := range cases {
		store := NewStore(t.TempDir(), safefile.Skip)
		for index, row := range testCase.rows {
			target := record.TargetMinute{TargetIdentifier: quad9, Address: row.Address, Statistics: row.Statistics}
			write(t, store, record.Minute{StartedAt: start.Add(minutes(index)), Targets: []record.TargetMinute{target}})
		}
		row := read(t, store, start, start.Add(minutes(3)), minutes(3)).Rows[0]
		if row.Address != testCase.wantAddress || row.Reason != testCase.wantReason {
			t.Errorf("%s: the address is %q and the reason %q, want %q and %q",
				testCase.name, row.Address, row.Reason, testCase.wantAddress, testCase.wantReason)
		}
	}
}

func TestBlockedMinutesCountOnlyAlone(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	blocked := record.Statistics{LossPercent: math.NaN(), Reason: sampler.ReasonBlocked}
	for index := range 4 {
		write(t, store, minuteOfTarget(start.Add(minutes(index)), quad9, blocked))
	}
	writeAnswers(t, store, start.Add(minutes(4)), 10, 20, lost)
	writeAnswers(t, store, start.Add(minutes(5)), 30, lost)
	rows := read(t, store, start, start.Add(minutes(6)), minutes(2)).Rows
	if rows[0].Reason != sampler.ReasonBlocked || rows[0].hasPings() || !math.IsNaN(rows[0].LossPercent) {
		t.Errorf("the row is %+v, want a blocked one", rows[0])
	}
	if rows[2].Reason != sampler.ReasonNoAnswer || rows[2].Sent != 5 {
		t.Errorf("the row is %+v, want five pings", rows[2])
	}
	mixed := read(t, store, start, start.Add(minutes(5)), minutes(5)).Rows[0]
	if mixed.Reason != sampler.ReasonNoAnswer || mixed.Sent != 3 || mixed.MedianMilliseconds != 20 {
		t.Errorf("the row is %+v, want the results of the only minute with pings", mixed)
	}
}

func TestLongerRowsWithoutAnAnswer(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, lost, lost)
	writeAnswers(t, store, start.Add(minutes(1)), lost)
	writeAnswers(t, store, start.Add(minutes(2)), 10)
	writeAnswers(t, store, start.Add(minutes(3)), lost)
	rows := read(t, store, start, start.Add(minutes(4)), minutes(2)).Rows
	numbers := []float64{rows[0].MedianMilliseconds, rows[0].JitterMilliseconds, rows[0].FastestMilliseconds, rows[0].SlowestMilliseconds}
	for _, number := range numbers {
		if !math.IsNaN(number) {
			t.Errorf("the times of the first row are %v, want unknown ones", numbers)
		}
	}
	if rows[0].LossPercent != 100 || rows[0].DistributionMilliseconds != nil || rows[0].Reason != sampler.ReasonNoAnswer {
		t.Errorf("the first row is %+v, want three lost pings", rows[0])
	}
	if rows[1].LossPercent != 50 || rows[1].MedianMilliseconds != 10 || !math.IsNaN(rows[1].JitterMilliseconds) {
		t.Errorf("the second row is %+v, want one answer and one lost ping", rows[1])
	}
}
