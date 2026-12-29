// Package textfmt formats text for terminals, such as tables, round-trip times and durations.
package textfmt

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Column struct {
	Title string
	// AlignRight should be true for numbers.
	AlignRight bool
}

// Table writes a header line and the rows. Each column is as wide as its widest cell. The width is measured
// in runes, so that "µs" counts as two characters instead of three bytes. Columns are separated by two
// spaces, and lines do not have trailing spaces. Missing cells at the end of a row are empty.
func Table(writer io.Writer, columns []Column, rows [][]string) {
	titles := make([]string, len(columns))
	for columnIndex, column := range columns {
		titles[columnIndex] = column.Title
	}
	lines := append([][]string{titles}, rows...)
	widths := make([]int, len(columns))
	for _, line := range lines {
		for columnIndex := range columns {
			widths[columnIndex] = max(widths[columnIndex], utf8.RuneCountInString(cell(line, columnIndex)))
		}
	}
	var lineBuilder strings.Builder
	for _, line := range lines {
		for columnIndex, column := range columns {
			if columnIndex > 0 {
				lineBuilder.WriteString("  ")
			}
			text := cell(line, columnIndex)
			padding := strings.Repeat(" ", widths[columnIndex]-utf8.RuneCountInString(text))
			if column.AlignRight {
				lineBuilder.WriteString(padding + text)
			} else {
				lineBuilder.WriteString(text + padding)
			}
		}
		fmt.Fprintln(writer, strings.TrimRight(lineBuilder.String(), " "))
		lineBuilder.Reset()
	}
}

// cell returns an empty string if the row does not have a cell at columnIndex.
func cell(row []string, columnIndex int) string {
	if columnIndex < len(row) {
		return row[columnIndex]
	}
	return ""
}

// Wrap breaks text at spaces into lines of at most width runes. Longer words are not split and get their own
// lines.
func Wrap(text string, width int) []string {
	var lines []string
	line := ""
	for word := range strings.FieldsSeq(text) {
		lengthWithWord := utf8.RuneCountInString(line) + 1 + utf8.RuneCountInString(word)
		if line != "" && lengthWithWord > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// millisecondsPrecision is the number of decimals for round-trip times below belowMilliseconds.
type millisecondsPrecision struct {
	belowMilliseconds float64
	decimals          int
}

// Milliseconds formats a round-trip time in milliseconds, with three decimals below 1 ms ("0.052"), two below
// 10 ms ("1.23") and one from 10 ms on ("12.3").
func Milliseconds(value float64) string {
	precisions := []millisecondsPrecision{
		{belowMilliseconds: 1, decimals: 3},
		{belowMilliseconds: 10, decimals: 2},
	}
	for _, precision := range precisions {
		text := strconv.FormatFloat(value, 'f', precision.decimals, 64)
		// The precision depends on the rounded value. With three decimals, 0.9996 would become "1.000", which is
		// not below 1 ms. Therefore, it is formatted as "1.00". ParseFloat accepts every output of FormatFloat,
		// including NaN and infinity, and does not return an error.
		writtenValue, _ := strconv.ParseFloat(text, 64)
		if math.Abs(writtenValue) < precision.belowMilliseconds {
			return text
		}
	}
	return strconv.FormatFloat(value, 'f', 1, 64)
}

// Percent formats a percentage with one decimal ("12.5"). It returns "<0.1" and ">99.9" for values that would
// otherwise be rounded to 0.0 or 100.0.
func Percent(percent float64) string {
	switch {
	case percent > 0 && percent < 0.05:
		return "<0.1"
	case percent >= 99.95 && percent < 100:
		return ">99.9"
	}
	return strconv.FormatFloat(percent, 'f', 1, 64)
}

// PercentInWords formats a percentage for a sentence, such as "12.5%", "less than 0.1%" or "more than 99.9%"
// (see Percent).
func PercentInWords(percent float64) string {
	return strings.NewReplacer("<", "less than ", ">", "more than ").Replace(Percent(percent)) + "%"
}

// Duration formats a time span in its largest suitable unit with at most one decimal, for example "1.5
// minutes" or "3.5 days". Days are used only from two days on, because "24 hours" is easier to read than "1
// day".
func Duration(seconds int64) string {
	number, unit := durationParts(seconds)
	if number != "1" {
		unit += "s"
	}
	return number + " " + unit
}

type durationUnit struct {
	name    string
	seconds int64
	// fromSeconds is the shortest span that is written in this unit.
	fromSeconds int64
}

func durationParts(seconds int64) (string, string) {
	units := []durationUnit{
		{name: "day", seconds: 86400, fromSeconds: 2 * 86400},
		{name: "hour", seconds: 3600, fromSeconds: 3600},
		{name: "minute", seconds: 60, fromSeconds: 60},
	}
	for _, unit := range units {
		if seconds >= unit.fromSeconds {
			return oneDecimal(float64(seconds) / float64(unit.seconds)), unit.name
		}
	}
	return strconv.FormatInt(seconds, 10), "second"
}

// oneDecimal rounds a number to one decimal and omits a trailing ".0".
func oneDecimal(number float64) string {
	return strconv.FormatFloat(math.Round(number*10)/10, 'f', -1, 64)
}

// DurationInTwoUnits formats a time span with its two largest units, such as "3 min 20 s" or "1 h 12 min". It
// omits the smaller unit if its number is 0.
func DurationInTwoUnits(seconds int64) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%d s", seconds)
	case seconds < 3600:
		return joinTwoUnits(seconds/60, "min", seconds%60, "s")
	}
	return joinTwoUnits(seconds/3600, "h", seconds%3600/60, "min")
}

