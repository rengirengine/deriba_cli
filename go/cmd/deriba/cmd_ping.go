package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/probe"
	"deriba/internal/record"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

const pingUsage = `usage: deriba ping [options] HOST...

Ping servers or your router to test whether they respond. Deriba prints the
packet loss, the round-trip times and the jitter, the mean difference between
two consecutive round-trip times. HOST is a host name, an IP address or
_gateway, which stands for your router.

Press Ctrl-C to end the measurement early and print the results of the pings
that Deriba has already sent. The exit status is 1 if one of the hosts did not
respond to any ping or if the measurement failed.

options:
  --count N           number of pings per host, from 1 to 1000 (default 5)
  --interval SECONDS  time between two pings to the same host, from 0.001 to
                      3600 (default 1). Traceroute and Traceroute6 ping the
                      hosts in turn and wait for this time between two hosts.
  --timeout SECONDS   time to wait for a reply (the default depends on the
                      probe)
  --probe TYPE        measurement method: ICMP (default), ICMPv6, TCPPing, DNS,
                      Curl, Traceroute or Traceroute6. The last two also ping
                      the routers along the path to the hosts.
  --set NAME=VALUE    change a setting of the probe, such as --set port=443
                      (repeatable). List the settings with ` + "`deriba probes TYPE`" + `.
  --json              print the results as JSON

examples:
  deriba ping 1.1.1.1 8.8.8.8
  deriba ping _gateway 1.1.1.1
  deriba ping --probe Traceroute 1.1.1.1
  deriba ping --probe TCPPing --set port=443 example.org
  deriba ping --probe Curl --set urlformat=https://%host%/ www.apple.com`

const (
	shortestPingIntervalSeconds = 0.001
	longestPingIntervalSeconds  = 3600
)

type pingOptions struct {
	hosts              []string
	pingCount          int // the number of pings per host
	interval           time.Duration
	timeoutSeconds     string   // as written after --timeout (the probe parses it)
	probeTypeName      string   // the spelling of the type, such as "TCPPing" for --probe tcpping
	settingAssignments []string // NAME=VALUE, one for each --set
	outputJSON         bool
}

// intervalPerHost returns the time between two pings to the same host. If the routes are measured, the hosts
// are pinged in turn (see probe.MeasurementRequest).
func (options pingOptions) intervalPerHost() time.Duration {
	if probe.DescribeKnownType(options.probeTypeName).MeasuresHops {
		return options.interval * time.Duration(len(options.hosts))
	}
	return options.interval
}

// pingStatistics describes the pings to one host or to one hop of its route.
type pingStatistics struct {
	record.StatisticsDocument
	// Message is the latest error message of a lost ping, or nil.
	Message             *string  `json:"message"`
	AverageMilliseconds *float64 `json:"average_milliseconds"`
	// RoundTripTimesMilliseconds contains the counted pings in the order in which they were sent. The time of a
	// lost ping is nil.
	RoundTripTimesMilliseconds []*float64 `json:"round_trip_times_milliseconds"`
}

type pingResult struct {
	Host string `json:"host"`
	// Address is the address that was pinged, or nil if the hostname could not be resolved.
	Address *string `json:"address"`
	pingStatistics
	// IsRouteMeasured is true if the probe pinged the hops on the route to the host. It is false if the probe
	// type does not measure hops or the host could not be measured.
	IsRouteMeasured bool `json:"route_measured"`
	// DestinationHopNumber is nil if the hop number of the host is unknown.
	DestinationHopNumber *int            `json:"destination_hop_number"`
	Hops                 []pingHopResult `json:"hops"`
}

// pingDocument is the JSON document of `deriba ping --json`.
type pingDocument struct {
	Notes     []string     `json:"notes"`
	ProbeType string       `json:"probe_type"`
	Targets   []pingResult `json:"targets"`
}

