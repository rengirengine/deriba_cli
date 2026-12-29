package main

// `deriba diagnose` determines the cause of a connection problem. The package analysis derives the location from
// the measurements of the window.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/config"
	"deriba/internal/diagnosis"
	"deriba/internal/minute"
	"deriba/internal/recorder"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

const diagnoseUsage = `usage: deriba diagnose [--last SPAN] [--json]

Find the cause of a connection problem, for example in your Wi-Fi connection,
your router, the network of your internet provider (ISP), the DNS server or a
single server on the internet. Deriba prints the result as a sentence, such as
"The problem is in your Wi-Fi connection."

To locate the problem, Deriba compares the pings to your router (the target with
host = _gateway), to the local network and to the internet. As a reference for
the round-trip times, it uses the measurements from the same network during the
7 days before the time window. Deriba also considers the Wi-Fi signal, the
traffic between this computer and the router, and events such as the sleep of
the computer.

options:
  --last SPAN    length of the time window, such as 90, 5m or 1h (default 5m)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --json         print the location and the cause of the problem, the severity
                 (ok, degraded, down or unknown), the sentences and the
                 measurements as JSON
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

// diagnosedTime is equal to the default value of --last. The recorder uses it for its notifications.
const diagnosedTime = 5 * time.Minute

type diagnoseOptions struct {
	configurationPath string
	window            timeWindow
	outputJSON        bool
}

func runDiagnose(invocation *invocation, arguments []string) int {
	options, problem := parseDiagnoseOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, diagnoseUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	document, err := diagnose(invocation, configuration, options.window)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if options.outputJSON {
		return printJSON(invocation, document)
	}
	printDiagnosis(invocation, document)
	return exitSuccess
}

func parseDiagnoseOptions(invocation *invocation, arguments []string) (diagnoseOptions, *usageProblem) {
	flagSet := newFlagSet("diagnose")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "5m")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return diagnoseOptions{}, problem
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return diagnoseOptions{}, newUsageProblem("%v", err)
	}
	options := diagnoseOptions{
		configurationPath: *configurationPath,
		window:            window,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

// longestMeasuringGap is the maximum age of the latest pings while the recorder is running. The interval
// between two pings is at most one minute, and the recorder waits up to 10 seconds for a response.
const longestMeasuringGap = 75 * time.Second

// diagnose reads the measurements of the window and determines the location. The window starts at a full
// minute, because the history contains one row per minute.
func diagnose(invocation *invocation, configuration *config.Configuration, window timeWindow) (analysis.DiagnoseDocument, error) {
	window.start = window.start.Truncate(minute.Length())
	// Read the unrecorded minutes before the history. Otherwise, a minute that the recorder writes in between
	// would be missing from both.
	unrecorded, err := recorder.ReadUnrecorded(configuration.General.DataDirectory)
	if err != nil {
		return analysis.DiagnoseDocument{}, err
	}
	facts, err := readFacts(invocation, configuration, window, unrecorded)
	if err != nil {
		return analysis.DiagnoseDocument{}, err
	}
	ways, err := readMeasurementWays(configuration, window.start)
	if err != nil {
		return analysis.DiagnoseDocument{}, err
	}
	store := openHistory(configuration)
	var parts []comparablePart
	for index := range facts.Targets {
		target := &facts.Targets[index]
		if target.Problem != "" || target.IsRemoved {
			continue
		}
		part := ways.comparablePart(target.TargetIdentifier, window)
		statistics, err := summarizeWindow(store, target.TargetIdentifier, part.window, unrecorded, facts.Now)
		if err != nil {
			target.Problem = explainMissingHistory(target.TargetIdentifier, err).Error()
			continue
		}
		target.Statistics = statistics
		parts = append(parts, part)
	}
	document := analysis.Diagnose(facts)
	document.Observations = append(document.Observations, describeOtherMeasurements(parts)...)
	if document.Location == diagnosis.LocationNotMeasured {
		document.Advice = append(document.Advice, adviceWithoutMeasurements(invocation, document.Targets))
	}
	if !unrecorded.KnownUntil.IsZero() && window.end.Sub(unrecorded.KnownUntil) > longestMeasuringGap {
		observation := fmt.Sprintf("The recorder sent its latest pings at %s.", textfmt.ClockTime(unrecorded.KnownUntil, facts.Now))
		// Otherwise, adviceWithoutMeasurements already considers whether the recorder is running.
		if document.Location != diagnosis.LocationNotMeasured {
			observation += " Run `deriba status` to check whether it is still running."
		}
		document.Observations = append(document.Observations, observation)
	}
	return document, nil
}

// adviceWithoutMeasurements returns the advice for a connection that was not measured.
func adviceWithoutMeasurements(invocation *invocation, targets []analysis.DiagnoseTargetDocument) string {
	if len(targets) == 0 {
		return missingTargetsAdvice
	}
	var unmeasured []string
	isBlocked := false
	for _, target := range targets {
		if target.Layer == diagnosis.LayerThisComputer || target.State != diagnosis.StateUnknown {
			continue
		}
		unmeasured = append(unmeasured, target.TargetIdentifier)
		isBlocked = isBlocked || target.Reason != nil && *target.Reason == sampler.ReasonBlocked
	}
	switch {
	case len(unmeasured) == 0:
		return "Add a target with the host _gateway, which stands for your router, and at least two targets on the internet to the configuration."
	case isBlocked:
		return "Allow Deriba to send pings in the settings of the firewall and of other security programs on this computer."
	}
	return measuringAdvice(invocation, unmeasured) + "."
}

var diagnoseColumns = []textfmt.Column{
	{Title: "target"},
	{Title: "location"},
	{Title: "state"},
	{Title: "pings", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "median ms", AlignRight: true},
	{Title: "usual ms", AlignRight: true},
}

func printDiagnosis(invocation *invocation, document analysis.DiagnoseDocument) {
	fmt.Fprintln(invocation.stdout, document.Summary)
	if len(document.Explanation) > 0 {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, strings.Join(document.Explanation, " "))
	}
	if len(document.Advice) > 0 {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, strings.Join(document.Advice, " "))
	}
	if len(document.Observations) > 0 {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, strings.Join(document.Observations, " "))
	}
	printMarks(invocation, "Events in this time window:", document.Marks)
	if len(document.Targets) == 0 {
		return
	}
	fmt.Fprintf(invocation.stdout, "\nResults of the pings from %s:\n\n", localClockTimes(document.WindowStartUnixSeconds, document.WindowEndUnixSeconds))
	rows := make([][]string, 0, len(document.Targets))
	for _, target := range document.Targets {
		rows = append(rows, []string{
			target.TargetIdentifier,
			strings.ReplaceAll(string(target.Layer), "_", " "),
			string(target.State),
			strconv.Itoa(target.Sent + target.NotSent),
			percentOrDash(target.LossPercent),
			millisecondsOrDash(target.MedianMilliseconds),
			millisecondsOrDash(target.UsualMedianMilliseconds),
		})
	}
	textfmt.Table(invocation.stdout, diagnoseColumns, rows)
}
