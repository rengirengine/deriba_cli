package history

import (
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"deriba/internal/safefile"
)

func summarizeQuad9(t *testing.T, store *Store, startedAt time.Time, endedAt time.Time) Summary {
	t.Helper()
	summary, err := store.SummarizeTarget(quad9, startedAt, endedAt, endedAt)
	if err != nil {
		t.Fatal(err)
	}
	return summary
}

func TestTheSummaryOfAWindowContainsEachMinuteOnce(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	// Each minute has a different number of pings, so that a missing or duplicate minute changes the sum.
	const minuteCount = 6 * 60
	for index := range minuteCount {
		answers := slices.Repeat([]float64{10}, index+1)
		writeAnswers(t, store, start.Add(minutes(index)), answers...)
	}
	// The last two hours remain unfinished.
	finishHours(t, store, start.Add(4*hourLength))
	for _, window := range [][2]int{
		{0, minuteCount}, {17, 5*60 + 5}, {60, 120}, {61, 119}, {30, 90}, {59, 121}, {200, 201}, {0, 0}, {5, 3},
	} {
		first, last := window[0], window[1]
		want := 0
		for index := first; index < last; index++ {
			want += index + 1
		}
		summary := summarizeQuad9(t, store, start.Add(minutes(first)), start.Add(minutes(last)))
		if summary.Sent != want || !summary.StartedAt.Equal(start.Add(minutes(first))) {
			t.Errorf("the summary of the minutes %d to %d starts at %v and has %d pings, want %d", first, last, summary.StartedAt, summary.Sent, want)
		}
	}
	// The first and the last minute lie only partly within this window.
	summary := summarizeQuad9(t, store, start.Add(1), start.Add(minutes(4)-1))
	if summary.Sent != 2+3 || !summary.DataStartedAt.Equal(start) {
		t.Errorf("got %+v, want the pings of the second and the third minute", summary)
	}
}

func TestTheSummaryOfAWindowMatchesItsMinutes(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	random := rand.New(rand.NewPCG(7, 7))
	var times []float64
	lostPings := 0
	const minuteCount = 5 * 60
	for index := range minuteCount {
		var minute []float64
		for range 60 {
			if random.Float64() < 0.02 {
				minute = append(minute, lost)
				lostPings++
				continue
			}
			milliseconds := 10 + math.Round(random.ExpFloat64()*4000)/1000
			minute = append(minute, milliseconds)
			times = append(times, milliseconds)
		}
		writeAnswers(t, store, start.Add(minutes(index)), minute...)
	}
	finishHours(t, store, start.Add(3*hourLength))
	slices.Sort(times)
	summary := summarizeQuad9(t, store, start, start.Add(minutes(minuteCount)))
	if summary.Lost != lostPings || summary.FastestMilliseconds != float32Of(times[0]) || summary.SlowestMilliseconds != float32Of(times[len(times)-1]) {
		t.Errorf("got %+v, want %d lost pings and times from %v to %v", summary, lostPings, times[0], times[len(times)-1])
	}
	// Each stored value represents a twentieth of its row, so the median can be off by up to a fortieth.
	lowest := times[len(times)*19/40]
	highest := times[len(times)*21/40]
	if summary.MedianMilliseconds < lowest || summary.MedianMilliseconds > highest {
		t.Errorf("the median is %v, want a value between %v and %v", summary.MedianMilliseconds, lowest, highest)
	}
	wantLoss := 100 * float64(lostPings) / (60 * minuteCount)
	if math.Abs(summary.LossPercent-wantLoss) > 0.001 {
		t.Errorf("the loss is %v, want %v", summary.LossPercent, wantLoss)
	}
}

// float32Of rounds a number in the same way as the file format.
func float32Of(number float64) float64 {
	return math.Round(float64(float32(number))*1000) / 1000
}

func TestTheSummaryOfAWindowWithoutMinutes(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	_, err := store.SummarizeTarget(quad9, start, start.Add(hourLength), start.Add(hourLength))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v for a target without a file, want os.ErrNotExist", err)
	}
	writeAnswers(t, store, start, 10)
	summary := summarizeQuad9(t, store, start.Add(minutes(1)), start.Add(5*hourLength))
	if summary.hasPings() || !math.IsNaN(summary.LossPercent) || !math.IsNaN(summary.MedianMilliseconds) {
		t.Errorf("got %+v for a window without minutes", summary)
	}
}

// The file keeps the minutes of the last two hours.
func TestTheSummaryOfATimeWithoutMinutes(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 120, 24)
	const minuteCount = 5 * 60
	for index := range minuteCount {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
		finishHours(t, store, start.Add(minutes(index)))
	}
	cases := []struct {
		name         string
		firstMinute  int
		lastMinute   int
		pings        int
		isIncomplete bool
	}{
		{"a part of an hour", 130, 170, 0, true},
		{"parts of two hours", 30, 90, 0, true},
		{"an hour with parts beside it", 30, 130, 60, false},
		{"a part of an hour that is kept", 190, 200, 10, false},
		{"an hour that is partly kept", 170, 200, 20, false},
		{"a window without time", 130, 130, 0, false},
	}
	for _, testCase := range cases {
		startedAt := start.Add(minutes(testCase.firstMinute))
		endedAt := start.Add(minutes(testCase.lastMinute))
		summary, err := store.SummarizeTarget(quad9, startedAt, endedAt, start.Add(minutes(minuteCount)))
		if errors.Is(err, ErrOnlyHoursKept) != testCase.isIncomplete || summary.Sent != testCase.pings {
			t.Errorf("%s: got %d pings and the error %v, want %d pings", testCase.name, summary.Sent, err, testCase.pings)
		}
	}
}

