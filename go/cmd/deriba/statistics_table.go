package main

// This file contains the columns that the tables of `deriba report` and `deriba hops` share.

import (
	"strconv"

	"deriba/internal/record"
	"deriba/internal/textfmt"
)

var statisticsColumns = []textfmt.Column{
	{Title: "pings", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "median", AlignRight: true},
	{Title: "jitter", AlignRight: true},
	{Title: "fastest", AlignRight: true},
	{Title: "slowest", AlignRight: true},
	{Title: "measured", AlignRight: true},
}

// statisticsCells returns the cells for statisticsColumns. The number of pings includes those that could not
// leave the computer, because they count as lost.
func statisticsCells(statistics record.StatisticsDocument) []string {
	pingCount := statistics.Sent + statistics.NotSent
	lostCount := statistics.Lost + statistics.NotSent
	return []string{
		strconv.Itoa(pingCount),
		lossOrDash(statistics.LossPercent, pingCount, lostCount),
		millisecondsOrDash(statistics.MedianMilliseconds),
		millisecondsOrDash(statistics.JitterMilliseconds),
		millisecondsOrDash(statistics.FastestMilliseconds),
		millisecondsOrDash(statistics.SlowestMilliseconds),
		textfmt.Duration(int64(statistics.MeasuredSeconds)),
	}
}

// millisecondsNote explains the columns of all tables with round-trip times.
const millisecondsNote = "The round-trip times are in milliseconds, as is the jitter, the mean difference between two consecutive round-trip times."

const statisticsNote = millisecondsNote + " The measured time excludes the periods in which the computer was asleep or the recorder was not running."

const unsentPingsNote = "The lost pings include those that could not leave the computer, for example because it was not connected to a network."
