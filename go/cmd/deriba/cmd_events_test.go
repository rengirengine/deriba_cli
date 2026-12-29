package main

// This file tests the documents of `deriba events` and the option --after, with which programs continue after
// the last event that they read. The tests write the event log in the same format as the daemon
// (see EventLogFile in csharp/src/Events).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"deriba/internal/paths"
)

// readEventsAfter returns the document of `deriba events --after --json`. It returns an error instead of
// calling t.Fatal, because it is also called from a goroutine.
func readEventsAfter(home string, after int64, arguments ...string) (eventsDocument, error) {
	arguments = append([]string{"events", "--after", strconv.FormatInt(after, 10), "--json"}, arguments...)
	r := runWithEnvironment(map[string]string{"HOME": home}, arguments...)
	var document eventsDocument
	err := json.Unmarshal([]byte(r.stdout), &document)
	if err != nil || r.exitCode != exitSuccess || document.EventsAreMissing == nil {
		return eventsDocument{}, fmt.Errorf("deriba %q: exit code %d, output:\n%s%s", arguments, r.exitCode, r.stdout, r.stderr)
	}
	return document, nil
}

// shortenFollowPollInterval sets the interval of --follow to one millisecond until the test ends.
func shortenFollowPollInterval(t *testing.T) {
	t.Helper()
	previousInterval := followPollInterval
	followPollInterval = time.Millisecond
	t.Cleanup(func() { followPollInterval = previousInterval })
}

// listEventsUntil runs `deriba events` with the arguments. With --follow, the command runs until stop is
// closed.
func listEventsUntil(t *testing.T, stop <-chan struct{}, output *synchronizedBuffer, home string, arguments ...string) {
	t.Helper()
	options, problem := parseEventsOptions(arguments)
	if problem != nil {
		t.Errorf("deriba events %q: %s", arguments, problem.firstLine)
		return
	}
	invocation := &invocation{
		stdout: output,
		stderr: output,
		paths:  paths.Paths{EventLogFile: paths.Location{Path: eventLogPathIn(home)}},
	}
	if exitCode := listEvents(invocation, options, stop); exitCode != exitSuccess {
		t.Errorf("deriba events %q: exit code %d:\n%s", arguments, exitCode, output.String())
	}
}

// numbersOf returns the numbers of the events, or 0 for events without a number.
func numbersOf(events []map[string]any) []int64 {
	var numbers []int64
	for _, event := range events {
		numbers = append(numbers, eventNumber(event))
	}
	return numbers
}

// numbersInOutput returns the event numbers in the printed descriptions (see numberedEvent).
func numbersInOutput(output string) []int64 {
	var numbers []int64
	for _, match := range regexp.MustCompile(`Event (\d+)\.`).FindAllStringSubmatch(output, -1) {
		number, _ := strconv.ParseInt(match[1], 10, 64) // the pattern matches only digits
		numbers = append(numbers, number)
	}
	return numbers
}

func TestEventsAfterANumber(t *testing.T) {
	home := t.TempDir()
	oldEvent := numberedEvent(3)
	oldEvent["occurred_at_unix_seconds"] = time.Now().Add(-48 * time.Hour).Unix()
	raisedAlert := numberedEvent(4)
	raisedAlert["event_kind"] = "alert_raised"
	raisedAlert["target_identifier"] = "Internet.Quad9"
	writeEvents(t, home, eventWithoutNumber(), numberedEvent(1), numberedEvent(2), oldEvent, raisedAlert)

	cases := []struct {
		after     int64
		arguments []string
		numbers   []int64
		note      string // the text output without events
	}{
		{0, nil, []int64{1, 2, 3, 4}, ""},
		{2, nil, []int64{3, 4}, ""},
		{4, nil, nil, "The event log does not contain any events after event number 4.\n"},
		{1, []string{"--kind", "alert"}, []int64{4}, ""},
		{1, []string{"--target", "Quad9"}, []int64{4}, ""},
		{1, []string{"--kind", "note"}, nil, "The event log does not contain any events after event number 1 that match --kind note.\n"},
		{4, []string{"--target", "Quad9", "--kind", "note,alert"}, nil,
			"The event log does not contain any events after event number 4 that match --target Quad9 and --kind note,alert.\n"},
	}
	for _, testCase := range cases {
		document, err := readEventsAfter(home, testCase.after, testCase.arguments...)
		if err != nil {
			t.Fatal(err)
		}
		if *document.EventsAreMissing || !slices.Equal(numbersOf(document.Events), testCase.numbers) {
			t.Errorf("after %d with %q: events are missing: %t, events: %v, want the events %v",
				testCase.after, testCase.arguments, *document.EventsAreMissing, numbersOf(document.Events), testCase.numbers)
		}
		arguments := append([]string{"events", "--after", strconv.FormatInt(testCase.after, 10)}, testCase.arguments...)
		r := runCLI(t, home, arguments...)
		requireSuccess(t, r)
		if !slices.Equal(numbersInOutput(r.stdout), testCase.numbers) || (testCase.note != "" && r.stdout != testCase.note) {
			t.Errorf("deriba %q: want the events %v %s, got:\n%s", arguments, testCase.numbers, testCase.note, r.stdout)
		}
	}
}

