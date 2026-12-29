package chart

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"deriba/internal/textfmt"
)

// The plot does not have a frame. It consists of faint lines at the latency ticks, a baseline at 0 ms and the
// median line, which ends with the latest median as a label.

// ANSI codes of the parts of the chart. Everything except the median line and the loss marks is gray, so that
// these remain prominent.
const (
	ansiBold      = "1"
	ansiGray      = "90"
	ansiFaintGray = "2;90"
)

// The median symbol is a heavy line character, so that consecutive medians form a line that differs from the
// lighter baseline.
const (
	medianSymbol       = '━'
	ruleSymbol         = '┈'
	baselineSymbol     = '─'
	baselineTickSymbol = '┬'
)

// captionWidth limits the caption to a readable line length in wide terminals.
const captionWidth = 72

// smokeShade is a block character for up to maximumShare of the round-trip times of a column.
type smokeShade struct {
	symbol       rune
	maximumShare float64
	// The lightest shade is faint, so that single slow pings do not distract from the median.
	ansiColor string
}

// smokeShades returns the shades in ascending order of their shares.
func smokeShades() []smokeShade {
	return []smokeShade{
		{symbol: '░', maximumShare: 0.10, ansiColor: ansiFaintGray},
		{symbol: '▒', maximumShare: 0.25, ansiColor: ansiGray},
		{symbol: '▓', maximumShare: 0.50, ansiColor: ansiGray},
		{symbol: '█', maximumShare: 1, ansiColor: ansiGray},
	}
}

type terminalCell struct {
	symbol rune
	// ansiColor is an ANSI color code, or empty for the default color.
	ansiColor string
}

type terminalLabel struct {
	text      string
	ansiColor string
}

type terminalRenderer struct {
	writer   *bufio.Writer
	subject  Subject
	frame    plotFrame
	summary  windowSummary
	useColor bool
	// width is the number of columns of the plot, without the labels.
	width int
	// lineCount is the number of lines of the plot. Line 0 is the bottom line, and its center represents 0 ms.
	lineCount int
	// linesPerTick is the number of lines between two latency ticks.
	linesPerTick int
	// lineMilliseconds is the latency difference between two adjacent lines.
	lineMilliseconds float64
	// labelWidth is the width of the label column to the left of the plot.
	labelWidth int
	ticks      []timeTick
	marks      []lossMark
	// timelineRow contains the letter for each column, or 0 for a column without an event.
	timelineRow []rune
	// endLine is the line of the latest median, and endLabel is its text. The label is empty if the window does
	// not contain a median.
	endLine  int
	endLabel terminalLabel
}

// RenderTerminal draws the chart with Unicode block characters. The series must not have more rows than the
// chart has columns. Darker cells contain a larger share of the round-trip times of a row. Columns without
// measurements contain only the grid lines.
func RenderTerminal(writer io.Writer, subject Subject, options TerminalOptions) error {
	renderer := newTerminalRenderer(writer, subject, options)
	renderer.writeHeader()
	renderer.writePlot()
	renderer.writeTimeLabels()
	renderer.writeLossMarks()
	renderer.writeTimeline()
	renderer.writeCaption()
	return renderer.writer.Flush()
}

// newTerminalRenderer rounds the requested height, so that each latency tick falls on the center of a line.
// The buffered writer keeps the first write error, which Flush returns in RenderTerminal.
func newTerminalRenderer(writer io.Writer, subject Subject, options TerminalOptions) *terminalRenderer {
	frame := newPlotFrame(subject.Series, 4)
	tickIntervals := max(1, len(frame.ticksMilliseconds)-1)
	requestedLines := options.Height
	if requestedLines <= 0 {
		requestedLines = 12
	}
	linesPerTick := max(1, int(math.Round(float64(requestedLines-1)/float64(tickIntervals))))
	renderer := &terminalRenderer{
		writer:           bufio.NewWriter(writer),
		subject:          subject,
		frame:            frame,
		summary:          newWindowSummary(subject, frame),
		useColor:         usesColor(options),
		width:            options.Width,
		lineCount:        tickIntervals*linesPerTick + 1,
		linesPerTick:     linesPerTick,
		lineMilliseconds: frame.tickIntervalMilliseconds / float64(linesPerTick),
		ticks:            timeTicks(frame.startTime, frame.endTime, options.Width),
		marks:            lossMarks(frame.series.Rows, options.Width),
		timelineRow:      timelineRow(subject.Timeline, frame.startTime.Unix(), frame.endTime.Unix(), options.Width),
	}
	renderer.endLine, renderer.endLabel = renderer.latestMedian()
	renderer.labelWidth = renderer.widestLabel()
	return renderer
}

func usesColor(options TerminalOptions) bool {
	switch options.Color {
	case ColorAlways:
		return true
	case ColorAutomatic:
		return options.OutputIsTerminal && os.Getenv("NO_COLOR") == ""
	}
	return false
}

