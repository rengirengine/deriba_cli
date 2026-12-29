package main

// This file contains `deriba status`, which prints the state of the daemon and the results of the latest
// minute.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"deriba/internal/link"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

const statusUsage = `usage: deriba status [--json]

Check whether the recorder, the program that measures your connection in the
background, is running. Deriba prints the median round-trip time, the jitter and
the packet loss of the latest minute for all servers and routers in your
configuration file, with their active alerts. You can also see how the computer
is connected to your router and to the internet.

If the recorder is running but not measuring, Deriba prints the reason. The exit
status is 1 if the recorder is not running.

options:
  --json  print the status as JSON`

// readComputer reads the power state of the computer. Tests replace it.
var readComputer = link.ReadComputer

type statusOptions struct {
	outputJSON bool
}

func runStatus(invocation *invocation, arguments []string) int {
	options, problem := parseStatusOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, statusUsage, problem)
	}
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	if options.outputJSON {
		document, err := client.statusDocument()
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		return printJSON(invocation, document)
	}
	status, err := client.status()
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	printDaemonStatus(invocation, status)
	return exitSuccess
}

func parseStatusOptions(arguments []string) (statusOptions, *usageProblem) {
	flagSet := newFlagSet("status")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return statusOptions{}, problem
	}
	options := statusOptions{
		outputJSON: *outputJSON,
	}
	return options, nil
}

var daemonTargetColumns = []textfmt.Column{
	{Title: "target"},
	{Title: "probe"},
	{Title: "interval", AlignRight: true},
	{Title: "router interval", AlignRight: true},
	{Title: "median ms", AlignRight: true},
	{Title: "jitter ms", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "active alerts"},
}

// describeDaemonNetwork describes the route to the internet.
func describeDaemonNetwork(network daemonNetwork) string {
	since := localClock(network.SinceUnixSeconds)
	if network.Description == sampler.DescriptionWithoutRoute {
		return fmt.Sprintf("Since %s, the computer has not been connected to the internet.", since)
	}
	return fmt.Sprintf("Since %s, the computer has been connected to the internet over %s.", since, network.Description)
}

// describeDaemonLink describes the connection to the router, for example "The computer is connected to the
// router over Wi-Fi (en0) with a strong signal (-52 dBm). On average, it received 1.25 Mbit/s and sent
// 310 kbit/s in the latest minute."
func describeDaemonLink(daemonLink daemonLink) string {
	description := "The computer is connected to the router through " + *daemonLink.InterfaceName
	if daemonLink.WiFi != nil {
		description = "The computer is connected to the router over Wi-Fi (" + *daemonLink.InterfaceName + ")"
		wifi := daemonLink.WiFi.WiFi()
		strength := link.StrengthOfSignal(wifi.SignalDBm, wifi.NoiseDBm)
		if strength != "" {
			description += fmt.Sprintf(" with a %s signal (%.0f dBm)", strength, wifi.SignalDBm)
		}
	}
	description += "."
	if daemonLink.ReceivedBitsPerSecond == nil || daemonLink.SentBitsPerSecond == nil {
		return description
	}
	return description + fmt.Sprintf(" On average, it received %s and sent %s in the latest minute.",
		textfmt.BitRate(*daemonLink.ReceivedBitsPerSecond), textfmt.BitRate(*daemonLink.SentBitsPerSecond))
}

func printDaemonStatus(invocation *invocation, status daemonStatus) {
	printWrapped(invocation, fmt.Sprintf("The recorder (deribad %s, process %d) has been running since %s with the configuration file %s.",
		status.DaemonVersion, status.DaemonProcessID, localClock(status.StartedAtUnixSeconds), status.ConfigurationPath))
	printWrapped(invocation, describeWorkerProblem(status))
	printWrapped(invocation, describeVersionMismatch(status))
	printMetricsAddress(invocation, status)
	if status.LastWake != nil {
		fmt.Fprintf(invocation.stdout, "The computer last woke at %s after %s of sleep.\n",
			localClock(status.LastWake.WokeAtUnixSeconds), textfmt.DurationInTwoUnits(status.LastWake.SleptSeconds))
	}
	if status.Network != nil {
		printWrapped(invocation, describeDaemonNetwork(*status.Network))
	}
	if status.Link != nil && status.Link.InterfaceName != nil {
		printWrapped(invocation, describeDaemonLink(*status.Link))
	}
	if status.MeasuredUntilUnixSeconds == nil {
		fmt.Fprint(invocation.stdout, "\nThe recorder has not completed the results of the first minute yet.\n\n")
	} else {
		fmt.Fprintf(invocation.stdout, "\nResults of the minute that ended at %s:\n\n", localClock(*status.MeasuredUntilUnixSeconds))
	}
	var targetRows [][]string
	for _, target := range status.Targets {
		targetRows = append(targetRows, daemonTargetRow(target))
	}
	textfmt.Table(invocation.stdout, daemonTargetColumns, targetRows)
	if isSavingEnergy(invocation, status) {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, "Because the computer is on battery or in Low Power Mode, the recorder pings the targets at intervals that are "+
			"five times as long as in the table, up to 60 seconds. Targets with `pace = fixed` keep their interval.")
	}
	printDaemonProblems(invocation, status)
}

