package history

import (
	"math/rand/v2"
	"os"
	"slices"
	"testing"
	"time"

	"deriba/internal/safefile"
)

// hourRow returns the finished row of an hour from the file of quad9.
func hourRow(t *testing.T, store *Store, startedAt time.Time) (Row, bool) {
	t.Helper()
	opened, err := store.targetFile(quad9).open(os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	stored, err := opened.hours.read(startedAt, startedAt.Add(hourLength))
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) == 0 {
		return Row{}, false
	}
	return decodeStatistics(stored[0]), true
}

func TestAnHourGetsItsRowAfterItsEnd(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 90 {
		writeAnswers(t, store, start.Add(minutes(index)), float64(index), float64(2*index), lost)
	}
	beforeRow := read(t, store, start, start.Add(hourLength), hourLength).Rows
	finishHours(t, store, start.Add(hourLength-time.Nanosecond))
	if _, isWritten := hourRow(t, store, start); isWritten {
		t.Error("the hour has a row before its end")
	}
	finishHours(t, store, start.Add(hourLength))
	row, isWritten := hourRow(t, store, start)
	if !isWritten || row.Sent != 180 || row.Lost != 60 {
		t.Errorf("the row of the hour is %+v, want the pings of 60 minutes", row)
	}
	if got, want := text(read(t, store, start, start.Add(hourLength), hourLength).Rows), text(beforeRow); got != want {
		t.Errorf("the hour is %s with its row, but %s from its minutes", got, want)
	}
	if _, isWritten := hourRow(t, store, start.Add(hourLength)); isWritten {
		t.Error("the second hour has a row before its end")
	}
}

func TestALateMinuteMakesItsHourUnfinishedAgain(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 10)
	finishHours(t, store, start.Add(hourLength))
	writeAnswers(t, store, start.Add(minutes(59)), 20)
	finishHours(t, store, start.Add(hourLength))
	if row, _ := hourRow(t, store, start); row.Sent != 2 {
		t.Errorf("the row of the hour has %d pings, want 2 with that of the late minute", row.Sent)
	}
	// Without the file, a new row for the first hour would show that FinishHours calculates unchanged hours
	// again.
	err := os.Remove(store.targetFile(quad9).path)
	if err != nil {
		t.Fatal(err)
	}
	writeAnswers(t, store, start.Add(hourLength), 30)
	finishHours(t, store, start.Add(2*hourLength))
	if _, isWritten := hourRow(t, store, start); isWritten {
		t.Error("the first hour has a row in the new file")
	}
}

func TestANewStoreFinishesTheHoursOfTheEarlierOne(t *testing.T) {
	directory := t.TempDir()
	earlierStore := NewStore(directory, safefile.Skip)
	// The file keeps the minutes of 26 hours.
	createWithRings(t, earlierStore.targetFile(quad9), 26*60, 1000)
	measure := func(store *Store, from int, until int) {
		for index := from; index < until; index++ {
			writeAnswers(t, store, start.Add(minutes(index)), 10)
			finishHours(t, store, start.Add(minutes(index+1)))
		}
	}
	measure(earlierStore, 0, 20)
	store := NewStore(directory, safefile.Skip)
	measure(store, 25*60, 25*60+1)
	if row, isWritten := hourRow(t, store, start); !isWritten || row.Sent != 20 {
		t.Errorf("the first hour has a row: %v, with %d pings, want one with 20 pings", isWritten, row.Sent)
	}
	measure(store, 25*60+1, 28*60)
	if row := read(t, store, start, start.Add(minutes(20)), minutes(20)).Rows[0]; row.hasPings() {
		t.Errorf("the first minutes have %d pings, want them to be replaced", row.Sent)
	}
	if hour := read(t, store, start, start.Add(hourLength), hourLength).Rows[0]; hour.Sent != 20 {
		t.Errorf("the first hour has %d pings after its minutes were replaced, want 20", hour.Sent)
	}
}

