package main

// `deriba outages` lists the periods in which the internet connection failed or lost packets. The package
// analysis detects and locates these problems.

import (
	"time"

	"deriba/internal/analysis"
	"deriba/internal/license"
	"deriba/internal/recorder"
)

const outagesUsage = `usage: deriba outages [--last SPAN] [--report] [--json]

Determine when your internet connection was interrupted, and whether the problem
was in your Wi-Fi connection, in your local network or in the network of your
internet provider (ISP).

Deriba lists the outages, during which none of the targets on the internet
(servers in your configuration file) responded, and the periods of packet loss,
during which more than half of these targets lost at least 5% of their pings.
Periods in which the computer was not connected to a network are also in the
list. Problems of a single target and periods in which the computer was asleep
do not count as outages.

options:
  --last SPAN    length of the time window, such as 24h, 7d or 1y (default 7d)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --report       print a report for your internet provider about the problems
                 that Deriba located between your router and the internet
  --json         print all periods as JSON
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

type outagesOptions struct {
	configurationPath string
	window            timeWindow
	printReport       bool
	outputJSON        bool
}

func runOutages(invocation *invocation, arguments []string) int {
	options, problem := parseOutagesOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, outagesUsage, problem)
	}
	if options.printReport && readLicenseOfComputer(invocation).State == license.StateExpired {
		return printFailure(invocation, "the report for your internet provider requires the full version of Deriba. %s", waysToLicense())
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	facts, err := readFacts(invocation, configuration, options.window, recorder.Unrecorded{})
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	switch {
	case options.outputJSON:
		return printJSON(invocation, analysis.Outages(facts))
	case options.printReport:
		ways, err := readMeasurementWays(configuration, options.window.start)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		factsOfNetwork, wasElsewhere := facts.OfLastNetwork()
		printProviderReport(invocation, ways, options.window, analysis.Outages(factsOfNetwork), wasElsewhere)
	default:
		printOutageLog(invocation, options.window, analysis.Outages(facts))
	}
	return exitSuccess
}

func parseOutagesOptions(invocation *invocation, arguments []string) (outagesOptions, *usageProblem) {
	flagSet := newFlagSet("outages")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "7d")
	printReport := flagSet.Bool("report", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return outagesOptions{}, problem
	}
	if *printReport && *outputJSON {
		return outagesOptions{}, newUsageProblem("outages cannot print the report and the JSON document at the same time. Remove --report or --json")
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return outagesOptions{}, newUsageProblem("%v", err)
	}
	options := outagesOptions{
		configurationPath: *configurationPath,
		window:            window,
		printReport:       *printReport,
		outputJSON:        *outputJSON,
	}
	return options, nil
}
