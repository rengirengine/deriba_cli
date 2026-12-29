package main

// This file prints the measurement of `deriba live` as a table.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"deriba/internal/textfmt"
)

// liveTableOutput prints the table at the end of the measurement. In a terminal, it also updates the table
// continuously. Events and notes are written to standard error.
type liveTableOutput struct {
	invocation *invocation
	plan       livePlan
	// screen is nil if the output is not a terminal.
	screen *terminalScreen
}

func (output *liveTableOutput) start(line liveStartLine) {
	for _, note := range line.Notes {
		fmt.Fprintf(output.invocation.stderr, "deriba: note: %s\n", note)
	}
	printWrapped(output.invocation, output.plan.heading)
	fmt.Fprintln(output.invocation.stdout)
}

func (output *liveTableOutput) update(events []liveEventLine, line liveUpdateLine) {
	if len(events) > 0 {
		output.clearScreen()
	}
	for _, event := range events {
		clock := time.Unix(int64(event.UnixSeconds), 0).Local().Format("15:04:05")
		fmt.Fprintf(output.invocation.stderr, "%s  %s\n", clock, event.Message)
	}
	if output.screen != nil {
		output.screen.draw(liveTableLines(line))
	}
}

// end replaces the table in the terminal with a complete one. The previous tables may have been truncated to
// the size of the window.
func (output *liveTableOutput) end(line liveUpdateLine) {
	output.clearScreen()
	for _, tableLine := range liveTableLines(line) {
		fmt.Fprintln(output.invocation.stdout, tableLine)
	}
	fmt.Fprintln(output.invocation.stdout)
	printWrapped(output.invocation, millisecondsNote)
	if output.plan.measuresRoutes() {
		printWrapped(output.invocation, routerLossNote)
	}
}

func (output *liveTableOutput) clearScreen() {
	if output.screen != nil {
		output.screen.clear()
	}
}

// liveColumns are the columns of the table. The leading spaces in one title reserve the width of a round-trip
// time, so that the columns do not move with each update.
var liveColumns = []textfmt.Column{
	{Title: "host"},
	{Title: "pings", AlignRight: true},
	{Title: "lost", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "  last", AlignRight: true},
	{Title: "median", AlignRight: true},
	{Title: "fastest", AlignRight: true},
	{Title: "slowest", AlignRight: true},
	{Title: "jitter", AlignRight: true},
}

// firstLiveTimeColumn is the index of the first column in liveColumns that contains a round-trip time.
const firstLiveTimeColumn = 4

// liveTableLines returns the header and one line for each host and for each router on the way to it. A
// message about a host follows its values. If the host has not responded to any ping, the message replaces
// the round-trip times.
func liveTableLines(line liveUpdateLine) []string {
	var rows [][]string
	var messages []string
	for _, target := range line.Targets {
		row := append([]string{textfmt.Printable(target.TargetIdentifier)}, liveSummaryCells(target.Summary)...)
		message := ""
		if target.Message != nil {
			message = "  " + textfmt.Printable(*target.Message)
			if target.Summary.FastestMilliseconds == nil {
				row = row[:firstLiveTimeColumn]
			}
		}
		rows = append(rows, row)
		messages = append(messages, message)
		for _, hop := range target.Hops {
			address := silentHopAddress
			if hop.Address != nil {
				address = *hop.Address
			}
			hopCell := fmt.Sprintf("%4d  %s", hop.HopNumber, address)
			rows = append(rows, append([]string{hopCell}, liveSummaryCells(hop.Summary)...))
			messages = append(messages, "")
		}
	}
	var table strings.Builder
	textfmt.Table(&table, liveColumns, rows)
	lines := strings.Split(strings.TrimSuffix(table.String(), "\n"), "\n")
	for rowIndex, message := range messages {
		lines[rowIndex+1] += message
	}
	return lines
}

// liveSummaryCells returns the cells after the name of a host or router. The first two values include the
// pings that could not be sent.
func liveSummaryCells(summary liveSummaryDocument) []string {
	pingCount := summary.Sent + summary.NotSent
	lostCount := summary.Lost + summary.NotSent
	return []string{
		strconv.Itoa(pingCount),
		strconv.Itoa(lostCount),
		lossOrDash(summary.LossPercent, pingCount-summary.Waiting, lostCount),
		millisecondsOrDash(summary.LastMilliseconds),
		millisecondsOrDash(summary.MedianMilliseconds),
		millisecondsOrDash(summary.FastestMilliseconds),
		millisecondsOrDash(summary.SlowestMilliseconds),
		millisecondsOrDash(summary.JitterMilliseconds),
	}
}
