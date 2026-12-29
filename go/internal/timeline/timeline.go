// Package timeline converts the event log of the daemon into marks for a time axis. A mark is a moment or a
// period that the measurements do not explain, such as a sleep of the computer, a stop of the daemon or a
// change of the network. The charts draw the marks and the outage log lists them, so that a sleep does not
// appear to be an outage.
package timeline

import (
	"cmp"
	"slices"
	"strings"
)

type Kind string

// Asleep, DaemonNotRunning, LoadTest and Repair are periods. The other kinds are moments.
const (
	// Asleep is derived from a computer_woke event.
	Asleep Kind = "asleep"
	// DaemonNotRunning is the period between a daemon_stopped event and the next daemon_started event.
	DaemonNotRunning Kind = "daemon_not_running"
	// DaemonStarted is the start of a daemon whose previous stop is not in the log, for example after a power
	// failure.
	DaemonStarted Kind = "daemon_started"
	// The following kinds equal the names of their events.
	NetworkChanged     Kind = "network_changed"
	VPNConnected       Kind = "vpn_connected"
	VPNDisconnected    Kind = "vpn_disconnected"
	WiFiRoamed         Kind = "wifi_roamed"
	WiFiChannelChanged Kind = "wifi_channel_changed"
	LoadTest           Kind = "load_test"
	Repair             Kind = "repair"
	Note               Kind = "note"
)

func (kind Kind) IsPeriod() bool {
	switch kind {
	case Asleep, DaemonNotRunning, LoadTest, Repair:
		return true
	}
	return false
}

// IsPause returns true for periods in which the daemon did not measure.
func (kind Kind) IsPause() bool {
	return kind == Asleep || kind == DaemonNotRunning
}

// Mark is a moment or a period. For a moment, EndUnixSeconds equals StartUnixSeconds.
type Mark struct {
	// Description is one line, either the text of a note or a description of the event.
	Description      string `json:"description"`
	EndUnixSeconds   int64  `json:"end_unix_seconds"`
	Kind             Kind   `json:"kind"`
	StartUnixSeconds int64  `json:"start_unix_seconds"`
}

// Overlaps returns true if the mark and the window have a moment in common, including both ends of the
// window.
func (mark Mark) Overlaps(startUnixSeconds int64, endUnixSeconds int64) bool {
	return mark.StartUnixSeconds <= endUnixSeconds && mark.EndUnixSeconds >= startUnixSeconds
}

// Marks returns the marks sorted by their start. events are the decoded lines of the event log in their
// original order. nowUnixSeconds is the end of the period of a daemon that has not started again.
func Marks(events []map[string]any, nowUnixSeconds int64) []Mark {
	var marks []Mark
	// daemonStoppedAt is the time of the latest daemon_stopped event. It is valid only while daemonIsStopped is
	// true.
	daemonStoppedAt := int64(0)
	daemonIsStopped := false
	for _, event := range events {
		occurredAtUnixSeconds, hasTime := numberOf(event, "occurred_at_unix_seconds")
		if !hasTime {
			continue
		}
		occurredAt := int64(occurredAtUnixSeconds)
		eventKind := textOf(event, "event_kind")
		switch eventKind {
		case "daemon_stopped":
			daemonStoppedAt = occurredAt
			daemonIsStopped = true
		case "daemon_started":
			marks = append(marks, daemonStartMark(event, occurredAt, daemonStoppedAt, daemonIsStopped))
			daemonIsStopped = false
		case "computer_woke":
			marks = append(marks, sleepMark(event, occurredAt))
		case "load_test":
			marks = append(marks, periodMark(LoadTest, event, occurredAt))
		case "repair":
			marks = append(marks, periodMark(Repair, event, occurredAt))
		case "network_changed", "vpn_connected", "vpn_disconnected", "wifi_roamed", "wifi_channel_changed", "note":
			// These events have the same names as their kinds.
			marks = append(marks, momentMark(Kind(eventKind), event, occurredAt))
		}
	}
	if daemonIsStopped && nowUnixSeconds >= daemonStoppedAt {
		stillStopped := Mark{
			Description:      "The recorder stopped and has not started again.",
			EndUnixSeconds:   nowUnixSeconds,
			Kind:             DaemonNotRunning,
			StartUnixSeconds: daemonStoppedAt,
		}
		marks = append(marks, stillStopped)
	}
	slices.SortStableFunc(marks, func(mark Mark, otherMark Mark) int {
		return cmp.Compare(mark.StartUnixSeconds, otherMark.StartUnixSeconds)
	})
	return marks
}

