// Package assistant answers messages of the user and recommends repairs.
//
// The answer comes from a language model: Claude or ChatGPT with the API key of the company or of the user, or
// Apple's model on this Mac. Models cannot run commands. They return a Choice with one of a fixed set of actions,
// which the program validates before it shows a button. Simple commands such as "undo" do not require a
// language model.
package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"deriba/internal/repair"
	"deriba/internal/textfmt"
)

type Action string

const (
	ActionNone Action = "none"
	// ActionRepair shows the button for a repair.
	ActionRepair Action = "repair"
	ActionUndo   Action = "undo"
	// ActionPause pauses automatic repairs until a specified time.
	ActionPause    Action = "pause"
	ActionContinue Action = "continue"
	// ActionNever forbids a repair. ActionOffer allows it again.
	ActionNever Action = "never"
	ActionOffer Action = "offer"
	// ActionAlone allows a repair to run automatically. The user must confirm this rule.
	ActionAlone Action = "alone"
	// ActionRules lists the permissions of the user.
	ActionRules Action = "rules"
	// ActionReport creates a report for the internet provider.
	ActionReport Action = "report"
)

var actions = []Action{
	ActionNone, ActionRepair, ActionUndo, ActionPause, ActionContinue, ActionNever, ActionOffer, ActionAlone, ActionRules, ActionReport,
}

// Source is the origin of a choice.
type Source string

const (
	SourceWords   Source = "words"
	SourceClaude  Source = "claude"
	SourceChatGPT Source = "chatgpt"
	SourceApple   Source = "apple"
)

// Choice is an answer. Language models return it as JSON that matches schema.
type Choice struct {
	// Answer contains one or two sentences for the user.
	Answer string `json:"answer"`
	Action Action `json:"action"`
	// Repair is set for the actions repair, never, offer and alone. Models return "none" for the other actions.
	Repair repair.ID `json:"repair"`
	// Until is the end of a pause in local time, such as "2026-12-28T08:00". It is empty for the other actions.
	Until string `json:"until"`

	Source Source `json:"-"`
}

// noRepair is the JSON value for a choice without a repair.
const noRepair repair.ID = "none"

const (
	timeLayout = "2006-01-02T15:04"
	// longestAnswer is the maximum number of characters, in order to reject faulty answers. Valid answers have
	// about two sentences.
	longestAnswer = 600
	// longestPause prevents a typing mistake from pausing the repairs for years.
	longestPause = 366 * 24 * time.Hour
)

// ErrBroken is returned if an answer does not match the schema or is not possible in the current situation.
var ErrBroken = errors.New("Deriba cannot use the answer of the language model")

// schema returns the JSON schema of a choice. It must be identical for all requests, so that the API can
// cache it.
func schema() map[string]any {
	repairs := []string{string(noRepair)}
	for _, entry := range repair.Table {
		repairs = append(repairs, string(entry.ID))
	}
	names := make([]string, 0, len(actions))
	for _, action := range actions {
		names = append(names, string(action))
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"answer": map[string]any{"type": "string", "description": "The cause and the next step."},
			"action": map[string]any{"type": "string", "enum": names},
			"repair": map[string]any{"type": "string", "enum": repairs, "description": "For the actions repair, never, offer and alone. Otherwise none."},
			"until":  map[string]any{"type": "string", "description": "For the action pause: a local time such as 2026-12-28T08:00. Otherwise empty."},
		},
		"required":             []string{"answer", "action", "repair", "until"},
		"additionalProperties": false,
	}
}

// readChoice decodes and validates the answer of a language model. It does not correct invalid answers.
func readChoice(text string, request Request, source Source) (Choice, error) {
	var choice Choice
	err := json.Unmarshal([]byte(text), &choice)
	if err != nil {
		return Choice{}, fmt.Errorf("%w: %w", ErrBroken, err)
	}
	if choice.Repair == noRepair {
		choice.Repair = ""
	}
	choice.Answer = plainAnswer(request.Names.Restore(choice.Answer))
	choice.Source = source
	return choice, choice.check(request)
}

// plainAnswer removes control characters except for line breaks, because they could move the cursor of a
// terminal.
func plainAnswer(text string) string {
	var lines []string
	for line := range strings.Lines(strings.TrimSpace(text)) {
		lines = append(lines, strings.TrimSpace(textfmt.Printable(line)))
	}
	return strings.Join(lines, "\n")
}

func (choice Choice) check(request Request) error {
	switch {
	case choice.Answer == "" || utf8.RuneCountInString(choice.Answer) > longestAnswer:
		return fmt.Errorf("%w: \"answer\" has %d characters instead of 1 to %d", ErrBroken, utf8.RuneCountInString(choice.Answer), longestAnswer)
	case !slices.Contains(actions, choice.Action):
		return fmt.Errorf("%w: the action %q is unknown", ErrBroken, choice.Action)
	}
	switch choice.Action {
	case ActionRepair:
		if !slices.ContainsFunc(request.Case.PossibleRepairs, func(possible PossibleRepair) bool { return possible.Repair == choice.Repair }) {
			return fmt.Errorf("%w: the repair %q is not one of \"possible_repairs\"", ErrBroken, choice.Repair)
		}
	case ActionNever, ActionOffer, ActionAlone:
		entry, isKnown := repair.Find(choice.Repair)
		if !isKnown || choice.Action == ActionAlone && !entry.MayRunAlone {
			return fmt.Errorf("%w: the action %s is not possible for the repair %q", ErrBroken, choice.Action, choice.Repair)
		}
	case ActionPause:
		until, err := choice.End()
		if err != nil || !until.After(request.Now) || until.Sub(request.Now) > longestPause {
			return fmt.Errorf("%w: a pause cannot end at %q, only at a local time within the next year, such as 2026-12-28T08:00", ErrBroken, choice.Until)
		}
	}
	return nil
}

// askAgain returns the message to a language model after an invalid answer.
func askAgain(reason error) string {
	return "Deriba cannot use this answer: " + strings.TrimPrefix(reason.Error(), ErrBroken.Error()+": ") + ". Answer again."
}

// End returns the end of a pause.
func (choice Choice) End() (time.Time, error) {
	return time.ParseInLocation(timeLayout, choice.Until, time.Local)
}
