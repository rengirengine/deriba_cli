package chart

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/history"
	"deriba/internal/textfmt"
)

// unitSeparator joins a number and its unit, so that they stay on one line. wrapCaption replaces it with a
// space.
const unitSeparator = "\x1f"

// numberPattern matches the numbers of a caption with their units. The charts emphasize them.
var numberPattern = regexp.MustCompile(`[0-9]+(?:[.,:][0-9]+)*(?: ms|%)?`)

type windowSummary struct {
	subject            Subject
	frame              plotFrame
	medianMilliseconds valueSummary
	jitterMilliseconds valueSummary
	lossPercent        valueSummary
}

type valueSummary struct {
	// average is weighted with the measured seconds of the rows. It is NaN if the value is unknown for all rows.
	// The other fields are then empty.
	average float64
	// If several rows have the lowest or the highest value, the earliest one is stored.
	lowest  rowValue
	highest rowValue
	latest  rowValue
}

type rowValue struct {
	number    float64
	startTime time.Time
	endTime   time.Time
}

func newWindowSummary(subject Subject, frame plotFrame) windowSummary {
	return windowSummary{
		subject: subject,
		frame:   frame,
		medianMilliseconds: summarizeRows(frame, func(row history.Row) float64 {
			return row.MedianMilliseconds
		}),
		jitterMilliseconds: summarizeRows(frame, func(row history.Row) float64 {
			return row.JitterMilliseconds
		}),
		lossPercent: summarizeRows(frame, func(row history.Row) float64 {
			return lossPercentOf(row)
		}),
	}
}

// summarizeRows summarizes the values that numberOf returns for the rows. It skips NaN.
func summarizeRows(frame plotFrame, numberOf func(row history.Row) float64) valueSummary {
	summary := valueSummary{}
	sum := 0.0
	measuredSeconds := 0.0
	for _, row := range frame.series.Rows {
		value := rowValue{number: numberOf(row), startTime: row.StartedAt.Local(), endTime: frame.endOf(row)}
		if math.IsNaN(value.number) {
			continue
		}
		if measuredSeconds == 0 || value.number < summary.lowest.number {
			summary.lowest = value
		}
		if measuredSeconds == 0 || value.number > summary.highest.number {
			summary.highest = value
		}
		summary.latest = value
		sum += value.number * row.MeasuredSeconds
		measuredSeconds += row.MeasuredSeconds
	}
	// This is 0/0, and therefore NaN, if the value is unknown for all rows.
	summary.average = sum / measuredSeconds
	return summary
}

// captionParts contains the parts of a caption that differ between the terminal chart and the SVG chart.
type captionParts struct {
	// smoke and events are the sentences that explain the smoke and the row of events.
	smoke   string
	events  string
	marks   []lossMark
	inColor bool
}

// captionParagraphs returns the sentences of the caption, grouped into up to three paragraphs: the medians
// and the smoke, the packet loss and the probe, and the events. The first one is omitted if all pings were
// lost, and the last one if the window does not contain events.
func (summary windowSummary) captionParagraphs(parts captionParts) [][]string {
	var paragraphs [][]string
	lineSentences := summary.describeLine()
	hasLine := len(lineSentences) > 0
	if hasLine {
		paragraphs = append(paragraphs, append(lineSentences, parts.smoke))
	}
	paragraphs = append(paragraphs, slices.Concat(
		summary.describeLoss(),
		describeLossMarks(parts.marks, parts.inColor && hasLine),
		summary.describeProbe(),
	))
	if timelineSentences := summary.describeTimeline(parts.events); len(timelineSentences) > 0 {
		paragraphs = append(paragraphs, timelineSentences)
	}
	return paragraphs
}