func runPing(invocation *invocation, arguments []string) int {
	options, problem := parsePingOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, pingUsage, problem)
	}
	request, problem := newPingRequest(options)
	if problem != nil {
		return printUsageProblem(invocation, pingUsage, problem)
	}
	if !options.outputJSON {
		fmt.Fprintf(invocation.stdout, "Deriba is measuring %s with the probe %s, sending %s per host at intervals of %g s.\n",
			textfmt.Count(len(options.hosts), "host"),
			options.probeTypeName,
			textfmt.Count(options.pingCount, "ping"),
			options.intervalPerHost().Seconds())
	}
	measurement, wasInterrupted, err := measureUntilInterrupt(request)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	wrapper, hasWrapper := findProxyWrapper(invocation.environment)
	if hasWrapper {
		measurement.Notes = append(measurement.Notes, wrapper.note())
	}
	results := newPingResults(options.hosts, measurement)
	if options.outputJSON {
		document := pingDocument{
			Notes:     emptyWhenNil(measurement.Notes),
			ProbeType: options.probeTypeName,
			Targets:   results,
		}
		printStatus := printJSON(invocation, document)
		if printStatus != exitSuccess {
			return printStatus
		}
		return pingExitStatus(results)
	}
	printPingResults(invocation, measurement.Notes, results)
	if probe.DescribeKnownType(options.probeTypeName).MeasuresHops {
		printPingRoutes(invocation, results)
	}
	fmt.Fprintln(invocation.stdout)
	printWrapped(invocation, millisecondsNote)
	if wasInterrupted {
		fmt.Fprintln(invocation.stdout, "\nThe results include only the pings that Deriba sent before you ended the measurement.")
	}
	return pingExitStatus(results)
}

// pingExitStatus returns exitFailure if a host did not respond to any ping or could not be resolved, so that
// scripts can detect unreachable hosts.
func pingExitStatus(results []pingResult) int {
	for _, result := range results {
		if result.Lost == result.Sent {
			return exitFailure
		}
	}
	return exitSuccess
}

func parsePingOptions(arguments []string) (pingOptions, *usageProblem) {
	flagSet := newFlagSet("ping")
	pingCount := flagSet.Int("count", 5, "")
	intervalSeconds := flagSet.Float64("interval", 1, "")
	timeoutSeconds := flagSet.String("timeout", "", "")
	probeTypeName := flagSet.String("probe", "ICMP", "")
	outputJSON := flagSet.Bool("json", false, "")
	var settingAssignments stringList
	flagSet.Var(&settingAssignments, "set", "")
	hosts, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return pingOptions{}, problem
	}
	problem = findHostProblem("ping", hosts)
	if problem != nil {
		return pingOptions{}, problem
	}
	if *pingCount < 1 || *pingCount > probe.MaximumPingCount {
		return pingOptions{}, newUsageProblem("%d is not a valid value for --count. Use a number of pings from 1 to %d",
			*pingCount, probe.MaximumPingCount)
	}
	isAllowedInterval := *intervalSeconds >= shortestPingIntervalSeconds && *intervalSeconds <= longestPingIntervalSeconds
	if !isAllowedInterval {
		return pingOptions{}, newUsageProblem("%g is not a valid value for --interval. Use a number of seconds from %g to %d",
			*intervalSeconds, shortestPingIntervalSeconds, longestPingIntervalSeconds)
	}
	canonicalProbeTypeName, problem := parseProbeTypeName(*probeTypeName)
	if problem != nil {
		return pingOptions{}, problem
	}
	options := pingOptions{
		hosts:              hosts,
		pingCount:          *pingCount,
		interval:           durationOfSeconds(*intervalSeconds),
		timeoutSeconds:     *timeoutSeconds,
		probeTypeName:      canonicalProbeTypeName,
		settingAssignments: settingAssignments,
		outputJSON:         *outputJSON,
	}
	return options, nil
}

