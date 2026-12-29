package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestEventsInLocalTime(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "deriba", "events.jsonl")
	now := `{"occurred_at_unix_seconds": %d, "occurred_at_iso8601": "x", "event_kind": "%s", "description": "%s"}`
	lines := []string{
		fmt.Sprintf(now, 1, "daemon_started", "long ago"),
		fmt.Sprintf(now, time.Now().Unix()-60, "computer_woke", "The computer was asleep for about 1 h, unless its clock was set forward. The recorder could not measure the connection during this time."),
		"not json at all",
		fmt.Sprintf(now, time.Now().Unix()-30, "alert_raised", "The alert packetloss started for A. 20% of the pings to a.example were lost between 14:32 and 14:33, compared with the threshold of 10%."),
	}
	os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o644)

	r := d.run(t, "events", "--last", "1h")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "computer_woke", "The computer was asleep for about 1 h", "alert_raised", "The alert packetloss started for A.")
	if strings.Contains(r.stdout, "long ago") || strings.Contains(r.stdout, "occurred_at_iso8601") {
		t.Fatalf("only the last hour, in readable form:\n%s", r.stdout)
	}
	if !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  computer_woke`).MatchString(r.stdout) {
		t.Fatalf("events start with their local time:\n%s", r.stdout)
	}
}

// After a rotation, events.jsonl.1 contains the older events. `deriba events` must print them first. It must
// also print them if the current log does not exist yet.
func TestEventsAcrossARotation(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "deriba", "events.jsonl")
	event := `{"occurred_at_unix_seconds": %d, "occurred_at_iso8601": "x", "event_kind": "%s", "description": "%s"}` + "\n"
	now := time.Now().Unix()
	os.WriteFile(log+".1", []byte(fmt.Sprintf(event, now-120, "computer_woke", "older")), 0o644)

	r := d.run(t, "events", "--last", "1h", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "older")

	os.WriteFile(log, []byte(fmt.Sprintf(event, now-60, "alert_raised", "newer")), 0o644)
	r = d.run(t, "events", "--last", "1h")
	requireSuccess(t, r)
	older := strings.Index(r.stdout, "older")
	newer := strings.Index(r.stdout, "newer")
	if older < 0 || newer < 0 || older > newer {
		t.Fatalf("the rotated events come first:\n%s", r.stdout)
	}
}

// The previous log is a FIFO, so reading it blocks until the test has rotated the current log. Both files
// must then be read again, so that they belong together.
func TestEventsRotationWhileReadingHistory(t *testing.T) {
	log := filepath.Join(t.TempDir(), "events.jsonl")
	previous := rotatedEventLogPath(log)
	if err := syscall.Mkfifo(previous, 0o600); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_raised", "A", "middle"})
	follower := &eventLogFollower{path: log}
	type result struct {
		events []map[string]any
		err    error
	}
	done := make(chan result, 1)
	go func() {
		defer follower.close()
		events, err := follower.readHistory(0)
		done <- result{events, err}
	}()

	writer, err := os.OpenFile(previous, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := os.Rename(log, previous); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_cleared", "A", "last"})
	if _, err := fmt.Fprintln(writer, `{"description":"first"}`); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || len(got.events) != 2 || got.events[0]["description"] != "middle" || got.events[1]["description"] != "last" {
		t.Fatalf("want middle then last after rotation, got %v (%v)", got.events, got.err)
	}
}

// writeEventLog appends events to an event log. An event consists of its kind, a target identifier (or "")
// and a description.
func writeEventLog(t *testing.T, path string, events ...[3]string) {
	t.Helper()
	var lines []string
	for _, event := range events {
		line := map[string]any{
			"occurred_at_unix_seconds": time.Now().Unix() - 60,
			"occurred_at_iso8601":      "x",
			"event_kind":               event[0],
			"description":              event[2],
		}
		if event[1] != "" {
			line["target_identifier"] = event[1]
		}
		encoded, _ := json.Marshal(line)
		lines = append(lines, string(encoded))
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	file.WriteString(strings.Join(lines, "\n") + "\n")
}

func TestEventsFilters(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "deriba", "events.jsonl")
	writeEventLog(t, log,
		[3]string{"daemon_started", "", "The recorder started."},
		[3]string{"alert_raised", "Internet.Quad9", "Quad9 raised."},
		[3]string{"alert_cleared", "Local.Gateway", "Gateway cleared."},
		[3]string{"alert_state_not_saved", "", "Not saved."})

	r := d.run(t, "events", "--target", "Quad9")
	requireSuccess(t, r)
	if !strings.Contains(r.stdout, "Quad9 raised.") || strings.Contains(r.stdout, "Gateway") || strings.Contains(r.stdout, "daemon_started") {
		t.Fatalf("--target Quad9:\n%s", r.stdout)
	}
	r = d.run(t, "events", "--kind", "alert_raised,alert_cleared")
	requireSuccess(t, r)
	if !strings.Contains(r.stdout, "Quad9 raised.") || !strings.Contains(r.stdout, "Gateway cleared.") || strings.Contains(r.stdout, "Not saved.") {
		t.Fatalf("--kind alert_raised,alert_cleared:\n%s", r.stdout)
	}
	// --kind also selects all kinds that begin with its value and an underscore.
	r = d.run(t, "events", "--kind", "alert", "--kind", "daemon")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Quad9 raised.", "Gateway cleared.", "Not saved.", "The recorder started.")
	r = d.run(t, "events", "--kind", "alrt")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "alert"?`) {
		t.Fatalf("misspelled kind prefix: %+v", r)
	}
	r = d.run(t, "events", "--kind", "alert_rasied")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "alert_raised"?`) {
		t.Fatalf("misspelled kind: %+v", r)
	}
	r = d.run(t, "events", "--target", "Nowhere")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "The event log does not contain any events of the last 24 hours that match --target Nowhere.\n")
}

// synchronizedBuffer is a bytes.Buffer that is safe for concurrent use.
type synchronizedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

func waitForOutput(t *testing.T, output *synchronizedBuffer, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("the output lacks %q:\n%s", text, output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --follow must print new events that match the filter, including those after a rotation of the log.
func TestEventsFollowTheLogAcrossARotation(t *testing.T) {
	previousInterval := followPollInterval
	followPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { followPollInterval = previousInterval })
	directory := t.TempDir()
	log := filepath.Join(directory, "events.jsonl")
	writeEventLog(t, log, [3]string{"daemon_started", "", "Old event."})
	follower := &eventLogFollower{path: log}
	t.Cleanup(follower.close)
	events, err := follower.readHistory(0)
	if err != nil || len(events) != 1 {
		t.Fatalf("readHistory: %v %v", events, err)
	}

	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	options := eventsOptions{filter: eventFilter{kinds: []string{"alert"}}}
	stop := make(chan struct{})
	finished := make(chan int)
	go func() {
		finished <- followEvents(invocation, follower, nil, options, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		if code := <-finished; code != exitSuccess {
			t.Errorf("exit code %d:\n%s", code, output.String())
		}
	})
	waitForOutput(t, output, "Deriba is waiting for new events")
	writeEventLog(t, log, [3]string{"alert_raised", "A", "Raised before the rotation."}, [3]string{"storage_failed", "", "Not an alert."})
	waitForOutput(t, output, "Raised before the rotation.")
	// The daemon appends an event to the old log, renames it and starts a new one.
	writeEventLog(t, log, [3]string{"alert_cleared", "A", "Cleared in the old log."})
	if err := os.Rename(log, log+".1"); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_raised", "B", "Raised in the new log."})
	waitForOutput(t, output, "Raised in the new log.")
	text := output.String()
	requireContains(t, text, "Cleared in the old log.")
	if strings.Contains(text, "Old event.") || strings.Contains(text, "Not an alert.") {
		t.Fatalf("--follow printed old or unselected events:\n%s", text)
	}
	if strings.Index(text, "Cleared in the old log.") > strings.Index(text, "Raised in the new log.") {
		t.Fatalf("the events are out of order:\n%s", text)
	}
}

// The daemon can append an event and rotate the log between the read of the history and the first poll. The
// events of both files must be printed exactly once.
func TestEventsRotationBeforeFirstFollowPoll(t *testing.T) {
	home := t.TempDir()
	writeEvents(t, home, firstEventAfter(0, 1))
	follower := newFollower(t, home)
	writeEvents(t, home, numberedEvent(2))
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(2, 3))
	requireNewEvents(t, follower, false, 2)
	requireNewEvents(t, follower, false, 3)
	requireNewEvents(t, follower, false)
}

// The daemon may still be writing the last line of the log when --follow starts. The event must be printed
// when the line is complete.
func TestEventsFollowAnEventThatIsBeingWritten(t *testing.T) {
	previousInterval := followPollInterval
	followPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { followPollInterval = previousInterval })
	log := filepath.Join(t.TempDir(), "events.jsonl")
	complete := fmt.Sprintf(`{"occurred_at_unix_seconds": %d, "event_kind": "alert_raised", "description": "Finished later."}`, time.Now().Unix())
	os.WriteFile(log, []byte(complete[:20]), 0o644)
	follower := &eventLogFollower{path: log}
	t.Cleanup(follower.close)
	events, err := follower.readHistory(0)
	if err != nil || len(events) != 0 || string(follower.partialLine) != complete[:20] {
		t.Fatalf("readHistory: %v, partial line %q, error %v", events, follower.partialLine, err)
	}

	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	stop := make(chan struct{})
	finished := make(chan int)
	go func() {
		finished <- followEvents(invocation, follower, events, eventsOptions{}, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		if code := <-finished; code != exitSuccess {
			t.Errorf("exit code %d:\n%s", code, output.String())
		}
	})
	waitForOutput(t, output, "Deriba is waiting for new events")
	os.WriteFile(log, []byte(complete+"\n"), 0o644)
	waitForOutput(t, output, "Finished later.")
}

func TestEventsJSONWithoutAnEventLog(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "events", "--json")
	requireSuccess(t, r)
	var document eventsDocument
	if err := json.Unmarshal([]byte(r.stdout), &document); err != nil || document.Events == nil || len(document.Events) != 0 {
		t.Fatalf("want an empty JSON list of events, got %v:\n%s", err, r.stdout)
	}
}

// The descriptions must be aligned, even for the longest kind.
func TestEventsAlignTheLongestKind(t *testing.T) {
	output := &bytes.Buffer{}
	invocation := &invocation{stdout: output, stderr: output}
	printEvent(invocation, map[string]any{"event_kind": "configuration_reload_failed", "description": "Long."})
	printEvent(invocation, map[string]any{"event_kind": "alert_raised", "description": "Short."})
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if strings.Index(lines[0], "Long.") != strings.Index(lines[1], "Short.") {
		t.Fatalf("the descriptions are not aligned:\n%s", output.String())
	}
}

// --target must accept the same spellings as the other commands, such as the last parts of the identifier or
// a path with slashes, regardless of case.
func TestEventsTargetFilterAcceptsTheSpellingsOfOtherCommands(t *testing.T) {
	event := map[string]any{"event_kind": "alert_raised", "target_identifier": "Internet.Quad9"}
	for _, query := range []string{"Internet.Quad9", "Quad9", "quad9", "/Internet/Quad9", "internet/quad9", " Quad9 "} {
		if !(eventFilter{targetQuery: query}).matches(event) {
			t.Errorf("--target %q does not select the events of Internet.Quad9", query)
		}
	}
	for _, query := range []string{"Quad", "Internet", "Other.Quad9"} {
		if (eventFilter{targetQuery: query}).matches(event) {
			t.Errorf("--target %q selects the events of Internet.Quad9", query)
		}
	}
}
