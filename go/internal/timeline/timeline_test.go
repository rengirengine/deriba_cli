package timeline

import (
	"maps"
	"slices"
	"testing"
)

// event returns a decoded event. JSON numbers are decoded as float64.
func event(occurredAtUnixSeconds int64, kind string, details map[string]any) map[string]any {
	decoded := map[string]any{
		"occurred_at_unix_seconds": float64(occurredAtUnixSeconds),
		"event_kind":               kind,
		"description":              "Description of " + kind + ".",
	}
	maps.Copy(decoded, details)
	return decoded
}

func TestMarksOfSleepAndDaemonStops(t *testing.T) {
	events := []map[string]any{
		event(1_000, "daemon_started", map[string]any{"previous_stop_was_recorded": true}),
		event(5_000, "computer_woke", map[string]any{"slept_seconds": float64(1_800)}),
		event(6_000, "daemon_stopped", nil),
		event(6_300, "daemon_started", map[string]any{"previous_stop_was_recorded": true}),
		// The daemon was killed, so the log does not contain its stop.
		event(9_000, "daemon_started", map[string]any{"previous_stop_was_recorded": false}),
		event(9_500, "daemon_stopped", nil),
	}
	want := []Mark{
		{Kind: DaemonStarted, StartUnixSeconds: 1_000, EndUnixSeconds: 1_000, Description: "The recorder started."},
		{Kind: Asleep, StartUnixSeconds: 3_200, EndUnixSeconds: 5_000, Description: "The computer was asleep."},
		{Kind: DaemonNotRunning, StartUnixSeconds: 6_000, EndUnixSeconds: 6_300, Description: "The recorder was not running."},
		{
			Kind: DaemonStarted, StartUnixSeconds: 9_000, EndUnixSeconds: 9_000,
			Description: "The recorder started after its previous run had ended unexpectedly, for example because of a power failure.",
		},
		{
			Kind: DaemonNotRunning, StartUnixSeconds: 9_500, EndUnixSeconds: 10_000,
			Description: "The recorder stopped and has not started again.",
		},
	}
	if got := Marks(events, 10_000); !slices.Equal(got, want) {
		t.Errorf("Marks() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMarksOfMomentsAndLoadTests(t *testing.T) {
	events := []map[string]any{
		event(100, "network_changed", nil),
		event(200, "vpn_connected", nil),
		event(300, "vpn_disconnected", nil),
		event(400, "wifi_roamed", nil),
		event(500, "wifi_channel_changed", nil),
		event(660, "load_test", map[string]any{"started_at_unix_seconds": float64(600)}),
		// A load test without a start time has a length of zero.
		event(700, "load_test", nil),
		{"occurred_at_unix_seconds": float64(800), "event_kind": "note", "description": "The technician\nreplaced  the modem."},
		// Other kinds of events do not produce marks.
		event(900, "alert_raised", nil),
		event(910, "measuring_failed", nil),
		{"event_kind": "note", "description": "An event without a time."},
	}
	marks := Marks(events, 1_000)
	var kinds []Kind
	for _, mark := range marks {
		kinds = append(kinds, mark.Kind)
	}
	wantKinds := []Kind{NetworkChanged, VPNConnected, VPNDisconnected, WiFiRoamed, WiFiChannelChanged, LoadTest, LoadTest, Note}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("kinds = %v, want %v", kinds, wantKinds)
	}
	if loadTest := marks[5]; loadTest.StartUnixSeconds != 600 || loadTest.EndUnixSeconds != 660 {
		t.Errorf("load test = %+v, want the period from 600 to 660", loadTest)
	}
	if loadTest := marks[6]; loadTest.StartUnixSeconds != 700 || loadTest.EndUnixSeconds != 700 {
		t.Errorf("load test without a start = %+v, want the moment 700", loadTest)
	}
	if note := marks[7]; note.Description != "The technician replaced the modem." {
		t.Errorf("note = %q, want its text on one line", note.Description)
	}
	if moment := marks[0]; moment.Description != "Description of network_changed." || moment.EndUnixSeconds != moment.StartUnixSeconds {
		t.Errorf("network change = %+v", moment)
	}
}

func TestMarksAreSortedByTheirStart(t *testing.T) {
	// The daemon records the sleep at its end, after the note that the user wrote before the sleep.
	events := []map[string]any{
		event(1_000, "note", nil),
		event(5_000, "computer_woke", map[string]any{"slept_seconds": float64(4_500)}),
	}
	marks := Marks(events, 6_000)
	if len(marks) != 2 || marks[0].Kind != Asleep || marks[1].Kind != Note {
		t.Errorf("Marks() = %+v, want the sleep before the note", marks)
	}
}

func TestOverlapping(t *testing.T) {
	marks := []Mark{
		{Kind: Asleep, StartUnixSeconds: 0, EndUnixSeconds: 100},
		{Kind: Note, StartUnixSeconds: 100, EndUnixSeconds: 100},
		{Kind: Asleep, StartUnixSeconds: 150, EndUnixSeconds: 400},
		{Kind: Note, StartUnixSeconds: 301, EndUnixSeconds: 301},
	}
	got := Overlapping(marks, 100, 300)
	if len(got) != 3 || got[0].StartUnixSeconds != 0 || got[1].Kind != Note || got[2].StartUnixSeconds != 150 {
		t.Errorf("Overlapping() = %+v, want the marks that touch the window from 100 to 300", got)
	}
	if got := Overlapping(marks, 500, 600); got != nil {
		t.Errorf("Overlapping() after all marks = %+v, want nothing", got)
	}
}

func TestKinds(t *testing.T) {
	for _, kind := range []Kind{Asleep, DaemonNotRunning, LoadTest} {
		if !kind.IsPeriod() {
			t.Errorf("%s is not a period", kind)
		}
	}
	for _, kind := range []Kind{DaemonStarted, NetworkChanged, VPNConnected, VPNDisconnected, WiFiRoamed, WiFiChannelChanged, Note} {
		if kind.IsPeriod() {
			t.Errorf("%s is a period", kind)
		}
	}
	if !Asleep.IsPause() || !DaemonNotRunning.IsPause() || LoadTest.IsPause() {
		t.Error("only the sleep and the stops of the recorder are times without measurements")
	}
}
