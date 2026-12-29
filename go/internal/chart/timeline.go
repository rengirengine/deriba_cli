package chart

import (
	"fmt"
	"math"
	"time"

	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

// This file draws the events of the timeline: a row of letters in both charts, and bands and dashed lines in
// the plot of the SVG chart. The events explain gaps in the measurements, such as sleep, and sudden changes
// of the round-trip times, such as a change of the network.

type timelineStyle struct {
	kind timeline.Kind
	// symbol is the letter in the row of events.
	symbol rune
	// hex is the color in the SVG chart, for the band of a period or the line of a moment.
	hex string
}

// timelineStyles returns the styles in ascending priority. If several marks share a column, the letter of the
// later style is shown. Moments come after periods, because a period usually covers other columns too.
func timelineStyles() []timelineStyle {
	return []timelineStyle{
		{kind: timeline.Asleep, symbol: 'z', hex: "#e6ecf5"},
		{kind: timeline.DaemonNotRunning, symbol: 'o', hex: "#eeeeee"},
		{kind: timeline.LoadTest, symbol: 't', hex: "#fff1cc"},
		{kind: timeline.Repair, symbol: 'r', hex: "#d5f0dc"},
		{kind: timeline.WiFiChannelChanged, symbol: 'w', hex: "#8a6d3b"},
		{kind: timeline.WiFiRoamed, symbol: 'w', hex: "#8a6d3b"},
		{kind: timeline.NetworkChanged, symbol: 'n', hex: "#b05a00"},
		{kind: timeline.VPNDisconnected, symbol: 'v', hex: "#6a4c93"},
		{kind: timeline.VPNConnected, symbol: 'v', hex: "#6a4c93"},
		{kind: timeline.DaemonStarted, symbol: 'o', hex: "#777777"},
		{kind: timeline.Note, symbol: '*', hex: "#333333"},
	}
}

// timelineStyleOf returns the style of a kind and its position in timelineStyles. It returns false for a kind
// that the charts do not draw.
func timelineStyleOf(kind timeline.Kind) (timelineStyle, int, bool) {
	for position, style := range timelineStyles() {
		if style.kind == kind {
			return style, position, true
		}
	}
	return timelineStyle{}, 0, false
}

// timelineColumns returns the first and the last column that a mark covers in a row of columnCount columns.
// It returns false for a mark outside the window. Moments cover one column.
func timelineColumns(mark timeline.Mark, startUnixSeconds int64, endUnixSeconds int64, columnCount int) (int, int, bool) {
	if columnCount <= 0 || endUnixSeconds <= startUnixSeconds || !mark.Overlaps(startUnixSeconds, endUnixSeconds) {
		return 0, 0, false
	}
	columnSeconds := float64(endUnixSeconds-startUnixSeconds) / float64(columnCount)
	markStart := max(mark.StartUnixSeconds, startUnixSeconds)
	markEnd := min(mark.EndUnixSeconds, endUnixSeconds)
	firstColumnIndex := min(int(math.Floor(float64(markStart-startUnixSeconds)/columnSeconds)), columnCount-1)
	if !mark.Kind.IsPeriod() {
		return firstColumnIndex, firstColumnIndex, true
	}
	lastColumnIndex := int(math.Ceil(float64(markEnd-startUnixSeconds)/columnSeconds)) - 1
	lastColumnIndex = max(firstColumnIndex, min(lastColumnIndex, columnCount-1))
	return firstColumnIndex, lastColumnIndex, true
}

const timelineRowLabel = "events"

// timelineRow returns the letter for each column of the row of events, or 0 for a column without a mark.
func timelineRow(marks []timeline.Mark, startUnixSeconds int64, endUnixSeconds int64, columnCount int) []rune {
	row := make([]rune, columnCount)
	// positions contains the position in timelineStyles for each letter in row.
	positions := make([]int, columnCount)
	for _, mark := range marks {
		style, position, isDrawn := timelineStyleOf(mark.Kind)
		firstColumnIndex, lastColumnIndex, isInWindow := timelineColumns(mark, startUnixSeconds, endUnixSeconds, columnCount)
		if !isDrawn || !isInWindow {
			continue
		}
		for columnIndex := firstColumnIndex; columnIndex <= lastColumnIndex; columnIndex++ {
			if row[columnIndex] == 0 || position >= positions[columnIndex] {
				row[columnIndex] = style.symbol
				positions[columnIndex] = position
			}
		}
	}
	return row
}

func hasTimelineLetters(row []rune) bool {
	for _, symbol := range row {
		if symbol != 0 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- caption

// If more moments of one kind occurred, the caption states only their number.
const maximumListedMoments = 4

// The caption quotes up to maximumListedNotes notes and shortens each to maximumNoteCharacters characters.
const (
	maximumListedNotes    = 3
	maximumNoteCharacters = 80
)

// describeTimeline returns the sentences about the marks in the window, or nil if there are none.
// introduction explains the row of events and differs between the charts.
func (summary windowSummary) describeTimeline(introduction string) []string {
	visibleMarks := timeline.Overlapping(summary.subject.Timeline, summary.frame.startTime.Unix(), summary.frame.endTime.Unix())
	if len(visibleMarks) == 0 {
		return nil
	}
	sentences := []string{introduction}
	sentences = append(sentences, summary.describePeriods(visibleMarks, timeline.Asleep, "The computer was asleep")...)
	sentences = append(sentences, summary.describePeriods(visibleMarks, timeline.DaemonNotRunning, "The recorder was not running")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.DaemonStarted, "The recorder started")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.NetworkChanged, "The internet connection of the computer changed")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.VPNConnected, "The computer connected to a VPN or another tunnel")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.VPNDisconnected, "The computer disconnected from a VPN or another tunnel")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.WiFiRoamed, "The Wi-Fi connection changed to another access point")...)
	sentences = append(sentences, summary.describeMoments(visibleMarks, timeline.WiFiChannelChanged, "The channel of the Wi-Fi connection changed")...)
	sentences = append(sentences, summary.describePeriods(visibleMarks, timeline.LoadTest, "Deriba tested the connection under load")...)
	sentences = append(sentences, summary.describePeriods(visibleMarks, timeline.Repair, "Deriba made or undid a repair")...)
	sentences = append(sentences, summary.describeNotes(visibleMarks)...)
	return append(sentences, describeTimelineEffects(visibleMarks)...)
}