// setAutomaticIPVersion sets ipversion = auto for the probe types that have this setting. Without it, `deriba
// ping` and `deriba live` could not measure hosts without an IPv4 address or on networks that support only
// IPv6. The default remains if --set specifies ipversion or sourceaddress, because a source address
// determines the IP version.
func setAutomaticIPVersion(probeTypeName string, probeSettings probe.Settings) {
	hasIPVersionSetting := slices.ContainsFunc(probe.DescribeKnownType(probeTypeName).Settings, func(setting probe.SettingDescription) bool {
		return setting.Name == "ipversion"
	})
	_, setsIPVersion := probeSettings["ipversion"]
	_, setsSourceAddress := probeSettings["sourceaddress"]
	if hasIPVersionSetting && !setsIPVersion && !setsSourceAddress {
		probeSettings["ipversion"] = "auto"
	}
}

// readProbeSettings returns the settings of the probe and those of its targets, based on --timeout and --set.
// Settings of --set are assigned to the targets if the probe type supports them there, and to the probe
// otherwise.
func readProbeSettings(
	probeTypeName string,
	timeoutSeconds string,
	settingAssignments []string,
) (probe.Settings, probe.Settings, *usageProblem) {
	probeSettings := probe.Settings{}
	if timeoutSeconds != "" {
		probeSettings["timeout"] = timeoutSeconds
	}
	targetSettings := probe.Settings{}
	targetSettingNames := probe.DescribeKnownType(probeTypeName).TargetSettingNames()
	for _, settingAssignment := range settingAssignments {
		name, value, found := strings.Cut(settingAssignment, "=")
		if !found {
			return nil, nil, newUsageProblem("%q is not a valid value for --set. Use the form NAME=VALUE, such as port=443", settingAssignment)
		}
		if slices.Contains(targetSettingNames, name) {
			targetSettings[name] = value
		} else {
			probeSettings[name] = value
		}
	}
	setAutomaticIPVersion(probeTypeName, probeSettings)
	return probeSettings, targetSettings, nil
}

func newPingRequest(options pingOptions) (probe.MeasurementRequest, *usageProblem) {
	probeSettings, targetSettings, problem := readProbeSettings(
		options.probeTypeName, options.timeoutSeconds, options.settingAssignments)
	if problem != nil {
		return probe.MeasurementRequest{}, problem
	}
	request := probe.MeasurementRequest{
		ProbeType:     options.probeTypeName,
		ProbeSettings: probeSettings,
		PingCount:     options.pingCount,
		Interval:      options.interval,
	}
	for hostIndex, host := range options.hosts {
		// The index makes the identifier unique if the same host is specified twice.
		target := probe.Target{
			Identifier: fmt.Sprintf("%d:%s", hostIndex, host),
			Host:       host,
			Settings:   targetSettings,
		}
		request.Targets = append(request.Targets, target)
	}
	err := probe.ValidateSettings(options.probeTypeName, probeSettings, namedByHost(request.Targets))
	if err != nil {
		return probe.MeasurementRequest{}, newUsageProblem("%v", err)
	}
	return request, nil
}

// namedByHost replaces the identifiers with the hosts, because the errors about settings contain the identifier.
func namedByHost(targets []probe.Target) []probe.Target {
	named := slices.Clone(targets)
	for index := range named {
		named[index].Identifier = named[index].Host
	}
	return named
}

// measureUntilInterrupt runs the measurement and ends it early on Control-C. The second result is true if it
// was interrupted.
func measureUntilInterrupt(request probe.MeasurementRequest) (probe.Measurement, bool, error) {
	interruptContext, stopListeningForInterrupt := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopListeningForInterrupt()
	measurement, err := probe.Measure(interruptContext, request)
	wasInterrupted := interruptContext.Err() != nil
	return measurement, wasInterrupted, err
}

// newPingResults returns the results in the order of the hosts on the command line.
func newPingResults(hosts []string, measurement probe.Measurement) []pingResult {
	var results []pingResult
	for targetIndex, target := range measurement.Targets {
		result := pingResult{
			Host:            hosts[targetIndex],
			pingStatistics:  newPingStatistics(target.Pings),
			IsRouteMeasured: target.IsRouteMeasured,
			Hops:            newPingHopResults(target.Routers),
		}
		for _, ping := range target.Pings {
			if ping.Address != "" {
				result.Address = &ping.Address
			}
		}
		if target.DestinationHopNumber > 0 {
			result.DestinationHopNumber = &target.DestinationHopNumber
		}
		results = append(results, result)
	}
	return results
}

