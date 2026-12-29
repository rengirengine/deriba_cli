package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"deriba/internal/safefile"
)

type State string

const (
	StateRunning State = "running"
	StateDone    State = "done"
	StateFailed  State = "failed"
	StateRefused State = "refused"
	StateStopped State = "stopped"
)

// Reason explains the state of a task to the server.
type Reason string

const (
	ReasonNotAllowed   Reason = "not_allowed"
	ReasonNotInstalled Reason = "not_installed"
	ReasonNotSignedIn  Reason = "not_signed_in"
	ReasonPersonalPlan Reason = "personal_plan"
	ReasonTooMany      Reason = "too_many"
	ReasonTimeout      Reason = "timeout"
	ReasonNoProposal   Reason = "no_proposal"
	ReasonFailed       Reason = "failed"
)

// Task is the local record of a task.
type Task struct {
	ID    string `json:"id"`
	Agent Name   `json:"agent"`
	Level Level  `json:"level"`
	// Of is the ID of the earlier task whose proposal this task implements. Text is then the proposal.
	Of     string `json:"of"`
	Text   string `json:"text"`
	Folder string `json:"folder"`

	State    State  `json:"state"`
	Reason   Reason `json:"reason"`
	Answer   string `json:"answer"`
	Proposal string `json:"proposal"`
	// IsReported is true after the server has accepted the result.
	IsReported         bool  `json:"is_reported"`
	StartedUnixSeconds int64 `json:"started_unix_seconds"`
	EndedUnixSeconds   int64 `json:"ended_unix_seconds"`
}

const (
	// timeOfMemory is how long the Mac stores a task, and how long its proposal is valid.
	timeOfMemory = 24 * time.Hour
	// longestHistory is the size limit in bytes. The tasks of one day require less.
	longestHistory = 1 << 26
)

// History is the file with the tasks of the last 24 hours. Only the user can read it.
type History struct {
	Path string
}

// Read returns the tasks of the last 24 hours, the oldest first.
func (history History) Read(now time.Time) ([]Task, error) {
	content, err := safefile.Read(history.Path, longestHistory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tasks []Task
	err = json.Unmarshal(content, &tasks)
	if err != nil {
		return nil, fmt.Errorf("the file %s with the tasks of the last 24 hours is damaged (%w). Delete the file to continue", history.Path, err)
	}
	return slices.DeleteFunc(tasks, func(task Task) bool {
		return now.Sub(time.Unix(task.StartedUnixSeconds, 0)) > timeOfMemory
	}), nil
}

// Put adds the task or replaces the entry with the same ID.
func (history History) Put(task Task, now time.Time) error {
	tasks, err := history.Read(now)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(tasks, func(known Task) bool { return known.ID == task.ID })
	if index < 0 {
		tasks = append(tasks, task)
	} else {
		tasks[index] = task
	}
	return writePrivately(history.Path, tasks)
}

// Delete deletes all tasks. The company can then no longer request the implementation of an earlier proposal.
func (history History) Delete() error {
	err := os.Remove(history.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
