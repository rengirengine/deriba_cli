package chart

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"deriba/internal/timeline"
)

// timelineWindowStart is the start of syntheticSeries, which covers one hour in 12 rows of 5 minutes.
const timelineWindowStart = 1_700_000_000

func summaryWithMarks(marks []timeline.Mark) windowSummary {
	subject := syntheticSubject()
	subject.Timeline = marks
	return newWindowSummary(subject, newPlotFrame(subject.Series, 4))
}

func period(kind timeline.Kind, startOffsetSeconds int64, endOffsetSeconds int64) timeline.Mark {
	return timeline.Mark{
		Kind:             kind,
		StartUnixSeconds: timelineWindowStart + startOffsetSeconds,
		EndUnixSeconds:   timelineWindowStart + endOffsetSeconds,
	}
}

func moment(kind timeline.Kind, offsetSeconds int64) timeline.Mark {
	return period(kind, offsetSeconds, offsetSeconds)
}

func TestTimelineRowPlacesTheLetters(t *testing.T) {
	marks := []timeline.Mark{
		// The sleep began before the window and ended after 10 minutes.
		period(timeline.Asleep, -600, 600),
		// The network changed in the last column of the sleep.
		moment(timeline.NetworkChanged, 590),
		moment(timeline.VPNConnected, 1_800),
		// Periods that are shorter than a column still have a letter.
		period(timeline.LoadTest, 2_400, 2_430),
		moment(timeline.Note, 3_600),
		moment(timeline.Note, 3_700),
		{Kind: "unknown_kind", StartUnixSeconds: timelineWindowStart + 900, EndUnixSeconds: timelineWindowStart + 900},
	}
	row := timelineRow(marks, timelineWindowStart, timelineWindowStart+3_600, 12)
	var text strings.Builder
	for _, symbol := range row {
		if symbol == 0 {
			symbol = ' '
		}
		text.WriteRune(symbol)
	}
	// Each column covers 5 minutes. The note at the end of the window is in the last column, and the note after
	// the window is omitted.
	if want := "zn    v t  *"; text.String() != want {
		t.Errorf("row = %q, want %q", text.String(), want)
	}
	if !hasTimelineLetters(row) || hasTimelineLetters(timelineRow(nil, timelineWindowStart, timelineWindowStart+3_600, 12)) {
		t.Error("hasTimelineLetters is wrong for a row with letters or for an empty row")
	}
	if got := timelineRow(marks, timelineWindowStart, timelineWindowStart, 12); hasTimelineLetters(got) {
		t.Errorf("row of an empty window = %q, want no letters", string(got))
	}
}

func TestCaptionDescribesTheTimeline(t *testing.T) {
	marks := []timeline.Mark{
		period(timeline.Asleep, -600, 600),
		period(timeline.DaemonNotRunning, 1_200, 1_500),
		period(timeline.DaemonNotRunning, 3_300, 4_000),
		moment(timeline.NetworkChanged, 700),
		moment(timeline.VPNConnected, 1_800),
		moment(timeline.VPNConnected, 2_400),
		{Kind: timeline.Note, StartUnixSeconds: timelineWindowStart + 3_000, EndUnixSeconds: timelineWindowStart + 3_000, Description: "New modem."},
		moment(timeline.Note, 9_000),
	}
	want := []string{
		"The row.",
		"The computer was asleep from the start of the time window to 22:23 (z).",
		"The recorder was not running 2 times, for 10 minutes in total (o).",
		"The internet connection of the computer changed at 22:25 (n).",
		"The computer connected to a VPN or another tunnel 2 times, at 22:43 and 22:53 (v).",
		`The note at 23:03 reads "New modem." (*).`,
		"Deriba did not measure the connection while the computer was asleep or the recorder was not running.",
		"The round-trip times before and after a change of the connection are not comparable, because the packets took another route.",
	}
	if got := plainSentences(summaryWithMarks(marks).describeTimeline("The row.")); !slices.Equal(got, want) {
		t.Errorf("describeTimeline() =\n%q\nwant\n%q", got, want)
	}
	if got := summaryWithMarks([]timeline.Mark{moment(timeline.Note, 9_000)}).describeTimeline("The row."); got != nil {
		t.Errorf("describeTimeline() of a mark outside the window = %q, want nothing", got)
	}
}

func TestCaptionCountsManyMomentsAndNotes(t *testing.T) {
	var marks []timeline.Mark
	for index := range int64(5) {
		marks = append(marks, moment(timeline.WiFiRoamed, 600*index))
		note := moment(timeline.Note, 600*index+60)
		note.Description = strings.Repeat("long ", 20)
		marks = append(marks, note)
	}
	marks = append(marks, period(timeline.LoadTest, -100, 4_000))
	sentences := plainSentences(summaryWithMarks(marks).describeTimeline("The row."))
	if !slices.Contains(sentences, "The Wi-Fi connection changed to another access point 5 times (w).") {
		t.Errorf("the caption does not count the moments: %q", sentences)
	}
	if !slices.Contains(sentences, "The asterisks also mark 2 more notes.") {
		t.Errorf("the caption does not count the other notes: %q", sentences)
	}
	if !slices.Contains(sentences, "Deriba tested the connection under load during the whole time window (t).") {
		t.Errorf("the caption does not describe a period over the whole window: %q", sentences)
	}
	quoted := 0
	for _, sentence := range sentences {
		if strings.HasPrefix(sentence, "The note at ") {
			quoted++
			if !strings.Contains(sentence, "…") || len([]rune(sentence)) > 120 {
				t.Errorf("the note is not cut: %q", sentence)
			}
		}
	}
	if quoted != maximumListedNotes {
		t.Errorf("the caption quotes %d notes, want %d", quoted, maximumListedNotes)
	}
}