func TestEventsAfterChecksItsNumber(t *testing.T) {
	cases := []struct {
		arguments []string
		want      string
	}{
		{[]string{"--after", "5", "--last", "24h"}, "deriba: events cannot use --last and --after at the same time. Remove --last or --after"},
		{[]string{"--after", "-1"}, "deriba: -1 is not a valid value for --after. Use 0 or a higher number"},
		{[]string{"--after", "yesterday"}, `"yesterday" is not a valid value for --after. Use a whole number`},
		{[]string{"--after"}, "--after requires a value"},
	}
	for _, testCase := range cases {
		r := runCLI(t, t.TempDir(), append([]string{"events"}, testCase.arguments...)...)
		if r.exitCode != exitUsage || r.stdout != "" || !strings.Contains(r.stderr, testCase.want) {
			t.Errorf("deriba events %q: exit code %d, stdout %q, stderr:\n%s", testCase.arguments, r.exitCode, r.stdout, r.stderr)
		}
	}
}

func TestEventsAfterRecognizesMissingEvents(t *testing.T) {
	rotatedLog := eventLines(t, firstEventAfter(10, 11), numberedEvent(12))
	currentLog := eventLines(t, firstEventAfter(12, 13), numberedEvent(14))
	// The user deleted the log with the events 13 to 20 while the daemon was running.
	logAfterDeletedLog := eventLines(t, firstEventAfter(20, 21), numberedEvent(22))
	// The rotated log starts with notes that were kept from earlier logs. Note 5 was the first event of its log.
	// Note 10 was the last event before event 11.
	keptNotes := eventLines(t, firstEventAfter(4, 5), numberedEvent(10))
	logWithoutNumbers := eventLines(t, eventWithoutNumber())
	logWithFirstNumbers := logWithoutNumbers + eventLines(t, numberedEvent(7), numberedEvent(8))
	// The user deleted the events up to number 20 while the daemon was stopped. The daemon could read only the
	// last remaining number and continued with event 100.
	logAfterStop := eventLines(t, firstEventAfter(12, 100))
	onlyLogAfterStop := eventLines(t, firstEventAfter(0, 100))
	rotatedLogAfterStop := eventLines(t, firstEventAfter(12, 100), numberedEvent(101))
	// The user removed the first lines of the log, for example with tail.
	shortenedLog := eventLines(t, numberedEvent(20), numberedEvent(100))
	// The command `echo > events.jsonl` left one line break in the log.
	logAfterEmptyLine := "\n" + eventLines(t, numberedEvent(100))

	cases := []struct {
		meaningOfNumber string
		rotatedLog      string
		currentLog      string
		after           int64
		areMissing      bool
		numbers         []int64
	}{
		{"an event before the rotated log", rotatedLog, currentLog, 9, true, []int64{11, 12, 13, 14}},
		{"the last event before the rotated log", rotatedLog, currentLog, 10, false, []int64{11, 12, 13, 14}},
		{"an event in the rotated log", rotatedLog, currentLog, 11, false, []int64{12, 13, 14}},
		{"the last event in the rotated log", rotatedLog, currentLog, 12, false, []int64{13, 14}},
		{"the last event", rotatedLog, currentLog, 14, false, nil},
		{"a number after the last event", rotatedLog, currentLog, 15, true, []int64{11, 12, 13, 14}},
		{"an event in a deleted rotated log", "", currentLog, 11, true, []int64{13, 14}},
		{"the last event in a deleted rotated log", "", currentLog, 12, false, []int64{13, 14}},
		{"the last event before a deleted log", rotatedLog, logAfterDeletedLog, 12, true, []int64{21, 22}},
		{"the last event in a deleted log", rotatedLog, logAfterDeletedLog, 20, false, []int64{21, 22}},
		{"a kept note", keptNotes + rotatedLog, currentLog, 5, true, []int64{10, 11, 12, 13, 14}},
		{"a kept note directly before the rotated log", keptNotes + rotatedLog, currentLog, 10, false, []int64{11, 12, 13, 14}},
		{"an event in the rotated log without a current log", rotatedLog, "", 11, false, []int64{12}},
		{"0 before the first number", logWithoutNumbers, logWithFirstNumbers, 0, false, []int64{7, 8}},
		{"a number after the last event of logs that begin without numbers", logWithoutNumbers, logWithFirstNumbers, 9, true, []int64{0, 0, 7, 8}},
		{"0 without a number in the log", "", logWithoutNumbers, 0, false, nil},
		{"an event that a log without numbers does not contain", "", logWithoutNumbers, 1, true, []int64{0}},
		{"an event in a log that was deleted during a stop", rotatedLog, logAfterStop, 15, true, []int64{11, 12, 100}},
		{"an event that the user removed", rotatedLog, eventLines(t, firstEventAfter(12, 13), numberedEvent(15)), 14, true, []int64{11, 12, 13, 15}},
		{"the last event before a log that was deleted during a stop", rotatedLog, logAfterStop, 12, false, []int64{100}},
		{"an event in one of two logs that were deleted during a stop", "", onlyLogAfterStop, 15, true, []int64{100}},
		{"an event in the first lines that the user removed", "", shortenedLog, 15, true, []int64{20, 100}},
		{"the last event before the first lines that the user removed", rotatedLog, shortenedLog, 12, true, []int64{20, 100}},
		{"the first event after the lines that the user removed", rotatedLog, shortenedLog, 20, false, []int64{100}},
		{"0 before the first lines that the user removed", "", shortenedLog, 0, false, []int64{20, 100}},
		{"an event before an empty line", "", logAfterEmptyLine, 15, true, []int64{100}},
		{"an event before the first one of a rotated log with kept notes", keptNotes + rotatedLogAfterStop, eventLines(t, firstEventAfter(101, 102)), 15, true, []int64{5, 10, 100, 101, 102}},
		{"0 without a log", "", "", 0, false, nil},
		{"an event without a log", "", "", 1, true, nil},
	}
	for _, testCase := range cases {
		home := t.TempDir()
		writeEventLogs(t, home, testCase.rotatedLog, testCase.currentLog)
		document, err := readEventsAfter(home, testCase.after)
		if err != nil {
			t.Fatalf("%s: %v", testCase.meaningOfNumber, err)
		}
		if *document.EventsAreMissing != testCase.areMissing || !slices.Equal(numbersOf(document.Events), testCase.numbers) {
			t.Errorf("%s: events are missing: %t, events: %v", testCase.meaningOfNumber, *document.EventsAreMissing, numbersOf(document.Events))
		}
	}
}

