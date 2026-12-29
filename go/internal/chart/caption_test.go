package chart

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
)

// plainSentences replaces the unit separators with spaces.
func plainSentences(sentences []string) []string {
	var plain []string
	for _, sentence := range sentences {
		plain = append(plain, strings.ReplaceAll(sentence, unitSeparator, " "))
	}
	return plain
}

func summaryOfSeries(series history.Series) windowSummary {
	subject := Subject{
		Noun:      "target",
		ProbeName: "ICMP",
		Interval:  time.Second,
		Series:    series,
	}
	return newWindowSummary(subject, newPlotFrame(series, 4))
}

func TestCaptionDescribesTheLine(t *testing.T) {
	// Seven rows have a median of 15 ms, starting at 22:13. Three rows have a median of 35 ms, starting at
	// 22:58.
	want := []string{
		"The line represents the median round-trip time in periods of 5 minutes, which averaged 21.0 ms and was 35.0 ms at the end.",
		"The lowest median was 15.0 ms at 22:13, while the highest one was 35.0 ms at 22:58.",
		"The jitter, the difference between two consecutive round-trip times, averaged 1.60 ms.",
	}
	if got := plainSentences(summaryOfSeries(syntheticSeries()).describeLine()); !slices.Equal(got, want) {
		t.Errorf("describeLine() = %q, want %q", got, want)
	}

	// The caption omits the lowest and the highest median if all medians are equal, and the jitter if it is
	// unknown.
	row := measuredRow(syntheticStart, 10, 0)
	row.JitterMilliseconds = math.NaN()
	series := history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{row}}
	want = []string{"The line represents the median round-trip time in periods of 5 minutes, which averaged 15.0 ms and was 15.0 ms at the end."}
	if got := plainSentences(summaryOfSeries(series).describeLine()); !slices.Equal(got, want) {
		t.Errorf("describeLine() of one row = %q, want %q", got, want)
	}

	series.Rows = []history.Row{unansweredRow(syntheticStart, 100)}
	if got := summaryOfSeries(series).describeLine(); got != nil {
		t.Errorf("describeLine() without an answer = %q, want nothing", got)
	}
}

// Medians above the axis are drawn at the upper edge, so the caption must say that their real value is higher.
func TestCaptionMentionsMediansAboveTheAxis(t *testing.T) {
	series := history.Series{RowLength: 5 * time.Minute}
	for index := range 30 {
		series.Rows = append(series.Rows, measuredRow(syntheticStart.Add(time.Duration(index)*series.RowLength), 10, 0))
	}
	series.Rows[7] = measuredRow(series.Rows[7].StartedAt, 795, 0)
	const want = "Medians above 30 ms exceed the scale of the chart and appear at its upper edge."
	if got := plainSentences(summaryOfSeries(series).describeLine()); !slices.Contains(got, want) {
		t.Errorf("describeLine() = %q lacks %q", got, want)
	}
	series.Rows[7] = series.Rows[6]
	if got := plainSentences(summaryOfSeries(series).describeLine()); slices.Contains(got, want) {
		t.Errorf("describeLine() without a high median = %q contains %q", got, want)
	}
}

func TestAveragesAreWeightedWithTheMeasuredTime(t *testing.T) {
	short := measuredRow(syntheticStart, 45, 50)
	short.MeasuredSeconds = 75
	complete := measuredRow(syntheticStart.Add(5*time.Minute), 5, 0)
	series := history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{short, complete}}
	summary := summaryOfSeries(series)
	if got := summary.lossPercent.average; math.Abs(got-10) > 1e-9 {
		t.Errorf("average loss = %v, want 10", got)
	}
	if got := summary.medianMilliseconds.average; math.Abs(got-18) > 1e-9 {
		t.Errorf("average median = %v, want 18", got)
	}
}