// widestLabel returns the width of the longest label in the label column.
func (renderer *terminalRenderer) widestLabel() int {
	widest := 0
	if hasMarks(renderer.marks) {
		widest = utf8.RuneCountInString(lossRowLabel)
	}
	if hasTimelineLetters(renderer.timelineRow) {
		widest = utf8.RuneCountInString(timelineRowLabel)
	}
	for line := 0; line < renderer.lineCount; line += renderer.linesPerTick {
		widest = max(widest, utf8.RuneCountInString(renderer.latencyLabel(line)))
	}
	return widest
}

// figureWidth returns the width of the plot including the label column and the label of the latest median.
func (renderer *terminalRenderer) figureWidth() int {
	width := renderer.labelWidth + 1 + renderer.width
	if renderer.endLabel.text != "" {
		width += 1 + utf8.RuneCountInString(renderer.endLabel.text)
	}
	return width
}

// ---------------------------------------------------------------- lines

// paint adds the ANSI code to the text if the chart uses color.
func (renderer *terminalRenderer) paint(text string, ansiCode string) string {
	if !renderer.useColor || ansiCode == "" || text == "" {
		return text
	}
	return "\x1b[" + ansiCode + "m" + text + "\x1b[0m"
}

// paintCells joins the symbols of the cells. Consecutive cells of the same color share one ANSI code.
func (renderer *terminalRenderer) paintCells(cells []terminalCell) string {
	var builder strings.Builder
	runStart := 0
	for index := 1; index <= len(cells); index++ {
		if index < len(cells) && cells[index].ansiColor == cells[runStart].ansiColor {
			continue
		}
		var run strings.Builder
		for _, cell := range cells[runStart:index] {
			run.WriteRune(cell.symbol)
		}
		builder.WriteString(renderer.paint(run.String(), cells[runStart].ansiColor))
		runStart = index
	}
	return builder.String()
}

// writeLine writes a right-aligned label, a space and the content, without trailing spaces.
func (renderer *terminalRenderer) writeLine(label string, content string) {
	padding := strings.Repeat(" ", max(0, renderer.labelWidth-utf8.RuneCountInString(label)))
	line := padding + renderer.paint(label, ansiGray) + " " + content
	fmt.Fprintln(renderer.writer, strings.TrimRight(line, " "))
}

// ---------------------------------------------------------------- header

func (renderer *terminalRenderer) writeHeader() {
	for _, line := range textfmt.Wrap(renderer.subject.Title, renderer.figureWidth()) {
		fmt.Fprintln(renderer.writer, renderer.paint(line, ansiBold))
	}
	subtitle := describeSubtitle(renderer.subject.Host, renderer.frame)
	for _, line := range wrapCaption([]string{subtitle}, renderer.figureWidth()) {
		fmt.Fprintln(renderer.writer, renderer.paint(line, ansiGray))
	}
	fmt.Fprintln(renderer.writer)
}

// ---------------------------------------------------------------- plot

func (renderer *terminalRenderer) writePlot() {
	grid := renderer.plotGrid()
	for line := renderer.lineCount - 1; line >= 0; line-- {
		label := ""
		if line%renderer.linesPerTick == 0 {
			label = renderer.latencyLabel(line)
		}
		content := renderer.paintCells(grid[line])
		if line == renderer.endLine && renderer.endLabel.text != "" {
			content += " " + renderer.paint(renderer.endLabel.text, renderer.endLabel.ansiColor)
		}
		renderer.writeLine(label, content)
	}
}

func (renderer *terminalRenderer) latencyLabel(line int) string {
	return renderer.frame.latencyLabel(float64(line) * renderer.lineMilliseconds)
}

// lineOf returns the line that is nearest to a latency, counted from the bottom. Latencies above the top are
// in the top line.
func (renderer *terminalRenderer) lineOf(milliseconds float64) int {
	line := int(math.Round(milliseconds / renderer.lineMilliseconds))
	return max(0, min(renderer.lineCount-1, line))
}

// plotGrid returns the cells of the plot. The first index is the line, counted from the bottom.
func (renderer *terminalRenderer) plotGrid() [][]terminalCell {
	grid := make([][]terminalCell, renderer.lineCount)
	for line := range grid {
		grid[line] = renderer.emptyLine(line)
	}
	rows := renderer.frame.series.Rows
	for columnIndex := range renderer.width {
		row := rows[rowOfColumn(columnIndex, renderer.width, len(rows))]
		if math.IsNaN(row.MedianMilliseconds) {
			continue
		}
		renderer.shadeColumn(grid, columnIndex, row.DistributionMilliseconds)
		grid[renderer.lineOf(row.MedianMilliseconds)][columnIndex] = terminalCell{
			symbol:    medianSymbol,
			ansiColor: colorOfLoss(lossPercentOf(row)).ansi,
		}
	}
	return grid
}

// emptyLine returns a line of the grid: the baseline with its time ticks for line 0, a faint line at the
// other latency ticks, and spaces elsewhere.
func (renderer *terminalRenderer) emptyLine(line int) []terminalCell {
	cells := make([]terminalCell, renderer.width)
	cell := terminalCell{symbol: ' '}
	switch {
	case line == 0:
		cell = terminalCell{symbol: baselineSymbol, ansiColor: ansiGray}
	case line%renderer.linesPerTick == 0:
		cell = terminalCell{symbol: ruleSymbol, ansiColor: ansiFaintGray}
	}
	for columnIndex := range cells {
		cells[columnIndex] = cell
	}
	if line == 0 {
		for _, tick := range renderer.ticks {
			cells[tick.column] = terminalCell{symbol: baselineTickSymbol, ansiColor: ansiGray}
		}
	}
	return cells
}