// The options filter the events of the document, but last_event_number always refers to the whole log.
func TestEventsDocumentContainsTheLastNumberOfTheLog(t *testing.T) {
	rotatedLog := eventLines(t, firstEventAfter(10, 11), numberedEvent(12))
	currentLog := eventLines(t, firstEventAfter(12, 13), eventWithoutNumber())
	logWithoutNumbers := eventLines(t, eventWithoutNumber())
	cases := []struct {
		rotatedLog string
		currentLog string
		arguments  []string
		lastNumber string
	}{
		{rotatedLog, currentLog, nil, "13"},
		{rotatedLog, currentLog, []string{"--last", "1s"}, "13"},
		{rotatedLog, currentLog, []string{"--kind", "note"}, "13"},
		{rotatedLog, currentLog, []string{"--target", "Quad9"}, "13"},
		{rotatedLog, currentLog, []string{"--after", "5"}, "13"},
		{rotatedLog, currentLog, []string{"--after", "13"}, "13"},
		{rotatedLog, currentLog, []string{"--after", "14"}, "13"},
		{rotatedLog, "", nil, "12"},
		{"", logWithoutNumbers, nil, "null"},
		{"", "", nil, "null"},
	}
	for _, testCase := range cases {
		home := t.TempDir()
		writeEventLogs(t, home, testCase.rotatedLog, testCase.currentLog)
		r := runCLI(t, home, append([]string{"events", "--json"}, testCase.arguments...)...)
		requireSuccess(t, r)
		if !strings.HasSuffix(r.stdout, `"last_event_number": `+testCase.lastNumber+"\n}\n") {
			t.Errorf("deriba events --json %q: want the last number %s, got:\n%s", testCase.arguments, testCase.lastNumber, r.stdout)
		}
	}
}

