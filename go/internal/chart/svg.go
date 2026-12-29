package chart

import (
	"bufio"
	"fmt"
	"html"
	"io"
	"math"
	"strings"

	"deriba/internal/history"
	"deriba/internal/timeline"
)

// The SVG chart has the same layout as the terminal chart. In addition, its plot shows a band for each period
// of the timeline and a dashed line for each moment.

// Size of the plot and its margins in pixels. The right margin contains the label of the latest median.
const (
	svgPlotWidthPixels   = 800
	svgPlotHeightPixels  = 240
	svgLeftMarginPixels  = 44
	svgRightMarginPixels = 64
	svgTopMarginPixels   = 62
)

// Horizontal position of the right edge of the plot, and vertical positions of the baseline, the time labels
// and the row of lost pings.
const (
	svgPlotRightPixels  = svgLeftMarginPixels + svgPlotWidthPixels
	svgBaselinePixels   = svgTopMarginPixels + svgPlotHeightPixels
	svgTimeLabelsPixels = svgBaselinePixels + 18
	svgLossMarksPixels  = svgTimeLabelsPixels + svgRowPixels
)

// Sizes of the rows and of the caption below the plot. The caption is wrapped at svgCaptionCharacters
// characters.
const (
	svgRowPixels         = 18
	svgLineHeightPixels  = 17
	svgCaptionCharacters = 112
	svgCharacterPixels   = 6
	svgMarkColumnPixels  = 10
)

// smokeBandCount is half of the 20 round-trip times in the distribution of a row, because each band has two
// of them as its borders.
const smokeBandCount = 10

// smokeGray returns the gray that SmokePing uses for a band. Band 1 is the outermost and lightest one.
func smokeGray(band int) string {
	level := 19*(smokeBandCount-band) + 50
	return fmt.Sprintf("#%02x%02x%02x", level, level, level)
}

type svgRenderer struct {
	writer  *bufio.Writer
	subject Subject
	frame   plotFrame
	// marks has one element for each svgMarkColumnPixels of the width.
	marks []lossMark
	// timelineMarks overlap the time window. timelineRow contains one letter, or 0, for each svgMarkColumnPixels
	// of the width.
	timelineMarks []timeline.Mark
	timelineRow   []rune
	// Empty captionLines separate paragraphs.
	captionLines []string
}

// RenderSVG writes a standalone SVG document.
func RenderSVG(writer io.Writer, subject Subject) error {
	renderer := newSVGRenderer(writer, subject)
	renderer.writeHeader()
	renderer.writeLatencyGrid()
	renderer.writeTimelinePeriods()
	renderer.writeSmokeBands()
	renderer.writeMedians()
	renderer.writeTimelineMoments()
	renderer.writeTimeAxis()
	renderer.writeLossMarks()
	renderer.writeTimelineRow()
	renderer.writeCaption()
	fmt.Fprintln(renderer.writer, "</svg>")
	return renderer.writer.Flush()
}

func newSVGRenderer(writer io.Writer, subject Subject) *svgRenderer {
	const columnCount = svgPlotWidthPixels / svgMarkColumnPixels
	frame := newPlotFrame(subject.Series, 5)
	startUnixSeconds := frame.startTime.Unix()
	endUnixSeconds := frame.endTime.Unix()
	renderer := &svgRenderer{
		writer:        bufio.NewWriter(writer),
		subject:       subject,
		frame:         frame,
		marks:         lossMarks(frame.series.Rows, columnCount),
		timelineMarks: timeline.Overlapping(subject.Timeline, startUnixSeconds, endUnixSeconds),
		timelineRow:   timelineRow(subject.Timeline, startUnixSeconds, endUnixSeconds, columnCount),
	}
	paragraphs := newWindowSummary(subject, frame).captionParagraphs(captionParts{
		smoke: "The gray bands around the line represent the spread of the round-trip times and are darkest close to the median.",
		events: "The letters below the time axis mark events, " +
			"which appear in the plot as colored bands or, if they lasted only a moment, as dashed lines.",
		marks:   renderer.marks,
		inColor: true,
	})
	for index, sentences := range paragraphs {
		if index > 0 {
			renderer.captionLines = append(renderer.captionLines, "")
		}
		renderer.captionLines = append(renderer.captionLines, wrapCaption(sentences, svgCaptionCharacters)...)
	}
	return renderer
}

// timelineY returns the vertical position of the row of events. It moves up if the row of lost pings is
// omitted.
func (renderer *svgRenderer) timelineY() int {
	y := svgLossMarksPixels
	if hasMarks(renderer.marks) {
		y += svgRowPixels
	}
	return y
}

// captionY returns the vertical position of the first line of the caption. It moves up if the rows above it
// are omitted.
func (renderer *svgRenderer) captionY() int {
	y := renderer.timelineY() + 8
	if hasTimelineLetters(renderer.timelineRow) {
		y += svgRowPixels
	}
	return y
}

func (renderer *svgRenderer) xOf(unixSeconds int64) float64 {
	startUnixSeconds := renderer.frame.startTime.Unix()
	endUnixSeconds := renderer.frame.endTime.Unix()
	fractionOfWindow := float64(unixSeconds-startUnixSeconds) / float64(endUnixSeconds-startUnixSeconds)
	return svgLeftMarginPixels + fractionOfWindow*svgPlotWidthPixels
}

