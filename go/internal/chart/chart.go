// Package chart draws smoke charts in the style of SmokePing, in the terminal and as SVG files. Both show the
// distribution of the round-trip times, their medians in the color of the packet loss, a row of digits for
// the packet loss, a row of letters for events such as sleep, and a caption.
package chart

import (
	"math"
	"slices"
	"strconv"
	"time"

	"deriba/internal/history"
	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

// Subject is the target or the hop that a chart shows.
type Subject struct {
	Title string
	// Host is the address in the subtitle.
	Host string
	// Noun is "target" or "router".
	Noun string
	// ProbeName and Interval appear in the caption, as in "Deriba measures this target every second with the
	// probe ICMP." The interval is 0 for a router that is no longer measured, which omits the sentence.
	ProbeName string
	Interval  time.Duration
	// Series must contain at least one row.
	Series history.Series
	// Timeline contains the marks for the row of events, such as periods of sleep. Marks outside the rows of the
	// series are ignored.
	Timeline []timeline.Mark
}

type ColorMode int

const (
	// ColorAutomatic enables colors if the output is a terminal and the environment variable NO_COLOR is not set
	// (https://no-color.org).
	ColorAutomatic ColorMode = iota
	ColorAlways
	ColorNever
)

type TerminalOptions struct {
	// Width is the number of columns of the plot, without the labels.
	Width int
	// Height is the approximate number of lines of the plot. 0 stands for 12 lines. The actual number differs by
	// up to two lines, so that each latency tick falls on a line, and is never lower than the number of ticks.
	Height int
	Color  ColorMode
	// OutputIsTerminal is used only with ColorAutomatic.
	OutputIsTerminal bool
}

// ---------------------------------------------------------------- frame

// plotFrame contains the values that the terminal chart and the SVG chart share.
type plotFrame struct {
	series history.Series
	// Both times are in the local time zone.
	startTime                time.Time
	endTime                  time.Time
	topMilliseconds          float64
	tickIntervalMilliseconds float64
	// ticksMilliseconds starts at 0 and ends at topMilliseconds.
	ticksMilliseconds []float64
}

// newPlotFrame returns a frame with about tickCount latency ticks above 0.
func newPlotFrame(series history.Series, tickCount int) plotFrame {
	topMilliseconds, tickIntervalMilliseconds := niceScale(latencyScaleMilliseconds(series.Rows), tickCount)
	frame := plotFrame{
		series:                   series,
		startTime:                series.Rows[0].StartedAt.Local(),
		topMilliseconds:          topMilliseconds,
		tickIntervalMilliseconds: tickIntervalMilliseconds,
	}
	frame.endTime = frame.endOf(series.Rows[len(series.Rows)-1])
	for tick := 0.0; tick <= topMilliseconds*(1+1e-9); tick += tickIntervalMilliseconds {
		frame.ticksMilliseconds = append(frame.ticksMilliseconds, tick)
	}
	return frame
}

func (frame plotFrame) endOf(row history.Row) time.Time {
	return row.StartedAt.Add(frame.series.RowLength).Local()
}

// describeWindow returns the time window, for example "Tue Dec 8 14:45 to Wed Dec 9 14:45 +03". It omits the
// second date if both are equal. It adds the year if the window crosses a year boundary or did not end in the
// current year.
func (frame plotFrame) describeWindow() string {
	dateLayout := "Mon Jan 2 15:04"
	if frame.startTime.Year() != frame.endTime.Year() || frame.endTime.Year() != time.Now().Year() {
		dateLayout = "Mon Jan 2 2006 15:04"
	}
	endLayout := dateLayout
	if isSameDay(frame.startTime, frame.endTime) {
		endLayout = "15:04"
	}
	return textfmt.TimeSpan(frame.startTime, dateLayout, frame.endTime, endLayout)
}

// ---------------------------------------------------------------- scale

// niceScale returns the top and the tick interval of an axis for values up to maximum, with about tickCount
// intervals. The interval is 1, 2, 2.5 or 5 times a power of ten, and the top is a multiple of it.
func niceScale(maximum float64, tickCount int) (float64, float64) {
	hasUsableMaximum := maximum > 0 && !math.IsInf(maximum, 1)
	if !hasUsableMaximum {
		maximum = 1
	}
	roughInterval := maximum / float64(tickCount)
	magnitude := math.Pow(10, math.Floor(math.Log10(roughInterval)))
	interval := 0.0
	for _, step := range []float64{1, 2, 2.5, 5, 10} {
		if step*magnitude >= roughInterval*(1-1e-9) {
			interval = step * magnitude
			break
		}
	}
	top := math.Ceil(maximum/interval-1e-9) * interval
	return top, interval
}

// latencyScaleMilliseconds returns the latency that the y-axis must reach: 1.2 times the 95th percentile of
// the medians and distributions. With the maximum instead, a few slow pings would compress the rest of the
// chart. Values above the top are drawn at the top.
func latencyScaleMilliseconds(rows []history.Row) float64 {
	var allMilliseconds []float64
	for _, row := range rows {
		allMilliseconds = append(allMilliseconds, row.DistributionMilliseconds...)
		if !math.IsNaN(row.MedianMilliseconds) {
			allMilliseconds = append(allMilliseconds, row.MedianMilliseconds)
		}
	}
	if len(allMilliseconds) == 0 {
		return 1
	}
	slices.Sort(allMilliseconds)
	percentile95Index := int(math.Ceil(0.95*float64(len(allMilliseconds)))) - 1
	return 1.2 * allMilliseconds[percentile95Index]
}

// latencyLabel formats a tick such as "20" or "7.5". All labels of an axis have the same number of decimals.
func (frame plotFrame) latencyLabel(milliseconds float64) string {
	decimals := 0
	for decimals < 3 {
		scaledInterval := frame.tickIntervalMilliseconds * math.Pow(10, float64(decimals))
		if math.Abs(scaledInterval-math.Round(scaledInterval)) < 1e-6 {
			break
		}
		decimals++
	}
	return strconv.FormatFloat(milliseconds, 'f', decimals, 64)
}

// ---------------------------------------------------------------- columns

// rowOfColumn returns the index of the row at the center of a column.
func rowOfColumn(columnIndex int, columnCount int, rowCount int) int {
	return (2*columnIndex + 1) * rowCount / (2 * columnCount)
}

// columnOfRow returns the index of the column at the center of a row, or the left one if the center lies
// between two columns.
func columnOfRow(rowIndex int, rowCount int, columnCount int) int {
	return ((2*rowIndex+1)*columnCount - 1) / (2 * rowCount)
}