// writeLogsWithKeptNotes writes the logs of an old installation. The rotated log begins with the notes 2 and
// 3 of an older log. The daemon deleted the other events of that log.
func writeLogsWithKeptNotes(t *testing.T, home string) {
	t.Helper()
	firstNote := numberedEvent(2)
	secondNote := numberedEvent(3)
	firstNote["event_kind"] = "note"
	secondNote["event_kind"] = "note"
	rotatedLog := eventLines(t, firstNote, secondNote, firstEventAfter(10, 11), numberedEvent(12))
	writeEventLogs(t, home, rotatedLog, eventLines(t, firstEventAfter(12, 13), numberedEvent(14)))
}

// A program that processes two events per run must reach the end of a log that begins with kept notes.
func TestEventsAfterInSmallParts(t *testing.T) {
	home := t.TempDir()
	writeLogsWithKeptNotes(t, home)
	lastNumber := int64(0)
	var numbers []int64
	for range 4 {
		document, err := readEventsAfter(home, lastNumber)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range document.Events[:min(2, len(document.Events))] {
			lastNumber = eventNumber(event)
			numbers = append(numbers, lastNumber)
		}
	}
	if want := []int64{2, 3, 11, 12, 13, 14}; !slices.Equal(numbers, want) {
		t.Errorf("the program received the events %v, want %v", numbers, want)
	}
}

// A program that reads only one kind of event continues after last_event_number. It must receive each event
// once and be informed once of missing events.
func TestEventsAfterTheLastNumberWithAFilter(t *testing.T) {
	for kind, wantNumbers := range map[string][]int64{"note": {3}, "alert": nil} {
		home := t.TempDir()
		writeLogsWithKeptNotes(t, home)
		lastNumber := int64(2)
		var numbers []int64
		var areMissing []bool
		for range 3 {
			document, err := readEventsAfter(home, lastNumber, "--kind", kind)
			if err != nil {
				t.Fatal(err)
			}
			if document.LastEventNumber == nil {
				t.Fatalf("--kind %s: the document does not contain the last number", kind)
			}
			numbers = append(numbers, numbersOf(document.Events)...)
			areMissing = append(areMissing, *document.EventsAreMissing)
			lastNumber = *document.LastEventNumber
		}
		if !slices.Equal(numbers, wantNumbers) || !slices.Equal(areMissing, []bool{true, false, false}) {
			t.Errorf("--kind %s: received the events %v, want %v. Events are missing: %v", kind, numbers, wantNumbers, areMissing)
		}
	}
}

