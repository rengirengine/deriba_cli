package chart

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/record"
)

// The expected times of the tests are in UTC.
func TestMain(main *testing.M) {
	time.Local = time.UTC
	os.Exit(main.Run())
}

func replaceLocalTimeZone(t *testing.T, location *time.Location) {
	t.Helper()
	previous := time.Local
	time.Local = location
	t.Cleanup(func() { time.Local = previous })
}

// syntheticStart is 22:13:20 UTC on November 14, 2023.
var syntheticStart = time.Unix(1_700_000_000, 0)

// syntheticSeries returns 12 rows of 5 minutes. All pings of row 5 were lost, and row 8 does not contain
// measurements. Rows 9 to 11 have a packet loss of 15% and higher round-trip times.
func syntheticSeries() history.Series {
	series := history.Series{RowLength: 5 * time.Minute, DataStartedAt: syntheticStart.Add(-time.Hour)}
	for index := range 12 {
		startedAt := syntheticStart.Add(time.Duration(index) * series.RowLength)
		row := measuredRow(startedAt, 10, 0)
		switch {
		case index == 5:
			row = unansweredRow(startedAt, 100)
		case index == 8:
			row = unansweredRow(startedAt, math.NaN())
		case index > 8:
			row = measuredRow(startedAt, 30, 15)
		}
		series.Rows = append(series.Rows, row)
	}
	return series
}

// measuredRow returns a row of 5 minutes. Its 20 round-trip times are 0.5 ms apart. The median is 5 ms above
// the fastest one, and the jitter is a tenth of the fastest one.
func measuredRow(startedAt time.Time, fastestMilliseconds float64, lossPercent float64) history.Row {
	statistics := record.Statistics{
		Sent:                300,
		Lost:                int(3 * lossPercent),
		MeasuredSeconds:     300,
		LossPercent:         lossPercent,
		MedianMilliseconds:  fastestMilliseconds + 5,
		FastestMilliseconds: fastestMilliseconds,
		SlowestMilliseconds: fastestMilliseconds + 9.5,
		JitterMilliseconds:  fastestMilliseconds / 10,
	}
	for index := range 20 {
		statistics.DistributionMilliseconds = append(statistics.DistributionMilliseconds, fastestMilliseconds+float64(index)/2)
	}
	return history.Row{StartedAt: startedAt, Statistics: statistics}
}

// unansweredRow returns a row without round-trip times. A loss of NaN represents a gap in the measurements.
func unansweredRow(startedAt time.Time, lossPercent float64) history.Row {
	statistics := record.Statistics{
		LossPercent:         lossPercent,
		MedianMilliseconds:  math.NaN(),
		FastestMilliseconds: math.NaN(),
		SlowestMilliseconds: math.NaN(),
		JitterMilliseconds:  math.NaN(),
	}
	if !math.IsNaN(lossPercent) {
		statistics.Sent = 10_000
		statistics.Lost = int(math.Round(100 * lossPercent))
		statistics.MeasuredSeconds = 300
	}
	return history.Row{StartedAt: startedAt, Statistics: statistics}
}

// gapFromTo returns a series without measurements.
func gapFromTo(startedAt time.Time, endedAt time.Time) history.Series {
	return history.Series{
		RowLength: endedAt.Sub(startedAt),
		Rows:      []history.Row{unansweredRow(startedAt, math.NaN())},
	}
}

func TestNiceScale(t *testing.T) {
	for _, c := range []struct {
		maximum      float64
		wantTop      float64
		wantInterval float64
	}{
		{43.1, 50, 10}, {9.2, 10, 2}, {0.73, 0.8, 0.2}, {120, 125, 25}, {1, 1, 0.2}, {0, 1, 0.2},
	} {
		top, interval := niceScale(c.maximum, 5)
		if math.Abs(top-c.wantTop) > 1e-9 || math.Abs(interval-c.wantInterval) > 1e-9 {
			t.Errorf("niceScale(%v) = %v/%v, want %v/%v", c.maximum, top, interval, c.wantTop, c.wantInterval)
		}
	}
}