func Overlapping(marks []Mark, startUnixSeconds int64, endUnixSeconds int64) []Mark {
	var overlapping []Mark
	for _, mark := range marks {
		if mark.Overlaps(startUnixSeconds, endUnixSeconds) {
			overlapping = append(overlapping, mark)
		}
	}
	return overlapping
}

// daemonStartMark returns the period since the stop of the daemon if the log contains the stop. A daemon that
// was killed or lost power cannot record its stop, so the mark is then the moment of the start.
func daemonStartMark(event map[string]any, startedAt int64, stoppedAt int64, stopIsKnown bool) Mark {
	if stopIsKnown && stoppedAt <= startedAt {
		return Mark{
			Description:      "The recorder was not running.",
			EndUnixSeconds:   startedAt,
			Kind:             DaemonNotRunning,
			StartUnixSeconds: stoppedAt,
		}
	}
	description := "The recorder started."
	stopWasRecorded, isBoolean := event["previous_stop_was_recorded"].(bool)
	if isBoolean && !stopWasRecorded {
		description = "The recorder started after its previous run had ended unexpectedly, for example because of a power failure."
	}
	return Mark{
		Description:      description,
		EndUnixSeconds:   startedAt,
		Kind:             DaemonStarted,
		StartUnixSeconds: startedAt,
	}
}

// sleepMark returns a period of zero length if the event does not contain slept_seconds.
func sleepMark(event map[string]any, wokeAt int64) Mark {
	sleptSeconds, hasLength := numberOf(event, "slept_seconds")
	if !hasLength || sleptSeconds < 0 {
		sleptSeconds = 0
	}
	return Mark{
		Description:      "The computer was asleep.",
		EndUnixSeconds:   wokeAt,
		Kind:             Asleep,
		StartUnixSeconds: wokeAt - int64(sleptSeconds),
	}
}

// periodMark returns the period of a load test or a repair. The event is recorded after the end and contains
// the start.
func periodMark(kind Kind, event map[string]any, recordedAt int64) Mark {
	startedAt := recordedAt
	startedAtUnixSeconds, hasStart := numberOf(event, "started_at_unix_seconds")
	if hasStart && int64(startedAtUnixSeconds) <= recordedAt {
		startedAt = int64(startedAtUnixSeconds)
	}
	endedAt := recordedAt
	endedAtUnixSeconds, hasEnd := numberOf(event, "ended_at_unix_seconds")
	if hasEnd && int64(endedAtUnixSeconds) >= startedAt && int64(endedAtUnixSeconds) <= recordedAt {
		endedAt = int64(endedAtUnixSeconds)
	}
	return Mark{
		Description:      oneLine(textOf(event, "description")),
		EndUnixSeconds:   endedAt,
		Kind:             kind,
		StartUnixSeconds: startedAt,
	}
}

func momentMark(kind Kind, event map[string]any, occurredAt int64) Mark {
	return Mark{
		Description:      oneLine(textOf(event, "description")),
		EndUnixSeconds:   occurredAt,
		Kind:             kind,
		StartUnixSeconds: occurredAt,
	}
}

// numberOf returns the number in a field. The second result is false if the field does not contain a number.
func numberOf(event map[string]any, field string) (float64, bool) {
	number, isNumber := event[field].(float64)
	return number, isNumber
}

// textOf returns the text in a field, or an empty string if the field does not contain text.
func textOf(event map[string]any, field string) string {
	text, _ := event[field].(string)
	return text
}

// oneLine replaces line breaks and repeated spaces with single spaces.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
