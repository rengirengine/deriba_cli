package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"deriba/internal/alertpattern"
	"deriba/internal/config"
	"deriba/internal/textfmt"
)

const alertsUsage = `usage: deriba alerts SUBCOMMAND [options]

The recorder can notify you about packet loss and long round-trip times. Define
these alerts in the section *** Alerts *** of the configuration file.

subcommands:
  list [--config FILE]
      list the alerts with their recipients and targets
  explain [--type loss|rtt] [--config FILE] PATTERN|NAME
      describe in plain English when a pattern or an alert matches
  test --pattern P --history H [--type loss|rtt] [--complete-since-start]
      compare a pattern with the values that you enter for the previous minutes
  send-test [ALERT]
      send a test message to the recipients of ALERT, or of all alerts

The pattern of an alert contains one condition per minute, separated by commas:
  >10%  packet loss above 10 percent
  >100  median round-trip time above 100 milliseconds
  ==U   unknown round-trip time, because all pings were lost
  *N*   up to N minutes with any value
  ==S   start of the measurements

If a pattern contains a percent sign, Deriba compares it with the packet loss,
and otherwise with the median round-trip time. You can select one of these
quantities with --type. All subcommands print JSON with --json.`

const alertsListUsage = `usage: deriba alerts list [--config FILE] [--json]

List the alerts in the configuration file with the conditions that trigger them,
their recipients, and the targets that use them.

options:
  --config FILE  list the alerts of this configuration file
  --json         print the alerts as JSON`

const alertsExplainUsage = `usage: deriba alerts explain [--type loss|rtt] [--config FILE] [--json]
                             PATTERN|NAME

Before you use a PATTERN in your configuration file, run deriba alerts explain
to read in plain English when the pattern matches. If you have already defined
the alert, enter its NAME instead.

Deriba compares patterns that contain a percent sign with the packet loss, and
all others with the median round-trip time. Use --type if you want to select the
quantity yourself.

options:
  --type loss|rtt  packet loss or round-trip time
  --config FILE    configuration file that defines the alert
  --json           print the pattern and its explanation as JSON`

const alertsTestUsage = `usage: deriba alerts test --pattern P --history H [--type loss|rtt]
                          [--complete-since-start] [--json]

Test a pattern without waiting for a connection problem. Deriba compares the
pattern with the values that you enter for the previous minutes and prints
whether the alert would be active.

options:
  --pattern P             pattern of the alert, such as ">10%,>10%"
  --history H             one value per minute, oldest first, such as
                          "0,5,U,20". U is an unknown value.
  --type loss|rtt         packet loss or round-trip time
  --complete-since-start  treat the first value as the first minute of the
                          measurements. Patterns that begin with ==S require
                          this option.
  --json                  print the result as JSON`

const alertsSendTestUsage = `usage: deriba alerts send-test [--json] [ALERT]

Verify that your alerts reach you by sending a test message to the recipients of
ALERT, or to the recipients of all alerts. The recorder must be running, because
it sends the messages.

The recipients include those in the alertee settings of the targets. Desktop
notifications and e-mails are marked as tests. Alert programs receive their
usual arguments, and the environment variable DERIBA_ALERT_TEST has the value 1.
If a delivery fails, the exit status is 1.

options:
  --json  print the deliveries as JSON`

func alertsSubcommands() []command {
	return []command{
		{name: "list", usage: alertsListUsage, run: runAlertsList},
		{name: "explain", usage: alertsExplainUsage, run: runAlertsExplain},
		{name: "test", usage: alertsTestUsage, run: runAlertsTest},
		{name: "send-test", usage: alertsSendTestUsage, run: runAlertsSendTest},
	}
}

func runAlerts(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "alerts", alertsUsage, alertsSubcommands(), arguments)
}

type alertsListOptions struct {
	configurationPath string
	outputJSON        bool
}

