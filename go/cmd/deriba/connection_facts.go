package main

// This file reads the facts that the package analysis needs for `deriba diagnose` and `deriba outages`: the
// minutes and hours of the targets, the periods without responses, the link and the events.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/config"
	"deriba/internal/history"
	"deriba/internal/minute"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/recorder"
)

// readFacts returns the facts about the connection in a window. It reads neither the statistics of the
// targets nor the unrecorded measurements, because only `deriba diagnose` needs them.
func readFacts(invocation *invocation, configuration *config.Configuration, window timeWindow, unrecorded recorder.Unrecorded) (analysis.Facts, error) {
	now := time.Now()
	reader := newRowReader(configuration, window, unrecorded, now)
	records, err := pinglog.ReadSilences(configuration.General.DataDirectory, reader.startedAt)
	if err != nil {
		return analysis.Facts{}, fmt.Errorf("cannot read the times at which the targets did not respond: %w", err)
	}
	usual, err := pinglog.ReadCircumstances(configuration.General.DataDirectory, reader.startedAt.Add(-analysis.UsualWindow))
	if err != nil {
		return analysis.Facts{}, fmt.Errorf("cannot read the network changes of the computer: %w", err)
	}
	records.Networks = usual.Networks
	reader.targetLists = usual.TargetLists
	ways := newMeasurementWays(configuration, usual)
	records.Add(unrecorded.Records...)
	facts := analysis.Facts{
		Window:  analysis.Window{Start: window.start, End: window.end},
		Now:     now,
		Records: records,
		Marks:   readTimeline(invocation, window.start.Unix(), window.end.Unix()),
	}
	for _, target := range configuration.MeasuredTargets() {
		analyzed := newAnalyzedTarget(configuration, target, ways.comparablePart(target.Identifier, window))
		err := explainMissingHistory(target.Identifier, reader.readTarget(&analyzed))
		if err != nil {
			analyzed.Problem = err.Error()
		}
		facts.Targets = append(facts.Targets, analyzed)
	}
	for _, target := range removedTargets(configuration, records.TargetLists) {
		err := reader.readTarget(&target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			target.Problem = err.Error()
		}
		facts.Targets = append(facts.Targets, target)
	}
	facts.LinkRows = reader.readLink()
	facts.MinutesStartedAt = reader.minutesStartedAt
	return facts, nil
}

// newAnalyzedTarget returns a target without its measurements. The host and the probe are those at the end of
// the window.
func newAnalyzedTarget(configuration *config.Configuration, target *config.TargetSection, part comparablePart) analysis.Target {
	measured := part.measuredTarget(target)
	return analysis.Target{
		TargetIdentifier: target.Identifier,
		ProbeName:        measured.ProbeName,
		Host:             measured.Host,
		IPVersion:        part.ipVersion(configuration, target),
		MeasuresHops:     probeTypeMeasuresHops(part.probeType(configuration, target)),
		IntervalSeconds:  measured.Pace.Interval.Seconds(),
		Statistics:       record.NewStatistics(nil),
	}
}

// removedTargets returns the targets that the recorder measured according to these lists but that are no
// longer in the configuration. Their ProbeName is the type of the probe, because the lists do not contain its
// name.
func removedTargets(configuration *config.Configuration, targetLists []*pinglog.TargetsRecord) []analysis.Target {
	isListed := map[string]bool{}
	for _, target := range configuration.MeasuredTargets() {
		isListed[target.Identifier] = true
	}
	var removed []analysis.Target
	for _, list := range targetLists {
		for _, document := range list.Targets {
			if isListed[document.TargetIdentifier] {
				continue
			}
			isListed[document.TargetIdentifier] = true
			target := analysis.Target{
				TargetIdentifier: document.TargetIdentifier,
				ProbeName:        document.ProbeType,
				Host:             document.Host,
				IntervalSeconds:  document.IntervalSeconds,
				IsRemoved:        true,
			}
			if document.IPVersion != nil {
				target.IPVersion = *document.IPVersion
			}
			removed = append(removed, target)
		}
	}
	return removed
}

type rowReader struct {
	store  *history.Store
	now    time.Time
	window timeWindow
	// targetLists contains the lists of measured targets since the start of the usual window (see
	// analysis.UsualWindow).
	targetLists []*pinglog.TargetsRecord
	// startedAt and endedAt are full hours that limit the rows. The package analysis also needs the hour before the
	// window.
	startedAt time.Time
	endedAt   time.Time
	// minutesStartedAt is the time from which minutes are stored. The earlier rows are hours.
	minutesStartedAt time.Time
	// unrecorded contains the minutes after those of the history.
	unrecorded recorder.Unrecorded
}

