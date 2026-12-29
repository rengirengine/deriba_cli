package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"deriba/internal/record"
	"deriba/internal/textfmt"
)

// printFailure prints a message with the prefix "deriba: " to standard error and returns exitFailure.
func printFailure(invocation *invocation, format string, arguments ...any) int {
	fmt.Fprintf(invocation.stderr, "deriba: "+format+"\n", arguments...)
	return exitFailure
}

// printConfigurationError prints why the configuration could not be loaded and returns exitFailure. It prints
// problems in the file without the prefix "deriba: ", because each line already begins with a file name and a
// line number.
func printConfigurationError(invocation *invocation, err error) int {
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stderr, "%v\n", err)
	return exitFailure
}

// printWrapped prints a paragraph in lines of at most 100 characters. It prints nothing for an empty
// paragraph.
func printWrapped(invocation *invocation, paragraph string) {
	for _, wrappedLine := range textfmt.Wrap(paragraph, 100) {
		fmt.Fprintln(invocation.stdout, wrappedLine)
	}
}

func printJSON(invocation *invocation, document any) int {
	err := writeIndentedJSON(invocation.stdout, document)
	if err != nil {
		return printFailure(invocation, "Deriba could not write the JSON document: %v", err)
	}
	return exitSuccess
}

// printJSONLine prints a document as one line of JSON. It is intended for commands that print until they are
// interrupted.
func printJSONLine(invocation *invocation, document any) {
	line, err := json.Marshal(document)
	if err != nil {
		panic(fmt.Sprintf("invariant: a line of %T cannot be encoded as JSON: %v", document, err))
	}
	fmt.Fprintf(invocation.stdout, "%s\n", line)
}

func writeIndentedJSON(writer io.Writer, document any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(document)
}

// emptyWhenNil replaces nil with an empty list, because the JSON documents must contain [] instead of null.
func emptyWhenNil[Item any](items []Item) []Item {
	if items == nil {
		return []Item{}
	}
	return items
}

func millisecondsOrDash(value *float64) string {
	if value == nil {
		return "-"
	}
	return textfmt.Milliseconds(*value)
}

func percentOrDash(value *float64) string {
	if value == nil {
		return "-"
	}
	return textfmt.Percent(*value)
}

func percentInWords(value *float64) string {
	if value == nil {
		return "an unknown percentage"
	}
	return textfmt.PercentInWords(*value)
}

// lossOrDash formats the packet loss for a table cell. The loss in a document is rounded, so the counts
// determine whether it may appear as 0% or 100% (see record.DistinctLossPercent). The counts must not include
// pings that are still waiting for a response.
func lossOrDash(lossPercent *float64, pingCount int, lostCount int) string {
	if lossPercent == nil {
		return "-"
	}
	return textfmt.Percent(record.DistinctLossPercent(*lossPercent, pingCount, lostCount))
}

func isTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	if !ok {
		return false
	}
	information, err := file.Stat()
	return err == nil && information.Mode()&os.ModeCharDevice != 0
}

// localClock formats a Unix time in local time. It adds the date unless the time is today.
func localClock(unixSeconds int64) string {
	return textfmt.ClockTime(time.Unix(unixSeconds, 0), time.Now())
}

func localClockTimes(startUnixSeconds int64, endUnixSeconds int64) string {
	return textfmt.ClockTimes(time.Unix(startUnixSeconds, 0), time.Unix(endUnixSeconds, 0), time.Now())
}

func localDateAndTime(unixSeconds int64) string {
	return time.Unix(unixSeconds, 0).Local().Format("2006-01-02 15:04:05")
}
