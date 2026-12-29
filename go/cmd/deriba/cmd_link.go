package main

// `deriba link` reads the current connection between this computer and its router. It also summarizes the
// samples that the recorder has stored (see cmd_link_history.go).

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/probe"
	"deriba/internal/textfmt"
)

const linkUsage = `usage: deriba link [--last SPAN] [--follow] [--json]

Use deriba link to determine whether a weak Wi-Fi signal or heavy traffic slows
down the connection between this computer and your router. Deriba prints the
traffic of all programs on this computer and, over Wi-Fi, the name of the
network, the access point, the channel, the signal, the noise and the link rate.

The recorder, the background program of Deriba, stores the traffic, the signal,
the noise and the link rate once per minute. Deriba also prints a summary of
these values for the time window.

options:
  --last SPAN    length of the time window, such as 90m, 2d or 1w (default 3h)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --follow       print the traffic and the Wi-Fi signal every second until you
                 press Ctrl-C
  --json         print the values as JSON, or one object per line with --follow
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

// The tests replace these variables. linkSampleDuration is the time over which the traffic is measured, and
// linkFollowInterval is the time between two lines of --follow.
var (
	readLink           = probe.ReadLink
	newLinkMeter       = link.NewMeter
	linkSampleDuration = time.Second
	linkFollowInterval = time.Second
)

// linkFollowRefreshTicks is the number of lines after which --follow reads the interface and the Wi-Fi
// connection again.
const linkFollowRefreshTicks = 5

type linkOptions struct {
	configurationPath string
	window            timeWindow
	follow            bool
	outputJSON        bool
}

// linkDocument is the output of `deriba link --json`. Its fields are in the alphabetical order of their JSON
// names.
type linkDocument struct {
	// History contains the stored samples of the window. If it is nil, HistoryProblem contains the reason.
	History        *linkHistoryDocument `json:"history"`
	HistoryProblem string               `json:"history_problem"`
	InterfaceName  *string              `json:"interface_name"`
	// Network is the result of NetworkDescription.Summary.
	Network string `json:"network"`
	// Problems explains which values are unknown and why.
	Problems              []string             `json:"problems"`
	ReceivedBitsPerSecond *float64             `json:"received_bits_per_second"`
	SentBitsPerSecond     *float64             `json:"sent_bits_per_second"`
	SignalStrength        *link.SignalStrength `json:"signal_strength"`
	TunnelInterfaceNames  []string             `json:"tunnel_interface_names"`
	WiFi                  *link.WiFiDocument   `json:"wifi"`
}

func runLink(invocation *invocation, arguments []string) int {
	options, problem := parseLinkOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, linkUsage, problem)
	}
	if options.follow {
		return followLink(invocation, options, nil)
	}
	report := readLink(context.Background(), linkSampleDuration, invocation.paths.WiFiProgram.Path)
	stored, err := readLinkHistory(invocation, options)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if options.outputJSON {
		return printJSON(invocation, newLinkDocument(report, stored))
	}
	printLinkReport(invocation, report)
	printLinkHistory(invocation, options.window, stored)
	return exitSuccess
}

func parseLinkOptions(invocation *invocation, arguments []string) (linkOptions, *usageProblem) {
	flagSet := newFlagSet("link")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "3h")
	follow := flagSet.Bool("follow", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return linkOptions{}, problem
	}
	for _, name := range []string{"last", "since", "until", "config"} {
		if *follow && optionIsGiven(flagSet, name) {
			return linkOptions{}, newUsageProblem("--%s does not have an effect with --follow. Remove --%s or --follow", name, name)
		}
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return linkOptions{}, newUsageProblem("%v", err)
	}
	options := linkOptions{
		configurationPath: *configurationPath,
		window:            window,
		follow:            *follow,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

func newLinkDocument(report probe.LinkReport, stored linkHistory) linkDocument {
	sample := report.Sample
	document := linkDocument{
		History:               newLinkHistoryDocument(stored),
		HistoryProblem:        stored.problem,
		InterfaceName:         jsonvalue.NullWhenZero(sample.InterfaceName),
		Network:               report.Network.Summary(),
		Problems:              linkProblems(report),
		ReceivedBitsPerSecond: jsonvalue.RoundedOrNull(sample.Throughput.ReceivedBitsPerSecond),
		SentBitsPerSecond:     jsonvalue.RoundedOrNull(sample.Throughput.SentBitsPerSecond),
		TunnelInterfaceNames:  emptyWhenNil(sample.TunnelInterfaceNames),
	}
	if sample.WiFi != nil {
		wifiDocument := sample.WiFi.Document()
		document.WiFi = &wifiDocument
		document.SignalStrength = link.StrengthOfSignal(sample.WiFi.SignalDBm, sample.WiFi.NoiseDBm).Document()
	}
	return document
}

const unknownLinkProblem = "Deriba cannot examine the link to the router, because this computer is not connected to the internet"

// linkProblems returns a sentence without a final period for each reason why values are unknown. If all
// values are known, it returns an empty list instead of nil.
func linkProblems(report probe.LinkReport) []string {
	problems := []string{}
	if report.Sample.InterfaceName == "" {
		return append(problems, unknownLinkProblem)
	}
	if report.CountersError != nil {
		problems = append(problems, fmt.Sprintf("Deriba cannot measure the traffic of %s: %v", report.Sample.InterfaceName, report.CountersError))
	}
	if report.WiFiError != nil {
		problems = append(problems, fmt.Sprintf("Deriba cannot read the Wi-Fi connection of %s: %v", report.Sample.InterfaceName, report.WiFiError))
	}
	return problems
}

func printLinkReport(invocation *invocation, report probe.LinkReport) {
	sample := report.Sample
	if sample.InterfaceName == "" {
		fmt.Fprintln(invocation.stdout, unknownLinkProblem+".")
		return
	}
	connection := "This computer is connected to the router through " + sample.InterfaceName + "."
	if sample.WiFi != nil {
		connection = "This computer is connected to the router over Wi-Fi (" + sample.InterfaceName + ")."
	}
	fmt.Fprintln(invocation.stdout, connection)
	var rows [][2]string
	if sample.WiFi != nil {
		rows = append(rows, wifiRows(*sample.WiFi)...)
	}
	if report.CountersError == nil {
		traffic := fmt.Sprintf("%s received and %s sent, measured over %s", textfmt.BitRate(sample.Throughput.ReceivedBitsPerSecond),
			textfmt.BitRate(sample.Throughput.SentBitsPerSecond), textfmt.Duration(int64(math.Round(linkSampleDuration.Seconds()))))
		rows = append(rows, [2]string{"traffic", traffic})
	}
	rows = append(rows, [2]string{"route", report.Network.Summary()})
	if len(sample.TunnelInterfaceNames) > 0 {
		rows = append(rows, [2]string{"tunnel", "The computer sends its internet traffic through " + describePointToPointInterfaces(sample.TunnelInterfaceNames) + "."})
	}
	for _, row := range rows {
		title := row[0]
		for _, line := range textfmt.Wrap(row[1], 87) {
			fmt.Fprintf(invocation.stdout, "  %-10s %s\n", title, line)
			title = ""
		}
	}
	for _, problem := range linkProblems(report) {
		printWrapped(invocation, "note: "+problem)
	}
}

// wifiRows omits the channel, the signal and the link rate if they are unknown.
func wifiRows(wifi link.WiFi) [][2]string {
	var rows [][2]string
	switch {
	case wifi.NetworkName != "" && wifi.AccessPoint != "":
		rows = append(rows, [2]string{"network", fmt.Sprintf("%s (access point %s)", wifi.NetworkName, wifi.AccessPoint)})
	case wifi.NetworkName != "":
		rows = append(rows, [2]string{"network", wifi.NetworkName})
	case wifi.AccessPoint != "":
		rows = append(rows, [2]string{"network", "access point " + wifi.AccessPoint})
	default:
		rows = append(rows, [2]string{"network", "unknown, because the operating system does not provide Deriba with the names of the network and the access point"})
	}
	if wifi.Channel > 0 {
		rows = append(rows, [2]string{"channel", describeWiFiChannel(wifi)})
	}
	if !math.IsNaN(wifi.SignalDBm) {
		rows = append(rows, [2]string{"signal", describeWiFiSignal(wifi)})
	}
	if !math.IsNaN(wifi.TransmitRateMegabitsPerSecond) {
		rows = append(rows, [2]string{"link rate", textfmt.BitRate(wifi.TransmitRateMegabitsPerSecond * 1e6)})
	}
	return rows
}

// describeWiFiChannel returns a text such as "36 in the 5 GHz band, 80 MHz wide (802.11ac)". It omits unknown
// values.
func describeWiFiChannel(wifi link.WiFi) string {
	description := strconv.Itoa(wifi.Channel)
	if wifi.BandGigahertz > 0 {
		description += " in the " + strconv.FormatFloat(wifi.BandGigahertz, 'f', -1, 64) + " GHz band"
	}
	if wifi.ChannelWidthMegahertz > 0 {
		description += fmt.Sprintf(", %d MHz wide", wifi.ChannelWidthMegahertz)
	}
	if wifi.PHYMode != "" {
		description += " (" + wifi.PHYMode + ")"
	}
	return description
}

// describeWiFiSignal returns a text such as "-52 dBm (strong), noise -94 dBm, signal-to-noise ratio 42 dB".
// It omits the noise and the ratio if the noise is unknown.
func describeWiFiSignal(wifi link.WiFi) string {
	description := fmt.Sprintf("%.0f dBm (%s)", wifi.SignalDBm, link.StrengthOfSignal(wifi.SignalDBm, wifi.NoiseDBm))
	if math.IsNaN(wifi.NoiseDBm) {
		return description
	}
	return description + fmt.Sprintf(", noise %.0f dBm, signal-to-noise ratio %.0f dB", wifi.NoiseDBm, wifi.SignalToNoiseDecibels())
}
