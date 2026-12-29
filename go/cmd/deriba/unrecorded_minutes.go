package main

// This file combines the history with the minutes that the recorder has not written yet. Only the diagnosis
// uses these minutes, because it describes the current state.

import (
	"errors"
	"os"
	"slices"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/history"
	"deriba/internal/minute"
	"deriba/internal/record"
	"deriba/internal/recorder"
)

// divideTime returns the end of the time that the history covers, and the unrecorded minutes after it.
func divideTime(startedAt time.Time, endedAt time.Time, unrecorded recorder.Unrecorded) (time.Time, []record.Minute) {
	minutes := slices.DeleteFunc(slices.Clone(unrecorded.Minutes), func(minute record.Minute) bool {
		return minute.StartedAt.Before(startedAt) || !minute.StartedAt.Before(endedAt)
	})
	if len(minutes) == 0 {
		return endedAt, nil
	}
	return minutes[0].StartedAt, minutes
}

// resultsInMinute returns empty statistics if the target was not measured in this minute.
func resultsInMinute(targetIdentifier string, minute record.Minute) history.Row {
	for _, target := range minute.Targets {
		if target.TargetIdentifier == targetIdentifier {
			return history.Row{StartedAt: minute.StartedAt, Address: target.Address, Statistics: target.Statistics}
		}
	}
	return history.Row{StartedAt: minute.StartedAt, Statistics: record.NewStatistics(nil)}
}

// summarizeWindow returns empty statistics if the target has never been measured.
func summarizeWindow(
	store *history.Store, targetIdentifier string, window timeWindow, unrecorded recorder.Unrecorded, now time.Time,
) (record.Statistics, error) {
	endOfHistory, minutes := divideTime(window.start, window.end, unrecorded)
	summary, err := store.SummarizeTarget(targetIdentifier, window.start, endOfHistory, now)
	if errors.Is(err, os.ErrNotExist) {
		summary.Statistics = record.NewStatistics(nil)
	} else if err != nil {
		return record.Statistics{}, err
	}
	rows := []history.Row{summary.Row}
	for _, minute := range minutes {
		rows = append(rows, resultsInMinute(targetIdentifier, minute))
	}
	return history.Combine(rows...).Statistics, nil
}

// readTarget adds the rows and hours to the target. It returns os.ErrNotExist if the target has never been
// measured.
func (reader *rowReader) readTarget(target *analysis.Target) error {
	endOfHistory, minutes := divideTime(reader.startedAt, reader.endedAt, reader.unrecorded)
	err := reader.readHistory(target, endOfHistory)
	var latest []analysis.Row
	for _, unwritten := range minutes {
		// The last minute is incomplete and ends at the latest observation.
		length := min(minute.Length(), reader.unrecorded.KnownUntil.Sub(unwritten.StartedAt))
		if length > 0 {
			latest = append(latest, analyzedRows([]history.Row{resultsInMinute(target.TargetIdentifier, unwritten)}, length)...)
		}
	}
	isNew := errors.Is(err, os.ErrNotExist) && len(latest) > 0
	if err != nil && !isNew {
		return err
	}
	target.Rows = append(target.Rows, latest...)
	return nil
}