func newRowReader(configuration *config.Configuration, window timeWindow, unrecorded recorder.Unrecorded, now time.Time) *rowReader {
	startedAt := window.start.Add(-minute.HourLength()).Truncate(minute.HourLength())
	return &rowReader{
		store:            openHistory(configuration),
		now:              now,
		window:           window,
		startedAt:        startedAt,
		endedAt:          window.end.Add(minute.HourLength()).Truncate(minute.HourLength()),
		minutesStartedAt: startedAt,
		unrecorded:       unrecorded,
	}
}

// readHistory adds the rows and the hours of the history to a target. The rows end at endedAt. The error
// matches os.ErrNotExist if the history does not contain the target.
func (reader *rowReader) readHistory(target *analysis.Target, endedAt time.Time) error {
	rows, err := reader.store.ReadShortestRows(target.TargetIdentifier, reader.startedAt, endedAt, reader.now)
	if err != nil {
		return err
	}
	usualWindow := history.Window{
		StartedAt: reader.startedAt.Add(-analysis.UsualWindow),
		EndedAt:   reader.endedAt,
		RowLength: minute.HourLength(),
	}
	hours, err := reader.store.ReadTarget(target.TargetIdentifier, usualWindow, reader.now)
	if err != nil {
		return err
	}
	reader.minutesStartedAt = rows.MinutesStartedAt
	target.Rows = append(analyzedRows(rows.Hours, minute.HourLength()), analyzedRows(rows.Minutes, minute.Length())...)
	comparableHours := slices.DeleteFunc(hours.Rows, func(hour history.Row) bool {
		return hour.StartedAt.Before(reader.measurementStartedAt(target.TargetIdentifier))
	})
	target.Hours = analyzedRows(comparableHours, hours.RowLength)
	return nil
}

// measurementStartedAt returns the time since which the target had the host and the measurement method that
// it had at the end of the window. It is zero if neither of them changed in the usual window.
func (reader *rowReader) measurementStartedAt(targetIdentifier string) time.Time {
	measurement, _ := pinglog.MeasurementBefore(reader.targetLists, targetIdentifier, reader.window.end)
	return measurement.StartedAt
}

// analyzedRows omits rows without pings.
func analyzedRows(rows []history.Row, length time.Duration) []analysis.Row {
	analyzed := make([]analysis.Row, 0, len(rows))
	for _, row := range rows {
		if row.Sent+row.NotSent == 0 {
			continue
		}
		analyzed = append(analyzed, analysis.Row{
			Row: outage.Row{
				Period:             periodOfRow(row.StartedAt, length),
				Pings:              float64(row.Sent + row.NotSent),
				LostPings:          float64(row.Lost + row.NotSent),
				MeasuredSeconds:    row.MeasuredSeconds,
				LossPercent:        row.LossPercent,
				Reason:             row.Reason,
				MedianMilliseconds: row.MedianMilliseconds,
			},
			Address: row.Address,
		})
	}
	return analyzed
}

func periodOfRow(startedAt time.Time, length time.Duration) outage.Period {
	return outage.Period{
		StartUnixSeconds: pinglog.UnixSeconds(startedAt),
		EndUnixSeconds:   pinglog.UnixSeconds(startedAt.Add(length)),
	}
}

// readLink returns the rows of the link and its hours in the usual window before them. If the file is missing
// or cannot be read, it returns nil, because the link only helps to explain a problem. `deriba link` prints
// the reason.
func (reader *rowReader) readLink() []analysis.LinkRow {
	windows := []history.Window{
		{StartedAt: reader.startedAt.Add(-analysis.UsualWindow), EndedAt: reader.minutesStartedAt, RowLength: minute.HourLength()},
		{StartedAt: reader.minutesStartedAt, EndedAt: reader.endedAt, RowLength: minute.Length()},
	}
	var rows []analysis.LinkRow
	for _, window := range windows {
		series, err := reader.store.ReadLink(window, reader.now)
		if err != nil {
			return nil
		}
		for _, row := range series.Rows {
			rows = append(rows, analysis.LinkRow{
				Period:                periodOfRow(row.StartedAt, series.RowLength),
				KnownMinutes:          row.KnownMinutes(),
				ReceivedBitsPerSecond: row.ReceivedBitsPerSecond,
				SentBitsPerSecond:     row.SentBitsPerSecond,
				SignalDBm:             row.SignalDBm,
				NoiseDBm:              row.NoiseDBm,
				TunnelShare:           row.TunnelShare,
			})
		}
	}
	return rows
}
