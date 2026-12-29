package history

import (
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/record"
	"deriba/internal/safefile"
)

func readLink(t *testing.T, store *Store, endedAt time.Time, rowLength time.Duration) []LinkRow {
	t.Helper()
	window := Window{StartedAt: start, EndedAt: endedAt, RowLength: rowLength}
	series, err := store.ReadLink(window, endedAt.Add(minutes(2)))
	if err != nil {
		t.Fatal(err)
	}
	return series.Rows
}

func TestTheRowOfALink(t *testing.T) {
	unknown := math.NaN()
	withoutWiFi := link.Sample{InterfaceName: "en5", Throughput: link.Throughput{ReceivedBitsPerSecond: 8, SentBitsPerSecond: 0}}
	withTunnel := wifiSample()
	withTunnel.TunnelInterfaceNames = []string{"utun4"}
	cases := []struct {
		name   string
		sample link.Sample
		want   LinkRow
	}{
		{"Wi-Fi", wifiSample(), LinkRow{start, 1200, 300.5, -51, -92, 866.7, 0, [6]int{1, 1, 1, 1, 1, 1}}},
		{"Wi-Fi with a tunnel", withTunnel, LinkRow{start, 1200, 300.5, -51, -92, 866.7, 1, [6]int{1, 1, 1, 1, 1, 1}}},
		{"a cable", withoutWiFi, LinkRow{start, 8, 0, unknown, unknown, unknown, 0, [6]int{1, 1, 0, 0, 0, 1}}},
		{"an unknown link", link.Sample{Throughput: link.UnknownThroughput()}, LinkRow{start, unknown, unknown, unknown, unknown, unknown, unknown, [6]int{}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := NewStore(t.TempDir(), safefile.Skip)
			write(t, store, record.Minute{StartedAt: start, Link: &testCase.sample})
			rows := readLink(t, store, start.Add(minuteLength), minuteLength)
			if got, want := text(rows), text([]LinkRow{testCase.want}); got != want {
				t.Errorf("the rows are %s, want %s", got, want)
			}
		})
	}
}

func TestAMinuteWithoutAReadingOfTheLink(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 10)
	_, err := store.ReadLink(Window{}, start)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the error is %v, want a missing file", err)
	}
}

func TestAnEmptyHourOfTheLinkCanStillArrive(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	sample := wifiSample()
	write(t, store, record.Minute{StartedAt: start, Link: &sample})
	window := Window{StartedAt: start, EndedAt: start.Add(2 * hourLength), RowLength: hourLength}
	for now, want := range map[time.Time]int{window.EndedAt.Add(minuteLength): 1, window.EndedAt.Add(minutes(2)): 2} {
		series, err := store.ReadLink(window, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(series.Rows) != want {
			t.Errorf("%d rows %v after the end of the window, want %d", len(series.Rows), now.Sub(window.EndedAt), want)
		}
	}
}

// writeRandomLinks writes the minutes of one day. The computer is active in every fourth hour and wakes for
// one minute in the other hours. Each value is unknown in a third of the minutes.
func writeRandomLinks(t *testing.T, store *Store) []LinkRow {
	t.Helper()
	random := rand.New(rand.NewPCG(5, 6))
	numberOrUnknown := func(limit int) float64 {
		if random.IntN(3) == 0 {
			return math.NaN()
		}
		return float64(random.IntN(limit))
	}
	var written []LinkRow
	for index := range 24 * 60 {
		if index/60%4 != 0 && index%60 != 17 {
			continue
		}
		sample := link.Sample{
			Throughput: link.Throughput{ReceivedBitsPerSecond: numberOrUnknown(10_000), SentBitsPerSecond: numberOrUnknown(5000)},
			WiFi: &link.WiFi{
				SignalDBm:                     -numberOrUnknown(90),
				NoiseDBm:                      -numberOrUnknown(100),
				TransmitRateMegabitsPerSecond: numberOrUnknown(1200),
			},
		}
		switch random.IntN(3) {
		case 0:
			sample.InterfaceName = "en0"
		case 1:
			sample.InterfaceName = "en0"
			sample.TunnelInterfaceNames = []string{"utun4"}
		}
		startedAt := start.Add(minutes(index))
		written = append(written, newLinkRow(startedAt, sample))
		write(t, store, record.Minute{StartedAt: startedAt, Link: &sample})
	}
	return written
}

func TestALongerRowOfTheLinkContainsTheMeansOfTheKnownMinutes(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	written := writeRandomLinks(t, store)
	end := start.Add(24 * hourLength)
	for _, isFinished := range []bool{false, true} {
		if isFinished {
			finishHours(t, store, end)
		}
		for _, rowLength := range []time.Duration{minutes(5), hourLength, 3 * hourLength, 24 * hourLength} {
			rows := readLink(t, store, end, rowLength)
			if len(rows) != int(24*hourLength/rowLength) {
				t.Errorf("%d rows of %v, want them to fill a day", len(rows), rowLength)
			}
			for _, row := range rows {
				for index, got := range row.numbers() {
					sum := 0.0
					count := 0
					for _, minute := range written {
						offset := minute.StartedAt.Sub(row.StartedAt)
						number := *minute.numbers()[index]
						if offset >= 0 && offset < rowLength && !math.IsNaN(number) {
							sum += number
							count++
						}
					}
					want := sum / float64(count)
					// The tolerance is higher than the rounding of one value, because the hourly averages are rounded as
					// well.
					if isUnknown := count == 0; isUnknown != math.IsNaN(*got) || math.Abs(*got-want) > 0.0011 {
						t.Errorf("number %d of the row of %v at %v is %v, want %v", index, rowLength, row.StartedAt, *got, want)
					}
				}
			}
		}
	}
}

func TestTheKnownMinutesOfALongRowOfTheLink(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	sample := wifiSample()
	// In the first half of the day, the computer slept for the last quarter of each hour.
	for index := range 24 * 60 {
		if index < 12*60 && index%60 >= 45 {
			continue
		}
		write(t, store, record.Minute{StartedAt: start.Add(minutes(index)), Link: &sample})
	}
	end := start.Add(24 * hourLength)
	finishHours(t, store, end)
	for rowLength, want := range map[time.Duration][]int{
		12 * hourLength: {12 * 45, 12 * 60},
		24 * hourLength: {12*45 + 12*60},
	} {
		rows := readLink(t, store, end, rowLength)
		var knownMinutes []int
		for _, row := range rows {
			knownMinutes = append(knownMinutes, row.KnownMinutes())
		}
		if !slices.Equal(knownMinutes, want) {
			t.Errorf("the rows of %v have %v known minutes, want %v", rowLength, knownMinutes, want)
		}
		all := CombineLinkRows(rows)
		if all.KnownMinutes() != 12*45+12*60 || all.SignalDBm != sample.WiFi.SignalDBm {
			t.Errorf("the rows of %v together are %+v, want all minutes with the same signal", rowLength, all)
		}
	}
}
