package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Name identifies an agent in the messages of the server. It is also the file name of the program.
type Name string

const (
	Claude Name = "claude"
	Codex  Name = "codex"
)

func Names() []Name { return []Name{Claude, Codex} }

func (name Name) Title() string {
	if name == Codex {
		return "Codex"
	}
	return "Claude Code"
}

// Toolbox contains the paths and variables that the agents need.
type Toolbox struct {
	// Deriba is the path of this program, whose command mcp gives the agents access to the measurements.
	Deriba string
	// Variables is the environment of the agents. It replaces the environment of the shell, which can contain
	// secrets.
	Variables map[string]string
	// Processes is the path of the file with the processes of the current run, which EndLeftovers reads.
	Processes string
}

// Problem explains why an agent cannot perform a task.
type Problem struct {
	Reason Reason
	Text   string
}

func (problem Problem) Error() string { return problem.Text }

// timeoutOfSignIn is the time limit for checking whether the user is signed in.
const timeoutOfSignIn = 30 * time.Second

// Installed returns the agents that are installed and permitted.
func (permission Permission) Installed() []Name {
	return slices.DeleteFunc(Names(), func(name Name) bool {
		_, err := permission.program(name)
		return err != nil
	})
}

// program returns the path of an agent, or a Problem if another user could have changed the file.
func (permission Permission) program(name Name) (string, error) {
	path, isKnown := permission.Programs[name]
	if !isKnown {
		return "", Problem{ReasonNotInstalled, "it is not installed on this Mac. Install it, then run `deriba agents allow` again with the same options"}
	}
	_, err := checkPath(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", Problem{ReasonNotInstalled, fmt.Sprintf("the program %s no longer exists. Install it again, then run `deriba agents allow` with the same options", path)}
	case err != nil:
		return "", Problem{ReasonNotInstalled, err.Error()}
	}
	return path, nil
}

// Check returns a Problem if the agent is currently not usable.
func (toolbox Toolbox) Check(ctx context.Context, name Name, permission Permission) error {
	program, err := permission.program(name)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, timeoutOfSignIn)
	defer stop()
	if name == Claude {
		return toolbox.checkClaude(ctx, program)
	}
	if permission.Folder == "" {
		return Problem{ReasonNotAllowed, "it requires a folder. Select the folder with `deriba agents allow --folder DIRECTORY`, unless your company selects the folder on this Mac"}
	}
	return toolbox.checkCodex(ctx, program)
}

type answer struct {
	Answer   string `json:"answer"`
	Proposal string `json:"proposal"`
}

// schemaOfAnswer separates the findings of the agents from the changes that they propose.
const schemaOfAnswer = `{"type":"object","properties":{` +
	`"answer":{"type":"string","description":"What you found or did, in plain words"},` +
	`"proposal":{"type":"string","description":"The exact change that a person can approve, or an empty text"}},` +
	`"required":["answer","proposal"],"additionalProperties":false}`

// run executes a prompt. Without a folder, the agent works in an empty temporary directory.
func (toolbox Toolbox) run(ctx context.Context, name Name, permission Permission, level Level, order string) (answer, error) {
	program, err := permission.program(name)
	if err != nil {
		return answer{}, err
	}
	desk, err := os.MkdirTemp("", "deriba-task-")
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = os.RemoveAll(desk) }()
	if name == Claude {
		return toolbox.runClaude(ctx, program, permission.Folder, desk, level, order)
	}
	return toolbox.runCodex(ctx, program, permission.Folder, desk, level, order)
}

// process prepares a run of an agent. In PATH, the programs of macOS come first. The directory of the agent
// follows, because some installations require another program in the same directory.
func (toolbox Toolbox) process(program string, arguments ...string) process {
	environment := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin:" + filepath.Dir(program)}
	for name, value := range toolbox.Variables {
		environment = append(environment, name+"="+value)
	}
	return process{program: program, arguments: arguments, environment: environment, family: toolbox.Processes}
}

// measurements returns the tools of `deriba mcp` that only read the measurements of this Mac. The other tools
// contact a website that the agent chooses, or open a window.
func measurements() []string {
	return []string{"get_card", "look_at_time", "list_problems", "list_hops", "write_report"}
}

// inJSON encodes a value for a setting. Both agents accept JSON strings and lists.
func inJSON(value any) string {
	content, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("invariant: %T cannot be encoded as JSON: %v", value, err))
	}
	return string(content)
}
