package main

// This file contains the functions with which the commands find a target and open its measurements. It also
// contains the messages for targets without measurements.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/history"
	"deriba/internal/minute"
	"deriba/internal/textfmt"
)

func openHistory(configuration *config.Configuration) *history.Store {
	return history.NewStore(configuration.General.DataDirectory, nil)
}

// inRows returns the window for the package history. Its rows are long enough to divide the window into about
// rowCount rows.
func (window timeWindow) inRows(rowCount int) history.Window {
	return history.Window{
		StartedAt: window.start,
		EndedAt:   window.end,
		RowLength: window.end.Sub(window.start) / time.Duration(rowCount),
	}
}

func explainWindowWithoutRows(rowLength time.Duration, windowEnd time.Time, now time.Time) error {
	row := textfmt.Duration(int64(rowLength / time.Second))
	if now.Sub(windowEnd) < minute.LongestDelay {
		return fmt.Errorf("this time window does not contain a complete period of %s yet, "+
			"because the recorder finishes the results of a period up to three minutes after its end. "+
			"Use a longer time window, such as `--last 10m`", row)
	}
	return fmt.Errorf("this time window is too short, because the stored results cover periods of %s. Select a time window of at least %s",
		row, textfmt.Duration(int64(2*rowLength/time.Second)))
}

// explainMissingRows returns the error for a series without rows. The window ends before the first
// measurement, or it is too short.
func explainMissingRows(measured measuredSeries, now time.Time) error {
	rowLength := measured.series.RowLength
	dataStartedAt := measured.series.DataStartedAt
	windowEnd := measured.part.window.end
	switch {
	case !measured.part.changedAt.IsZero():
		return measured.part.withoutRows(rowLength)
	case !windowEnd.After(dataStartedAt):
		return fmt.Errorf("the first stored measurement of %s took place at %s, after the end of this time window. Select a later time window",
			measured.name(), localClock(dataStartedAt.Unix()))
	}
	return explainWindowWithoutRows(rowLength, windowEnd, now)
}

// explainMissingHistory translates the errors of the package history. If the target does not have a file in
// the history, the result is a *noMeasurementsYet.
func explainMissingHistory(targetIdentifier string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &noMeasurementsYet{targetIdentifier: targetIdentifier}
	case errors.Is(err, history.ErrOnlyHoursKept):
		return errOnlyHoursKept
	}
	return err
}

// errOnlyHoursKept replaces history.ErrOnlyHoursKept with advice for the user. The history no longer contains
// the minutes of this time window.
var errOnlyHoursKept = errors.New("this time window is too short, because only the statistics per hour are still stored for this period. " +
	"Select a time window of at least 2 hours")

// noMeasurementsYet is the error for a target that has never been measured, for example because it is new.
type noMeasurementsYet struct {
	targetIdentifier string
}

func (problem *noMeasurementsYet) Error() string {
	return problem.targetIdentifier + " has not been measured yet"
}

// missingTargetsAdvice is printed by the commands that summarize all targets.
const missingTargetsAdvice = "The configuration file does not contain any targets, which are the servers and routers that Deriba measures. " +
	"Add a target by setting `host` in a section below *** Targets ***."

// printSeriesFailure prints why the series of a target could not be read, and returns exitFailure. For a
// target that has never been measured, it adds the result of measuringAdvice.
func printSeriesFailure(invocation *invocation, err error) int {
	var notMeasuredYet *noMeasurementsYet
	if errors.As(err, &notMeasuredYet) {
		advice := measuringAdvice(invocation, []string{notMeasuredYet.targetIdentifier})
		return printFailure(invocation, "%v. %s", err, advice)
	}
	return printFailure(invocation, "%v", err)
}

// describeNeverMeasured returns the sentences about targets that have never been measured.
func describeNeverMeasured(invocation *invocation, targetIdentifiers []string) string {
	return "Results for " + textfmt.JoinWithConjunction(targetIdentifiers, "and") + " are not available yet. " +
		measuringAdvice(invocation, targetIdentifiers) + "."
}

// measuringAdvice returns advice about targets that have never been measured, without a final period. It
// depends on whether the daemon is running and whether the daemon already measures these targets.
func measuringAdvice(invocation *invocation, targetIdentifiers []string) string {
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	status, err := client.status()
	if errors.Is(err, fs.ErrPermission) {
		return "The recorder, which runs for all users of this Mac, provides the first results of new targets within three minutes"
	}
	if err != nil {
		return "Run `deriba start` to start the recorder, which measures your connection in the background"
	}
	var measuredByDaemon []string
	var notMeasuredByDaemon []string
	for _, targetIdentifier := range targetIdentifiers {
		isMeasured := slices.ContainsFunc(status.Targets, func(target daemonTargetStatus) bool {
			return target.TargetIdentifier == targetIdentifier
		})
		if isMeasured {
			measuredByDaemon = append(measuredByDaemon, targetIdentifier)
		} else {
			notMeasuredByDaemon = append(notMeasuredByDaemon, targetIdentifier)
		}
	}
	var sentences []string
	if len(measuredByDaemon) > 0 {
		sentences = append(sentences, fmt.Sprintf("The recorder is already measuring %s and will provide the first results within three minutes",
			referToTargets(measuredByDaemon, targetIdentifiers, "and")))
	}
	if len(notMeasuredByDaemon) > 0 {
		sentences = append(sentences, fmt.Sprintf("The recorder does not measure %s yet. "+
			"Run `deriba reload` to load the changed configuration", referToTargets(notMeasuredByDaemon, targetIdentifiers, "or")))
	}
	return strings.Join(sentences, ". ")
}

// referToTargets returns "this target" or "these targets" if targets contains all of allTargets, and the
// identifiers otherwise.
func referToTargets(targets []string, allTargets []string, conjunction string) string {
	if len(targets) < len(allTargets) {
		return textfmt.JoinWithConjunction(targets, conjunction)
	}
	if len(targets) == 1 {
		return "this target"
	}
	return "these targets"
}

// openTarget loads the configuration and finds the target for query. If either step fails, it prints the
// reason and returns the exit status for the command. Otherwise, the status is exitSuccess.
func openTarget(invocation *invocation, configurationPath string, query string) (*config.Configuration, *config.TargetSection, int) {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return nil, nil, printConfigurationError(invocation, err)
	}
	target, err := configuration.FindTarget(query)
	if err != nil {
		return nil, nil, printFailure(invocation, "%v", err)
	}
	return configuration, target, exitSuccess
}

// checkTargetIsMeasured returns an error for a group of targets, which does not have measurements.
func checkTargetIsMeasured(target *config.TargetSection) error {
	if !target.IsMeasured() {
		return fmt.Errorf("%s is a group of targets and does not have measurements of its own. Select a target in this group instead", target.Identifier)
	}
	return nil
}