func TestDescribeMoment(t *testing.T) {
	zone := time.FixedZone("+03", 3*3600)
	replaceLocalTimeZone(t, zone)
	moment := time.Date(2023, time.December, 8, 21, 40, 0, 0, zone)
	year := time.Now().Year()
	for _, c := range []struct {
		start  time.Time
		end    time.Time
		moment time.Time
		want   string
	}{
		{start: moment.Add(-time.Hour), end: moment.Add(time.Hour), moment: moment, want: "21:40"},
		{start: moment.Add(-24 * time.Hour), end: moment.Add(3 * time.Hour), moment: moment, want: "21:40 on Friday"},
		{start: moment.AddDate(0, 0, -7), end: moment.Add(time.Hour), moment: moment, want: "21:40 on Dec 8, 2023"},
		// This window is shorter than a week, but it contains two parts of a Friday.
		{start: moment.AddDate(0, 0, -7).Add(time.Hour), end: moment.Add(time.Minute), moment: moment, want: "21:40 on Dec 8, 2023"},
		{start: moment.AddDate(0, 0, -6), end: moment.Add(140 * time.Minute), moment: moment, want: "21:40 on Friday"},
		{
			start:  time.Date(year, time.March, 1, 0, 0, 0, 0, zone),
			end:    time.Date(year, time.April, 1, 0, 0, 0, 0, zone),
			moment: time.Date(year, time.March, 23, 21, 0, 0, 0, zone),
			want:   "21:00 on Mar 23",
		},
	} {
		summary := windowSummary{frame: newPlotFrame(gapFromTo(c.start, c.end), 4)}
		if got := summary.describeMoment(c.moment); got != c.want {
			t.Errorf("describeMoment() from %s to %s = %q, want %q", c.start, c.end, got, c.want)
		}
	}
}

func TestDescribeTimeOfARow(t *testing.T) {
	december := func(day int, hour int, minute int) time.Time {
		return time.Date(2023, time.December, day, hour, minute, 0, 0, time.UTC)
	}
	for _, c := range []struct {
		start     time.Time
		length    time.Duration
		dayLayout string
		want      string
	}{
		{start: december(13, 14, 3), length: 6 * time.Minute, want: "at 14:03"},
		{start: december(13, 23, 57), length: 6 * time.Minute, dayLayout: "Monday", want: "at 23:57 on Wednesday"},
		{start: december(13, 14, 0), length: 10 * time.Minute, want: "between 14:00 and 14:10"},
		{start: december(13, 12, 0), length: 12 * time.Hour, dayLayout: "Jan 2", want: "between 12:00 and 24:00 on Dec 13"},
		{start: december(13, 15, 0), length: 12 * time.Hour, dayLayout: "Jan 2", want: "between 15:00 on Dec 13 and 03:00 on Dec 14"},
		{start: december(13, 0, 0), length: 24 * time.Hour, dayLayout: "Monday", want: "on Wednesday"},
		{start: december(13, 3, 0), length: 24 * time.Hour, dayLayout: "Jan 2", want: "between Dec 13 and Dec 14"},
		{start: december(7, 0, 0), length: 6 * 24 * time.Hour, dayLayout: "Jan 2", want: "between Dec 7 and Dec 12"},
	} {
		value := rowValue{startTime: c.start, endTime: c.start.Add(c.length)}
		if got := value.describeTime(c.dayLayout); got != c.want {
			t.Errorf("describeTime() of %s from %s = %q, want %q", c.length, c.start.Format(time.DateTime), got, c.want)
		}
	}
}

