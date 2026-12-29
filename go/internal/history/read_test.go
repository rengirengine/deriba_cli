package history

import (
	"math"
	"slices"
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/safefile"
)

func TestTheNextLengthOfRows(t *testing.T) {
	day := 24 * hourLength
	lengths := []time.Duration{
		minutes(1), minutes(2), minutes(3), minutes(4), minutes(5), minutes(6),
		minutes(10), minutes(12), minutes(15), minutes(20), minutes(30),
		hourLength, 2 * hourLength, 3 * hourLength, 4 * hourLength, 6 * hourLength, 8 * hourLength, 12 * hourLength,
		day, 2 * day, 3 * day, 4 * day, 5 * day,
	}
	previous := time.Duration(0)
	for _, length := range lengths {
		for _, atLeast := range []time.Duration{previous + 1, length - 1, length} {
			if got := possibleRowLength(atLeast); got != length {
				t.Errorf("the length for at least %v is %v, want %v", atLeast, got, length)
			}
		}
		previous = length
	}
	for _, atLeast := range []time.Duration{0, -hourLength} {
		if got := possibleRowLength(atLeast); got != minuteLength {
			t.Errorf("the length for at least %v is %v, want a minute", atLeast, got)
		}
	}
}

func startsOf(rows []Row) []time.Time {
	var starts []time.Time
	for _, row := range rows {
		starts = append(starts, row.StartedAt)
	}
	return starts
}