func runAlertsList(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsListOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsListUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	if options.outputJSON {
		return printJSON(invocation, newAlertsListDocument(configuration))
	}
	if len(configuration.Alerts.Order) == 0 {
		fmt.Fprintf(invocation.stdout, "The configuration file %s does not define any alerts.\n", options.configurationPath)
		return exitSuccess
	}
	for _, alertName := range configuration.Alerts.Order {
		alert := configuration.Alerts.Definitions[alertName]
		printAlert(invocation, alertName, alert, targetsUsingAlert(configuration, alertName))
	}
	return exitSuccess
}

func parseAlertsListOptions(invocation *invocation, arguments []string) (alertsListOptions, *usageProblem) {
	flagSet := newFlagSet("alerts list")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return alertsListOptions{}, problem
	}
	options := alertsListOptions{
		configurationPath: *configurationPath,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

func targetsUsingAlert(configuration *config.Configuration, alertName string) []string {
	var targetIdentifiers []string
	for _, target := range configuration.MeasuredTargets() {
		for _, targetAlertName := range target.AlertNames {
			if targetAlertName == alertName {
				targetIdentifiers = append(targetIdentifiers, target.Identifier)
			}
		}
	}
	return targetIdentifiers
}

func printAlert(invocation *invocation, alertName string, alert *config.AlertDefinition, targetIdentifiers []string) {
	whenItNotifies := "every minute while the pattern matches (without edgetrigger)"
	if alert.EdgeTrigger {
		whenItNotifies = "when the pattern starts to match and when it stops matching (edgetrigger)"
	}
	fmt.Fprintf(invocation.stdout, "%s (%s): %s\n", alertName, alert.Type, alert.Pattern.Source)
	fmt.Fprintf(invocation.stdout, "  %s\n", alert.Pattern.Explain())
	if alert.Recipients == "" {
		fmt.Fprintln(invocation.stdout, "  recipients: only the recipients in the alertee settings of the targets")
	} else {
		fmt.Fprintf(invocation.stdout, "  recipients: %s\n", alert.Recipients)
	}
	fmt.Fprintf(invocation.stdout, "  notifications: %s\n", whenItNotifies)
	targets := "none (add the alert to the setting \"alerts\" of a target or a group)"
	if len(targetIdentifiers) > 0 {
		targets = strings.Join(targetIdentifiers, ", ")
	}
	fmt.Fprintf(invocation.stdout, "  targets: %s\n", targets)
}

type alertsExplainOptions struct {
	configurationPath  string
	patternType        string
	patternOrAlertName string
	outputJSON         bool
}

func runAlertsExplain(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsExplainOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsExplainUsage, problem)
	}
	alert, found, configurationErr := findConfiguredAlert(invocation, options.configurationPath, options.patternOrAlertName)
	if found && options.outputJSON {
		return printJSON(invocation, newAlertsExplainDocument(&alert.Name, alert.Pattern))
	}
	if found {
		fmt.Fprintf(invocation.stdout, "%s (%s): %s\n%s\n", alert.Name, alert.Type, alert.Pattern.Source, alert.Pattern.Explain())
		return exitSuccess
	}
	kind, inferredKindNote := patternKind(options.patternType, options.patternOrAlertName)
	pattern, err := alertpattern.Parse(kind, options.patternOrAlertName)
	if err != nil && options.patternType != "" {
		// An alert in the configuration has a type, so the user means a pattern.
		return printFailure(invocation, "%v", err)
	}
	if err != nil && configurationErr != nil {
		// The argument can be a wrong pattern or the name of an alert in this configuration.
		printConfigurationError(invocation, configurationErr)
		return printFailure(invocation, "%v", err)
	}
	if err != nil {
		return printFailure(invocation, "%q is neither the name of an alert in the configuration file nor a valid pattern: %v", options.patternOrAlertName, err)
	}
	if options.outputJSON {
		return printJSON(invocation, newAlertsExplainDocument(nil, pattern))
	}
	if inferredKindNote != "" {
		fmt.Fprintln(invocation.stdout, inferredKindNote)
	}
	fmt.Fprintln(invocation.stdout, pattern.Explain())
	return exitSuccess
}