// describeLine describes the medians and the jitter. It returns nil if the window does not contain a
// round-trip time.
func (summary windowSummary) describeLine() []string {
	medians := summary.medianMilliseconds
	if math.IsNaN(medians.average) {
		return nil
	}
	sentences := []string{
		fmt.Sprintf("The line represents the median round-trip time in periods of %s, which averaged %s and was %s at the end.",
			captionDuration(int64(summary.frame.series.RowLength/time.Second)),
			captionMilliseconds(medians.average), captionMilliseconds(medians.latest.number)),
	}
	if medians.highest.number > medians.lowest.number {
		sentence := fmt.Sprintf("The lowest median was %s %s, while the highest one was %s %s.",
			captionMilliseconds(medians.lowest.number), summary.describeLowestTime(),
			captionMilliseconds(medians.highest.number), medians.highest.describeTime(summary.dayLayout()))
		sentences = append(sentences, sentence)
	}
	if frame := summary.frame; medians.highest.number > frame.topMilliseconds {
		sentence := fmt.Sprintf("Medians above %s exceed the scale of the chart and appear at its upper edge.",
			frame.latencyLabel(frame.topMilliseconds)+unitSeparator+"ms")
		sentences = append(sentences, sentence)
	}
	if !math.IsNaN(summary.jitterMilliseconds.average) {
		sentence := fmt.Sprintf("The jitter, the difference between two consecutive round-trip times, averaged %s.",
			captionMilliseconds(summary.jitterMilliseconds.average))
		sentences = append(sentences, sentence)
	}
	return sentences
}

// describeLowestTime omits the day if the highest median occurred on the same day, because the caption writes
// that day directly afterwards.
func (summary windowSummary) describeLowestTime() string {
	lowest := summary.medianMilliseconds.lowest
	highest := summary.medianMilliseconds.highest
	if isSameDay(lowest.startTime, highest.lastMoment()) && isSameDay(lowest.lastMoment(), highest.startTime) {
		return lowest.describeTime("")
	}
	return lowest.describeTime(summary.dayLayout())
}

// describeTime returns the start of a short row, such as "at 21:40 on Friday", or the time span of a longer
// one, such as "between 12:00 and 24:00 on Dec 13". Rows of at least a day are described without a time of
// day, as in "between Dec 7 and Dec 12". An empty dayLayout omits the day.
func (value rowValue) describeTime(dayLayout string) string {
	if value.isShort() {
		return "at " + clockOnDay(value.startTime.Format(clockLayout), value.startTime, dayLayout)
	}
	lastMoment := value.lastMoment()
	isWithinOneDay := isSameDay(value.startTime, lastMoment)
	if value.endTime.Sub(value.startTime) >= 24*time.Hour {
		if isWithinOneDay {
			return "on " + lastMoment.Format(dayLayout)
		}
		return "between " + value.startTime.Format(dayLayout) + " and " + lastMoment.Format(dayLayout)
	}
	startClock := value.startTime.Format(clockLayout)
	endClock := value.endTime.Format(clockLayout)
	if endClock == "00:00" {
		// Midnight at the end of a row is written as 24:00, because the day in the text is the previous one.
		endClock = "24:00"
	}
	if isWithinOneDay {
		return "between " + startClock + " and " + clockOnDay(endClock, lastMoment, dayLayout)
	}
	return "between " + clockOnDay(startClock, value.startTime, dayLayout) + " and " + clockOnDay(endClock, lastMoment, dayLayout)
}

// isShort returns true if the caption mentions only the start of the row.
func (value rowValue) isShort() bool {
	return value.endTime.Sub(value.startTime) < 10*time.Minute
}

func (value rowValue) lastMoment() time.Time {
	if value.isShort() {
		return value.startTime
	}
	return value.endTime.Add(-time.Nanosecond)
}

const clockLayout = "15:04"

// clockOnDay returns a text such as "21:40 on Friday". An empty dayLayout omits the day.
func clockOnDay(clock string, day time.Time, dayLayout string) string {
	if dayLayout == "" {
		return clock
	}
	return clock + " on " + day.Format(dayLayout)
}

func isSameDay(first time.Time, second time.Time) bool {
	return first.Format(time.DateOnly) == second.Format(time.DateOnly)
}

// dayLayout returns the format for days in the window, or an empty string if the window lies within one day.
// Windows that contain the same weekday twice show dates.
func (summary windowSummary) dayLayout() string {
	startTime := summary.frame.startTime
	endTime := summary.frame.endTime
	year, month, day := startTime.Date()
	sameWeekday := time.Date(year, month, day+7, 0, 0, 0, 0, startTime.Location())
	switch {
	case isSameDay(startTime, endTime):
		return ""
	case !endTime.After(sameWeekday):
		return "Monday"
	case startTime.Year() == endTime.Year() && endTime.Year() == time.Now().Year():
		return "Jan 2"
	}
	return "Jan 2, 2006"
}

// describeMoment returns a time in the window, such as "21:40" or "21:40 on Friday".
func (summary windowSummary) describeMoment(moment time.Time) string {
	return clockOnDay(moment.Format(clockLayout), moment, summary.dayLayout())
}

