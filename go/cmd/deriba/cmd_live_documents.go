package main

// This file contains the lines of `deriba live --json`. The table of `deriba live` displays the same
// documents.

import (
	"deriba/internal/jsonvalue"
	"deriba/internal/live"
	"deriba/internal/pinglog"
)

type liveLineKind string

const (
	liveLineStart  liveLineKind = "start"
	liveLineUpdate liveLineKind = "update"
	liveLineEvent  liveLineKind = "event"
	liveLineEnd    liveLineKind = "end"
)

// liveStartLine is the first line. It describes what the command measures.
type liveStartLine struct {
	Kind               liveLineKind            `json:"kind"`
	StartedUnixSeconds float64                 `json:"started_unix_seconds"`
	Notes              []string                `json:"notes"`
	Targets            []liveTargetDescription `json:"targets"`
}

type liveTargetDescription struct {
	TargetIdentifier string  `json:"target_identifier"`
	Host             string  `json:"host"`
	ProbeType        string  `json:"probe_type"`
	IntervalSeconds  float64 `json:"interval_seconds"`
	// ResolutionSeconds is the duration that each row of the host covers.
	ResolutionSeconds float64 `json:"resolution_seconds"`
	// RouteResolutionSeconds is the duration that each row of a router covers. It is nil if the routers are not
	// measured.
	RouteResolutionSeconds *float64 `json:"route_resolution_seconds"`
}

// liveUpdateLine contains the current state of the measurement. The last line has the same fields and the
// kind liveLineEnd.
type liveUpdateLine struct {
	Kind        liveLineKind         `json:"kind"`
	UnixSeconds float64              `json:"unix_seconds"`
	Targets     []liveTargetDocument `json:"targets"`
}

type liveTargetDocument struct {
	TargetIdentifier string `json:"target_identifier"`
	// Address is nil while the address of the host is unknown.
	Address *string `json:"address"`
	// Message explains why the latest ping failed. It is nil after a response and after a ping that was lost
	// without an error.
	Message *string `json:"message"`
	// Rows contains the rows that were completed since the previous line.
	Rows    []rowDocument       `json:"rows"`
	Summary liveSummaryDocument `json:"summary"`
	Hops    []liveHopDocument   `json:"hops"`
}

// liveHopDocument contains the results of one router on the route to a host.
type liveHopDocument struct {
	HopNumber int `json:"hop_number"`
	// Address is nil if the router has not responded yet.
	Address *string             `json:"address"`
	Rows    []rowDocument       `json:"rows"`
	Summary liveSummaryDocument `json:"summary"`
}

// liveSummaryDocument contains the values of live.Summary. Unknown numbers are nil.
type liveSummaryDocument struct {
	Sent                int      `json:"sent"`
	Lost                int      `json:"lost"`
	NotSent             int      `json:"not_sent"`
	Waiting             int      `json:"waiting"`
	LossPercent         *float64 `json:"loss_percent"`
	LastMilliseconds    *float64 `json:"last_milliseconds"`
	MedianMilliseconds  *float64 `json:"median_milliseconds"`
	FastestMilliseconds *float64 `json:"fastest_milliseconds"`
	SlowestMilliseconds *float64 `json:"slowest_milliseconds"`
	JitterMilliseconds  *float64 `json:"jitter_milliseconds"`
}

// The event log of the daemon uses the same names for computer_woke and network_changed.
type liveEventKind string

const (
	liveEventComputerWoke   liveEventKind = "computer_woke"
	liveEventRetroContinued liveEventKind = "retro_continued"
	liveEventClockSetBack   liveEventKind = "clock_set_back"
	liveEventNetworkChanged liveEventKind = "network_changed"
)

// liveEventLine is an event that interrupted the pings.
type liveEventLine struct {
	Kind        liveLineKind `json:"kind"`
	UnixSeconds float64      `json:"unix_seconds"`
	// StartUnixSeconds is the start of the interruption. It is equal to UnixSeconds for an event without a
	// duration.
	StartUnixSeconds float64       `json:"start_unix_seconds"`
	EventKind        liveEventKind `json:"event_kind"`
	Message          string        `json:"message"`
}

type liveJSONOutput struct {
	invocation *invocation
}

func (output liveJSONOutput) start(line liveStartLine) {
	printJSONLine(output.invocation, line)
}

func (output liveJSONOutput) update(events []liveEventLine, line liveUpdateLine) {
	for _, event := range events {
		printJSONLine(output.invocation, event)
	}
	printJSONLine(output.invocation, line)
}

func (output liveJSONOutput) end(line liveUpdateLine) {
	printJSONLine(output.invocation, line)
}

func newLiveStartLine(plan livePlan) liveStartLine {
	line := liveStartLine{
		Kind:               liveLineStart,
		StartedUnixSeconds: pinglog.UnixSeconds(plan.startedAt),
		Notes:              append([]string{}, plan.notes...),
		Targets:            []liveTargetDescription{},
	}
	for _, target := range plan.targets {
		line.Targets = append(line.Targets, target.describe())
	}
	return line
}

func (target liveTargetPlan) describe() liveTargetDescription {
	description := liveTargetDescription{
		TargetIdentifier:  target.identifier,
		Host:              target.host,
		ProbeType:         target.probeType,
		IntervalSeconds:   target.interval.Seconds(),
		ResolutionSeconds: live.RowLength(target.interval).Seconds(),
	}
	if target.routeInterval > 0 {
		routeResolutionSeconds := live.RowLength(target.routeInterval).Seconds()
		description.RouteResolutionSeconds = &routeResolutionSeconds
	}
	return description
}

// If all pings of a row were discarded, its values are null.
func newLiveRows(rows []live.Row) []rowDocument {
	documents := []rowDocument{}
	for _, row := range rows {
		documents = append(documents, newRowDocument(row.Row, row.Length))
	}
	return documents
}

func newLiveSummary(summary live.Summary) liveSummaryDocument {
	return liveSummaryDocument{
		Sent:                summary.Sent,
		Lost:                summary.Lost,
		NotSent:             summary.NotSent,
		Waiting:             summary.Waiting,
		LossPercent:         jsonvalue.RoundedOrNull(summary.LossPercent()),
		LastMilliseconds:    jsonvalue.RoundedOrNull(summary.LastMilliseconds),
		MedianMilliseconds:  jsonvalue.RoundedOrNull(summary.MedianMilliseconds),
		FastestMilliseconds: jsonvalue.RoundedOrNull(summary.FastestMilliseconds),
		SlowestMilliseconds: jsonvalue.RoundedOrNull(summary.SlowestMilliseconds),
		JitterMilliseconds:  jsonvalue.RoundedOrNull(summary.JitterMilliseconds),
	}
}