func parseAlertsExplainOptions(invocation *invocation, arguments []string) (alertsExplainOptions, *usageProblem) {
	flagSet := newFlagSet("alerts explain")
	patternType := flagSet.String("type", "", "")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return alertsExplainOptions{}, problem
	}
	if len(positionals) != 1 {
		return alertsExplainOptions{}, newUsageProblem("alerts explain requires one PATTERN or the NAME of one alert")
	}
	options := alertsExplainOptions{
		configurationPath:  *configurationPath,
		patternType:        *patternType,
		patternOrAlertName: positionals[0],
		outputJSON:         *outputJSON,
	}
	return options, nil
}

// findConfiguredAlert returns an error if the configuration cannot be loaded. `deriba alerts explain` prints
// this error only if the argument is not a pattern, because it also accepts patterns without a configuration.
func findConfiguredAlert(invocation *invocation, configurationPath string, name string) (*config.AlertDefinition, bool, error) {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return nil, false, err
	}
	alert, found := configuration.Alerts.Definitions[name]
	return alert, found, nil
}

type alertsTestOptions struct {
	patternType        string
	patternSource      string
	historyText        string
	completeSinceStart bool
	outputJSON         bool
}

func runAlertsTest(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsTestOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsTestUsage, problem)
	}
	kind, inferredKindNote := patternKind(options.patternType, options.patternSource)
	pattern, err := alertpattern.Parse(kind, options.patternSource)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	// Parse the history after the pattern, so that an error in the pattern is reported first.
	historyValues, problem := parseHistory(options.historyText)
	if problem != nil {
		return printUsageProblem(invocation, alertsTestUsage, problem)
	}
	history := alertpattern.History{
		Values:             historyValues,
		CompleteSinceStart: options.completeSinceStart,
	}
	if options.outputJSON {
		return printJSON(invocation, newAlertsTestDocument(pattern, history))
	}
	if inferredKindNote != "" {
		fmt.Fprintln(invocation.stdout, inferredKindNote)
	}
	result := "The alert would not be active, because the pattern does not match these values."
	if pattern.Matches(history) {
		result = "The alert would be active, because the pattern matches these values."
	}
	fmt.Fprintf(invocation.stdout, "%s\nValues of the previous minutes, oldest first: %s\n%s\n", pattern.Explain(), options.historyText, result)
	return exitSuccess
}

func parseAlertsTestOptions(arguments []string) (alertsTestOptions, *usageProblem) {
	flagSet := newFlagSet("alerts test")
	patternType := flagSet.String("type", "", "")
	patternSource := flagSet.String("pattern", "", "")
	historyText := flagSet.String("history", "", "")
	completeSinceStart := flagSet.Bool("complete-since-start", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return alertsTestOptions{}, problem
	}
	if *patternSource == "" || *historyText == "" {
		return alertsTestOptions{}, newUsageProblem("alerts test requires both --pattern and --history")
	}
	options := alertsTestOptions{
		patternType:        *patternType,
		patternSource:      *patternSource,
		historyText:        *historyText,
		completeSinceStart: *completeSinceStart,
		outputJSON:         *outputJSON,
	}
	return options, nil
}

// parseHistory reads the values of --history. Each value is a number with an optional percent sign, or U for
// an unknown value, which becomes NaN.
func parseHistory(historyText string) ([]float64, *usageProblem) {
	var values []float64
	for field := range strings.SplitSeq(historyText, ",") {
		valueText := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(field), "%"))
		if strings.EqualFold(valueText, "U") {
			values = append(values, math.NaN())
			continue
		}
		value, err := strconv.ParseFloat(valueText, 64)
		if err != nil {
			return nil, newUsageProblem("history value %q is neither a number nor U", valueText)
		}
		values = append(values, value)
	}
	return values, nil
}

// patternKind returns the value of --type. If it is empty, the kind depends on whether the pattern contains a
// percent sign, and the second result is a note for the user about this choice.
func patternKind(patternType string, patternSource string) (alertpattern.Kind, string) {
	if patternType != "" {
		return alertpattern.Kind(patternType), ""
	}
	if strings.Contains(patternSource, "%") {
		return alertpattern.KindPacketLossPercent, "Deriba compares this pattern with the packet loss, because it contains a percent sign."
	}
	return alertpattern.KindMedianRoundTripTimeMilliseconds, "Deriba compares this pattern with the median round-trip time, because it does not contain a percent sign."
}

