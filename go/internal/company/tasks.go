package company

import (
	"context"
	"net/url"
)

// These are the URL paths for the tasks of Claude Code and Codex. The recorder that is installed for all
// users forwards requests to both.
const (
	PathOfNextTask = "/mac/tasks/next"
	pathOfTasks    = "/mac/tasks/"
)

func PathOfTaskResult(id string) string { return pathOfTasks + url.PathEscape(id) + "/result" }

// TaskQuestion requests the next task. While a task is running, it also reports to the server that the task
// is still active.
type TaskQuestion struct {
	User string `json:"user"`
	// Agents contains the names of the installed agents.
	Agents []string `json:"agents"`
	Level  string   `json:"level"`
	// Running is the ID of the current task, or empty.
	Running string `json:"running"`
}

type TaskReply struct {
	// Task is nil if there is no new task.
	Task *Task `json:"task"`
	// Stop is true if the current task must be stopped.
	Stop        bool  `json:"stop"`
	NextSeconds int64 `json:"next_seconds"`
}

// Task is a task for Claude Code or Codex.
type Task struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
	Level string `json:"level"`
	Text  string `json:"text"`
	// Of is the ID of the earlier task whose proposal this task implements. Text is then empty.
	Of string `json:"of"`
	// ProposalSHA256 is the hexadecimal digest of the proposal that the administrator approved.
	ProposalSHA256 string `json:"proposal_sha256"`
}

type TaskResult struct {
	State    string `json:"state"`
	Answer   string `json:"answer"`
	Proposal string `json:"proposal"`
	// Reason is an agents.Reason. It is empty for a completed task.
	Reason string `json:"reason"`
}

func (client *Client) NextTask(ctx context.Context, question TaskQuestion) (TaskReply, error) {
	var reply TaskReply
	err := client.post(ctx, PathOfNextTask, question, &reply)
	return reply, err
}

func (client *Client) EndTask(ctx context.Context, id string, result TaskResult) error {
	var reply struct{}
	return client.post(ctx, PathOfTaskResult(id), result, &reply)
}