func TestTheRowsLieCompletelyWithinTheWindow(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 60 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	cases := []struct {
		name      string
		startedAt time.Time
		endedAt   time.Time
		want      []time.Time
	}{
		{"on the grid", start.Add(minutes(10)), start.Add(minutes(20)), []time.Time{start.Add(minutes(10)), start.Add(minutes(15))}},
		{"beside the grid", start.Add(minutes(10) + 1), start.Add(minutes(25) - 1), []time.Time{start.Add(minutes(15))}},
		{"shorter than a row", start.Add(minutes(11)), start.Add(minutes(19)), nil},
		{"without a length", start.Add(minutes(10)), start.Add(minutes(10)), nil},
		{"with its end before its start", start.Add(minutes(20)), start.Add(minutes(10)), nil},
	}
	for _, testCase := range cases {
		got := startsOf(read(t, store, testCase.startedAt, testCase.endedAt, minutes(5)).Rows)
		if !slices.EqualFunc(got, testCase.want, time.Time.Equal) {
			t.Errorf("the rows of a window %s start at %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestTheRowsOfAllFilesHaveTheSameGrid(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	sample := wifiSample()
	minute := minuteOfTarget(start.Add(minutes(11)), quad9, statisticsOf(t, 10))
	minute.Link = &sample
	write(t, store, minute)
	// The window covers ten days and does not begin at a full hour.
	window := Window{StartedAt: start.Add(-minutes(7777)), EndedAt: start.Add(minutes(6623)), RowLength: minutes(1)}
	for window.RowLength <= 3*24*hourLength {
		target, targetError := store.ReadTarget(quad9, window, window.EndedAt)
		link, linkError := store.ReadLink(window, window.EndedAt)
		if targetError != nil || linkError != nil {
			t.Fatal(targetError, linkError)
		}
		if target.RowLength != window.RowLength || link.RowLength != window.RowLength || len(target.Rows) == 0 {
			t.Errorf("%d rows of %v and %v, want rows of %v", len(target.Rows), target.RowLength, link.RowLength, window.RowLength)
		}
		for index, row := range target.Rows {
			if !row.StartedAt.Equal(link.Rows[index].StartedAt) || !row.StartedAt.Equal(row.StartedAt.Truncate(target.RowLength)) {
				t.Errorf("row %d of %v starts at %v and %v", index, target.RowLength, row.StartedAt, link.Rows[index].StartedAt)
			}
			hasMinute := !row.StartedAt.After(minute.StartedAt) && row.StartedAt.Add(target.RowLength).After(minute.StartedAt)
			if row.hasPings() != hasMinute {
				t.Errorf("the row of %v at %v has pings: %v", target.RowLength, row.StartedAt, row.hasPings())
			}
		}
		window.RowLength = possibleRowLength(window.RowLength + 1)
	}
}

func TestAWindowWithAnotherLengthOfRows(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 10)
	for asked, want := range map[time.Duration]time.Duration{0: minuteLength, minutes(7): minutes(10), minutes(90): 2 * hourLength} {
		series := read(t, store, start, start.Add(2*hourLength), asked)
		if series.RowLength != want || len(series.Rows) != int(2*hourLength/want) {
			t.Errorf("%d rows of %v for a length of %v, want rows of %v", len(series.Rows), series.RowLength, asked, want)
		}
	}
}

func TestAGapIsARowWithoutPings(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	sample := wifiSample()
	for _, index := range []int{0, 2} {
		minute := minuteOfTarget(start.Add(minutes(index)), quad9, statisticsOf(t, 10, lost))
		minute.Link = &sample
		write(t, store, minute)
	}
	unknown := math.NaN()
	want := Row{StartedAt: start.Add(minutes(1)), Statistics: record.Statistics{
		LossPercent:         unknown,
		MedianMilliseconds:  unknown,
		FastestMilliseconds: unknown,
		SlowestMilliseconds: unknown,
		JitterMilliseconds:  unknown,
	}}
	if got := read(t, store, start, start.Add(minutes(3)), minuteLength).Rows[1]; text(got) != text(want) {
		t.Errorf("the gap is %+v, want %+v", got, want)
	}
	wantLink := LinkRow{
		StartedAt:                     start.Add(minutes(1)),
		ReceivedBitsPerSecond:         unknown,
		SentBitsPerSecond:             unknown,
		SignalDBm:                     unknown,
		NoiseDBm:                      unknown,
		TransmitRateMegabitsPerSecond: unknown,
		TunnelShare:                   unknown,
	}
	if got := readLink(t, store, start.Add(minutes(3)), minuteLength)[1]; text(got) != text(wantLink) {
		t.Errorf("the gap of the link is %+v, want %+v", got, wantLink)
	}
}

func TestMinutesThatCanStillArriveAreLeftOut(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 10 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	endOfData := start.Add(minutes(10))
	// Results arrive up to one and a half minutes after the end of their minute.
	longestDelay := minuteLength + minuteLength/2
	cases := []struct {
		name      string
		now       time.Time
		endedAt   time.Time
		rowLength time.Duration
		want      int
	}{
		{"immediately after a minute", endOfData.Add(minutes(1)), endOfData.Add(minutes(1)), minuteLength, 10},
		{"just before the minute is late", endOfData.Add(minutes(1) + longestDelay - 1), endOfData.Add(minutes(2)), minuteLength, 10},
		{"when the minute is late", endOfData.Add(minutes(1) + longestDelay), endOfData.Add(minutes(2)), minuteLength, 11},
		{"after a long time", endOfData.Add(hourLength), endOfData.Add(minutes(5)), minuteLength, 15},
		{"for a window that ends in the future", endOfData, endOfData.Add(hourLength), minuteLength, 10},
		{"for longer rows that lack all minutes", endOfData.Add(minutes(5) + longestDelay - 1), endOfData.Add(minutes(5)), minutes(5), 2},
		{"for longer rows that are late", endOfData.Add(minutes(5) + longestDelay), endOfData.Add(minutes(5)), minutes(5), 3},
		{"for a longer row that lacks its last minute", endOfData.Add(minutes(2) + longestDelay - 1), endOfData.Add(minutes(2)), minutes(4), 2},
		{"for a longer row whose last minute is late", endOfData.Add(minutes(2) + longestDelay), endOfData.Add(minutes(2)), minutes(4), 3},
		{"for a longer row with its last minute", endOfData, endOfData, minutes(5), 2},
		{"for an hour without its last minute", start.Add(hourLength + longestDelay - 1), start.Add(hourLength), hourLength, 0},
		{"for an hour whose last minute is late", start.Add(hourLength + longestDelay), start.Add(hourLength), hourLength, 1},
	}
	for _, testCase := range cases {
		window := Window{StartedAt: start, EndedAt: testCase.endedAt, RowLength: testCase.rowLength}
		series, err := store.ReadTarget(quad9, window, testCase.now)
		if err != nil {
			t.Fatal(err)
		}
		if len(series.Rows) != testCase.want {
			t.Errorf("%s, the series has %d rows, want %d", testCase.name, len(series.Rows), testCase.want)
		}
	}
	// Gaps remain in the series if a later minute has a result.
	writeAnswers(t, store, endOfData.Add(minutes(2)), 20)
	window := Window{StartedAt: start, EndedAt: endOfData.Add(minutes(3)), RowLength: minuteLength}
	series, err := store.ReadTarget(quad9, window, endOfData.Add(minutes(3)))
	if err != nil {
		t.Fatal(err)
	}
	if got := medians(series.Rows)[9:]; !slices.Equal(got, []float64{10, -1, -1, 20}) {
		t.Errorf("the last medians are %v, want two gaps before the last minute", got)
	}
}

func TestTheStartOfTheData(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	firstMinute := start.Add(hourLength + minutes(35))
	writeAnswers(t, store, firstMinute, 10)
	writeAnswers(t, store, firstMinute.Add(minutes(1)), 10)
	end := start.Add(3 * hourLength)
	check := func(startedAt time.Time, rowLength time.Duration, want time.Time) {
		t.Helper()
		if got := read(t, store, startedAt, end, rowLength).DataStartedAt; !got.Equal(want) {
			t.Errorf("the data in rows of %v starts at %v, want %v", rowLength, got, want)
		}
	}
	for _, rowLength := range []time.Duration{minuteLength, minutes(10), hourLength, 3 * hourLength} {
		check(start, rowLength, firstMinute)
	}
	// DataStartedAt must not depend on the window.
	check(start.Add(2*hourLength), minuteLength, firstMinute)
	// Write an earlier minute later, as after a clock that was ahead.
	earlierMinute := start.Add(minutes(20))
	writeAnswers(t, store, earlierMinute, 10)
	check(start, minuteLength, earlierMinute)
	check(start, minutes(5), earlierMinute)
	check(start, hourLength, earlierMinute)
	check(start.Add(hourLength), minuteLength, firstMinute)
}

// If the clock was a day ahead at first, the first minute in the header is later than the rows. Even then,
// DataStartedAt must not depend on the window.
func TestTheStartOfTheDataAfterAWrongClock(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start.Add(24*hourLength), 10)
	firstMinute := start.Add(minutes(25))
	end := start.Add(5 * hourLength)
	for minute := firstMinute; minute.Before(end); minute = minute.Add(minuteLength) {
		writeAnswers(t, store, minute, 10)
	}
	for _, areHoursFinished := range []bool{false, true} {
		if areHoursFinished {
			finishHours(t, store, end)
		}
		for _, startedAt := range []time.Time{start, start.Add(hourLength), start.Add(2*hourLength + minutes(30))} {
			for _, rowLength := range []time.Duration{minuteLength, minutes(5), hourLength} {
				if got := read(t, store, startedAt, end, rowLength).DataStartedAt; !got.Equal(firstMinute) {
					t.Errorf("the data in rows of %v from %v starts at %v, want %v", rowLength, startedAt, got, firstMinute)
				}
			}
			summary, err := store.SummarizeTarget(quad9, startedAt, end, end)
			if err != nil {
				t.Fatal(err)
			}
			if !summary.DataStartedAt.Equal(firstMinute) {
				t.Errorf("the data of the window from %v starts at %v, want %v", startedAt, summary.DataStartedAt, firstMinute)
			}
		}
	}
}

func TestAWindowWhoseFirstMinutesAreNotKept(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 120, 24)
	for index := range 300 {
		writeAnswers(t, store, start.Add(minutes(index)), float64(index))
		finishHours(t, store, start.Add(minutes(index)))
	}
	now := start.Add(minutes(300))
	cases := []struct {
		name      string
		startedAt time.Time
		now       time.Time
		rowLength time.Duration
		want      time.Duration
	}{
		{"all minutes are kept", start.Add(minutes(180)), now, minuteLength, minuteLength},
		{"the current minute is not over", start.Add(minutes(180)), now.Add(minuteLength - 1), minuteLength, minuteLength},
		{"the first minute was replaced", start.Add(minutes(180)), now.Add(minuteLength), minuteLength, hourLength},
		{"the window starts within the first minute", start.Add(minutes(180) + 1), now.Add(minuteLength), minuteLength, minuteLength},
		{"the window is much older", start, now, minutes(5), hourLength},
		{"the first row starts after the replaced minutes", start.Add(minutes(179)), now, minutes(5), minutes(5)},
		{"the rows are longer than an hour", start, now, 2 * hourLength, 2 * hourLength},
	}
	for _, testCase := range cases {
		window := Window{StartedAt: testCase.startedAt, EndedAt: now, RowLength: testCase.rowLength}
		series, err := store.ReadTarget(quad9, window, testCase.now)
		if err != nil {
			t.Fatal(err)
		}
		if series.RowLength != testCase.want {
			t.Errorf("%s: the rows have the length %v, want %v", testCase.name, series.RowLength, testCase.want)
		}
		if got := medians(series.Rows); slices.Contains(got, -1) || len(got) == 0 {
			t.Errorf("%s: the medians are %v, want known ones", testCase.name, got)
		}
	}
}