func runAlertsSendTest(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("alerts send-test")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsSendTestUsage, problem)
	}
	if len(positionals) > 1 {
		return printUsageProblem(invocation, alertsSendTestUsage, newUsageProblem("alerts send-test accepts at most one ALERT"))
	}
	alertName := ""
	if len(positionals) == 1 {
		alertName = positionals[0]
	}
	// The delivery can take many seconds. Print this note to standard error, so that standard output contains
	// only the results.
	if !*outputJSON {
		fmt.Fprintln(invocation.stderr, "The delivery of the test messages can take up to 60 seconds per recipient.")
	}
	answer, err := newDaemonClient(invocation.paths.DaemonSocket.Path).sendTestAlerts(alertName)
	var refusal *daemonRefusal
	if errors.As(err, &refusal) && refusal.errorMessage != "" {
		return printFailure(invocation, "the recorder did not send the test messages: %s", refusal.errorMessage)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if *outputJSON {
		return printTestDeliveriesDocument(invocation, answer)
	}
	if len(answer.Deliveries) == 0 && alertName != "" {
		fmt.Fprintf(invocation.stdout, "The recorder did not send a test message, because neither the alert %s nor its targets have a recipient. Enter a recipient in the setting \"to\" of this alert.\n", alertName)
		return exitSuccess
	}
	if len(answer.Deliveries) == 0 {
		fmt.Fprintln(invocation.stdout, "The recorder did not send a test message, because none of the targets uses an alert with a recipient. Run `deriba alerts list` to see the alerts, their recipients and their targets.")
		return exitSuccess
	}
	return printTestDeliveries(invocation, answer.Deliveries)
}

var testDeliveryColumns = []textfmt.Column{
	{Title: "alert"},
	{Title: "target"},
	{Title: "recipient"},
	{Title: "result"},
}

// printTestDeliveries returns exitFailure if a delivery failed.
func printTestDeliveries(invocation *invocation, deliveries []testDelivery) int {
	var rows [][]string
	var problems []string
	for _, delivery := range deliveries {
		result := fmt.Sprintf("delivered in %s s", strconv.FormatFloat(float64(delivery.DurationMilliseconds)/1000, 'f', 1, 64))
		if !delivery.Succeeded {
			result = "failed"
			message := "the recorder did not report a reason"
			if delivery.ErrorMessage != nil && *delivery.ErrorMessage != "" {
				message = *delivery.ErrorMessage
			}
			problems = append(problems, fmt.Sprintf("  %s: %s", delivery.Recipient, message))
		}
		rows = append(rows, []string{delivery.AlertName, delivery.TargetIdentifier, delivery.Recipient, result})
	}
	failedCount := len(problems)
	fmt.Fprintf(invocation.stdout, "The recorder delivered %d of %s.\n\n", len(deliveries)-failedCount, textfmt.Count(len(deliveries), "test message"))
	textfmt.Table(invocation.stdout, testDeliveryColumns, rows)
	if failedCount == 0 {
		fmt.Fprintf(invocation.stdout, "\nCheck whether %s.\n", describeDeliveryChecks(deliveries))
		return exitSuccess
	}
	fmt.Fprintf(invocation.stdout, "\nfailed deliveries:\n%s\n", strings.Join(problems, "\n"))
	return exitFailure
}

// describeDeliveryChecks returns what the user should check, such as "the notifications appeared and the
// e-mails arrived".
func describeDeliveryChecks(deliveries []testDelivery) string {
	checks := map[string]string{
		"desktop_notification": "the notifications appeared",
		"email":                "the e-mails arrived",
		"program":              "the alert programs ran as expected",
	}
	var sentences []string
	for _, kind := range []string{"desktop_notification", "email", "program"} {
		usesKind := slices.ContainsFunc(deliveries, func(delivery testDelivery) bool {
			return delivery.RecipientKind == kind
		})
		if usesKind {
			sentences = append(sentences, checks[kind])
		}
	}
	if len(sentences) == 0 {
		return "the test messages arrived"
	}
	return textfmt.JoinWithConjunction(sentences, "and")
}