// The caption writes the day only once if both medians occurred on the same day.
func TestDescribeTheTimeOfTheLowestMedian(t *testing.T) {
	start := time.Date(2023, time.December, 13, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		lowestRow  int
		highestRow int
		want       string
	}{
		{lowestRow: 2, highestRow: 3, want: "between 12:00 and 18:00, while the highest one was 45.0 ms between 18:00 and 24:00 on Wednesday."},
		{lowestRow: 3, highestRow: 1, want: "between 18:00 and 24:00, while the highest one was 45.0 ms between 06:00 and 12:00 on Wednesday."},
		{lowestRow: 3, highestRow: 4, want: "between 18:00 and 24:00 on Wednesday, while the highest one was 45.0 ms between 00:00 and 06:00 on Thursday."},
		{lowestRow: 4, highestRow: 3, want: "between 00:00 and 06:00 on Thursday, while the highest one was 45.0 ms between 18:00 and 24:00 on Wednesday."},
	} {
		series := history.Series{RowLength: 6 * time.Hour}
		for index := range 8 {
			fastestMilliseconds := 20.0
			switch index {
			case c.lowestRow:
				fastestMilliseconds = 10
			case c.highestRow:
				fastestMilliseconds = 40
			}
			series.Rows = append(series.Rows, measuredRow(start.Add(time.Duration(index)*series.RowLength), fastestMilliseconds, 0))
		}
		want := "The lowest median was 15.0 ms " + c.want
		if got := plainSentences(summaryOfSeries(series).describeLine())[1]; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDescribeLoss(t *testing.T) {
	// All pings of the row at 22:38 were lost.
	want := []string{"The packet loss averaged 13.2% and was 15.0% at the end, with a maximum of 100.0% at 22:38."}
	if got := summaryOfSeries(syntheticSeries()).describeLoss(); !slices.Equal(got, want) {
		t.Errorf("describeLoss() = %q, want %q", got, want)
	}
	for _, c := range []struct {
		lossPercent float64
		want        string
	}{

		{lossPercent: 0, want: "The target responded to all pings during this time window."},
		{lossPercent: 0.04, want: "The packet loss averaged less than 0.1% and was less than 0.1% at the end, with a maximum of less than 0.1% at 22:13."},
		{lossPercent: 2.06, want: "The packet loss averaged 2.1% and was 2.1% at the end, with a maximum of 2.1% at 22:13."},
		{lossPercent: 99.97, want: "The packet loss averaged more than 99.9% and was more than 99.9% at the end, with a maximum of more than 99.9% at 22:13."},
		{lossPercent: 100, want: "All pings during this time window were lost."},
	} {
		series := history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{unansweredRow(syntheticStart, c.lossPercent)}}
		if got := summaryOfSeries(series).describeLoss()[0]; got != c.want {
			t.Errorf("describeLoss() of %v%% = %q, want %q", c.lossPercent, got, c.want)
		}
	}
}

// Without a reply, the chart does not contain a line whose color the caption could explain.
func TestCaptionOmitsTheLineIfAllPingsWereLost(t *testing.T) {
	series := history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{unansweredRow(syntheticStart, 100)}}
	paragraphs := summaryOfSeries(series).captionParagraphs(captionParts{marks: lossMarks(series.Rows, 2), inColor: true})
	want := []string{
		"All pings during this time window were lost.",
		"The cross below the time axis stands for a packet loss of 100%.",
		"Deriba measures this target every second with the probe ICMP.",
	}
	if len(paragraphs) != 1 || !slices.Equal(plainSentences(paragraphs[0]), want) {
		t.Errorf("captionParagraphs() = %q, want one paragraph with %q", paragraphs, want)
	}
}

func colorOfHex(hex string) lossColor {
	colors := lossColors()
	return colors[slices.IndexFunc(colors, func(color lossColor) bool { return color.hex == hex })]
}

