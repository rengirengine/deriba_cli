package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/timeline"
)

func eventLogPathIn(home string) string {
	return filepath.Join(home, ".local", "state", "deriba", "events.jsonl")
}

// writeEvents appends events to the event log. Each map contains the fields of one line.
func writeEvents(t *testing.T, home string, events ...map[string]any) {
	t.Helper()
	path := eventLogPathIn(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(eventLines(t, events...)); err != nil {
		t.Fatal(err)
	}
}

func eventLines(t *testing.T, events ...map[string]any) string {
	t.Helper()
	var lines strings.Builder
	for _, event := range events {
		line, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(line)
		lines.WriteByte('\n')
	}
	return lines.String()
}

// loggedEvent returns an event that occurred secondsAgo seconds ago.
func loggedEvent(secondsAgo int64, kind string, description string, details map[string]any) map[string]any {
	return loggedEventAt(time.Now().Add(-time.Duration(secondsAgo)*time.Second), kind, description, details)
}

func loggedEventAt(moment time.Time, kind string, description string, details map[string]any) map[string]any {
	event := map[string]any{
		"occurred_at_unix_seconds": moment.Unix(),
		"event_kind":               kind,
		"description":              description,
	}
	maps.Copy(event, details)
	return event
}

func TestShowMarksTheEventsOfTheWindow(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	writeEvents(t, home,
		// This event is before the window.
		loggedEventAt(noon.Add(-time.Hour), "vpn_connected", "The packets leave through utun4.", nil),
		loggedEventAt(noon.Add(45*time.Minute), "computer_woke", "The computer was asleep.", map[string]any{"slept_seconds": 900}),
		loggedEventAt(noon.Add(90*time.Minute), "network_changed", "The internet connection changed.", nil),
		loggedEventAt(noon.Add(150*time.Minute), "note", "The technician replaced the modem.", nil),
	)
	r := runInWindow(t, home, minutesAfter(noon, 0, 180), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	// The letters that mark the sleep are below the gap in the line.
	requireLine(t, r.stdout, "       ━━━━━━━━━━     ━━━━━━━━━━━━━━━━━━━━━━━━━  ━━━━━━━━━━━━━━━━━━ 12.0 ms")
	requireLine(t, r.stdout, "events           zzzzz               n                   *")
	requireContains(t, withoutLineBreaks(r.stdout),
		"The letters below the time axis mark the times of events.",
		"The computer was asleep from 12:30 to 12:45 (z).",
		"The internet connection of the computer changed at 13:30 (n).",
		`The note at 14:30 reads "The technician replaced the modem." (*).`,
		"Deriba did not measure the connection while the computer was asleep.")
	if r.stderr != "" {
		t.Errorf("unexpected output on standard error: %s", r.stderr)
	}
}

func TestShowWithoutAnEventLogHasNoRowOfEvents(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 0, 180), "show", "Cloudflare")
	requireSuccess(t, r)
	if strings.Contains(r.stdout, "events") || r.stderr != "" {
		t.Errorf("a chart without an event log mentions events:\n%s%s", r.stdout, r.stderr)
	}
}

func TestExportContainsTheMarksOfTheWindow(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 0, 180)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, window, "export", "Cloudflare", "--format", "json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"marks": []`)

	writeEvents(t, home,
		loggedEventAt(noon.Add(20*time.Minute), "daemon_stopped", "The recorder stopped.", nil),
		loggedEventAt(noon.Add(30*time.Minute), "daemon_started", "deribad started.", map[string]any{"previous_stop_was_recorded": true}),
		loggedEventAt(noon.Add(150*time.Minute), "vpn_connected", "The packets to the internet now leave through utun4.", nil),
	)
	r = runInWindow(t, home, window, "export", "Cloudflare", "--format", "json")
	document := decodeExport(t, r)
	want := []timeline.Mark{
		{
			Kind:             timeline.DaemonNotRunning,
			StartUnixSeconds: noon.Add(20 * time.Minute).Unix(),
			EndUnixSeconds:   noon.Add(30 * time.Minute).Unix(),
			Description:      "The recorder was not running.",
		},
		{
			Kind:             timeline.VPNConnected,
			StartUnixSeconds: noon.Add(150 * time.Minute).Unix(),
			EndUnixSeconds:   noon.Add(150 * time.Minute).Unix(),
			Description:      "The packets to the internet now leave through utun4.",
		},
	}
	if !slices.Equal(document.Marks, want) {
		t.Errorf("got the marks %+v, want %+v", document.Marks, want)
	}

	r = runInWindow(t, home, window, "export", "Cloudflare", "--format", "svg")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `class="period"`, `class="moment"`)
	requireContains(t, textOfDrawing(r.stdout),
		"The recorder was not running from 12:20 to 12:30 (o).",
		"The computer connected to a VPN or another tunnel at 14:30 (v).",
		"Deriba did not measure the connection while the recorder was not running.")
}

func TestAnUnreadableEventLogDoesNotStopTheChart(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	// Reading a directory as a file fails.
	err := os.MkdirAll(eventLogPathIn(home), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	r := runInWindow(t, home, minutesAfter(noon, 0, 180), "show", "Cloudflare")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "The line represents the median round-trip time in periods of 3 minutes, which averaged 12.0 ms ")
	requireContains(t, r.stderr, "deriba: note: the results do not include the events of this time window, because Deriba could not read the event log (")
}