// newPingStatistics summarizes the pings, which must be in the order in which they were sent.
func newPingStatistics(pings []sampler.Ping) pingStatistics {
	statistics := record.NewStatistics(pings)
	document := pingStatistics{
		StatisticsDocument:         statistics.Document(),
		Message:                    jsonvalue.NullWhenZero(statistics.Message),
		RoundTripTimesMilliseconds: []*float64{},
	}
	var sumMilliseconds float64
	for _, ping := range pings {
		switch ping.Outcome {
		case sampler.OutcomeAnswered:
			milliseconds := float64(ping.RoundTripTime) / float64(time.Millisecond)
			sumMilliseconds += milliseconds
			document.RoundTripTimesMilliseconds = append(document.RoundTripTimesMilliseconds, jsonvalue.RoundedOrNull(milliseconds))
		case sampler.OutcomeLost, sampler.OutcomeNotSent:
			document.RoundTripTimesMilliseconds = append(document.RoundTripTimesMilliseconds, nil)
		}
	}
	// Without responses, 0/0 results in NaN, which becomes null.
	answerCount := statistics.Sent - statistics.Lost
	document.AverageMilliseconds = jsonvalue.RoundedOrNull(sumMilliseconds / float64(answerCount))
	return document
}

var pingStatisticsColumns = []textfmt.Column{
	{Title: "lost", AlignRight: true},
	{Title: "fastest", AlignRight: true},
	{Title: "median", AlignRight: true},
	{Title: "average", AlignRight: true},
	{Title: "slowest", AlignRight: true},
	{Title: "jitter", AlignRight: true},
	{Title: "round-trip times in order (- if lost)"},
}

// printPingResults prints the notes of the measurement, a table with one row per host, and the problems of
// the hosts.
func printPingResults(invocation *invocation, notes []string, results []pingResult) {
	for _, note := range notes {
		fmt.Fprintf(invocation.stdout, "(%s)\n", note)
	}
	fmt.Fprintln(invocation.stdout)
	columns := append([]textfmt.Column{{Title: "host"}, {Title: "address"}}, pingStatisticsColumns...)
	var rows [][]string
	for _, result := range results {
		rows = append(rows, pingRow(result))
	}
	textfmt.Table(invocation.stdout, columns, rows)
	problems := pingProblems(results)
	if len(problems) > 0 {
		fmt.Fprintf(invocation.stdout, "\nProblems:\n%s\n", strings.Join(problems, "\n"))
	}
}

func pingRow(result pingResult) []string {
	address := "-"
	if result.Address != nil {
		address = *result.Address
	}
	return append([]string{result.Host, address}, pingStatisticsCells(result.pingStatistics)...)
}

// pingStatisticsCells returns the cells for pingStatisticsColumns. Pings that could not be sent are counted
// as lost.
func pingStatisticsCells(statistics pingStatistics) []string {
	var roundTripTimes []string
	for _, roundTripTimeMilliseconds := range statistics.RoundTripTimesMilliseconds {
		roundTripTimes = append(roundTripTimes, millisecondsOrDash(roundTripTimeMilliseconds))
	}
	return []string{
		fmt.Sprintf("%d/%d", statistics.Lost+statistics.NotSent, statistics.Sent+statistics.NotSent),
		millisecondsOrDash(statistics.FastestMilliseconds),
		millisecondsOrDash(statistics.MedianMilliseconds),
		millisecondsOrDash(statistics.AverageMilliseconds),
		millisecondsOrDash(statistics.SlowestMilliseconds),
		millisecondsOrDash(statistics.JitterMilliseconds),
		strings.Join(roundTripTimes, " "),
	}
}

// pingProblems returns the line "  HOST: PROBLEM" for each host with a problem, in alphabetical order.
func pingProblems(results []pingResult) []string {
	var problems []string
	for _, result := range results {
		if result.Message != nil {
			problems = append(problems, fmt.Sprintf("  %s: %s", result.Host, *result.Message))
		}
	}
	slices.Sort(problems)
	return problems
}