func TestTerminalChartMarksTheTimeline(t *testing.T) {
	subject := syntheticSubject()
	subject.Timeline = []timeline.Mark{period(timeline.Asleep, 600, 1_500), moment(timeline.NetworkChanged, 1_800)}
	options := TerminalOptions{Width: 60, Height: 8, Color: ColorNever}
	var withTimeline bytes.Buffer
	if err := RenderTerminal(&withTimeline, subject, options); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(withTimeline.String(), "\n")
	rowIndex := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), timelineRowLabel+" ") })
	if rowIndex < 0 {
		t.Fatalf("the chart does not have a row of events:\n%s", withTimeline.String())
	}
	// The label column is as wide as "events". Each column of the plot covers one minute, so the sleep fills
	// columns 10 to 24.
	row := []rune(lines[rowIndex])
	contentColumn := len([]rune(timelineRowLabel)) + 1
	if got := string(row[contentColumn+10 : contentColumn+25]); got != strings.Repeat("z", 15) {
		t.Errorf("columns of the sleep = %q, want 15 times z", got)
	}
	if got := row[contentColumn+30]; got != 'n' {
		t.Errorf("column of the network change = %q, want n", got)
	}
	if !strings.HasPrefix(strings.TrimSpace(lines[rowIndex-1]), "lost") {
		t.Errorf("the row of events does not follow the lost pings: %q", lines[rowIndex-1])
	}
	caption := strings.Join(strings.Fields(strings.Join(lines[rowIndex+1:], " ")), " ")
	for _, sentence := range []string{
		"The letters below the time axis mark the times of events.",
		"The computer was asleep from 22:23 to 22:38 (z).",
		"The internet connection of the computer changed at 22:43 (n).",
	} {
		if !strings.Contains(caption, sentence) {
			t.Errorf("the caption does not contain %q:\n%s", sentence, caption)
		}
	}

	var withoutTimeline bytes.Buffer
	if err := RenderTerminal(&withoutTimeline, syntheticSubject(), options); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(withoutTimeline.String(), timelineRowLabel) {
		t.Errorf("a chart without marks has a row of events:\n%s", withoutTimeline.String())
	}
}

func TestSVGChartMarksTheTimeline(t *testing.T) {
	subject := syntheticSubject()
	subject.Timeline = []timeline.Mark{
		period(timeline.Asleep, -600, 900),
		moment(timeline.VPNConnected, 1_800),
		period(timeline.DaemonNotRunning, 7_200, 7_500),
	}
	var withTimeline bytes.Buffer
	if err := RenderSVG(&withTimeline, subject); err != nil {
		t.Fatal(err)
	}
	var withoutTimeline bytes.Buffer
	if err := RenderSVG(&withoutTimeline, syntheticSubject()); err != nil {
		t.Fatal(err)
	}
	var periods, moments, letters []svgElement
	for _, element := range parseSVG(t, withTimeline.Bytes()) {
		switch element.attributes["class"] {
		case "period":
			periods = append(periods, element)
		case "moment":
			moments = append(moments, element)
		case "event":
			letters = append(letters, element)
		}
	}
	// The band of the sleep starts at the left edge of the plot. The plot is 800 pixels wide for one hour. The
	// period after the window is not drawn.
	if len(periods) != 1 || periods[0].attributes["x"] != "44.0" || periods[0].attributes["width"] != "200.0" {
		t.Errorf("bands = %+v, want one band of 200 pixels from the left edge", periods)
	}
	if len(moments) != 1 || moments[0].attributes["x1"] != "444.0" || moments[0].attributes["stroke"] != "#6a4c93" {
		t.Errorf("lines = %+v, want one line in the middle of the plot", moments)
	}
	var text strings.Builder
	for _, letter := range letters {
		text.WriteString(letter.text)
	}
	// The columns of the row are 10 pixels wide, so the sleep has 20 letters.
	if want := strings.Repeat("z", 20) + "v"; text.String() != want {
		t.Errorf("letters = %q, want %q", text.String(), want)
	}
	if !strings.Contains(withTimeline.String(), "The computer was asleep from the start of the time window to") {
		t.Errorf("the caption does not describe the sleep:\n%s", withTimeline.String())
	}
	for _, class := range []string{`class="period"`, `class="moment"`, `class="event"`} {
		if strings.Contains(withoutTimeline.String(), class) {
			t.Errorf("a chart without marks contains %s", class)
		}
	}
}