// middleOfColumn returns the horizontal center of a column of the rows below the plot.
func middleOfColumn(columnIndex int) float64 {
	return svgLeftMarginPixels + (float64(columnIndex)+0.5)*svgMarkColumnPixels
}

// yOf returns the vertical position of a latency. Latencies above the top are drawn at the top.
func (renderer *svgRenderer) yOf(milliseconds float64) float64 {
	top := renderer.frame.topMilliseconds
	fractionOfTop := math.Min(milliseconds, top) / top
	return svgTopMarginPixels + svgPlotHeightPixels*(1-fractionOfTop)
}

func (renderer *svgRenderer) writeHeader() {
	totalWidth := svgPlotRightPixels + svgRightMarginPixels
	totalHeight := renderer.captionY() + (len(renderer.captionLines)-1)*svgLineHeightPixels + 16
	fmt.Fprintf(renderer.writer,
		`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`+"\n",
		totalWidth, totalHeight, totalWidth, totalHeight)
	fmt.Fprint(renderer.writer,
		`<style>text{font-family:-apple-system,Helvetica,Arial,sans-serif;font-size:11px;fill:#333}`+
			`.title{font-size:15px;font-weight:600}.subtitle{font-size:12px;fill:#777}.quiet{fill:#888}`+
			`.day{font-weight:600}.caption{font-size:12px;fill:#777}.number{fill:#222}`+
			`.mark{font-size:10px;font-weight:600;text-anchor:middle}`+
			`.event{font-size:10px;text-anchor:middle;fill:#555}.moment{stroke-width:1;stroke-dasharray:4 3}`+
			`.rule{stroke:#e4e4e4;stroke-width:1;stroke-dasharray:2 3}.baseline{stroke:#999;stroke-width:1}</style>`+"\n")
	fmt.Fprintf(renderer.writer, `<rect width="%d" height="%d" fill="#ffffff"/>`+"\n", totalWidth, totalHeight)
	fmt.Fprintf(renderer.writer, `<text class="title" x="%d" y="24">%s</text>`+"\n",
		svgLeftMarginPixels, html.EscapeString(renderer.subject.Title))
	fmt.Fprintf(renderer.writer, `<text class="subtitle" x="%d" y="42">%s</text>`+"\n",
		svgLeftMarginPixels, html.EscapeString(strings.ReplaceAll(describeSubtitle(renderer.subject.Host, renderer.frame), unitSeparator, " ")))
}

// writeLatencyGrid writes a label and a dashed line for each latency tick, and a solid baseline at 0 ms.
func (renderer *svgRenderer) writeLatencyGrid() {
	for _, tick := range renderer.frame.ticksMilliseconds {
		class := "rule"
		if tick == 0 {
			class = "baseline"
		}
		fmt.Fprintf(renderer.writer, `<line class="%s" x1="%d" x2="%d" y1="%.1f" y2="%.1f"/>`,
			class, svgLeftMarginPixels, svgPlotRightPixels, renderer.yOf(tick), renderer.yOf(tick))
		fmt.Fprintf(renderer.writer, `<text class="quiet" x="%d" y="%.1f" text-anchor="end">%s</text>`+"\n",
			svgLeftMarginPixels-8, renderer.yOf(tick)+4, renderer.frame.latencyLabel(tick))
	}
}

// writeSmokeBands writes the outermost bands first, because the narrower bands must cover them.
func (renderer *svgRenderer) writeSmokeBands() {
	for band := 1; band <= smokeBandCount; band++ {
		for _, row := range renderer.frame.series.Rows {
			distribution := row.DistributionMilliseconds
			if len(distribution) == 0 {
				continue
			}
			leftX, rightX := renderer.sidesOf(row)
			topY := renderer.yOf(distribution[len(distribution)-band])
			bottomY := renderer.yOf(distribution[band-1])
			fmt.Fprintf(renderer.writer, `<rect class="smoke" x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`+"\n",
				leftX, topY, rightX-leftX, math.Max(bottomY-topY, 0.5), smokeGray(band))
		}
	}
}

// sidesOf returns the horizontal positions of the start and the end of a row.
func (renderer *svgRenderer) sidesOf(row history.Row) (float64, float64) {
	return renderer.xOf(row.StartedAt.Unix()), renderer.xOf(renderer.frame.endOf(row).Unix())
}

// writeMedians writes the median lines in their loss colors and the latest median to the right of the plot.
func (renderer *svgRenderer) writeMedians() {
	latestMedianMilliseconds := math.NaN()
	for _, row := range renderer.frame.series.Rows {
		if math.IsNaN(row.MedianMilliseconds) {
			continue
		}
		leftX, rightX := renderer.sidesOf(row)
		medianY := renderer.yOf(row.MedianMilliseconds)
		fmt.Fprintf(renderer.writer,
			`<line class="median" x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="2"/>`+"\n",
			leftX, rightX, medianY, medianY, colorOfLoss(lossPercentOf(row)).hex)
		latestMedianMilliseconds = row.MedianMilliseconds
	}
	if !math.IsNaN(latestMedianMilliseconds) {
		fmt.Fprintf(renderer.writer, `<text x="%d" y="%.1f">%s</text>`+"\n",
			svgPlotRightPixels+6, renderer.yOf(latestMedianMilliseconds)+4,
			millisecondsWithUnit(latestMedianMilliseconds))
	}
}