func TestTheOldestHourWithAMinuteIsFound(t *testing.T) {
	directory := t.TempDir()
	earlierStore := NewStore(directory, safefile.Skip)
	// The file keeps the minutes of 26 hours.
	createWithRings(t, earlierStore.targetFile(quad9), 26*60, 1000)
	for index := range 20 {
		writeAnswers(t, earlierStore, start.Add(minutes(index)), 10)
	}
	store := NewStore(directory, safefile.Skip)
	writeAnswers(t, store, start.Add(26*hourLength+minutes(5)), 10)
	finishHours(t, store, start.Add(26*hourLength+minutes(6)))
	// The later minute has overwritten one of the 20 minutes.
	if row, isWritten := hourRow(t, store, start); !isWritten || row.Sent != 19 {
		t.Errorf("the hour has a row: %v, with %d pings, want one with 19 pings", isWritten, row.Sent)
	}
}

func TestAnHourIsFoundInAFileThatWasDeletedAndCreatedAgain(t *testing.T) {
	directory := t.TempDir()
	earlierStore := NewStore(directory, safefile.Skip)
	writeAnswers(t, earlierStore, start, 10)
	err := os.Remove(earlierStore.TargetPath(quad9))
	if err != nil {
		t.Fatal(err)
	}
	writeAnswers(t, earlierStore, start.Add(minutes(1)), 10)
	store := NewStore(directory, safefile.Skip)
	writeAnswers(t, store, start.Add(hourLength), 10)
	finishHours(t, store, start.Add(hourLength))
	if _, isWritten := hourRow(t, store, start); !isWritten {
		t.Error("the hour of the new file does not have a row")
	}
}

func TestAnHourThatAWrongClockFinishedIsCalculatedAgain(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	// The clock is five hours ahead for one minute.
	writeAnswers(t, store, start.Add(5*hourLength+minutes(40)), 99)
	finishHours(t, store, start.Add(6*hourLength))
	if row, _ := hourRow(t, store, start.Add(5*hourLength)); row.Sent != 1 {
		t.Fatalf("the hour of the wrong clock has %d pings, want 1", row.Sent)
	}
	for index := range 30 {
		writeAnswers(t, store, start.Add(5*hourLength+minutes(index)), 10)
	}
	if hour := read(t, store, start.Add(5*hourLength), start.Add(6*hourLength), hourLength).Rows[0]; hour.Sent != 31 {
		t.Errorf("a reader finds %d pings in the hour, want 31", hour.Sent)
	}
	laterStore := NewStore(directory, safefile.Skip)
	writeAnswers(t, laterStore, start.Add(7*hourLength), 10)
	finishHours(t, laterStore, start.Add(7*hourLength+minuteLength))
	if row, _ := hourRow(t, laterStore, start.Add(5*hourLength)); row.Sent != 31 {
		t.Errorf("the row of the hour has %d pings after the next start, want 31", row.Sent)
	}
}

func TestTheHoursAreFoundAfterAStartWithAWrongClock(t *testing.T) {
	for name, wrongBy := range map[string]time.Duration{"behind": -200 * 24 * hourLength, "ahead": 200 * 24 * hourLength} {
		directory := t.TempDir()
		writeAnswers(t, NewStore(directory, safefile.Skip), start, 10)
		store := NewStore(directory, safefile.Skip)
		writeAnswers(t, store, start.Add(wrongBy), 10)
		// The clock is now correct.
		writeAnswers(t, store, start.Add(2*hourLength), 10)
		finishHours(t, store, start.Add(2*hourLength))
		if _, isWritten := hourRow(t, store, start); !isWritten {
			t.Errorf("the hour does not have a row after a start with a clock that was %s", name)
		}
	}
}

