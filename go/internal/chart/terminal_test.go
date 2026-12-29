package chart

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type terminalFigure struct {
	header []string
	// plotLines are the complete lines of the plot from top to bottom. plot contains the same lines without the
	// labels.
	plotLines []string
	plot      [][]rune
	// labeledLines are all lines with a label column: the plot, the times and the packet loss.
	labeledLines []string
	// contentColumn is the position in the line at which the plot begins.
	contentColumn int
	times         []rune
	lost          []rune
	// caption contains the text of captionLines, joined with single spaces.
	captionLines []string
	caption      string
}

// parseTerminalFigure splits the text of a chart into its parts. The plot ends with the baseline, which
// starts with '─' or '┬'.
func parseTerminalFigure(t *testing.T, text string, width int) terminalFigure {
	t.Helper()
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	var figure terminalFigure
	index := 0
	for ; index < len(lines) && lines[index] != ""; index++ {
		figure.header = append(figure.header, lines[index])
	}
	baselineIndex := slices.IndexFunc(lines, func(line string) bool { return strings.ContainsAny(line, "─┬") })
	if baselineIndex < 0 || baselineIndex+1 >= len(lines) {
		t.Fatalf("chart without a baseline and times:\n%s", text)
	}
	figure.contentColumn = slices.IndexFunc([]rune(lines[baselineIndex]), func(r rune) bool { return r == '─' || r == '┬' })
	cells := func(line string) []rune {
		runes := []rune(line + strings.Repeat(" ", figure.contentColumn+width))
		return runes[figure.contentColumn : figure.contentColumn+width]
	}
	for _, line := range lines[index+1 : baselineIndex+1] {
		figure.plotLines = append(figure.plotLines, line)
		figure.plot = append(figure.plot, cells(line))
	}
	figure.times = cells(lines[baselineIndex+1])
	index = baselineIndex + 2
	if index < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[index]), "lost") {
		figure.lost = cells(lines[index])
		index++
	}
	figure.labeledLines = lines[len(figure.header)+1 : index]
	figure.captionLines = lines[index:]
	figure.caption = strings.Join(strings.Fields(strings.Join(figure.captionLines, " ")), " ")
	return figure
}

// plotColumn returns the cells of a column from top to bottom.
func (figure terminalFigure) plotColumn(columnIndex int) []rune {
	var cells []rune
	for _, line := range figure.plot {
		cells = append(cells, line[columnIndex])
	}
	return cells
}

func syntheticSubject() Subject {
	return Subject{
		Title:     "Internet.Cloudflare",
		Host:      "1.1.1.1",
		Noun:      "target",
		ProbeName: "ICMP",
		Interval:  time.Second,
		Series:    syntheticSeries(),
	}
}

func TestTerminalChartShapes(t *testing.T) {
	var out bytes.Buffer
	options := TerminalOptions{Width: 12, Height: 8, Color: ColorNever}
	if err := RenderTerminal(&out, syntheticSubject(), options); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	figure := parseTerminalFigure(t, text, 12)
	subtitle := strings.Join(figure.header[1:], " ")
	if figure.header[0] != "Internet.Cloudflare" ||
		subtitle != "Round-trip times to 1.1.1.1 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC" {
		t.Fatalf("header %q", figure.header)
	}
	// The actual height can differ from the 8 requested lines by up to two lines.
	if len(figure.plot) < 6 || len(figure.plot) > 10 {
		t.Fatalf("%d lines in the plot:\n%s", len(figure.plot), text)
	}
	// All pings of row 5 were lost, and row 8 does not contain measurements. Their columns contain only the grid
	// lines.
	for _, columnIndex := range []int{5, 8} {
		if cells := figure.plotColumn(columnIndex); strings.Trim(string(cells), " ┈─┬") != "" {
			t.Fatalf("column %d = %q, want an empty column", columnIndex, string(cells))
		}
	}
	low, high := slices.Index(figure.plotColumn(0), '━'), slices.Index(figure.plotColumn(11), '━')
	if low < 0 || high < 0 || high >= low {
		t.Fatalf("median of the slow rows must be drawn higher: lines %d (15 ms) and %d (35 ms)\n%s", low, high, text)
	}
	if !strings.HasSuffix(figure.plotLines[high], "━ 35.0 ms") {
		t.Fatalf("the line of the latest median %q must end with its label", figure.plotLines[high])
	}
	if !strings.Contains(string(figure.times), "23:00") {
		t.Fatalf("times %q lack 23:00", string(figure.times))
	}
	if got := string(figure.lost); got != "     ×   333" {
		t.Fatalf("lost pings %q, want a cross for row 5 and 3 for rows 9 to 11", got)
	}
	for _, want := range []string{
		"The line represents the median round-trip time in periods of 5 minutes, which averaged 21.0 ms and was 35.0 ms at the end. " +
			"The lowest median was 15.0 ms at 22:13, while the highest one was 35.0 ms at 22:58. " +
			"The jitter, the difference between two consecutive round-trip times, averaged 1.60 ms. " +
			"The shading around the line represents the spread of the round-trip times and is darker where more pings had similar times.",
		"The packet loss averaged 13.2% and was 15.0% at the end, with a maximum of 100.0% at 22:38. " +
			"The digits below the time axis represent the highest packet loss in steps of 5%. " +
			"For example, the digit 2 stands for a loss of more than 5% and at most 10%. " +
			"The cross stands for a loss of 100%. Deriba measures this target every second with the probe ICMP.",
	} {
		if !strings.Contains(figure.caption, want) {
			t.Errorf("caption lacks %q:\n%s", want, figure.caption)
		}
	}
	if strings.Contains(strings.ToLower(figure.caption), "green") {
		t.Errorf("the caption of a chart without colors must not mention them:\n%s", figure.caption)
	}
	if strings.Contains(text, "·") {
		t.Fatalf("the chart must not contain middle dots:\n%s", text)
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatal("ColorNever must not emit escape codes")
	}
}

