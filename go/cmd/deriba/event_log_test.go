package main

// This file tests the reader of `deriba events --follow` while the daemon rotates the event log and the user
// changes it.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// numberedEvent returns an event whose description contains its number, as in "Event 12."
func numberedEvent(number int64) map[string]any {
	return loggedEvent(60, "storage_failed", fmt.Sprintf("Event %d.", number), map[string]any{"event_number": number})
}

// firstEventAfter returns the first event of a log. The argument previousNumber is the last number before the
// log.
func firstEventAfter(previousNumber int64, number int64) map[string]any {
	event := numberedEvent(number)
	event["follows_event_number"] = previousNumber
	return event
}

// eventWithoutNumber returns an event whose number the user removed from the log.
func eventWithoutNumber() map[string]any {
	return loggedEvent(60, "storage_failed", "An event without a number.", nil)
}

// writeEventLogs writes the rotated event log and the current one under home. An empty text stands for a
// missing file.
func writeEventLogs(t *testing.T, home string, rotatedLog string, currentLog string) {
	t.Helper()
	path := eventLogPathIn(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for filePath, text := range map[string]string{rotatedEventLogPath(path): rotatedLog, path: currentLog} {
		if text == "" {
			continue
		}
		if err := os.WriteFile(filePath, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// rotateEventLog rotates the event log under home in the same steps as the daemon (EventLogFile.Rotate).
func rotateEventLog(t *testing.T, home string) {
	t.Helper()
	path := eventLogPathIn(home)
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newRotatedPath := rotatedEventLogPath(path) + ".new"
	if err := os.WriteFile(newRotatedPath, log, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, rotatedEventLogPath(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newRotatedPath, rotatedEventLogPath(path)); err != nil {
		t.Fatal(err)
	}
}

// emptyEventLog truncates the event log under home, like the shell command `: > events.jsonl`.
func emptyEventLog(t *testing.T, home string) {
	t.Helper()
	if err := os.Truncate(eventLogPathIn(home), 0); err != nil {
		t.Fatal(err)
	}
}

func deleteEventLog(t *testing.T, home string) {
	t.Helper()
	if err := os.Remove(eventLogPathIn(home)); err != nil {
		t.Fatal(err)
	}
}

// replaceEventLog replaces the event log under home by renaming a new file, like sed -i and many editors.
func replaceEventLog(t *testing.T, home string, events ...map[string]any) {
	t.Helper()
	path := eventLogPathIn(home)
	if err := os.WriteFile(path+".edited", []byte(eventLines(t, events...)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".edited", path); err != nil {
		t.Fatal(err)
	}
}

// newFollower returns a follower that has read the existing event log under home.
func newFollower(t *testing.T, home string) *eventLogFollower {
	t.Helper()
	follower := &eventLogFollower{path: eventLogPathIn(home)}
	t.Cleanup(follower.close)
	_, err := follower.readHistory(0)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return follower
}

// followThreeEvents writes the events 1 to 3 to the event log under home and returns a follower that has read
// them.
func followThreeEvents(t *testing.T, home string) *eventLogFollower {
	t.Helper()
	writeEvents(t, home, firstEventAfter(0, 1), numberedEvent(2), numberedEvent(3))
	return newFollower(t, home)
}

// requireNewEvents requires that the next call of readNewEvents returns the events with these numbers and
// areMissing.
func requireNewEvents(t *testing.T, follower *eventLogFollower, areMissing bool, numbers ...int64) {
	t.Helper()
	events, someAreMissing, err := follower.readNewEvents()
	if err != nil {
		t.Fatal(err)
	}
	if someAreMissing != areMissing || !slices.Equal(numbersOf(events), numbers) {
		t.Fatalf("events are missing: %t, events: %v, want %t and %v", someAreMissing, numbersOf(events), areMissing, numbers)
	}
}

// After the user has emptied the log, the daemon continues at its start.
func TestFollowerReadsAnEmptiedLog(t *testing.T) {
	home := t.TempDir()
	follower := followThreeEvents(t, home)
	emptyEventLog(t, home)
	writeEvents(t, home, firstEventAfter(3, 4), numberedEvent(5))
	requireNewEvents(t, follower, false, 4, 5)

	// The follower can read the empty log before the next event.
	emptyEventLog(t, home)
	requireNewEvents(t, follower, false)
	writeEvents(t, home, firstEventAfter(5, 6))
	requireNewEvents(t, follower, false, 6)

	// The user removed event 7 before the follower read it.
	writeEvents(t, home, numberedEvent(7))
	emptyEventLog(t, home)
	requireNewEvents(t, follower, false)
	writeEvents(t, home, firstEventAfter(7, 8))
	requireNewEvents(t, follower, true, 8)
}

// The user deletes the log but not the rotated one. The follower must not repeat the events of the rotated
// log.
func TestFollowerReadsTheLogAfterADeletedOne(t *testing.T) {
	home := t.TempDir()
	writeEventLogs(t, home, eventLines(t, firstEventAfter(0, 1), numberedEvent(2)), eventLines(t, firstEventAfter(2, 3)))
	follower := newFollower(t, home)
	deleteEventLog(t, home)
	requireNewEvents(t, follower, false)
	requireNewEvents(t, follower, false)
	writeEvents(t, home, firstEventAfter(3, 4))
	requireNewEvents(t, follower, false, 4)

	// The follower still has the deleted file with event 5 open. It never opened the file with event 6.
	writeEvents(t, home, numberedEvent(5))
	deleteEventLog(t, home)
	writeEvents(t, home, firstEventAfter(5, 6))
	deleteEventLog(t, home)
	writeEvents(t, home, firstEventAfter(6, 7))
	requireNewEvents(t, follower, false, 5)
	requireNewEvents(t, follower, true, 7)
}

// The user removes individual events from the log. The follower must not repeat the others.
func TestFollowerReadsAnEditedLog(t *testing.T) {
	home := t.TempDir()
	follower := followThreeEvents(t, home)
	replaceEventLog(t, home, firstEventAfter(0, 1), numberedEvent(3))
	requireNewEvents(t, follower, false)
	writeEvents(t, home, numberedEvent(4))
	requireNewEvents(t, follower, false, 4)

	// The follower has already read event 4, which is now missing. It returns all events, because the user could
	// also have restored an older log with unknown events.
	replaceEventLog(t, home, firstEventAfter(0, 1), numberedEvent(3))
	requireNewEvents(t, follower, true, 1, 3)
	writeEvents(t, home, numberedEvent(5))
	requireNewEvents(t, follower, false, 5)
}

// The daemon can rotate the log several times between two readings, for example while the program that reads
// the output is suspended.
func TestFollowerReadsTheLogAfterSeveralRotations(t *testing.T) {
	home := t.TempDir()
	follower := followThreeEvents(t, home)
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(3, 4), numberedEvent(5))
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(5, 6))
	requireNewEvents(t, follower, false, 4, 5, 6)

	for _, number := range []int64{7, 8, 9} {
		rotateEventLog(t, home)
		writeEvents(t, home, firstEventAfter(number-1, number))
	}
	requireNewEvents(t, follower, true, 8, 9)
}

// The event numbers can decrease if the user deletes both logs and sets the clock back while the daemon is
// stopped. The follower then returns all events of the log.
func TestFollowerReadsLowerNumbers(t *testing.T) {
	home := t.TempDir()
	writeEvents(t, home, firstEventAfter(0, 1000), numberedEvent(1001))
	follower := newFollower(t, home)
	deleteEventLog(t, home)
	writeEvents(t, home, firstEventAfter(0, 500))
	requireNewEvents(t, follower, true, 500)
	writeEvents(t, home, numberedEvent(501))
	requireNewEvents(t, follower, false, 501)
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(501, 502))
	requireNewEvents(t, follower, false, 502)
}

// A line that the user edited can lack its number. For such an event, numbersOf returns 0.
func TestFollowerReadsALogWithoutNumbers(t *testing.T) {
	home := t.TempDir()
	follower := newFollower(t, home)
	writeEvents(t, home, eventWithoutNumber(), eventWithoutNumber())
	requireNewEvents(t, follower, false, 0, 0)
	writeEvents(t, home, numberedEvent(7))
	requireNewEvents(t, follower, false, 7)
}

// The follower can start before the daemon has finished the first line of the log.
func TestFollowerWaitsForTheFirstEvent(t *testing.T) {
	home := t.TempDir()
	follower := newFollower(t, home)
	requireNewEvents(t, follower, false)
	line := eventLines(t, firstEventAfter(0, 1))
	writeEventLogs(t, home, "", line[:20])
	requireNewEvents(t, follower, false)
	writeEventLogs(t, home, "", line)
	requireNewEvents(t, follower, false, 1)
}

// The follower starts before the logs exist.
func TestFollowerReadsBothLogsAfterItsStart(t *testing.T) {
	home := t.TempDir()
	follower := newFollower(t, home)
	writeEvents(t, home, firstEventAfter(0, 1), numberedEvent(2))
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(2, 3))
	requireNewEvents(t, follower, false, 1, 2, 3)
}

// The events 1 to 3 were deleted before the follower started, so they do not count as missing.
func TestFollowerStartsAfterADeletedLog(t *testing.T) {
	home := t.TempDir()
	follower := newFollower(t, home)
	writeEvents(t, home, firstEventAfter(3, 4))
	requireNewEvents(t, follower, false, 4)
}

// The daemon rotates the log three times after event 5. The follower first reads event 5 from its open log
// and reports the missing events afterwards.
func TestFollowerReportsMissingEventsAtTheirPlace(t *testing.T) {
	home := t.TempDir()
	follower := followThreeEvents(t, home)
	writeEvents(t, home, numberedEvent(4), numberedEvent(5))
	for _, number := range []int64{6, 7, 8} {
		rotateEventLog(t, home)
		writeEvents(t, home, firstEventAfter(number-1, number))
	}
	requireNewEvents(t, follower, false, 4, 5)
	requireNewEvents(t, follower, true, 7, 8)
}

// A failed write can leave an incomplete line at the end of a log, which the daemon then rotates.
func TestFollowerForgetsHalfALineOfTheRotatedLog(t *testing.T) {
	home := t.TempDir()
	follower := followThreeEvents(t, home)
	log, err := os.OpenFile(eventLogPathIn(home), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = log.WriteString(eventLines(t, numberedEvent(4))[:20])
	err = errors.Join(err, log.Close())
	if err != nil {
		t.Fatal(err)
	}
	requireNewEvents(t, follower, false)
	rotateEventLog(t, home)
	writeEvents(t, home, firstEventAfter(3, 5))
	requireNewEvents(t, follower, false, 5)
	writeEvents(t, home, numberedEvent(6))
	requireNewEvents(t, follower, false, 6)
}

// The follower reports missing events before it prints the next ones, also without --after.
func TestEventsFollowPrintsThatEventsAreMissing(t *testing.T) {
	shortenFollowPollInterval(t)
	cases := []struct {
		arguments []string
		line      string
	}{
		{[]string{"--follow"}, "The event log no longer contains all events after event number 3.\n"},
		{[]string{"--follow", "--json"}, `{"events_are_missing":true}` + "\n"},
		{[]string{"--follow", "--json", "--after", "2"}, `{"events_are_missing":true}` + "\n"},
	}
	for _, testCase := range cases {
		home := t.TempDir()
		writeEvents(t, home, firstEventAfter(0, 1), numberedEvent(2), numberedEvent(3))
		output := &synchronizedBuffer{}
		stop := make(chan struct{})
		var reader sync.WaitGroup
		stopReader := sync.OnceFunc(func() {
			close(stop)
			reader.Wait()
		})
		t.Cleanup(stopReader)
		reader.Go(func() {
			listEventsUntil(t, stop, output, home, testCase.arguments...)
		})
		waitForOutput(t, output, "Event 3.")
		replaceEventLog(t, home, firstEventAfter(5, 6))
		waitForOutput(t, output, "Event 6.")
		stopReader()
		beforeLine, afterLine, isPrinted := strings.Cut(output.String(), testCase.line)
		if !isPrinted || !strings.Contains(beforeLine, "Event 3.") || !slices.Equal(numbersInOutput(afterLine), []int64{6}) ||
			strings.Contains(afterLine, "missing") {
			t.Errorf("deriba events %q: want %q before event 6, got:\n%s", testCase.arguments, testCase.line, output.String())
		}
	}
}