// writeTimeAxis writes the time ticks and their labels. The labels of new days, months or years are bold.
func (renderer *svgRenderer) writeTimeAxis() {
	ticks := timeTicks(renderer.frame.startTime, renderer.frame.endTime, svgPlotWidthPixels/svgCharacterPixels)
	for _, tick := range ticks {
		x := renderer.xOf(tick.moment.Unix())
		class := "quiet"
		if tick.startsLongerUnit {
			class = "day"
		}
		fmt.Fprintf(renderer.writer, `<line class="baseline" x1="%.1f" x2="%.1f" y1="%d" y2="%d"/>`,
			x, x, svgBaselinePixels, svgBaselinePixels+4)
		fmt.Fprintf(renderer.writer, `<text class="%s" x="%.1f" y="%d" text-anchor="middle">%s</text>`+"\n",
			class, x, svgTimeLabelsPixels, html.EscapeString(tick.label))
	}
}

func (renderer *svgRenderer) writeLossMarks() {
	if !hasMarks(renderer.marks) {
		return
	}
	fmt.Fprintf(renderer.writer, `<text class="quiet" x="%d" y="%d" text-anchor="end">%s</text>`+"\n",
		svgLeftMarginPixels-8, svgLossMarksPixels, lossRowLabel)
	for columnIndex, mark := range renderer.marks {
		if mark.text == "" {
			continue
		}
		fmt.Fprintf(renderer.writer, `<text class="mark" x="%.1f" y="%d" fill="%s" style="fill:%s">%s</text>`,
			middleOfColumn(columnIndex), svgLossMarksPixels, mark.color.hex, mark.color.hex, html.EscapeString(mark.text))
	}
	fmt.Fprintln(renderer.writer)
}

// writeTimelinePeriods must run before writeSmokeBands, so that the measurements remain visible on top of the
// bands.
func (renderer *svgRenderer) writeTimelinePeriods() {
	for _, mark := range renderer.timelineMarks {
		style, _, isDrawn := timelineStyleOf(mark.Kind)
		if !isDrawn || !mark.Kind.IsPeriod() {
			continue
		}
		leftX := renderer.xOf(max(mark.StartUnixSeconds, renderer.frame.startTime.Unix()))
		rightX := renderer.xOf(min(mark.EndUnixSeconds, renderer.frame.endTime.Unix()))
		fmt.Fprintf(renderer.writer, `<rect class="period" x="%.1f" y="%d" width="%.1f" height="%d" fill="%s"/>`+"\n",
			leftX, svgTopMarginPixels, math.Max(rightX-leftX, 1), svgPlotHeightPixels, style.hex)
	}
}

func (renderer *svgRenderer) writeTimelineMoments() {
	for _, mark := range renderer.timelineMarks {
		style, _, isDrawn := timelineStyleOf(mark.Kind)
		if !isDrawn || mark.Kind.IsPeriod() {
			continue
		}
		x := renderer.xOf(mark.StartUnixSeconds)
		fmt.Fprintf(renderer.writer, `<line class="moment" x1="%.1f" x2="%.1f" y1="%d" y2="%d" stroke="%s"/>`+"\n",
			x, x, svgTopMarginPixels, svgBaselinePixels, style.hex)
	}
}

func (renderer *svgRenderer) writeTimelineRow() {
	if !hasTimelineLetters(renderer.timelineRow) {
		return
	}
	y := renderer.timelineY()
	fmt.Fprintf(renderer.writer, `<text class="quiet" x="%d" y="%d" text-anchor="end">%s</text>`+"\n",
		svgLeftMarginPixels-8, y, timelineRowLabel)
	for columnIndex, symbol := range renderer.timelineRow {
		if symbol == 0 {
			continue
		}
		fmt.Fprintf(renderer.writer, `<text class="event" x="%.1f" y="%d">%s</text>`,
			middleOfColumn(columnIndex), y, html.EscapeString(string(symbol)))
	}
	fmt.Fprintln(renderer.writer)
}

func (renderer *svgRenderer) writeCaption() {
	y := renderer.captionY()
	for _, line := range renderer.captionLines {
		fmt.Fprintf(renderer.writer, `<text class="caption" x="%d" y="%d">`, svgLeftMarginPixels, y)
		position := 0
		for _, match := range numberPattern.FindAllStringIndex(line, -1) {
			fmt.Fprintf(renderer.writer, `%s<tspan class="number">%s</tspan>`,
				html.EscapeString(line[position:match[0]]), html.EscapeString(line[match[0]:match[1]]))
			position = match[1]
		}
		fmt.Fprintf(renderer.writer, "%s</text>\n", html.EscapeString(line[position:]))
		y += svgLineHeightPixels
	}
}