// Each row covers five columns. Gaps must have neither a mark nor a median, and rows without packet loss must
// have only a median.
func TestTerminalChartMarksEachColumnWithALoss(t *testing.T) {
	var out bytes.Buffer
	if err := RenderTerminal(&out, syntheticSubject(), TerminalOptions{Width: 60, Color: ColorNever}); err != nil {
		t.Fatal(err)
	}
	figure := parseTerminalFigure(t, out.String(), 60)
	want := strings.Repeat(" ", 25) + "×××××" + strings.Repeat(" ", 15) + strings.Repeat("3", 15)
	if got := string(figure.lost); got != want {
		t.Errorf("lost pings %q, want %q", got, want)
	}
	for columnIndex := range 60 {
		isAnswered := slices.Contains(figure.plotColumn(columnIndex), medianSymbol)
		if row := columnIndex / 5; isAnswered == (row == 5 || row == 8) {
			t.Errorf("column %d of row %d has a median: %v", columnIndex, row, isAnswered)
		}
	}
}

func TestTerminalChartLayout(t *testing.T) {
	var out bytes.Buffer
	options := TerminalOptions{Width: 72, Color: ColorNever}
	if err := RenderTerminal(&out, syntheticSubject(), options); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	figure := parseTerminalFigure(t, text, 72)
	// The label column is as wide as "lost". The label "35.0 ms" of the latest median follows the plot after a
	// space.
	const contentColumn = 5
	const figureWidth = contentColumn + 72 + 1 + 7
	if figure.contentColumn != contentColumn {
		t.Fatalf("the plot starts in column %d, want %d:\n%s", figure.contentColumn, contentColumn, text)
	}
	labelPattern := regexp.MustCompile(`^ *([0-9.]+|lost)? $`)
	for _, line := range figure.labeledLines {
		runes := []rune(line)
		if len(runes) > figureWidth || (len(runes) > contentColumn && !labelPattern.MatchString(string(runes[:contentColumn]))) {
			t.Errorf("line %q: want a right-aligned label and at most %d columns", line, figureWidth)
		}
	}
	for _, line := range append(slices.Clone(figure.header), figure.captionLines...) {
		if len([]rune(line)) > captionWidth || strings.HasPrefix(line, " ") {
			t.Errorf("line %q: want at most %d columns from the left edge", line, captionWidth)
		}
	}
}

func TestTerminalColorFollowsNoColorConvention(t *testing.T) {
	var colored, plain bytes.Buffer
	RenderTerminal(&colored, syntheticSubject(), TerminalOptions{Width: 12, Height: 6, Color: ColorAlways})
	if !strings.Contains(colored.String(), "\x1b[32m━") || !strings.Contains(colored.String(), "\x1b[94m━") {
		t.Fatal("ColorAlways must color the median green without loss and violet with a loss of 15%")
	}
	words := strings.Fields(regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(colored.String(), ""))
	if !strings.Contains(strings.Join(words, " "), "The line is green in periods without lost pings and otherwise has the color of the mark below it.") {
		t.Fatalf("the caption of a chart in color must explain the colors:\n%s", colored.String())
	}
	t.Setenv("NO_COLOR", "1")
	RenderTerminal(&plain, syntheticSubject(), TerminalOptions{
		Width:            12,
		Height:           6,
		Color:            ColorAutomatic,
		OutputIsTerminal: true,
	})
	if strings.Contains(plain.String(), "\x1b[") {
		t.Fatal("NO_COLOR must win over automatic coloring")
	}
}

// TestCaptionNumbersStandOut checks that the words are gray and the numbers have the default color.
func TestCaptionNumbersStandOut(t *testing.T) {
	renderer := &terminalRenderer{useColor: true}
	got := renderer.paintCaptionLine("The lowest median was 19.6 ms at 09:35.")
	want := "\x1b[90mThe lowest median was \x1b[0m19.6 ms\x1b[90m at \x1b[0m09:35\x1b[90m.\x1b[0m"
	if got != want {
		t.Fatalf("paintCaptionLine() = %q, want %q", got, want)
	}
}