// The first line of the output reports missing events. In the JSON document, a field has this purpose, but
// only with --after.
func TestEventsAfterPrintsThatEventsAreMissing(t *testing.T) {
	home := t.TempDir()
	writeEvents(t, home, firstEventAfter(10, 11), numberedEvent(12))
	stop := make(chan struct{})
	close(stop) // --follow then reads new events only once
	const sentence = "The event log no longer contains all events after event number 9.\n"
	const missingLine = `{"events_are_missing":true}` + "\n"
	cases := []struct {
		arguments []string
		firstLine string // empty if no events are missing
		numbers   []int64
	}{
		{[]string{"--after", "9"}, sentence, []int64{11, 12}},
		{[]string{"--after", "9", "--follow"}, sentence, []int64{11, 12}},
		{[]string{"--after", "9", "--follow", "--json"}, missingLine, []int64{11, 12}},
		{[]string{"--after", "9", "--follow", "--json", "--kind", "note"}, missingLine, nil},
		{[]string{"--after", "11"}, "", []int64{12}},
		{[]string{"--after", "11", "--follow"}, "", []int64{12}},
		{[]string{"--after", "11", "--follow", "--json"}, "", []int64{12}},
		{[]string{"--json"}, "", []int64{11, 12}},
	}
	for _, testCase := range cases {
		buffer := &synchronizedBuffer{}
		listEventsUntil(t, stop, buffer, home, testCase.arguments...)
		output := buffer.String()
		reportsMissingEvents := strings.Contains(output, sentence) || strings.Contains(output, "events_are_missing")
		if !strings.HasPrefix(output, testCase.firstLine) || reportsMissingEvents != (testCase.firstLine != "") {
			t.Errorf("deriba events %q: want the first line %q, got:\n%s", testCase.arguments, testCase.firstLine, output)
		}
		if !slices.Equal(numbersInOutput(output), testCase.numbers) {
			t.Errorf("deriba events %q: want the events %v, got:\n%s", testCase.arguments, testCase.numbers, output)
		}
	}
}

// A program that stops after each event and continues with its number must receive each event once, although
// the log changes in the meantime.
func TestEventsAfterContinuesThroughChangesOfTheLog(t *testing.T) {
	firstLog := eventLines(t, eventWithoutNumber(), numberedEvent(1000), numberedEvent(1001), numberedEvent(2000))
	secondLog := eventLines(t, firstEventAfter(2000, 3000), numberedEvent(4000))
	halfLine := `{"description":"Event 5000.","event_ki`
	logAfterHalfLine := secondLog + halfLine + "\n" + eventLines(t, numberedEvent(6000))
	logAfterClockWasSetBack := logAfterHalfLine + eventLines(t, numberedEvent(7000), numberedEvent(8000), numberedEvent(8001), numberedEvent(8002))
	keptNote := eventLines(t, numberedEvent(1001))
	thirdLog := eventLines(t, firstEventAfter(8002, 8003), numberedEvent(9000))
	changes := []struct {
		description string
		rotatedLog  string
		currentLog  string
		newNumbers  []int64
	}{
		{"the first log", "", firstLog, []int64{1000, 1001, 2000}},
		{"a rotation", firstLog, secondLog, []int64{3000, 4000}},
		{"half a line after a power failure", firstLog, secondLog + halfLine, nil},
		{"the next events after half a line", firstLog, logAfterHalfLine + eventLines(t, numberedEvent(7000)), []int64{6000, 7000}},
		{"a clock that was set back", firstLog, logAfterClockWasSetBack, []int64{8000, 8001, 8002}},
		{"a rotation that keeps a note", keptNote + logAfterClockWasSetBack, thirdLog, []int64{8003, 9000}},
	}
	home := t.TempDir()
	lastNumber := int64(0)
	for _, change := range changes {
		writeEventLogs(t, home, change.rotatedLog, change.currentLog)
		var numbers []int64
		// The limit is one event higher than expected, so that additional events are detected.
		for len(numbers) <= len(change.newNumbers) {
			document, err := readEventsAfter(home, lastNumber)
			if err != nil {
				t.Fatalf("%s: %v", change.description, err)
			}
			if *document.EventsAreMissing {
				t.Fatalf("%s: events are missing after event %d", change.description, lastNumber)
			}
			if len(document.Events) == 0 {
				break
			}
			lastNumber = eventNumber(document.Events[0])
			numbers = append(numbers, lastNumber)
		}
		if !slices.Equal(numbers, change.newNumbers) {
			t.Errorf("%s: want the events %v, got %v", change.description, change.newNumbers, numbers)
		}
	}
}