func marksOfKind(marks []timeline.Mark, kind timeline.Kind) []timeline.Mark {
	var selected []timeline.Mark
	for _, mark := range marks {
		if mark.Kind == kind {
			selected = append(selected, mark)
		}
	}
	return selected
}

// letterOf returns the letter of a kind for the end of a sentence, such as " (z)".
func letterOf(kind timeline.Kind) string {
	style, _, isDrawn := timelineStyleOf(kind)
	if !isDrawn {
		return ""
	}
	return " (" + string(style.symbol) + ")"
}

// describePeriods returns the start and the end of a single period, or the number and the total duration of
// several periods. statement is the beginning of the sentence, such as "The computer was asleep".
func (summary windowSummary) describePeriods(marks []timeline.Mark, kind timeline.Kind, statement string) []string {
	periods := marksOfKind(marks, kind)
	switch len(periods) {
	case 0:
		return nil
	case 1:
		return []string{statement + " " + summary.describeSpan(periods[0]) + letterOf(kind) + "."}
	}
	totalSeconds := int64(0)
	for _, period := range periods {
		totalSeconds += min(period.EndUnixSeconds, summary.frame.endTime.Unix()) - max(period.StartUnixSeconds, summary.frame.startTime.Unix())
	}
	sentence := fmt.Sprintf("%s %d times, for %s in total%s.", statement, len(periods), captionDuration(totalSeconds), letterOf(kind))
	return []string{sentence}
}

// describeSpan returns a text such as "from 02:10 to 06:55". It refers to the start or the end of the time
// window if the period extends beyond it.
func (summary windowSummary) describeSpan(period timeline.Mark) string {
	startsBeforeWindow := period.StartUnixSeconds < summary.frame.startTime.Unix()
	endsAfterWindow := period.EndUnixSeconds > summary.frame.endTime.Unix()
	if startsBeforeWindow && endsAfterWindow {
		return "during the whole time window"
	}
	from := "the start of the time window"
	if !startsBeforeWindow {
		from = summary.describeMoment(time.Unix(period.StartUnixSeconds, 0))
	}
	to := "the end of the time window"
	if !endsAfterWindow {
		to = summary.describeMoment(time.Unix(period.EndUnixSeconds, 0))
	}
	return "from " + from + " to " + to
}

// describeMoments returns the times of the moments of one kind, or their number if there are more than
// maximumListedMoments. statement is the beginning of the sentence, such as "The recorder started".
func (summary windowSummary) describeMoments(marks []timeline.Mark, kind timeline.Kind, statement string) []string {
	moments := marksOfKind(marks, kind)
	if len(moments) == 0 {
		return nil
	}
	var times []string
	for _, moment := range moments {
		times = append(times, summary.describeMoment(time.Unix(moment.StartUnixSeconds, 0)))
	}
	switch {
	case len(moments) == 1:
		return []string{statement + " at " + times[0] + letterOf(kind) + "."}
	case len(moments) > maximumListedMoments:
		return []string{fmt.Sprintf("%s %d times%s.", statement, len(moments), letterOf(kind))}
	}
	sentence := fmt.Sprintf("%s %d times, at %s%s.", statement, len(moments), textfmt.JoinWithConjunction(times, "and"), letterOf(kind))
	return []string{sentence}
}

func (summary windowSummary) describeNotes(marks []timeline.Mark) []string {
	notes := marksOfKind(marks, timeline.Note)
	var sentences []string
	for index, note := range notes {
		if index == maximumListedNotes {
			sentences = append(sentences, fmt.Sprintf("The asterisks also mark %s.", textfmt.Count(len(notes)-maximumListedNotes, "more note")))
			break
		}
		moment := summary.describeMoment(time.Unix(note.StartUnixSeconds, 0))
		sentences = append(sentences, fmt.Sprintf("The note at %s reads %q%s.", moment, textfmt.Shorten(note.Description, maximumNoteCharacters), letterOf(timeline.Note)))
	}
	return sentences
}

// describeTimelineEffects returns the sentences that explain gaps in the measurements and changes of the
// round-trip times.
func describeTimelineEffects(marks []timeline.Mark) []string {
	var sentences []string
	wasAsleep := len(marksOfKind(marks, timeline.Asleep)) > 0
	wasNotRunning := len(marksOfKind(marks, timeline.DaemonNotRunning)) > 0
	switch {
	case wasAsleep && wasNotRunning:
		sentences = append(sentences, "Deriba did not measure the connection while the computer was asleep or the recorder was not running.")
	case wasAsleep:
		sentences = append(sentences, "Deriba did not measure the connection while the computer was asleep.")
	case wasNotRunning:
		sentences = append(sentences, "Deriba did not measure the connection while the recorder was not running.")
	}
	for _, mark := range marks {
		if mark.Kind == timeline.NetworkChanged || mark.Kind == timeline.VPNConnected || mark.Kind == timeline.VPNDisconnected {
			return append(sentences, "The round-trip times before and after a change of the connection are not comparable, "+
				"because the packets took another route.")
		}
	}
	return sentences
}