// requireMedianColor checks the color of the median line in both kinds of charts, and of the latest median
// beside the terminal chart.
func requireMedianColor(t *testing.T, series history.Series, want lossColor) {
	t.Helper()
	subject := Subject{
		Title:     "Office.VPN",
		Host:      "192.0.2.1",
		Noun:      "target",
		ProbeName: "ICMP",
		Interval:  time.Second,
		Series:    series,
	}
	var document, text bytes.Buffer
	err := errors.Join(RenderSVG(&document, subject), RenderTerminal(&text, subject, TerminalOptions{Width: 40, Color: ColorAlways}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(document.String(), `stroke="`+want.hex+`" stroke-width="2"`) {
		t.Errorf("the SVG chart does not draw the median in %s", want.hex)
	}
	inColor := func(content string) string {
		return "\x1b[" + want.ansi + "m" + content
	}
	for _, part := range []string{inColor(string(medianSymbol)), inColor("15.0 ms")} {
		if !strings.Contains(text.String(), part) {
			t.Errorf("the chart lacks %q:\n%q", part, text.String())
		}
	}
}

func TestASinglePingInALongRowIsVisible(t *testing.T) {
	const pingCount = 500_000
	for _, c := range []struct {
		lossPercent float64
		lostCount   int
		wantLoss    string
		wantMark    string
		wantColor   string
	}{
		{lossPercent: 0, lostCount: 1, wantLoss: "less than 0.1%", wantMark: "1", wantColor: "#00b8ff"},
		{lossPercent: 100, lostCount: pingCount - 1, wantLoss: "more than 99.9%", wantMark: "+", wantColor: "#ff0000"},
	} {
		// LossPercent is rounded to three decimals, so the single lost or answered ping appears only in the counts.
		// Half of the lost pings are counted as not sent.
		row := measuredRow(syntheticStart, 10, c.lossPercent)
		row.NotSent = c.lostCount / 2
		row.Sent = pingCount - row.NotSent
		row.Lost = c.lostCount - row.NotSent
		series := history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{row}}
		want := "The packet loss averaged " + c.wantLoss + " and was " + c.wantLoss + " at the end, with a maximum of " + c.wantLoss + " at 22:13."
		if got := summaryOfSeries(series).describeLoss()[0]; got != want {
			t.Errorf("describeLoss() with %d lost pings of %d = %q, want %q", c.lostCount, pingCount, got, want)
		}
		// Test both branches of lossMarks: a row as wide as a column, and a row that covers two columns.
		for columnCount := 1; columnCount <= 2; columnCount++ {
			if got := lossMarks(series.Rows, columnCount)[0]; got.text != c.wantMark || got.color.hex != c.wantColor {
				t.Errorf("mark with %d lost pings of %d = %+v, want %s in %s", c.lostCount, pingCount, got, c.wantMark, c.wantColor)
			}
		}
		requireMedianColor(t, series, colorOfHex(c.wantColor))
	}
}

func TestDescribeProbe(t *testing.T) {
	for _, c := range []struct {
		interval time.Duration
		want     []string
	}{
		{interval: time.Second, want: []string{"Deriba measures this router every second with the probe ICMP."}},
		{interval: 2500 * time.Millisecond, want: []string{"Deriba measures this router every 2.5 seconds with the probe ICMP."}},
		{interval: time.Minute, want: []string{"Deriba measures this router every 60 seconds with the probe ICMP."}},
		{interval: 0, want: nil},
	} {
		summary := summaryOfSeries(syntheticSeries())
		summary.subject.Noun = "router"
		summary.subject.Interval = c.interval
		if got := plainSentences(summary.describeProbe()); !slices.Equal(got, c.want) {
			t.Errorf("describeProbe() with an interval of %s = %q, want %q", c.interval, got, c.want)
		}
	}
}

func TestDescribeProbeOfAnEmptyWindow(t *testing.T) {
	summary := summaryOfSeries(history.Series{RowLength: 5 * time.Minute, Rows: []history.Row{unansweredRow(syntheticStart, math.NaN())}})
	if got := summary.describeLoss(); got != nil {
		t.Errorf("describeLoss() without measurements = %q, want nothing", got)
	}
	for interval, want := range map[time.Duration]string{
		5 * time.Second: "Although Deriba measures this target every 5 seconds with the probe ICMP, this time window does not contain any measurements.",
		0:               "Deriba did not measure this target during this time window.",
	} {
		summary.subject.Interval = interval
		if got := plainSentences(summary.describeProbe()); !slices.Equal(got, []string{want}) {
			t.Errorf("describeProbe() with an interval of %s = %q, want %q", interval, got, want)
		}
	}
}

func TestDescribeProbeOfANewTarget(t *testing.T) {
	series := syntheticSeries()
	series.DataStartedAt = syntheticStart.Add(15 * time.Minute)
	want := "The first stored measurement took place at 22:28."
	if got := summaryOfSeries(series).describeProbe(); got[len(got)-1] != want {
		t.Errorf("describeProbe() = %q, want %q at its end", got, want)
	}

	// The measurements began three days after the end of the window, so the caption must include the date.
	series.DataStartedAt = syntheticStart.Add(73 * time.Hour)
	want = "The first stored measurement took place at 23:13 on Nov 17, 2023, after the end of this time window."
	if got := summaryOfSeries(series).describeProbe(); got[len(got)-1] != want {
		t.Errorf("describeProbe() = %q, want %q at its end", got, want)
	}
}

func TestSubtitleKeepsTheWindowTogether(t *testing.T) {
	start := time.Date(2023, time.November, 14, 22, 13, 0, 0, time.UTC)
	frame := newPlotFrame(gapFromTo(start, start.Add(time.Hour)), 4)
	subtitle := describeSubtitle("8.8.8.8", frame)
	if got := wrapCaption([]string{subtitle}, 80); !slices.Equal(got, []string{"Round-trip times to 8.8.8.8 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle %q", got)
	}
	want := []string{"Round-trip times to 8.8.8.8 in ms,", "Tue Nov 14 2023 22:13 to 23:13 UTC"}
	if got := wrapCaption([]string{subtitle}, 50); !slices.Equal(got, want) {
		t.Errorf("wrapped subtitle %q, want %q", got, want)
	}
	if got := wrapCaption([]string{describeSubtitle("", frame)}, 80); !slices.Equal(got, []string{"Round-trip times in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle without a host %q", got)
	}
}

func TestNumberPatternFindsNumbersWithTheirUnits(t *testing.T) {
	got := numberPattern.FindAllString("The lowest median was 19.6 ms at 09:35. The packet loss averaged 1.0% in periods of 20 minutes.", -1)
	want := []string{"19.6 ms", "09:35", "1.0%", "20"}
	if !slices.Equal(got, want) {
		t.Errorf("numbers %q, want %q", got, want)
	}
}
