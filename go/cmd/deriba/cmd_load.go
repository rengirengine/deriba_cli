package main

// `deriba load` shows whether the targets respond more slowly while the computer sends or receives data. It
// groups the stored minutes by the traffic in the same minute. With --measure, it runs a load test (see
// cmd_load_measure.go).

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/history"
	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/linkload"
	"deriba/internal/minute"
	"deriba/internal/textfmt"
)

const loadUsage = `usage: deriba load [TARGET] [--last SPAN] [--busy-above RATE] [--json]
       deriba load --measure [--json]

Uploads and downloads can slow down your internet connection. Use deriba load to
compare the round-trip times and the packet loss in idle minutes with those in
minutes in which this computer mainly received or mainly sent data. Without a
TARGET, Deriba examines all servers and routers in your configuration file. The
comparison requires the statistics per minute, which Deriba stores for 90 days.

With --measure, Deriba tests the connection now with networkQuality, a program
of macOS. The test takes about 20 seconds and uses the full speed of your
connection. Deriba marks the time of the test in the charts.

options:
  --last SPAN        length of the time window, such as 90m or 7d (default 24h)
  --since TIME       start of the time window, instead of --last
  --until TIME       end of the time window (default now)
  --busy-above RATE  lowest rate of the receiving and sending minutes in bits
                     per second, such as 500k, 2M or 1G (default 1M)
  --measure          test the connection at full speed now (only on a Mac)
  --json             print the results as JSON
  --config FILE      use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

type loadOptions struct {
	configurationPath string
	targetQuery       string
	window            timeWindow
	busyBitsPerSecond float64
	measure           bool
	outputJSON        bool
}

// loadDocument is the output of `deriba load --json`. The fields are declared in the alphabetical order of
// their JSON names.
type loadDocument struct {
	BusyAboveBitsPerSecond float64 `json:"busy_above_bits_per_second"`
	// Findings contains the effects of the traffic, one for each affected target and direction, in sentences.
	Findings               []string   `json:"findings"`
	Targets                []loadLine `json:"targets"`
	WindowEndUnixSeconds   int64      `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds int64      `json:"window_start_unix_seconds"`
}

// loadLine contains the results of one target, grouped by the state of the link.
type loadLine struct {
	TargetIdentifier string            `json:"target_identifier"`
	ProbeName        string            `json:"probe_name"`
	Host             string            `json:"host"`
	Idle             loadStateDocument `json:"idle"`
	Receiving        loadStateDocument `json:"receiving"`
	Sending          loadStateDocument `json:"sending"`
	// ReceivingEffect and SendingEffect are none, slower, more_loss, slower_and_more_loss or unknown.
	ReceivingEffect    linkload.Effect `json:"receiving_effect"`
	SendingEffect      linkload.Effect `json:"sending_effect"`
	MinutesWithoutLink int             `json:"minutes_without_link"`
	Problem            string          `json:"problem"`
	// isNeverMeasured is true if the Problem is that the target has never been measured.
	isNeverMeasured bool
	// part is the part of the window that the line covers.
	part comparablePart
}

// allMinutes returns the number of minutes with pings.
func (line loadLine) allMinutes() int {
	return line.minutesWithLink() + line.MinutesWithoutLink
}

func (line loadLine) minutesWithLink() int {
	return line.Idle.Minutes + line.Receiving.Minutes + line.Sending.Minutes
}

// loadStateDocument summarizes the minutes in which the link had the same state. The statistics are null if
// there are none.
type loadStateDocument struct {
	Minutes            int      `json:"minutes"`
	MedianMilliseconds *float64 `json:"median_milliseconds"`
	LossPercent        *float64 `json:"loss_percent"`
}

func runLoad(invocation *invocation, arguments []string) int {
	options, problem := parseLoadOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, loadUsage, problem)
	}
	if options.measure {
		return measureLoad(invocation, options)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	targets := configuration.MeasuredTargets()
	if options.targetQuery != "" {
		target, err := configuration.FindTarget(options.targetQuery)
		if err == nil {
			err = checkTargetIsMeasured(target)
		}
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		targets = []*config.TargetSection{target}
	}
	lines, err := compareTargetsWithLink(configuration, targets, options)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	document := loadDocument{
		BusyAboveBitsPerSecond: options.busyBitsPerSecond,
		Findings:               loadFindings(lines),
		Targets:                lines,
		WindowEndUnixSeconds:   options.window.end.Unix(),
		WindowStartUnixSeconds: options.window.start.Unix(),
	}
	if options.outputJSON {
		return printJSON(invocation, document)
	}
	printLoadComparison(invocation, options, document)
	return exitSuccess
}

