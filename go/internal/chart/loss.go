package chart

// This file contains the colors of the median line and the row of digits that shows the packet loss.

import (
	"math"
	"slices"
	"strconv"

	"deriba/internal/history"
	"deriba/internal/record"
)

type lossColor struct {
	highestLossPercent float64
	// hex is the original color of SmokePing, for SVG charts.
	hex string
	// ansi is the code of the nearest ANSI foreground color, for terminals.
	ansi string
}

// lossColors returns the default colors of SmokePing, from the lowest to the highest packet loss. SmokePing
// defines them for lost pings out of 20, so one lost ping corresponds to 5%.
func lossColors() []lossColor {
	return []lossColor{
		{highestLossPercent: 0, hex: "#26ff00", ansi: "32"},   // green
		{highestLossPercent: 5, hex: "#00b8ff", ansi: "36"},   // cyan
		{highestLossPercent: 10, hex: "#0059ff", ansi: "34"},  // blue
		{highestLossPercent: 15, hex: "#5e00ff", ansi: "94"},  // violet
		{highestLossPercent: 20, hex: "#7e00ff", ansi: "35"},  // purple
		{highestLossPercent: 50, hex: "#dd00ff", ansi: "95"},  // magenta
		{highestLossPercent: 100, hex: "#ff0000", ansi: "31"}, // red
	}
}

func colorOfLoss(lossPercent float64) lossColor {
	colors := lossColors()
	for _, color := range colors {
		if lossPercent <= color.highestLossPercent {
			return color
		}
	}
	return colors[len(colors)-1]
}

// lossPercentOf returns 0% only if all pings of the row were answered, and 100% only if all were lost.
// Rounding could otherwise hide a single ping in a long row.
func lossPercentOf(row history.Row) float64 {
	return record.DistinctLossPercent(row.LossPercent, row.Sent+row.NotSent, row.Lost+row.NotSent)
}

const lossRowLabel = "lost"

// lossMark is the digit or symbol below one column of a chart. text is empty for a column without lost pings.
type lossMark struct {
	text  string
	color lossColor
}

// lossMarks returns a mark for each column. If a column covers several rows, it shows the highest packet loss
// of them.
func lossMarks(rows []history.Row, columnCount int) []lossMark {
	highestLossPercents := make([]float64, columnCount)
	if len(rows) < columnCount {
		for columnIndex := range highestLossPercents {
			row := rows[rowOfColumn(columnIndex, columnCount, len(rows))]
			highestLossPercents[columnIndex] = lossPercentOf(row)
		}
	} else {
		for rowIndex, row := range rows {
			columnIndex := columnOfRow(rowIndex, len(rows), columnCount)
			// Comparisons with NaN, the packet loss of a gap, are false.
			if lossPercent := lossPercentOf(row); lossPercent > highestLossPercents[columnIndex] {
				highestLossPercents[columnIndex] = lossPercent
			}
		}
	}
	marks := make([]lossMark, columnCount)
	for columnIndex, lossPercent := range highestLossPercents {
		if lossPercent > 0 {
			marks[columnIndex] = newLossMark(lossPercent)
		}
	}
	return marks
}

// newLossMark returns the mark of a packet loss above 0%. The digits are steps of 5%, rounded up. "+"
// represents more than 45%, and "×" represents 100%.
func newLossMark(lossPercent float64) lossMark {
	mark := lossMark{color: colorOfLoss(lossPercent)}
	units := int(math.Ceil(lossPercent / 5))
	switch {
	case lossPercent == 100:
		mark.text = "×"
	case units >= 10:
		mark.text = "+"
	default:
		mark.text = strconv.Itoa(units)
	}
	return mark
}

func hasMarks(marks []lossMark) bool {
	return slices.ContainsFunc(marks, func(mark lossMark) bool {
		return mark.text != ""
	})
}

func hasDigits(marks []lossMark) bool {
	return slices.ContainsFunc(marks, func(mark lossMark) bool {
		return mark.text >= "1" && mark.text <= "9"
	})
}

func hasMarkWithText(marks []lossMark, text string) bool {
	return slices.ContainsFunc(marks, func(mark lossMark) bool {
		return mark.text == text
	})
}

// describeLossMarks returns the sentences of the caption that explain the marks and their colors. It returns
// nil if there are none. The first sentence states the position of the marks.
func describeLossMarks(marks []lossMark, inColor bool) []string {
	if !hasMarks(marks) {
		return nil
	}
	var sentences []string
	meaning := " below the time axis stands for a packet loss of"
	if hasDigits(marks) {
		sentences = append(sentences, "The digits below the time axis represent the highest packet loss in steps of 5%. "+
			"For example, the digit 2 stands for a loss of more than 5% and at most 10%.")
		meaning = " stands for a loss of"
	}
	hasPlus := hasMarkWithText(marks, "+")
	hasCross := hasMarkWithText(marks, "×")
	switch {
	case hasPlus && hasCross:
		sentences = append(sentences, "The plus sign"+meaning+" more than 45% and the cross for a loss of 100%.")
	case hasPlus:
		sentences = append(sentences, "The plus sign"+meaning+" more than 45%.")
	case hasCross:
		sentences = append(sentences, "The cross"+meaning+" 100%.")
	}
	if inColor {
		sentences = append(sentences, "The line is green in periods without lost pings and otherwise has the color of the mark below it.")
	}
	return sentences
}
