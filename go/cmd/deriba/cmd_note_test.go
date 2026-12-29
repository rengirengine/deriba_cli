package main

import (
	"strings"
	"testing"
)

func TestNoteRecordsAnEventThroughTheDaemon(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "note", "Moved", "the router", "to the hallway.")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba added the note \"Moved the router to the hallway.\" at ")
	bodies := d.recordedEventBodies()
	if len(bodies) != 1 || bodies[0] != `{"event_kind":"note","description":"Moved the router to the hallway."}` {
		t.Fatalf("request bodies = %q", bodies)
	}

	r = d.run(t, "note", "--json", "--", "--not-an-option is part of the note")
	requireSuccess(t, r)
	var event map[string]any
	decodeDocument(t, r, &event)
	if event["event_kind"] != "note" || event["description"] != "--not-an-option is part of the note" || event["occurred_at_unix_seconds"] != float64(1700000200) {
		t.Fatalf("event = %v", event)
	}
}

func TestNoteChecksItsText(t *testing.T) {
	d := startFakeDaemon(t)
	cases := []struct {
		arguments []string
		want      string
	}{
		{[]string{"note"}, "deriba: note requires the TEXT of the note, such as \"Restarted the router\"\n"},
		{[]string{"note", "   "}, "deriba: note requires the TEXT of the note, such as \"Restarted the router\"\n"},
		{[]string{"note", strings.Repeat("é", 501)}, "deriba: the note has 501 characters. Shorten it to at most 500 characters\n"},
		{[]string{"note", "two\nlines"}, "deriba: the note contains a line break or another control character. Write the note in one line without control characters\n"},
	}
	for _, testCase := range cases {
		r := d.run(t, testCase.arguments...)
		if r.exitCode != exitUsage || !strings.Contains(r.stderr, testCase.want) {
			t.Errorf("deriba %q: exit code %d, stderr:\n%s", testCase.arguments, r.exitCode, r.stderr)
		}
	}
	if bodies := d.recordedEventBodies(); len(bodies) != 0 {
		t.Fatalf("the recorder received %q for notes that deriba refuses", bodies)
	}
	// A note of the maximum length is accepted.
	requireSuccess(t, d.run(t, "note", strings.Repeat("é", 500)))
}

func TestNoteWithoutADaemon(t *testing.T) {
	r := runCLIWithShortState(t, t.TempDir(), "note", "A note without a recorder.")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "deriba: the note was not added, because the recorder is not running (its socket ") ||
		!strings.Contains(r.stderr, "Start the recorder with `deriba start`") {
		t.Fatalf("note without a recorder: %+v", r)
	}
}

func TestNoteThatTheDaemonCannotWrite(t *testing.T) {
	d := startFakeDaemon(t)
	d.cannotWriteEvents = true
	want := "deriba: the note was not added, because the recorder could not write to its event log. You can find the reason in the recorder log (see `deriba config paths`)\n"
	requireNoDocument(t, d.run(t, "note", "A note."), exitFailure, want)
	requireNoDocument(t, d.run(t, "note", "--json", "A note."), exitFailure, want)
}

func TestDescribeRecordEventErrorGivesTheReasonOfTheDaemon(t *testing.T) {
	refused := &daemonRefusal{httpStatus: "400 Bad Request", errorMessage: "description must not be empty"}
	if got := describeRecordEventError(refused); got != "description must not be empty" {
		t.Errorf("a refusal: %q", got)
	}
}