func TestLatencyScaleIgnoresTheSlowestPings(t *testing.T) {
	var rows []history.Row
	for range 10 {
		row := measuredRow(syntheticStart, 10, 0)
		row.DistributionMilliseconds[19] = 500
		rows = append(rows, row)
	}
	// Each row contributes 20 times and its median. Without the slow ping, the highest values are 19 ms and 18.5
	// ms.
	if got, want := latencyScaleMilliseconds(rows), 1.2*19.0; math.Abs(got-want) > 1e-9 {
		t.Errorf("latencyScaleMilliseconds() = %v, want %v", got, want)
	}
	if got := latencyScaleMilliseconds([]history.Row{unansweredRow(syntheticStart, 100)}); got != 1 {
		t.Errorf("latencyScaleMilliseconds() without an answer = %v, want 1", got)
	}
}

// Every row must be visible if the chart has at least as many columns as rows.
func TestColumnsShowEveryRow(t *testing.T) {
	for _, c := range []struct{ rowCount, columnCount int }{
		{rowCount: 60, columnCount: 72},
		{rowCount: 36, columnCount: 80},
		{rowCount: 7, columnCount: 100},
		{rowCount: 12, columnCount: 12},
		{rowCount: 1, columnCount: 3},
	} {
		columnsOfRow := map[int]int{}
		for columnIndex := range c.columnCount {
			columnsOfRow[rowOfColumn(columnIndex, c.columnCount, c.rowCount)]++
		}
		for rowIndex := range c.rowCount {
			if columnsOfRow[rowIndex] == 0 {
				t.Errorf("%d rows in %d columns: row %d does not have a column", c.rowCount, c.columnCount, rowIndex)
			}
		}
	}
}

func TestDescribeWindow(t *testing.T) {
	windowFromTo := func(startedAt time.Time, endedAt time.Time) string {
		replaceLocalTimeZone(t, startedAt.Location())
		return newPlotFrame(gapFromTo(startedAt, endedAt), 4).describeWindow()
	}
	zone := time.FixedZone("+03", 3*3600)
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		start time.Time
		end   time.Time
		want  string
	}{
		{
			start: time.Date(2023, time.November, 14, 22, 13, 0, 0, time.UTC),
			end:   time.Date(2023, time.November, 14, 23, 13, 0, 0, time.UTC),
			want:  "Tue Nov 14 2023 22:13 to 23:13 UTC",
		},
		{
			start: time.Date(2023, time.December, 8, 14, 45, 0, 0, zone),
			end:   time.Date(2023, time.December, 9, 14, 45, 0, 0, zone),
			want:  "Fri Dec 8 2023 14:45 to Sat Dec 9 2023 14:45 +03",
		},
		// Daylight saving time ended within this window, when the clock changed from 03:00 to 02:00.
		{
			start: time.Date(2023, time.October, 29, 0, 30, 0, 0, time.UTC).In(berlin),
			end:   time.Date(2023, time.October, 29, 2, 30, 0, 0, time.UTC).In(berlin),
			want:  "Sun Oct 29 2023 02:30 CEST to 03:30 CET",
		},
	} {
		if got := windowFromTo(c.start, c.end); got != c.want {
			t.Errorf("describeWindow() = %q, want %q", got, c.want)
		}
	}
	// The year is omitted for windows in the current year.
	year := time.Now().Year()
	window := windowFromTo(time.Date(year, time.June, 1, 10, 0, 0, 0, zone), time.Date(year, time.June, 2, 10, 0, 0, 0, zone))
	if strings.Contains(window, fmt.Sprint(year)) || !strings.HasSuffix(window, "Jun 2 10:00 +03") {
		t.Errorf("describeWindow() = %q, want a window without the year", window)
	}
}

func TestLatencyLabelsAlignTheirDecimals(t *testing.T) {
	for _, c := range []struct {
		intervalMilliseconds float64
		milliseconds         float64
		want                 string
	}{
		{intervalMilliseconds: 10, milliseconds: 20, want: "20"},
		{intervalMilliseconds: 2.5, milliseconds: 10, want: "10.0"},
		{intervalMilliseconds: 2.5, milliseconds: 7.5, want: "7.5"},
		{intervalMilliseconds: 0.25, milliseconds: 1, want: "1.00"},
	} {
		frame := plotFrame{tickIntervalMilliseconds: c.intervalMilliseconds}
		if got := frame.latencyLabel(c.milliseconds); got != c.want {
			t.Errorf("latencyLabel(%v) with ticks %v apart = %q, want %q", c.milliseconds, c.intervalMilliseconds, got, c.want)
		}
	}
}
