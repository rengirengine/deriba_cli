package main

// This file stores the last question of the user (see `deriba ask`) and its answer for a few minutes, so that
// the user can continue with a question such as "why?" or "and yesterday?".

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"deriba/internal/assistant"
)

// timeOfExchange limits how long a new question can refer to the previous one.
const timeOfExchange = 10 * time.Minute

// storedExchange is the content of the file.
type storedExchange struct {
	assistant.Exchange
	UnixSeconds int64 `json:"unix_seconds"`
}

func (desk *repairDesk) exchangePath() string {
	return filepath.Join(desk.invocation.paths.OwnStateDirectory.Path, "last_question.json")
}

// lastExchange returns the previous question and its answer, or nil if they are older than timeOfExchange.
func (desk *repairDesk) lastExchange(now time.Time) *assistant.Exchange {
	var stored storedExchange
	content, err := os.ReadFile(desk.exchangePath())
	if err != nil || json.Unmarshal(content, &stored) != nil {
		return nil
	}
	age := now.Sub(time.Unix(stored.UnixSeconds, 0))
	if age < 0 || age > timeOfExchange {
		return nil
	}
	return &stored.Exchange
}

// rememberExchange writes a file that only the current user can read.
func (desk *repairDesk) rememberExchange(now time.Time, text string, choice assistant.Choice) error {
	exchange := assistant.Exchange{Text: text, Answer: choice.Answer, Action: choice.Action, Repair: choice.Repair}
	content, err := json.Marshal(storedExchange{Exchange: exchange, UnixSeconds: now.Unix()})
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(desk.exchangePath()), 0o700)
	if err != nil {
		return err
	}
	return os.WriteFile(desk.exchangePath(), content, 0o600)
}
