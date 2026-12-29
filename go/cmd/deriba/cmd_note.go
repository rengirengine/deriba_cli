package main

// `deriba note` records a note of the user in the event log of the daemon. The charts display it at its time.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const noteUsage = `usage: deriba note [--json] TEXT...

After a restart of your router or a call with your internet provider (ISP), add
a note with the current time. Deriba marks this time in the charts, where you
can compare the measurements before and after it. ` + "`deriba events`" + ` lists all
notes.

The TEXT consists of one line with at most 500 characters. The recorder, the
background program of Deriba, must be running, because it writes the note to its
event log.

options:
  --json  print the stored event as JSON`

// maximumNoteCharacters is the limit of the daemon for descriptions in POST /v1/events.
const maximumNoteCharacters = 500

func runNote(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("note")
	outputJSON := flagSet.Bool("json", false, "")
	words, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, noteUsage, problem)
	}
	text := strings.TrimSpace(strings.Join(words, " "))
	problem = checkNoteText(text)
	if problem != nil {
		return printUsageProblem(invocation, noteUsage, problem)
	}
	event, err := newDaemonClient(invocation.paths.DaemonSocket.Path).recordEvent("note", text, nil)
	if err != nil {
		return printFailure(invocation, "the note was not added, because %s", describeRecordEventError(err))
	}
	if *outputJSON {
		return printJSON(invocation, event)
	}
	occurredAtUnixSeconds, _ := eventUnixSeconds(event)
	fmt.Fprintf(invocation.stdout, "Deriba added the note \"%s\" at %s.\n", text, localClock(occurredAtUnixSeconds))
	return exitSuccess
}

// checkNoteText returns a usage problem if the daemon would reject the text.
func checkNoteText(text string) *usageProblem {
	if text == "" {
		return newUsageProblem("note requires the TEXT of the note, such as \"Restarted the router\"")
	}
	if utf8.RuneCountInString(text) > maximumNoteCharacters {
		return newUsageProblem("the note has %d characters. Shorten it to at most %d characters", utf8.RuneCountInString(text), maximumNoteCharacters)
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		return newUsageProblem("the note contains a line break or another control character. Write the note in one line without control characters")
	}
	return nil
}

// recordEventRequest is the body of POST /v1/events.
type recordEventRequest struct {
	EventKind   string         `json:"event_kind"`
	Description string         `json:"description"`
	Details     map[string]any `json:"details,omitempty"`
}

// recordEventAnswer is the response of the daemon to POST /v1/events.
type recordEventAnswer struct {
	Event map[string]any `json:"event"`
}

// recordEvent asks the daemon to add an event to its event log (POST /v1/events). It returns the recorded
// event with the time that the daemon set.
func (client *daemonClient) recordEvent(eventKind string, description string, details map[string]any) (map[string]any, error) {
	var answer recordEventAnswer
	request := recordEventRequest{EventKind: eventKind, Description: description, Details: details}
	err := client.requestWithBody(http.MethodPost, "/v1/events", request, &answer)
	if err != nil {
		return nil, err
	}
	if answer.Event == nil {
		return nil, errors.New("the response of the recorder does not contain the new event")
	}
	if eventNumber(answer.Event) == 0 {
		// The daemon assigns numbers only to the events in its log.
		return nil, errors.New("the recorder could not write to its event log. You can find the reason in the recorder log (see `deriba config paths`)")
	}
	return answer.Event, nil
}

func describeRecordEventError(err error) string {
	var refusal *daemonRefusal
	if errors.As(err, &refusal) && refusal.errorMessage != "" {
		return refusal.errorMessage
	}
	return err.Error()
}
