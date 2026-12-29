package main

import (
	"flag"
	"slices"
	"time"

	"deriba/internal/config"
	"deriba/internal/probe"
	"deriba/internal/textfmt"
)

// These constants limit --interval. Many systems allow intervals below 0.2 seconds only for root, because
// such pings can flood a network. For this reason, Deriba allows them only for a few hosts.
const (
	shortestLiveIntervalSeconds         = 0.1
	longestLiveIntervalSeconds          = 60
	shortestIntervalForManyHostsSeconds = 0.2
	maximumHostsBelowThatInterval       = 10
)

// longestLiveSpan is the limit of --last. For longer times, other commands such as `deriba show` summarize
// the pings.
const longestLiveSpan = time.Hour

// routeProbeTypeNames contains the probe types that can measure the routers on the route to a host. The other
// types do not send echo requests.
var routeProbeTypeNames = []string{"ICMP", "ICMPv6", "Traceroute", "Traceroute6"}

type liveOptions struct {
	outputJSON bool

	// These options apply to pings that this command sends.
	hosts    []string
	interval time.Duration
	// pingCount is the number of pings per host. If it is 0, the measurement continues until it is interrupted.
	pingCount          int
	measuresRoutes     bool
	timeoutSeconds     string   // the argument of --timeout, which the probe parses
	probeTypeName      string   // the canonical name of the type, such as "TCPPing" for --probe tcpping
	settingAssignments []string // NAME=VALUE, one for each --set

	// These options apply to the pings of the recorder. targetQueries is empty if this command sends the pings.
	targetQueries     []string
	configurationPath string
	lastSpan          time.Duration
}

func parseLiveOptions(invocation *invocation, arguments []string) (liveOptions, *usageProblem) {
	flagSet := newFlagSet("live")
	pingCount := flagSet.Int("count", 0, "")
	intervalSeconds := flagSet.Float64("interval", 1, "")
	measuresRoutes := flagSet.Bool("route", false, "")
	timeoutSeconds := flagSet.String("timeout", "", "")
	probeTypeName := flagSet.String("probe", "ICMP", "")
	outputJSON := flagSet.Bool("json", false, "")
	var settingAssignments stringList
	flagSet.Var(&settingAssignments, "set", "")
	var targetQueries stringList
	flagSet.Var(&targetQueries, "target", "")
	lastSpan := flagSet.String("last", "5m", "")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	hosts, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return liveOptions{}, problem
	}
	problem = findLiveCombinationProblem(flagSet, hosts)
	if problem != nil {
		return liveOptions{}, problem
	}
	if optionIsGiven(flagSet, "count") && *pingCount < 1 {
		return liveOptions{}, newUsageProblem("%d is not a valid value for --count. Use at least 1 ping per host", *pingCount)
	}
	canonicalProbeTypeName, problem := parseProbeTypeName(*probeTypeName)
	if problem != nil {
		return liveOptions{}, problem
	}
	lastSpanSeconds, err := config.ParseTimeSpan(*lastSpan)
	if err != nil {
		return liveOptions{}, newUsageProblem("%v", err)
	}
	options := liveOptions{
		outputJSON:         *outputJSON,
		hosts:              hosts,
		interval:           durationOfSeconds(*intervalSeconds),
		pingCount:          *pingCount,
		measuresRoutes:     *measuresRoutes || probe.DescribeKnownType(canonicalProbeTypeName).MeasuresHops,
		timeoutSeconds:     *timeoutSeconds,
		probeTypeName:      canonicalProbeTypeName,
		settingAssignments: settingAssignments,
		targetQueries:      targetQueries,
		configurationPath:  *configurationPath,
		lastSpan:           time.Duration(lastSpanSeconds) * time.Second,
	}
	if options.lastSpan > longestLiveSpan {
		return liveOptions{}, newUsageProblem("--last %s is longer than %s, the maximum for deriba live. "+
			"Run `deriba show TARGET` to see a longer time window", *lastSpan, textfmt.Duration(int64(longestLiveSpan.Seconds())))
	}
	return options, findLiveProblem(options, *intervalSeconds)
}

// findLiveCombinationProblem returns a problem if options for the pings of this command are combined with
// options for the pings of the recorder.
func findLiveCombinationProblem(flagSet *flag.FlagSet, hosts []string) *usageProblem {
	if !optionIsGiven(flagSet, "target") {
		for _, name := range []string{"last", "config"} {
			if optionIsGiven(flagSet, name) {
				return newUsageProblem("--%s applies only to the pings of the recorder. Add --target TARGET or remove --%s", name, name)
			}
		}
		return findHostProblem("live", hosts)
	}
	if len(hosts) > 0 {
		return newUsageProblem("live cannot show the pings of the recorder and measure other hosts at the same time. "+
			"Remove --target or %s", quotedArguments(hosts))
	}
	for _, name := range []string{"count", "interval", "route", "timeout", "probe", "set"} {
		if optionIsGiven(flagSet, name) {
			return newUsageProblem("--%s does not have an effect on the pings of the recorder. Remove --%s or --target", name, name)
		}
	}
	return nil
}

func findLiveProblem(options liveOptions, intervalSeconds float64) *usageProblem {
	isAllowedInterval := intervalSeconds >= shortestLiveIntervalSeconds && intervalSeconds <= longestLiveIntervalSeconds
	hasManyHosts := len(options.hosts) > maximumHostsBelowThatInterval
	switch {
	case !isAllowedInterval:
		return newUsageProblem("%g is not a valid value for --interval. Use a number of seconds from %g to %d",
			intervalSeconds, shortestLiveIntervalSeconds, longestLiveIntervalSeconds)
	case intervalSeconds < shortestIntervalForManyHostsSeconds && hasManyHosts:
		return newUsageProblem("the interval of %g s is too short for more than %d hosts. Use --interval %g or a longer interval",
			intervalSeconds, maximumHostsBelowThatInterval, shortestIntervalForManyHostsSeconds)
	case options.measuresRoutes && !slices.Contains(routeProbeTypeNames, options.probeTypeName):
		return newUsageProblem("the probe type %s cannot measure the routers along the path. Remove --route or use the probe type %s",
			options.probeTypeName, textfmt.JoinWithConjunction(routeProbeTypeNames, "or"))
	}
	for hostIndex, host := range options.hosts {
		if slices.Contains(options.hosts[:hostIndex], host) {
			return newUsageProblem("the host %s appears twice. Remove one of the two", host)
		}
	}
	return nil
}
