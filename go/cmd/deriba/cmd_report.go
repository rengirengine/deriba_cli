package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"deriba/internal/config"
	"deriba/internal/jsonvalue"
	"deriba/internal/record"
	"deriba/internal/textfmt"
)

const reportUsage = `usage: deriba report [options]

Compare the packet loss and the round-trip times of all targets, the servers and
routers in your configuration file. Deriba also prints for how long it measured
them during the time window. Pings that could not leave the computer count as
lost.

options:
  --last SPAN    length of the time window, such as 90m, 7d or 1y (default 24h)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --sort ORDER   worst (default), name, median, loss or jitter. With worst,
                 Deriba lists the targets without measurements first and sorts
                 the others by packet loss and then by median (highest first).
  --json         print the results as JSON
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

type reportOptions struct {
	configurationPath string
	window            timeWindow
	sortOrder         reportSortOrder
	outputJSON        bool
}

// reportSortOrder is a value of --sort. The first line of the report contains the description.
type reportSortOrder struct {
	description string
	less        func(first, second reportLine) bool
}

type reportLine struct {
	TargetIdentifier string `json:"target_identifier"`
	ProbeName        string `json:"probe_name"`
	Host             string `json:"host"`
	// IPVersion is 4 or 6 if the target is always measured over one IP version. Otherwise, it is nil, for
	// example for a host name with a TCPPing probe or for a probe with ipversion = auto.
	IPVersion    *int   `json:"ip_version"`
	DataFilePath string `json:"data_file_path"`
	// MeasuredSinceUnixSeconds is the start of the measurement if the target was first measured in the window,
	// or if its host, probe or settings changed in the window. Otherwise, it is nil.
	MeasuredSinceUnixSeconds *int64 `json:"measured_since_unix_seconds"`
	// Embedding places the statistics directly in the JSON object, between measured_since_unix_seconds and
	// problem.
	record.StatisticsDocument
	// Problem is the reason why the measurements could not be read, or empty.
	Problem string `json:"problem"`
	// part is the part of the window that the line covers.
	part comparablePart
}

// reportDocument is the output of `deriba report --json`. The fields are declared in the alphabetical order
// of their JSON names, so that the keys are printed in this order.
type reportDocument struct {
	// IPVersions compares the targets of IPv4 with those of IPv6. A version without targets has no entry.
	IPVersions             []ipVersionSummary `json:"ip_versions"`
	Targets                []reportLine       `json:"targets"`
	WindowEndUnixSeconds   int64              `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds int64              `json:"window_start_unix_seconds"`
}

func runReport(invocation *invocation, arguments []string) int {
	options, problem := parseReportOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, reportUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	lines, neverMeasured, err := summarizeMeasuredTargets(configuration, options.window)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	sort.SliceStable(lines, func(i, j int) bool {
		return options.sortOrder.less(lines[i], lines[j])
	})
	if options.outputJSON {
		document := reportDocument{
			IPVersions:             summarizeIPVersions(lines),
			Targets:                lines,
			WindowEndUnixSeconds:   options.window.end.Unix(),
			WindowStartUnixSeconds: options.window.start.Unix(),
		}
		return printJSON(invocation, document)
	}
	printReport(invocation, options, lines, neverMeasured)
	return exitSuccess
}