func parseLoadOptions(invocation *invocation, arguments []string) (loadOptions, *usageProblem) {
	flagSet := newFlagSet("load")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "24h")
	busyAbove := flagSet.String("busy-above", "1M", "")
	measure := flagSet.Bool("measure", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return loadOptions{}, problem
	}
	if len(positionals) > 1 {
		return loadOptions{}, newUsageProblem("load accepts at most one TARGET. Remove %s", quotedArguments(positionals[1:]))
	}
	if *measure && len(positionals) > 0 {
		return loadOptions{}, newUsageProblem("load --measure tests the connection of this computer and does not accept a TARGET. Remove %s", quotedArguments(positionals))
	}
	for _, name := range []string{"last", "since", "until", "busy-above", "config"} {
		if *measure && optionIsGiven(flagSet, name) {
			return loadOptions{}, newUsageProblem("--%s does not have an effect with --measure. Remove --%s or --measure", name, name)
		}
	}
	busyBitsPerSecond, isRate := parseBitRate(*busyAbove)
	if !isRate {
		return loadOptions{}, newUsageProblem("%q is not a valid value for --busy-above. Use a rate in bits per second above 0, such as 500k, 2M or 1G", *busyAbove)
	}
	now := time.Now()
	window, err := windowFlags.resolve(now)
	if err != nil {
		return loadOptions{}, newUsageProblem("%v", err)
	}
	oldestMinute := now.Add(-history.KeptMinutes)
	if window.end.Before(oldestMinute) {
		return loadOptions{}, newUsageProblem("load compares the statistics per minute, which the recorder deletes after %s. Select a later time window",
			textfmt.Duration(int64(history.KeptMinutes/time.Second)))
	}
	if window.start.Before(oldestMinute) {
		window.start = oldestMinute
	}
	options := loadOptions{
		configurationPath: *configurationPath,
		window:            window,
		busyBitsPerSecond: busyBitsPerSecond,
		measure:           *measure,
		outputJSON:        *outputJSON,
	}
	if len(positionals) == 1 {
		options.targetQuery = positionals[0]
	}
	return options, nil
}

// bitRatePattern matches rates such as 500k, 2M, 1.5m or 1G. The letters are decimal prefixes.
var bitRatePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([kKmMgG]?)$`)

// parseBitRate converts a text such as "500k" to bits per second. The second result is false if the text is
// not a rate above 0.
func parseBitRate(text string) (float64, bool) {
	match := bitRatePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(match[2]) {
	case "k":
		number *= 1e3
	case "m":
		number *= 1e6
	case "g":
		number *= 1e9
	}
	return number, number > 0
}

// compareTargetsWithLink returns a line for each target.
func compareTargetsWithLink(configuration *config.Configuration, targets []*config.TargetSection, options loadOptions) ([]loadLine, error) {
	store := openHistory(configuration)
	window := history.Window{StartedAt: options.window.start, EndedAt: options.window.end, RowLength: minute.Length()}
	traffic, err := readTraffic(store, window)
	if err != nil {
		return nil, err
	}
	ways, err := readMeasurementWays(configuration, options.window.start)
	if err != nil {
		return nil, err
	}
	// An empty slice instead of nil makes the JSON value [] instead of null.
	lines := []loadLine{}
	for _, target := range targets {
		part := ways.comparablePart(target.Identifier, options.window)
		measured := part.measuredTarget(target)
		line := loadLine{
			TargetIdentifier: target.Identifier,
			ProbeName:        measured.ProbeName,
			Host:             measured.Host,
			ReceivingEffect:  linkload.EffectUnknown,
			SendingEffect:    linkload.EffectUnknown,
			part:             part,
		}
		window.StartedAt = part.window.start
		series, err := store.ReadTarget(target.Identifier, window, time.Now())
		if err != nil {
			err = explainMissingHistory(target.Identifier, err)
			var notMeasuredYet *noMeasurementsYet
			line.isNeverMeasured = errors.As(err, &notMeasuredYet)
			line.Problem = err.Error()
		} else {
			line.addComparison(linkload.Compare(minutesWithTraffic(series.Rows, traffic), options.busyBitsPerSecond))
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// trafficOfMinutes contains the traffic of each minute. The keys are the start times in Unix seconds.
type trafficOfMinutes map[int64]link.Throughput

// readTraffic returns the stored traffic of a window. The result is empty if the recorder has never stored
// any.
func readTraffic(store *history.Store, window history.Window) (trafficOfMinutes, error) {
	series, err := store.ReadLink(window, time.Now())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	traffic := trafficOfMinutes{}
	for _, row := range series.Rows {
		traffic[row.StartedAt.Unix()] = link.Throughput{
			ReceivedBitsPerSecond: row.ReceivedBitsPerSecond,
			SentBitsPerSecond:     row.SentBitsPerSecond,
		}
	}
	return traffic, nil
}

// minutesWithTraffic adds the traffic of the link to the minutes of a target.
func minutesWithTraffic(rows []history.Row, traffic trafficOfMinutes) []linkload.Minute {
	minutes := make([]linkload.Minute, 0, len(rows))
	for _, row := range rows {
		throughput, isKnown := traffic[row.StartedAt.Unix()]
		if !isKnown {
			throughput = link.UnknownThroughput()
		}
		minutes = append(minutes, linkload.Minute{
			MeasuredSeconds:       row.MeasuredSeconds,
			LostPings:             row.Lost + row.NotSent,
			LossPercent:           row.LossPercent,
			MedianMilliseconds:    row.MedianMilliseconds,
			ReceivedBitsPerSecond: throughput.ReceivedBitsPerSecond,
			SentBitsPerSecond:     throughput.SentBitsPerSecond,
		})
	}
	return minutes
}

func (line *loadLine) addComparison(comparison linkload.Comparison) {
	line.Idle = newLoadStateDocument(comparison.Idle)
	line.Receiving = newLoadStateDocument(comparison.Receiving)
	line.Sending = newLoadStateDocument(comparison.Sending)
	line.ReceivingEffect = comparison.ReceivingEffect
	line.SendingEffect = comparison.SendingEffect
	line.MinutesWithoutLink = comparison.MinutesWithoutLink
}

func newLoadStateDocument(summary linkload.Summary) loadStateDocument {
	return loadStateDocument{
		Minutes:            summary.Minutes,
		MedianMilliseconds: jsonvalue.RoundedOrNull(summary.MedianMilliseconds),
		LossPercent:        jsonvalue.RoundedOrNull(summary.LossPercent),
	}
}