func TestLongRowsConsistOfFinishedAndUnfinishedHours(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 6 * 60 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	finishHours(t, store, start.Add(3*hourLength))
	rows := read(t, store, start, start.Add(8*hourLength), 2*hourLength).Rows
	var sent []int
	for _, row := range rows {
		sent = append(sent, row.Sent)
	}
	// The second row combines a finished hour and an unfinished one.
	if !slices.Equal(sent, []int{120, 120, 120, 0}) {
		t.Errorf("the rows have %v pings, want 120 in each row with minutes", sent)
	}
}

func TestAWindowThatBeginsLongBeforeTheData(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 90 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	finishHours(t, store, start.Add(hourLength))
	rowLength := 24 * hourLength
	end := start.Add(rowLength)
	readingStartedAt := time.Now()
	rows := read(t, store, end.Add(-100*365*rowLength), end, rowLength).Rows
	// Slow CI computers with the race detector need more than a second.
	if duration := time.Since(readingStartedAt); duration > 5*time.Second {
		t.Errorf("reading a hundred years took %v, want less than five seconds", duration)
	}
	if len(rows) != 100*365 {
		t.Fatalf("the window has %d rows, want one for each day", len(rows))
	}
	for index, row := range rows {
		want := 0
		if row.StartedAt.Equal(start) {
			want = 90
		}
		if row.Sent != want {
			t.Errorf("row %d has %d pings, want %d", index, row.Sent, want)
		}
	}
}

