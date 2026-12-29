package main

// This file contains the text output of `deriba load`.

import (
	"fmt"
	"slices"
	"strconv"

	"deriba/internal/jsonvalue"
	"deriba/internal/linkload"
	"deriba/internal/textfmt"
)

// loadFindings describes the effect of the traffic for each target and direction in which it affected the
// measurements. The result is never nil, so that the JSON value is [] instead of null.
func loadFindings(lines []loadLine) []string {
	findings := []string{}
	for _, line := range lines {
		for _, busy := range []struct {
			effect   linkload.Effect
			state    loadStateDocument
			activity string
		}{
			{line.SendingEffect, line.Sending, "sent data"},
			{line.ReceivingEffect, line.Receiving, "received data"},
		} {
			finding := describeLoadEffect(line.TargetIdentifier, busy.effect, line.Idle, busy.state, busy.activity)
			if finding != "" {
				findings = append(findings, finding)
			}
		}
	}
	return findings
}

// describeLoadEffect returns an empty string if the traffic did not affect the target.
func describeLoadEffect(targetIdentifier string, effect linkload.Effect, idle loadStateDocument, busy loadStateDocument, activity string) string {
	medians := fmt.Sprintf("from %s ms to %s ms", millisecondsOrDash(idle.MedianMilliseconds), millisecondsOrDash(busy.MedianMilliseconds))
	losses := fmt.Sprintf("from %s to %s",
		textfmt.PercentInWords(jsonvalue.NaNWhenNull(idle.LossPercent)), textfmt.PercentInWords(jsonvalue.NaNWhenNull(busy.LossPercent)))
	switch effect {
	case linkload.EffectSlower:
		return fmt.Sprintf("%s responded more slowly while the computer %s. Compared with the idle minutes, the median round-trip time increased %s.",
			targetIdentifier, activity, medians)
	case linkload.EffectMoreLoss:
		return fmt.Sprintf("%s lost more pings while the computer %s. Compared with the idle minutes, the packet loss increased %s.",
			targetIdentifier, activity, losses)
	case linkload.EffectSlowerAndMoreLoss:
		return fmt.Sprintf("%s responded more slowly and lost more pings while the computer %s. "+
			"Compared with the idle minutes, the median round-trip time increased %s and the packet loss %s.", targetIdentifier, activity, medians, losses)
	}
	return ""
}

var loadColumns = []textfmt.Column{
	{Title: "target"},
	{Title: "traffic"},
	{Title: "minutes", AlignRight: true},
	{Title: "median ms", AlignRight: true},
	{Title: "loss %", AlignRight: true},
}

// printLoadComparison prints the table, the findings, and the reasons why minutes or targets are missing.
func printLoadComparison(invocation *invocation, options loadOptions, document loadDocument) {
	if len(document.Targets) == 0 {
		printWrapped(invocation, missingTargetsAdvice)
		return
	}
	var rows [][]string
	for _, line := range document.Targets {
		if line.allMinutes() > 0 {
			rows = append(rows,
				loadRow(line.TargetIdentifier, "idle", line.Idle),
				loadRow("", "receiving", line.Receiving),
				loadRow("", "sending", line.Sending))
		}
	}
	introduction := describeWindow(options.window) + "."
	if len(rows) > 0 {
		introduction += fmt.Sprintf(" In the idle minutes, the computer received and sent less than %s.", textfmt.BitRate(options.busyBitsPerSecond))
	}
	printWrapped(invocation, introduction)
	if len(rows) > 0 {
		fmt.Fprintln(invocation.stdout)
		textfmt.Table(invocation.stdout, loadColumns, rows)
	}
	if conclusions := loadConclusions(document); len(conclusions) > 0 {
		fmt.Fprintln(invocation.stdout)
		for _, sentence := range conclusions {
			printWrapped(invocation, sentence)
		}
	}
	var parts []comparablePart
	for _, line := range document.Targets {
		parts = append(parts, line.part)
	}
	printOtherMeasurements(invocation, parts)
	var problems []string
	var neverMeasured []string
	for _, line := range document.Targets {
		switch {
		case line.isNeverMeasured:
			neverMeasured = append(neverMeasured, line.TargetIdentifier)
		case line.Problem != "":
			problems = append(problems, line.TargetIdentifier+": "+line.Problem+".")
		}
	}
	if len(neverMeasured) > 0 {
		problems = append(problems, describeNeverMeasured(invocation, neverMeasured))
	}
	for _, problem := range problems {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, problem)
	}
}

func loadRow(targetIdentifier string, stateName string, state loadStateDocument) []string {
	return []string{
		targetIdentifier,
		stateName,
		strconv.Itoa(state.Minutes),
		millisecondsOrDash(state.MedianMilliseconds),
		percentOrDash(state.LossPercent),
	}
}

// loadConclusions returns the sentences below the table, which contain either the findings or the reason why
// there is no comparison. The result is empty if none of the targets has ever been measured, because
// describeNeverMeasured explains this case.
func loadConclusions(document loadDocument) []string {
	allMinutes := 0
	minutesWithLink := 0
	minutesWithoutLink := 0
	mostIdleMinutes := 0
	isCompared := false
	for _, line := range document.Targets {
		allMinutes += line.allMinutes()
		minutesWithLink += line.minutesWithLink()
		minutesWithoutLink = max(minutesWithoutLink, line.MinutesWithoutLink)
		mostIdleMinutes = max(mostIdleMinutes, line.Idle.Minutes)
		if line.ReceivingEffect != linkload.EffectUnknown || line.SendingEffect != linkload.EffectUnknown {
			isCompared = true
		}
	}
	targets := "these targets"
	if len(document.Targets) == 1 {
		targets = "this target"
	}
	var sentences []string
	switch {
	case !slices.ContainsFunc(document.Targets, func(line loadLine) bool { return !line.isNeverMeasured }):
		return nil
	case allMinutes == 0:
		return []string{"Deriba did not measure " + targets + " during this time window."}
	case minutesWithLink == 0:
		return []string{"Deriba cannot compare the minutes, because the recorder did not store the traffic of the computer during this time window."}
	case len(document.Findings) > 0:
		sentences = append(sentences, document.Findings...)
	case isCompared:
		sentences = append(sentences, "The traffic of this computer did not noticeably increase the round-trip times or the packet loss of "+targets+".")
	case mostIdleMinutes < linkload.MinimumMinutes:
		sentences = append(sentences, fmt.Sprintf("Deriba cannot compare the minutes, because the time window contains fewer than %d idle minutes. "+
			"Select a higher rate with --busy-above, which increases the number of idle minutes.", linkload.MinimumMinutes))
	default:
		sentences = append(sentences, fmt.Sprintf("Deriba cannot compare the minutes, because the time window contains fewer than %[1]d receiving and fewer than %[1]d sending minutes. "+
			"Select a longer time window, or run `deriba load --measure` to test the connection now (only on a Mac).",
			linkload.MinimumMinutes))
	}
	if minutesWithoutLink > 0 {
		sentences = append(sentences, fmt.Sprintf("Deriba omits %s for which the recorder did not store the traffic of the computer.",
			textfmt.Count(minutesWithoutLink, "minute")))
	}
	return sentences
}
