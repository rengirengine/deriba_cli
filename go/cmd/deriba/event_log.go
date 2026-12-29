package main

// This file reads the event log of the daemon for `deriba events`. With --follow, eventLogFollower continues
// to read after the daemon has rotated the log or the user has changed it.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

// maximumEventLineBytes is the longest line of the event log that `deriba events` reads. The events of the
// daemon are far shorter.
const maximumEventLineBytes = 1024 * 1024

// eventLogFollower reads the lines that the daemon appends to the event log. It keeps the log open to read
// the rest of it after the daemon renamed it during a rotation. It then continues in the new log after
// lastNumber.
type eventLogFollower struct {
	path        string
	file        *os.File // nil until the log contains an event
	partialLine []byte   // the start of a line that the daemon is still writing
	lastNumber  int64    // the last number that was read, 0 before the first one
}

// readHistory returns the events of both logs since sinceUnixSeconds in the order of the logs. readNewEvents
// continues after the last event.
func (follower *eventLogFollower) readHistory(sinceUnixSeconds int64) ([]map[string]any, error) {
	previousEvents, currentEvents, err := follower.readBothLogs()
	events := slices.Concat(previousEvents, currentEvents)
	follower.lastNumber = lastEventNumber(events)
	events = slices.DeleteFunc(events, func(event map[string]any) bool {
		return eventOccurredBefore(event, sinceUnixSeconds)
	})
	return events, err
}

// readHistoryAfter returns the events of both logs after the given number in the order of the logs (see
// laterEvents). The second result is true if some of these events are missing. readNewEvents continues after
// the last event.
func (follower *eventLogFollower) readHistoryAfter(after int64) ([]map[string]any, bool, error) {
	previousEvents, currentEvents, err := follower.readBothLogs()
	follower.lastNumber = max(lastEventNumber(previousEvents), lastEventNumber(currentEvents))
	events, areMissing := laterEvents(previousEvents, currentEvents, after)
	return events, areMissing, err
}

// readNewEvents returns the events that the daemon recorded since the last call. The second result is true if
// earlier events are missing. After a rotation, the function first returns the rest of the old log, and the
// next call continues in the new log.
func (follower *eventLogFollower) readNewEvents() ([]map[string]any, bool, error) {
	// The check must precede the read. Otherwise, the follower would miss an event that the daemon appended
	// after the read and before it renamed the log.
	isReplaced, err := follower.logIsReplaced()
	if err != nil {
		return nil, false, err
	}
	events, err := follower.readToEnd()
	if err != nil || len(events) > 0 || !isReplaced {
		return events, false, err
	}
	follower.close()
	return follower.readReplacedLog()
}

// readReplacedLog reads both logs again after the daemon rotated the log or the user changed it. It returns
// the events after lastNumber (see laterEvents). The second result is true if some of these events are
// missing. The follower continues after the highest number in the logs, which can be lower than the previous
// one. It then repeats events if a program is still writing them to the log again.
func (follower *eventLogFollower) readReplacedLog() ([]map[string]any, bool, error) {
	previousEvents, currentEvents, err := follower.readBothLogs()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	if len(currentEvents) == 0 {
		// The follower waits for the first event of the new log, because this event shows whether earlier events
		// are missing.
		return nil, false, nil
	}
	lastReadNumber := follower.lastNumber
	follower.lastNumber = max(lastEventNumber(previousEvents), lastEventNumber(currentEvents))
	if lastReadNumber == 0 {
		// The follower has not read a numbered event yet, so it cannot miss any.
		return append(previousEvents, currentEvents...), false, nil
	}
	events, areMissing := laterEvents(previousEvents, currentEvents, lastReadNumber)
	return events, areMissing, nil
}