// printDaemonProblems prints the problems of the targets in the latest minute, if there are any.
func printDaemonProblems(invocation *invocation, status daemonStatus) {
	problems := daemonProblems(status)
	if len(problems) > 0 {
		fmt.Fprintf(invocation.stdout, "\nProblems that the recorder found in the latest minute:\n%s\n", strings.Join(problems, "\n"))
	}
}

// isSavingEnergy returns true while the recorder uses longer intervals. It reads the power state itself,
// because the status contains only the normal intervals.
func isSavingEnergy(invocation *invocation, status daemonStatus) bool {
	interfaceName := ""
	if status.Link != nil && status.Link.InterfaceName != nil {
		interfaceName = *status.Link.InterfaceName
	}
	// The error is ignored, because the status is complete without this note.
	reading, _ := readComputer(context.Background(), interfaceName, invocation.paths.WiFiProgram.Path)
	return reading.IsSavingEnergy != nil && *reading.IsSavingEnergy
}

// describeWorkerProblem returns an empty string while the daemon is measuring.
func describeWorkerProblem(status daemonStatus) string {
	if status.WorkerProblem == nil {
		return ""
	}
	return fmt.Sprintf("The recorder is not measuring at the moment, because %s. "+
		"The recorder will try to resume the measurements within one minute.", *status.WorkerProblem)
}

// describeVersionMismatch returns a sentence if the worker of the daemon has another version than this
// program, for example after an update. Otherwise, it returns an empty string.
func describeVersionMismatch(status daemonStatus) string {
	if status.WorkerVersion == version {
		return ""
	}
	return fmt.Sprintf("The recorder still uses version %s of Deriba, while this command belongs to version %s. "+
		"Restart the recorder with `deriba stop` and `deriba start` to update it.", status.WorkerVersion, version)
}

// daemonProblems returns the error messages of the targets in the latest minute.
func daemonProblems(status daemonStatus) []string {
	var problems []string
	for _, target := range status.Targets {
		if target.LastMinute != nil && target.LastMinute.Message != nil {
			problems = append(problems, fmt.Sprintf("  %s: %s", target.TargetIdentifier, *target.LastMinute.Message))
		}
	}
	return problems
}

// printMetricsAddress prints nothing if the daemon serves the metrics only on its socket.
func printMetricsAddress(invocation *invocation, status daemonStatus) {
	switch {
	case status.MetricsAddress == nil:
		return
	case status.IsServingMetrics:
		printWrapped(invocation, describeMetricsAddress(*status.MetricsAddress))
	default:
		printWrapped(invocation, metricsProblem(*status.MetricsAddress))
	}
}

func describeMetricsAddress(address string) string {
	return fmt.Sprintf("The recorder serves GET /metrics for Prometheus on %s.", address)
}

// metricsProblem describes a metrics address that the daemon cannot use, for example because another program
// uses the port.
func metricsProblem(address string) string {
	return fmt.Sprintf("The recorder cannot serve GET /metrics for Prometheus on %s at the moment. "+
		"You can find the reason in the recorder log (see `deriba config paths`).", address)
}

func daemonTargetRow(target daemonTargetStatus) []string {
	routeInterval := "-"
	if target.RouteIntervalSeconds != nil {
		routeInterval = describeInterval(*target.RouteIntervalSeconds)
	}
	var minute daemonMinute
	if target.LastMinute != nil {
		minute = *target.LastMinute
	}
	return []string{
		target.TargetIdentifier,
		target.ProbeType,
		describeInterval(target.IntervalSeconds),
		routeInterval,
		millisecondsOrDash(minute.MedianMilliseconds),
		millisecondsOrDash(minute.JitterMilliseconds),
		percentOrDash(minute.LossPercent),
		describeActiveAlerts(target),
	}
}

func describeInterval(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64) + " s"
}

// describeActiveAlerts lists the active alerts of a target, for example "packetloss since 16:27:39". It
// returns "-" if there are none.
func describeActiveAlerts(target daemonTargetStatus) string {
	if len(target.ActiveAlerts) == 0 {
		return "-"
	}
	var descriptions []string
	for _, alert := range target.ActiveAlerts {
		descriptions = append(descriptions, alert.AlertName+" since "+localClock(alert.RaisedAtUnixSeconds))
	}
	return strings.Join(descriptions, ", ")
}