// shadeColumn shades the cells of a column by the share of the round-trip times in each line.
func (renderer *terminalRenderer) shadeColumn(grid [][]terminalCell, columnIndex int, distributionMilliseconds []float64) {
	timesPerLine := make([]int, renderer.lineCount)
	for _, milliseconds := range distributionMilliseconds {
		timesPerLine[renderer.lineOf(milliseconds)]++
	}
	for line, timeCount := range timesPerLine {
		if timeCount == 0 {
			continue
		}
		shade := shadeForShare(float64(timeCount) / float64(len(distributionMilliseconds)))
		grid[line][columnIndex] = terminalCell{symbol: shade.symbol, ansiColor: shade.ansiColor}
	}
}

func shadeForShare(share float64) smokeShade {
	shades := smokeShades()
	for _, shade := range shades {
		if share <= shade.maximumShare {
			return shade
		}
	}
	return shades[len(shades)-1]
}

// latestMedian returns the line and the label of the latest median. The label is empty if the window does not
// contain a median.
func (renderer *terminalRenderer) latestMedian() (int, terminalLabel) {
	for _, row := range slices.Backward(renderer.frame.series.Rows) {
		if math.IsNaN(row.MedianMilliseconds) {
			continue
		}
		label := terminalLabel{
			text:      millisecondsWithUnit(row.MedianMilliseconds),
			ansiColor: colorOfLoss(lossPercentOf(row)).ansi,
		}
		return renderer.lineOf(row.MedianMilliseconds), label
	}
	return -1, terminalLabel{}
}

// ---------------------------------------------------------------- under the plot

// writeTimeLabels centers each label on its time tick and omits labels that would be too close to the
// previous one. The labels of new days, months or years have the default color instead of gray.
func (renderer *terminalRenderer) writeTimeLabels() {
	cells := make([]terminalCell, renderer.width)
	for columnIndex := range cells {
		cells[columnIndex] = terminalCell{symbol: ' '}
	}
	previousEnd := -2
	for _, tick := range renderer.ticks {
		text := []rune(tick.label)
		start := max(0, min(renderer.width-len(text), tick.column-len(text)/2))
		if start < previousEnd+2 || len(text) > renderer.width {
			continue
		}
		ansiColor := ansiGray
		if tick.startsLongerUnit {
			ansiColor = ""
		}
		for index, symbol := range text {
			cells[start+index] = terminalCell{symbol: symbol, ansiColor: ansiColor}
		}
		previousEnd = start + len(text)
	}
	renderer.writeLine("", renderer.paintCells(cells))
}

func (renderer *terminalRenderer) writeLossMarks() {
	if !hasMarks(renderer.marks) {
		return
	}
	cells := make([]terminalCell, renderer.width)
	for columnIndex, mark := range renderer.marks {
		cells[columnIndex] = terminalCell{symbol: ' '}
		if mark.text != "" {
			symbol, _ := utf8.DecodeRuneInString(mark.text)
			cells[columnIndex] = terminalCell{symbol: symbol, ansiColor: mark.color.ansi}
		}
	}
	renderer.writeLine(lossRowLabel, renderer.paintCells(cells))
}

func (renderer *terminalRenderer) writeTimeline() {
	if !hasTimelineLetters(renderer.timelineRow) {
		return
	}
	cells := make([]terminalCell, renderer.width)
	for columnIndex, symbol := range renderer.timelineRow {
		cells[columnIndex] = terminalCell{symbol: ' '}
		if symbol != 0 {
			cells[columnIndex] = terminalCell{symbol: symbol}
		}
	}
	renderer.writeLine(timelineRowLabel, renderer.paintCells(cells))
}

func (renderer *terminalRenderer) writeCaption() {
	paragraphs := renderer.summary.captionParagraphs(captionParts{
		smoke:   "The shading around the line represents the spread of the round-trip times and is darker where more pings had similar times.",
		events:  "The letters below the time axis mark the times of events.",
		marks:   renderer.marks,
		inColor: renderer.useColor,
	})
	for _, sentences := range paragraphs {
		fmt.Fprintln(renderer.writer)
		for _, line := range wrapCaption(sentences, min(captionWidth, renderer.figureWidth())) {
			fmt.Fprintln(renderer.writer, renderer.paintCaptionLine(line))
		}
	}
}

// paintCaptionLine paints the words gray and leaves the numbers in the default color.
func (renderer *terminalRenderer) paintCaptionLine(line string) string {
	var builder strings.Builder
	position := 0
	for _, match := range numberPattern.FindAllStringIndex(line, -1) {
		builder.WriteString(renderer.paint(line[position:match[0]], ansiGray))
		builder.WriteString(line[match[0]:match[1]])
		position = match[1]
	}
	builder.WriteString(renderer.paint(line[position:], ansiGray))
	return builder.String()
}