func parseReportOptions(invocation *invocation, arguments []string) (reportOptions, *usageProblem) {
	flagSet := newFlagSet("report")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "24h")
	sortOrderName := flagSet.String("sort", "worst", "")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return reportOptions{}, problem
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return reportOptions{}, newUsageProblem("%v", err)
	}
	sortOrder, known := findReportSortOrder(*sortOrderName)
	if !known {
		return reportOptions{}, choiceProblem("--sort", *sortOrderName, reportSortOrderNames)
	}
	options := reportOptions{
		configurationPath: *configurationPath,
		window:            window,
		sortOrder:         sortOrder,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

// summarizeMeasuredTargets returns a line for each target, and the identifiers of the targets that have never
// been measured.
func summarizeMeasuredTargets(configuration *config.Configuration, window timeWindow) ([]reportLine, []string, error) {
	ways, err := readMeasurementWays(configuration, window.start)
	if err != nil {
		return nil, nil, err
	}
	// An empty slice instead of nil makes the JSON value [] instead of null.
	lines := []reportLine{}
	var neverMeasured []string
	for _, target := range configuration.MeasuredTargets() {
		line, err := newReportLine(configuration, target, ways.comparablePart(target.Identifier, window))
		var notMeasuredYet *noMeasurementsYet
		if errors.As(err, &notMeasuredYet) {
			neverMeasured = append(neverMeasured, target.Identifier)
		}
		lines = append(lines, line)
	}
	return lines, neverMeasured, nil
}

// newReportLine summarizes one target. If the measurements cannot be read, it returns both the line and the
// error.
func newReportLine(configuration *config.Configuration, target *config.TargetSection, part comparablePart) (reportLine, error) {
	store := openHistory(configuration)
	measured := part.measuredTarget(target)
	line := reportLine{
		TargetIdentifier: target.Identifier,
		ProbeName:        measured.ProbeName,
		Host:             measured.Host,
		IPVersion:        jsonvalue.NullWhenZero(part.ipVersion(configuration, target)),
		DataFilePath:     store.TargetPath(target.Identifier),
		part:             part,
	}
	summary, err := store.SummarizeTarget(target.Identifier, part.window.start, part.window.end, time.Now())
	if err != nil {
		err = explainMissingHistory(target.Identifier, err)
		line.Problem = err.Error()
		return line, err
	}
	line.MeasuredSinceUnixSeconds = part.dataStart(summary.DataStartedAt)
	line.StatisticsDocument = summary.Document()
	return line, nil
}

var reportSortOrderNames = []string{"worst", "name", "median", "loss", "jitter"}

func findReportSortOrder(name string) (reportSortOrder, bool) {
	switch name {
	case "worst":
		return reportSortOrder{description: "sorted by packet loss and then by median (highest first)", less: worstFirst}, true
	case "name":
		return reportSortOrder{description: "sorted by name", less: byTargetIdentifier}, true
	case "median":
		return reportSortOrder{description: "sorted by median (highest first)", less: highestMedianFirst}, true
	case "loss":
		return reportSortOrder{description: "sorted by packet loss (highest first)", less: mostPacketLossFirst}, true
	case "jitter":
		return reportSortOrder{description: "sorted by jitter (highest first)", less: mostJitterFirst}, true
	}
	return reportSortOrder{}, false
}

// worstFirst sorts by packet loss and then by median, highest first. Targets without data come first.
func worstFirst(first, second reportLine) bool {
	firstLoss := valueOr(first.LossPercent, 101)
	secondLoss := valueOr(second.LossPercent, 101)
	if firstLoss != secondLoss {
		return firstLoss > secondLoss
	}
	return valueOr(first.MedianMilliseconds, math.Inf(1)) > valueOr(second.MedianMilliseconds, math.Inf(1))
}

func byTargetIdentifier(first, second reportLine) bool {
	return first.TargetIdentifier < second.TargetIdentifier
}

// highestMedianFirst places targets without data last.
func highestMedianFirst(first, second reportLine) bool {
	return valueOr(first.MedianMilliseconds, -1) > valueOr(second.MedianMilliseconds, -1)
}

// mostPacketLossFirst places targets without data last.
func mostPacketLossFirst(first, second reportLine) bool {
	return valueOr(first.LossPercent, -1) > valueOr(second.LossPercent, -1)
}

// mostJitterFirst places targets without data last.
func mostJitterFirst(first, second reportLine) bool {
	return valueOr(first.JitterMilliseconds, -1) > valueOr(second.JitterMilliseconds, -1)
}

func valueOr(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

var reportColumns = append([]textfmt.Column{{Title: "target"}, {Title: "probe"}}, statisticsColumns...)

// printReport prints the table, followed by the targets that have never been measured and those whose
// measurements could not be read.
func printReport(invocation *invocation, options reportOptions, lines []reportLine, neverMeasured []string) {
	if len(lines) == 0 {
		printWrapped(invocation, missingTargetsAdvice)
		return
	}
	fmt.Fprintf(invocation.stdout, "%s, %s\n", describeWindow(options.window), options.sortOrder.description)
	var tableLines []reportLine
	var failures []string
	for _, line := range lines {
		switch {
		case line.Problem == "":
			tableLines = append(tableLines, line)
		case !slices.Contains(neverMeasured, line.TargetIdentifier):
			failures = append(failures, line.TargetIdentifier+": "+line.Problem+".")
		}
	}
	if len(tableLines) > 0 {
		printReportTable(invocation, tableLines)
	}
	if len(neverMeasured) > 0 {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, describeNeverMeasured(invocation, neverMeasured))
	}
	for _, failure := range failures {
		fmt.Fprintf(invocation.stdout, "\n%s\n", failure)
	}
	printCurrentProblems(invocation, options.window.end)
}

func printReportTable(invocation *invocation, lines []reportLine) {
	var rows [][]string
	for _, line := range lines {
		rows = append(rows, append([]string{line.TargetIdentifier, line.ProbeName}, statisticsCells(line.StatisticsDocument)...))
	}
	fmt.Fprintln(invocation.stdout)
	textfmt.Table(invocation.stdout, reportColumns, rows)
	fmt.Fprintln(invocation.stdout)
	printWrapped(invocation, statisticsNote)
	hasUnsentPings := slices.ContainsFunc(lines, func(line reportLine) bool {
		return line.NotSent > 0
	})
	if hasUnsentPings {
		printWrapped(invocation, unsentPingsNote)
	}
	printMeasurementNotes(invocation, lines)
	printWrapped(invocation, describeIPVersions(lines))
}

// printMeasurementNotes prints notes about lines that cover only a part of the window or a previous
// configuration of the target.
func printMeasurementNotes(invocation *invocation, lines []reportLine) {
	printWrapped(invocation, describeNewTargets(lines))
	var parts []comparablePart
	for _, line := range lines {
		parts = append(parts, line.part)
	}
	printOtherMeasurements(invocation, parts)
}

// describeNewTargets returns a note about the targets that were first measured in the window, or an empty
// string.
func describeNewTargets(lines []reportLine) string {
	var starts []string
	for _, line := range lines {
		if line.MeasuredSinceUnixSeconds != nil && line.part.changedAt.IsZero() {
			starts = append(starts, fmt.Sprintf("%s at %s", line.TargetIdentifier, localClock(*line.MeasuredSinceUnixSeconds)))
		}
	}
	if len(starts) == 0 {
		return ""
	}
	return "The recorder began to measure " + textfmt.JoinWithConjunction(starts, "and") + ", after the start of this time window."
}

// currentProblemsWindow is the maximum age of the end of the window for which the report includes the current
// problems of the daemon.
const currentProblemsWindow = time.Hour

// printCurrentProblems prints the problems that the daemon reported for the latest minute, such as hosts that
// cannot be resolved. It prints nothing if the daemon is not running or if the window ended more than
// currentProblemsWindow ago.
func printCurrentProblems(invocation *invocation, windowEnd time.Time) {
	if time.Since(windowEnd) > currentProblemsWindow {
		return
	}
	status, err := newDaemonClient(invocation.paths.DaemonSocket.Path).status()
	if err != nil {
		return
	}
	printDaemonProblems(invocation, status)
}