// Two programs read the events concurrently while the daemon writes and rotates the log. One of them stops
// after each event, and the other one follows the log. Both must receive each event once.
func TestEventsAfterWithTwoReadersDuringRotations(t *testing.T) {
	shortenFollowPollInterval(t)
	const eventCount = 200
	const eventsPerLog = 10
	home := t.TempDir()
	outputs := []*synchronizedBuffer{{}, {}}
	stop := make(chan struct{})
	var readers sync.WaitGroup
	stopReaders := sync.OnceFunc(func() {
		close(stop)
		readers.Wait()
	})
	t.Cleanup(stopReaders)
	readers.Go(func() {
		readOneEventPerRun(t, stop, outputs[0], home)
	})
	readers.Go(func() {
		listEventsUntil(t, stop, outputs[1], home, "--after", "0", "--follow")
	})

	var wantNumbers []int64
	for firstNumber := int64(1); firstNumber < eventCount; firstNumber += eventsPerLog {
		writeEvents(t, home, firstEventAfter(firstNumber-1, firstNumber))
		wantNumbers = append(wantNumbers, firstNumber)
		for number := firstNumber + 1; number < firstNumber+eventsPerLog; number++ {
			writeEvents(t, home, numberedEvent(number))
			wantNumbers = append(wantNumbers, number)
		}
		// The rotation deletes the events of the previous log. Both readers have read them once they have printed
		// an event of the current log.
		for _, output := range outputs {
			waitForOutput(t, output, fmt.Sprintf("Event %d.", firstNumber))
		}
		rotateEventLog(t, home)
	}
	for _, output := range outputs {
		waitForOutput(t, output, fmt.Sprintf("Event %d.", eventCount))
	}
	stopReaders()
	for index, output := range outputs {
		if numbers := numbersInOutput(output.String()); !slices.Equal(numbers, wantNumbers) {
			t.Errorf("reader %d received the events %v", index, numbers)
		}
	}
}

// readOneEventPerRun runs `deriba events --after` repeatedly until stop is closed. Each run continues after
// the first event of the previous run.
func readOneEventPerRun(t *testing.T, stop <-chan struct{}, output *synchronizedBuffer, home string) {
	lastNumber := int64(0)
	for {
		select {
		case <-stop:
			return
		default:
		}
		document, err := readEventsAfter(home, lastNumber)
		if err != nil {
			t.Error(err)
			return
		}
		if *document.EventsAreMissing {
			t.Errorf("events are missing after event %d", lastNumber)
			return
		}
		if len(document.Events) > 0 {
			lastNumber = eventNumber(document.Events[0])
			fmt.Fprintln(output, document.Events[0]["description"])
		}
	}
}

func TestEventsPrintTheDocumentedForms(t *testing.T) {
	const heading = "`deriba events`"
	home := t.TempDir()
	numberAndTime := map[string]any{"event_number": 7, "occurred_at_iso8601": "2026-12-20T14:55:57Z"}
	writeEvents(t, home, loggedEvent(60, "note", "The technician replaced the modem.", numberAndTime))
	r := runCLI(t, home, "events", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", heading, 0)

	details := map[string]any{"event_number": 8, "occurred_at_iso8601": "2026-12-20T14:56:41Z", "reason": "stopped"}
	writeEvents(t, home, loggedEvent(30, "daemon_stopped", "The recorder stopped.", details))
	r = runCLI(t, home, "events", "--after", "7", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", heading, 1)

	// The log does not contain the events 4 to 6.
	stop := make(chan struct{})
	close(stop)
	output := &synchronizedBuffer{}
	listEventsUntil(t, stop, output, home, "--after", "3", "--follow", "--json")
	firstLine, _, _ := strings.Cut(output.String(), "\n")
	requireDocumentedForm(t, firstLine, "json.md", heading, 2)
}

func TestTheDocumentationListsTheKindsOfEvents(t *testing.T) {
	documentation, err := os.ReadFile(filepath.Join("..", "..", "..", "wiki", "api.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, events, _ := strings.Cut(string(documentation), "\n## Events\n")
	var documentedKinds []string
	for _, row := range regexp.MustCompile("(?m)^\\| (`.*?) \\|").FindAllStringSubmatch(events, -1) {
		if row[1] != "`event_kind`" {
			documentedKinds = append(documentedKinds, strings.Split(strings.Trim(row[1], "`"), "`, `")...)
		}
	}
	slices.Sort(documentedKinds)
	knownKinds := slices.Sorted(slices.Values(eventKinds))
	if !slices.Equal(documentedKinds, knownKinds) {
		t.Errorf("wiki/api.md lists the kinds\n%q\nwant\n%q", documentedKinds, knownKinds)
	}
}