func TestAnHourLongBeforeTheFirstMinuteOrLongAgo(t *testing.T) {
	// Files keep their hours for five years.
	sixYears := 6 * 365 * 24 * hourLength
	minute := start.Add(minutes(30))
	cases := []struct {
		name      string
		createdAt time.Time
		now       time.Time
	}{
		{"the clock was ahead when the file was created", minute.Add(sixYears), start.Add(2 * hourLength)},
		{"the computer was off for six years", minute, start.Add(sixYears)},
	}
	for _, testCase := range cases {
		store := NewStore(t.TempDir(), safefile.Skip)
		writeAnswers(t, store, testCase.createdAt, 10)
		writeAnswers(t, store, minute, 10)
		finishHours(t, store, start.Add(hourLength))
		window := Window{StartedAt: start, EndedAt: start.Add(hourLength), RowLength: hourLength}
		series, err := store.ReadTarget(quad9, window, testCase.now)
		if err != nil {
			t.Fatal(err)
		}
		if sent := series.Rows[0].Sent; sent != 1 {
			t.Errorf("%s: the hour has %d pings, want 1", testCase.name, sent)
		}
	}
}

// A wrong clock overwrites the row and the first minute of the first hour. The second hour is unfinished.
func TestAnHourWithoutARowIsCalculatedFromItsMinutes(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	// The file keeps the minutes of two hours.
	createWithRings(t, store.targetFile(quad9), 120, 24)
	for index := range 120 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	writeAnswers(t, store, start.Add(24*hourLength), 99)
	window := Window{StartedAt: start, EndedAt: start.Add(2 * hourLength), RowLength: hourLength}
	year := 365 * 24 * hourLength
	for passed, want := range map[time.Duration][]int{
		minutes(120): {59, 60},
		minutes(179): {59, 60},
		minutes(180): {0, 60},
		year:         {0, 60},
	} {
		series, err := store.ReadTarget(quad9, window, start.Add(passed))
		if err != nil {
			t.Fatal(err)
		}
		if got := []int{series.Rows[0].Sent, series.Rows[1].Sent}; !slices.Equal(got, want) {
			t.Errorf("the hours have %v pings after %v, want %v", got, passed, want)
		}
	}
}