func TestEachHourHasARowAfterRandomStarts(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 14))
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	now := start
	latest := start
	for range 3000 {
		switch random.IntN(50) {
		case 0:
			store = NewStore(directory, safefile.Skip)
		case 1:
			// Simulate sleep or a change of the clock.
			now = now.Add(minutes(random.IntN(1200) - 400))
		}
		writeAnswers(t, store, now, float64(random.IntN(100)))
		now = now.Add(minuteLength)
		finishHours(t, store, now)
		if now.After(latest) {
			latest = now
		}
	}
	// Write a minute after all other hours, so that the store finishes them.
	latest = latest.Truncate(hourLength).Add(hourLength)
	writeAnswers(t, store, latest, 10)
	finishHours(t, store, latest)
	opened, err := store.targetFile(quad9).open(os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	hours := 0
	for startOfHour := start.Add(-24 * hourLength); startOfHour.Before(latest); startOfHour = startOfHour.Add(hourLength) {
		combined, err := opened.combineHour(startOfHour)
		if err != nil {
			t.Fatal(err)
		}
		row, isWritten := hourRow(t, store, startOfHour)
		if isWritten != (combined.values != nil) {
			t.Errorf("the hour %v has a row: %v, and it has minutes: %v", startOfHour, isWritten, combined.values != nil)
			continue
		}
		if isWritten {
			hours++
			if got, want := text(row), text(decodeStatistics(combined)); got != want {
				t.Errorf("the row of the hour is %s, but its minutes give %s", got, want)
			}
		}
	}
	if hours < 50 {
		t.Errorf("%d hours have a row, want the story to contain at least 50", hours)
	}
}

func TestAClockThatIsSetBackRepeatsAnHour(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	measure := func(from int, until int, roundTripTime float64) {
		for index := from; index < until; index++ {
			writeAnswers(t, store, start.Add(minutes(index)), roundTripTime)
			finishHours(t, store, start.Add(minutes(index+1)))
		}
	}
	measure(0, 90, 10)
	measure(30, 60, 20)
	hour, _ := hourRow(t, store, start)
	want := slices.Concat(slices.Repeat([]float64{10}, 10), slices.Repeat([]float64{20}, 10))
	if hour.Sent != 60 || !slices.Equal(hour.DistributionMilliseconds, want) {
		t.Errorf("the repeated hour is %+v, want 60 pings, one half from each time", hour)
	}
	measure(60, 120, 30)
	hour, _ = hourRow(t, store, start.Add(hourLength))
	if hour.Sent != 60 || hour.FastestMilliseconds != 30 {
		t.Errorf("the second hour is %+v, want the later results alone", hour)
	}
}

func TestAWrongClockCostsOnlyTheRowsAtItsPlaces(t *testing.T) {
	wrongTimes := map[string]time.Time{
		"far in the future": start.Add(100*365*24*time.Hour + minutes(17)).Truncate(minuteLength),
		"far in the past":   start.Add(-30*365*24*time.Hour + minutes(17)).Truncate(minuteLength),
		"before 1970":       time.Date(1965, time.March, 4, 5, 17, 0, 0, time.UTC).Truncate(minuteLength),
	}
	for name, wrongTime := range wrongTimes {
		t.Run(name, func(t *testing.T) {
			store := NewStore(t.TempDir(), safefile.Skip)
			createWithRings(t, store.targetFile(quad9), 240, 24)
			for index := range 240 {
				writeAnswers(t, store, start.Add(minutes(index)), 10)
			}
			end := start.Add(4 * hourLength)
			finishHours(t, store, end)
			writeAnswers(t, store, wrongTime, 98)
			writeAnswers(t, store, wrongTime.Add(minuteLength), 99)
			finishHours(t, store, end)
			window := Window{StartedAt: start, EndedAt: end, RowLength: minuteLength}
			series, err := store.ReadTarget(quad9, window, end)
			if err != nil {
				t.Fatal(err)
			}
			known := 0
			for _, row := range series.Rows {
				if row.MedianMilliseconds == 10 {
					known++
				}
			}
			if known != 238 || len(series.Rows) != 240 {
				t.Errorf("%d of %d minutes are known, want all except for two", known, len(series.Rows))
			}
			for index, hour := range read(t, store, start, end, hourLength).Rows {
				if hour.Sent < 58 {
					t.Errorf("hour %d has %d pings, want at least 58", index, hour.Sent)
				}
			}
			wrongRows := read(t, store, wrongTime, wrongTime.Add(minutes(2)), minuteLength).Rows
			if got := medians(wrongRows); !slices.Equal(got, []float64{98, 99}) {
				t.Errorf("the medians at the wrong time are %v, want 98 and 99", got)
			}
		})
	}
}