func joinTwoUnits(larger int64, largerUnit string, smaller int64, smallerUnit string) string {
	if smaller == 0 {
		return fmt.Sprintf("%d %s", larger, largerUnit)
	}
	return fmt.Sprintf("%d %s %d %s", larger, largerUnit, smaller, smallerUnit)
}

// ClockTime formats a time in the time zone of now. Times on the same day as now are formatted like
// "14:05:09", and other times like "2026-12-20 14:05".
func ClockTime(moment time.Time, now time.Time) string {
	return moment.In(now.Location()).Format(clockLayout(moment, now))
}

// ClockTimes formats the start and the end of a period, such as "14:05:09 to 14:06:00". The start determines
// the format of both times (see ClockTime). If the period began on another day, both times include the date.
func ClockTimes(start time.Time, end time.Time, now time.Time) string {
	layout := clockLayout(start, now)
	return start.In(now.Location()).Format(layout) + " to " + end.In(now.Location()).Format(layout)
}

func clockLayout(moment time.Time, now time.Time) string {
	momentYear, momentMonth, momentDay := moment.In(now.Location()).Date()
	todayYear, todayMonth, todayDay := now.Date()
	if momentYear == todayYear && momentMonth == todayMonth && momentDay == todayDay {
		return "15:04:05"
	}
	return "2006-01-02 15:04"
}

// TimeSpan formats the start and the end of a window with these layouts and the time zone of the end, such as
// "14:00 to 15:00 CET". If the time zone changes within the window, that of the start is included as well,
// such as "02:30 CEST to 03:30 CET".
func TimeSpan(start time.Time, startLayout string, end time.Time, endLayout string) string {
	const zoneLayout = " MST"
	if start.Format(zoneLayout) != end.Format(zoneLayout) {
		startLayout += zoneLayout
	}
	return start.Format(startLayout) + " to " + end.Format(endLayout+zoneLayout)
}

// BitRate formats a data rate in its largest suitable unit with at most three significant digits, such as
// "850 bit/s", "12.4 kbit/s" or "1.25 Mbit/s". It returns "-" for NaN and infinity.
func BitRate(bitsPerSecond float64) string {
	if math.IsNaN(bitsPerSecond) || math.IsInf(bitsPerSecond, 0) {
		return "-"
	}
	units := []string{"bit/s", "kbit/s", "Mbit/s", "Gbit/s"}
	value := math.Abs(bitsPerSecond)
	unitIndex := 0
	// Values from 999.5 on would be rounded to 1000. They are written in the next unit.
	for unitIndex < len(units)-1 && value >= 999.5 {
		value /= 1000
		unitIndex++
	}
	decimals := 0
	switch {
	case unitIndex == 0:
		decimals = 0
	case value < 9.995:
		decimals = 2
	case value < 99.95:
		decimals = 1
	}
	sign := ""
	if bitsPerSecond < 0 {
		sign = "-"
	}
	return sign + strconv.FormatFloat(value, 'f', decimals, 64) + " " + units[unitIndex]
}

// ValueWithUnit appends a unit to a value, as in "1.5 seconds". It removes the "s" at the end of the unit if
// the value is 1. If the value or the unit is empty, it returns the value unchanged.
func ValueWithUnit(value string, unit string) string {
	if value == "" || unit == "" {
		return value
	}
	if value == "1" {
		unit = strings.TrimSuffix(unit, "s")
	}
	return value + " " + unit
}

// Count returns the count and the noun in the singular or plural, as in "1 probe", "0 probes" and "2
// entries".
func Count(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	plural := noun + "s"
	if stem, endsInRY := strings.CutSuffix(noun, "ry"); endsInRY {
		plural = stem + "ries"
	}
	return strconv.Itoa(count) + " " + plural
}

// Times returns the count as an adverb, as in "once", "0 times" and "2 times".
func Times(count int) string {
	if count == 1 {
		return "once"
	}
	return Count(count, "time")
}

// JoinWithConjunction joins items as in "A, B and C" or "A, B or C".
func JoinWithConjunction(items []string, conjunction string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conjunction + " " + items[len(items)-1]
}

// Printable replaces control characters and characters that change the writing direction with spaces. It must
// be applied to text from other computers, such as the name of a Wi-Fi network. Otherwise, such text could
// delete or forge lines in the terminal or change the title of the window.
func Printable(text string) string {
	validText := strings.ToValidUTF8(text, string(utf8.RuneError))
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) || unicode.Is(unicode.Bidi_Control, character) {
			return ' '
		}
		return character
	}, validText)
}

// Shorten returns at most maximumCharacters characters of the text. If the text is longer, the last one is an
// ellipsis.
func Shorten(text string, maximumCharacters int) string {
	if utf8.RuneCountInString(text) <= maximumCharacters {
		return text
	}
	return string([]rune(text)[:maximumCharacters-1]) + "…"
}