// isEmpty returns true if Deriba did not measure the target or the router in the window.
func (summary windowSummary) isEmpty() bool {
	return math.IsNaN(summary.lossPercent.average)
}

func (summary windowSummary) describeLoss() []string {
	losses := summary.lossPercent
	switch {
	case summary.isEmpty():
		return nil // See describeProbe.
	case losses.highest.number == 0:
		return []string{fmt.Sprintf("The %s responded to all pings during this time window.", summary.subject.Noun)}
	case losses.lowest.number == 100:
		return []string{"All pings during this time window were lost."}
	}
	return []string{
		fmt.Sprintf("The packet loss averaged %s and was %s at the end, with a maximum of %s %s.",
			textfmt.PercentInWords(losses.average), textfmt.PercentInWords(losses.latest.number),
			textfmt.PercentInWords(losses.highest.number), losses.highest.describeTime(summary.dayLayout())),
	}
}

// describeProbe returns the measuring interval and, for a new target or router, the start of its
// measurements. The first sentence also states that a window is empty.
func (summary windowSummary) describeProbe() []string {
	var sentences []string
	switch {
	case summary.subject.Interval > 0:
		intervalSeconds := strconv.FormatFloat(summary.subject.Interval.Seconds(), 'f', -1, 64)
		interval := strings.TrimPrefix(textfmt.ValueWithUnit(intervalSeconds, "seconds"), "1 ")
		sentence := fmt.Sprintf("Deriba measures this %s every %s with the probe %s",
			summary.subject.Noun, strings.ReplaceAll(interval, " ", unitSeparator), summary.subject.ProbeName)
		if summary.isEmpty() {
			sentence = "Although " + sentence + ", this time window does not contain any measurements"
		}
		sentences = append(sentences, sentence+".")
	case summary.isEmpty():
		sentences = append(sentences, fmt.Sprintf("Deriba did not measure this %s during this time window.", summary.subject.Noun))
	}
	dataStart := summary.frame.series.DataStartedAt.Local()
	if !dataStart.After(summary.frame.startTime) {
		return sentences
	}
	const sentence = "The first stored measurement took place at "
	if dataStart.Before(summary.frame.endTime) {
		return append(sentences, sentence+summary.describeMoment(dataStart)+".")
	}
	// The measurements began after the window, so the text needs a full date instead of the day format of the
	// window.
	return append(sentences, sentence+describeMomentWithDate(dataStart)+", after the end of this time window.")
}

// describeMomentWithDate returns a time such as "21:00 on Nov 23". It adds the year if it is not the current
// one.
func describeMomentWithDate(moment time.Time) string {
	if moment.Year() == time.Now().Year() {
		return moment.Format("15:04 on Jan 2")
	}
	return moment.Format("15:04 on Jan 2, 2006")
}

func wrapCaption(sentences []string, width int) []string {
	lines := textfmt.Wrap(strings.Join(sentences, " "), width)
	for index, line := range lines {
		lines[index] = strings.ReplaceAll(line, unitSeparator, " ")
	}
	return lines
}

// describeSubtitle returns the line below the title, such as "Round-trip times to 8.8.8.8 in ms, Fri Dec 4
// 18:20 to Sat Dec 5 18:20 UTC". The unitSeparator between the words of the time window makes wrapCaption
// move the window to the next line as a whole.
func describeSubtitle(host string, frame plotFrame) string {
	window := strings.ReplaceAll(frame.describeWindow(), " ", unitSeparator)
	if host == "" {
		return "Round-trip times in" + unitSeparator + "ms, " + window
	}
	return "Round-trip times to " + host + " in" + unitSeparator + "ms, " + window
}

// ---------------------------------------------------------------- numbers

// millisecondsWithUnit formats a round-trip time, such as "21.7 ms". It returns "-" for NaN and infinity.
func millisecondsWithUnit(milliseconds float64) string {
	if math.IsNaN(milliseconds) || math.IsInf(milliseconds, 0) {
		return "-"
	}
	return textfmt.Milliseconds(milliseconds) + " ms"
}

func captionMilliseconds(milliseconds float64) string {
	return strings.ReplaceAll(millisecondsWithUnit(milliseconds), " ", unitSeparator)
}

// captionDuration formats a duration, such as "5 minutes", with a unitSeparator before the unit.
func captionDuration(seconds int64) string {
	return strings.ReplaceAll(textfmt.Duration(seconds), " ", unitSeparator)
}