// readBothLogs returns the events of the previous log and those of the current log. The error is
// os.ErrNotExist if neither of them exists. The function opens the current log before it reads the previous
// one, and it starts again if the daemon rotates the log in the meantime. If the current log contains an
// event, it remains open for readNewEvents, and partialLine contains its unfinished last line. The function
// closes a log without events, so that readReplacedLog can later compare its first event with lastNumber.
func (follower *eventLogFollower) readBothLogs() ([]map[string]any, []map[string]any, error) {
	for {
		current, err := os.Open(follower.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		follower.file = current
		previousEvents, err := readLog(rotatedEventLogPath(follower.path))
		previousMissing := errors.Is(err, os.ErrNotExist)
		if err != nil && !previousMissing {
			return nil, nil, err
		}
		isReplaced, err := follower.logIsReplaced()
		if err != nil {
			return nil, nil, err
		}
		if isReplaced {
			follower.close()
			continue
		}
		if current == nil {
			if previousMissing {
				return nil, nil, os.ErrNotExist
			}
			return previousEvents, nil, nil
		}
		currentEvents, partialLine, err := readEvents(current)
		follower.partialLine = partialLine
		if len(currentEvents) == 0 {
			follower.close()
		}
		return previousEvents, currentEvents, err
	}
}

// laterEvents returns the events of the two logs after the given number. The second result is true if some of
// these events are missing.
//
// If the logs should contain the number but do not, the function returns all events. In this case, the user
// has deleted a log or restored an older copy of it, and the new events can have lower numbers.
func laterEvents(previousEvents []map[string]any, currentEvents []map[string]any, after int64) ([]map[string]any, bool) {
	previous := numbersOfLog(previousEvents)
	current := numbersOfLog(currentEvents)
	numberBefore := previous.before
	if current.before > previous.last {
		// The previous log does not exist, or a log between the two was deleted.
		numberBefore = current.before
	}
	events := slices.Concat(previousEvents, currentEvents)
	isKnown := slices.ContainsFunc(events, func(event map[string]any) bool { return eventNumber(event) == after })
	if after > numberBefore && !isKnown {
		return events, true
	}
	areMissing := after < numberBefore || previous.leaveOut(after) || current.leaveOut(after)
	return eventsAfter(events, after), areMissing
}

// logNumbers contains the event numbers that reveal missing events.
type logNumbers struct {
	before int64 // the last number before the log, 0 if the log does not contain it
	first  int64 // the number of the first event, without those of older logs
	last   int64
}

// numbersOfLog returns the numbers of a log. The first event of a log contains the last number before the log
// in the field follows_event_number. The previous log begins with notes and load tests of older logs, which
// keep their fields. Therefore, the last event with this field is the actual first event of the log. The
// field is missing in logs whose first lines the user removed.
func numbersOfLog(events []map[string]any) logNumbers {
	numbers := logNumbers{last: lastEventNumber(events)}
	for _, event := range events {
		numberBefore, isFirstOfLog := event["follows_event_number"].(float64)
		if isFirstOfLog {
			numbers.before = int64(numberBefore)
		}
		if isFirstOfLog || numbers.first == 0 {
			numbers.first = eventNumber(event)
		}
	}
	return numbers
}

// leaveOut returns true if the number lies between the last number before the log and the first number in it.
// Events with such numbers were removed.
func (numbers logNumbers) leaveOut(number int64) bool {
	return numbers.before < number && number < numbers.first
}

// lastEventNumber returns the highest number of the events, or 0 if they do not have numbers.
func lastEventNumber(events []map[string]any) int64 {
	lastNumber := int64(0)
	for _, event := range events {
		lastNumber = max(lastNumber, eventNumber(event))
	}
	return lastNumber
}

func eventsAfter(events []map[string]any, after int64) []map[string]any {
	var laterEvents []map[string]any
	for _, event := range events {
		if eventNumber(event) > after {
			laterEvents = append(laterEvents, event)
		}
	}
	return laterEvents
}

// eventNumber returns 0 for an event without a number. A line that the user edited can lack its number.
func eventNumber(event map[string]any) int64 {
	number, _ := event["event_number"].(float64)
	return int64(number)
}

// readToEnd returns the events that were appended to the open log. It keeps
// an unfinished last line for the next call.
func (follower *eventLogFollower) readToEnd() ([]map[string]any, error) {
	if follower.file == nil {
		return nil, nil
	}
	data, err := io.ReadAll(follower.file)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", follower.path, err)
	}
	data = append(follower.partialLine, data...)
	lastNewline := bytes.LastIndexByte(data, '\n')
	follower.partialLine = slices.Clone(data[lastNewline+1:])
	var events []map[string]any
	for line := range bytes.SplitSeq(data[:lastNewline+1], []byte("\n")) {
		if event, isEvent := decodeEvent(line); isEvent {
			events = append(events, event)
		}
	}
	follower.lastNumber = max(follower.lastNumber, lastEventNumber(events))
	return events, nil
}

// logIsReplaced returns true if the path of the event log refers to another file than the open one or if the
// open file became shorter. Without an open file, it returns true if the log contains an event. It does not
// detect that the user emptied the log if the log has reached its former size again since the last call.
func (follower *eventLogFollower) logIsReplaced() (bool, error) {
	if follower.file == nil {
		events, err := readLog(follower.path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return len(events) > 0, err
	}
	pathInfo, err := os.Stat(follower.path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	openInfo, err := follower.file.Stat()
	if err != nil {
		return false, err
	}
	readBytes, err := follower.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return false, err
	}
	return !os.SameFile(openInfo, pathInfo) || openInfo.Size() < readBytes, nil
}

func (follower *eventLogFollower) close() {
	if follower.file != nil {
		// An error of Close is irrelevant, because the log was opened only for reading.
		follower.file.Close()
		follower.file = nil
	}
}

// rotatedEventLogPath is the path to which the daemon renames the event log before the log exceeds 4 MiB
// (see EventLogFile.RotatedPathOf in csharp/src/Events).
func rotatedEventLogPath(eventLogPath string) string {
	return eventLogPath + ".1"
}

func readLog(path string) ([]map[string]any, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	events, _, err := readEvents(file)
	return events, err
}

// readEvents returns the events of all complete lines and the unfinished last line.
func readEvents(eventLog *os.File) ([]map[string]any, []byte, error) {
	var events []map[string]any
	lineNumber := 0
	reader := bufio.NewReader(eventLog)
	for {
		line, err := reader.ReadBytes('\n')
		lineNumber++
		if errors.Is(err, io.EOF) {
			return events, line, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("cannot read %s: %w", eventLog.Name(), err)
		}
		if len(line) > maximumEventLineBytes {
			return nil, nil, fmt.Errorf("cannot read %s, because line %d is longer than %d bytes", eventLog.Name(), lineNumber, maximumEventLineBytes)
		}
		if event, isEvent := decodeEvent(line); isEvent {
			events = append(events, event)
		}
	}
}

// decodeEvent returns false for lines that are not JSON objects.
func decodeEvent(line []byte) (map[string]any, bool) {
	var event map[string]any
	err := json.Unmarshal(line, &event)
	return event, err == nil && event != nil
}