func TestTheSummaryOfARouter(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 90 {
		write(t, store, minuteOfRouter(start.Add(minutes(index)), 3, []string{"192.0.2.3"}, statisticsOf(t, 5, lost)))
	}
	summary, err := store.SummarizeRouter(quad9, 3, start, start.Add(2*hourLength), start.Add(2*hourLength))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Sent != 180 || summary.LossPercent != 50 || summary.Address != "192.0.2.3" {
		t.Errorf("got %+v, want 180 pings and a loss of 50 %%", summary)
	}
	_, err = store.SummarizeRouter(quad9, 4, start, start.Add(hourLength), start.Add(hourLength))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v for a router without a file, want os.ErrNotExist", err)
	}
}

func TestTheShortestRowsOfAWindow(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 120, 24)
	for index := range 300 {
		writeAnswers(t, store, start.Add(minutes(index)), float64(index))
		finishHours(t, store, start.Add(minutes(index)))
	}
	finishHours(t, store, start.Add(minutes(300)))
	cases := []struct {
		name             string
		startedAt        time.Time
		endedAt          time.Time
		now              time.Time
		hours            int
		minutes          int
		minutesStartedAt time.Time
	}{
		{"all minutes are kept", start.Add(minutes(190)), start.Add(minutes(300)), start.Add(minutes(300)), 0, 110, start.Add(minutes(190))},
		{"two hours are older", start.Add(hourLength), start.Add(minutes(300)), start.Add(minutes(300)), 2, 120, start.Add(3 * hourLength)},
		// At minute 301, the file no longer keeps the first minute of the fourth hour.
		{"an hour is partly kept", start, start.Add(minutes(300)), start.Add(minutes(301)), 4, 60, start.Add(4 * hourLength)},
		{"the whole window is older", start, start.Add(2 * hourLength), start.Add(minutes(300)), 2, 0, start.Add(3 * hourLength)},
	}
	for _, testCase := range cases {
		rows, err := store.ReadShortestRows(quad9, testCase.startedAt, testCase.endedAt, testCase.now)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.Hours) != testCase.hours || len(rows.Minutes) != testCase.minutes || !rows.MinutesStartedAt.Equal(testCase.minutesStartedAt) {
			t.Errorf("%s: got %d hours and %d minutes from %v, want %d and %d from %v", testCase.name,
				len(rows.Hours), len(rows.Minutes), rows.MinutesStartedAt, testCase.hours, testCase.minutes, testCase.minutesStartedAt)
		}
		for _, row := range append(rows.Hours, rows.Minutes...) {
			if !row.hasPings() {
				t.Errorf("%s: the row at %v is empty", testCase.name, row.StartedAt)
			}
		}
	}
	_, err := store.ReadShortestRows("Internet.Unknown", start, start.Add(hourLength), start.Add(hourLength))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v for a target without a file, want os.ErrNotExist", err)
	}
}

func TestThePathsOfTheFiles(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	sample := wifiSample()
	minute := minuteOfRouter(start, 5, []string{"192.0.2.5"}, statisticsOf(t, 5))
	minute.Targets[0].Statistics = statisticsOf(t, 10)
	minute.Link = &sample
	write(t, store, minute)
	for _, path := range []string{store.TargetPath(quad9), store.RouterPath(quad9, 5), store.linkFile().path} {
		_, err := os.Stat(path)
		if err != nil || !filepath.IsAbs(path) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestARouterHasAFileAfterItsFirstAnswer(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	write(t, store, minuteOfRouter(start, 3, []string{"192.0.2.3"}, statisticsOf(t, 5)))
	write(t, store, minuteOfRouter(start, 4, nil, statisticsOf(t, lost)))
	if !store.routerFile(quad9, 3).exists() || store.routerFile(quad9, 4).exists() {
		t.Error("want a file for the router that answered alone")
	}
}

func TestTheDataStartWithTheOldestHourThatIsKept(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start.Add(minutes(30)), 10)
	fiveYears := keptHours * hourLength
	for now, want := range map[time.Time]time.Time{
		start.Add(2 * hourLength):             start.Add(minutes(30)),
		start.Add(fiveYears + 7*hourLength/2): start.Add(3 * hourLength),
	} {
		window := Window{StartedAt: now.Add(-hourLength), EndedAt: now, RowLength: minuteLength}
		series, err := store.ReadTarget(quad9, window, now)
		if err != nil {
			t.Fatal(err)
		}
		summary, err := store.SummarizeTarget(quad9, window.StartedAt, window.EndedAt, now)
		if err != nil {
			t.Fatal(err)
		}
		if !series.DataStartedAt.Equal(want) || !summary.DataStartedAt.Equal(want) {
			t.Errorf("the data starts at %v and %v, want %v", series.DataStartedAt, summary.DataStartedAt, want)
		}
	}
}
