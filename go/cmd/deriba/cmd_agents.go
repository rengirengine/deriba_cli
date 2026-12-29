package main

// `deriba agents` controls whether the company can send tasks to Claude Code or Codex on the computer of the
// user.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"deriba/internal/agents"
	"deriba/internal/company"
)

const agentsUsage = `usage: deriba agents
       deriba agents allow [--folder DIRECTORY] [--changes] [--yes]
       deriba agents forbid

Allow the administrators of your company to send tasks to Claude Code or Codex
on this Mac, for example to find the cause of an error. They cannot send tasks
until you or a configuration profile of your company gives this permission.
Without a subcommand, the command prints the current permission and the tasks of
the last 24 hours with their answers.

Claude Code and Codex use the accounts at Anthropic and OpenAI that are signed
in on this Mac. They can read the measurements of Deriba and, if you select a
folder, the files in it. Codex requires a folder and can read all files of your
user account. The administrators who can send tasks can also read the answers,
which can contain parts of these files.

` + "`deriba agents forbid`" + ` stops the current task, deletes the list of tasks and
prohibits new ones, even if a configuration profile allows them.

options:
  --folder DIRECTORY  allow Claude Code and Codex to read the files in this
                      folder
  --changes           also allow them to change files in this folder after an
                      administrator has read and approved the exact change
  --yes               give the permission without a question`

func agentsSubcommands() []command {
	return []command{
		{name: "allow", usage: agentsUsage, run: runAgentsAllow},
		{name: "forbid", usage: agentsUsage, run: runAgentsForbid},
		{name: "serve", usage: agentsUsage, run: runAgentsServe, hidden: true},
	}
}

func runAgents(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return runSubcommand(invocation, "agents", agentsUsage, agentsSubcommands(), arguments)
	}
	if err := checkPlaceOfAgents(invocation); err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	permission, folderErr := presentPermission(ctx, invocation)
	name := company.ReadState(companyStatePath(invocation)).Company
	if name == "" || permission.Level == agents.LevelNever {
		fmt.Fprintln(invocation.stdout, "Your company cannot send tasks to Claude Code or Codex on this Mac.")
	} else {
		printWrapped(invocation, "The administrators of "+name+" can send tasks to Claude Code and Codex on this Mac. "+describePermission(permission))
		if folderErr != nil {
			printWrapped(invocation, fmt.Sprintf("Claude Code and Codex cannot use the selected folder, because %v.", folderErr))
		}
		printAgents(ctx, invocation, permission)
		if lock, err := lockAgents(invocation); err == nil {
			_ = lock.Close()
			fmt.Fprintln(invocation.stdout, "\nThe background program that receives the tasks is not running. Start it with `"+commandToAllow(invocation, permission)+"`.")
		}
	}
	tasks, err := agentHistory(invocation).Read(time.Now())
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	printTasks(invocation, tasks)
	return exitSuccess
}

// commandToAllow returns the command that gives the current permission again. It contains only the folder that
// the user selected, because the company selects the folder in its configuration profile.
func commandToAllow(invocation *invocation, permission agents.Permission) string {
	command := "deriba agents allow"
	settings, _ := agents.ReadSettings(agentSettingsPath(invocation))
	if settings.Folder != "" && settings.Folder == permission.Folder {
		command += " --folder '" + strings.ReplaceAll(settings.Folder, "'", `'\''`) + "'"
	}
	if permission.Level == agents.LevelChange && permission.Folder != "" {
		command += " --changes"
	}
	return command
}

// describePermission describes what the agents can do with this permission.
func describePermission(permission agents.Permission) string {
	if permission.Folder == "" {
		return "Claude Code and Codex can read the measurements of Deriba, but they cannot read files."
	}
	mayChange := permission.Level == agents.LevelChange
	text := fmt.Sprintf("Claude Code and Codex can read the measurements of Deriba and the files in %s. Their answers, which your company receives, can contain all of this data.", permission.Folder)
	if _, hasCodex := permission.Programs[agents.Codex]; hasCodex {
		text += " Codex can also run programs on this Mac, which do not have network access but can read all files of your account"
		if mayChange {
			text += " and change files in this folder"
		}
		text += "."
	}
	if !mayChange {
		return text + " Neither Claude Code nor Codex can change files."
	}
	return text + " After an administrator has approved a proposed change, Claude Code and Codex change files in this folder without asking you again." +
		" People who control the server of your company can change all files in this folder, including programs that run later."
}

// printAgents prints for each agent whether it can receive tasks.
func printAgents(ctx context.Context, invocation *invocation, permission agents.Permission) {
	fmt.Fprintln(invocation.stdout)
	toolbox := toolboxOfAgents(invocation)
	for _, name := range agents.Names() {
		err := toolbox.Check(ctx, name, permission)
		if err != nil {
			printWrapped(invocation, fmt.Sprintf("%s cannot receive tasks, because %v.", name.Title(), err))
			continue
		}
		fmt.Fprintf(invocation.stdout, "%s can receive tasks.\n", name.Title())
	}
}

// reasonsOfTasks does not contain agents.ReasonFailed, because it only repeats the state.
var reasonsOfTasks = map[agents.Reason]string{
	agents.ReasonNotAllowed:   "the permission does not include this task",
	agents.ReasonNotInstalled: "the program is not installed",
	agents.ReasonNotSignedIn:  "the program is not signed in to an account",
	agents.ReasonPersonalPlan: "Anthropic does not permit these tasks with a personal plan",
	agents.ReasonTooMany:      "the limit of tasks per hour was reached",
	agents.ReasonTimeout:      "it took longer than 10 minutes",
	agents.ReasonNoProposal:   "the approved change is not stored on this Mac",
}

func printTasks(invocation *invocation, tasks []agents.Task) {
	for _, task := range slices.Backward(tasks) {
		state := string(task.State)
		if reason := reasonsOfTasks[task.Reason]; reason != "" {
			state += " because " + reason
		}
		if task.Level == agents.LevelChange {
			state += ", with permission to change files in " + task.Folder
		}
		fmt.Fprintf(invocation.stdout, "\n%s  %s (%s)\n", localClock(task.StartedUnixSeconds), task.Agent.Title(), state)
		printPart(invocation, "Task", task.Text)
		printPart(invocation, "Answer", task.Answer)
		printPart(invocation, "Proposal", task.Proposal)
	}
}

// printPart prints the text without wrapping, because the spaces in a proposal can be significant. The stored
// texts do not contain control characters.
func printPart(invocation *invocation, name string, text string) {
	if text != "" {
		fmt.Fprintf(invocation.stdout, "%s: %s\n", name, text)
	}
}

func runAgentsAllow(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("agents allow")
	folder := flagSet.String("folder", "", "")
	mayChange := flagSet.Bool("changes", false, "")
	isAgreed := flagSet.Bool("yes", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, agentsUsage, problem)
	}
	if err := checkPlaceOfAgents(invocation); err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	settings, permission, err := newAgentSettings(ctx, invocation, *folder, *mayChange)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	name := company.ReadState(companyStatePath(invocation)).Company
	printWrapped(invocation, fmt.Sprintf("With your permission, the administrators of %s can send tasks to Claude Code and Codex on this Mac. %s", name, describePermission(permission)))
	printWrapped(invocation, "The tasks use the account at Anthropic or OpenAI that is signed in on this Mac. You can list the tasks of the last 24 hours with `deriba agents` and withdraw your permission with `deriba agents forbid`.")
	printAgents(ctx, invocation, permission)
	if !*isAgreed {
		if !isInteractive(invocation) {
			return printFailure(invocation, "Deriba cannot ask for your permission, because this command is not running in a terminal. Add --yes to give the permission")
		}
		if !agreesTo(ctx, invocation, "Do you want to give this permission?") {
			fmt.Fprintln(invocation.stdout, "Deriba did not change the current permission.")
			return exitSuccess
		}
	}
	err = settings.Write(agentSettingsPath(invocation))
	if err == nil {
		err = startAgents(invocation)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stdout, "The administrators of %s can now send tasks to Claude Code and Codex on this Mac.\n", name)
	return exitSuccess
}

// newAgentSettings returns the settings that the user has requested, and the permission that results from
// them within the limits of the company.
func newAgentSettings(ctx context.Context, invocation *invocation, folder string, mayChange bool) (agents.Settings, agents.Permission, error) {
	home := invocation.environment("HOME")
	state := company.ReadState(companyStatePath(invocation))
	settings := agents.Settings{Level: agents.LevelLook, Connection: state.Connection}
	if state.Company == "" {
		return settings, agents.Permission{}, errors.New("this computer is not connected to a company. Connect it first with `deriba connect LINK`")
	}
	if mayChange {
		settings.Level = agents.LevelChange
	}
	if folder != "" {
		path, err := filepath.Abs(folder)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err != nil {
			return settings, agents.Permission{}, err
		}
		settings.Folder = path
	}
	settings.Programs = agents.FindPrograms(append(filepath.SplitList(invocation.environment("PATH")), agents.UsualDirectories(home)...))
	permission, err := agentPermission(ctx, invocation, settings, true)
	isManaged := readProfile(ctx, newRepairEngine(invocation, "")).IsManaged
	switch {
	case permission.Level == agents.LevelNever:
		return settings, permission, errors.New("your company does not allow tasks for Claude Code and Codex on this Mac")
	case permission.Level != settings.Level:
		return settings, permission, errors.New("your company does not allow changes to files. Run the command without --changes")
	case err != nil:
		return settings, permission, err
	case isManaged && mayChange && permission.Folder == "":
		return settings, permission, errors.New("Claude Code and Codex cannot change files, because your company has not selected a folder on this Mac")
	case settings.Folder != "" && settings.Folder != permission.Folder:
		return settings, permission, errors.New("your company selects the folder on this Mac. Run the command without --folder")
	case mayChange && permission.Folder == "":
		return settings, permission, errors.New("--changes requires --folder DIRECTORY")
	case len(permission.Programs) == 0:
		return settings, permission, errors.New("neither Claude Code nor Codex is installed on this Mac. Install one of them, then run this command again")
	}
	return settings, permission, nil
}

func agreesTo(ctx context.Context, invocation *invocation, question string) bool {
	fmt.Fprintf(invocation.stdout, "\n%s Enter y or n: ", question)
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(invocation.stdin).ReadString('\n')
		answer <- line
	}()
	select {
	case line := <-answer:
		return slices.Contains([]string{"y", "yes"}, strings.ToLower(strings.TrimSpace(line)))
	case <-ctx.Done():
		fmt.Fprintln(invocation.stdout)
		return false
	}
}

func runAgentsForbid(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("agents forbid"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, agentsUsage, problem)
	}
	err := checkPlaceOfAgents(invocation)
	if err == nil {
		err = errors.Join(agents.Settings{Level: agents.LevelNever}.Write(agentSettingsPath(invocation)), endAgents(invocation))
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintln(invocation.stdout, "Your company can no longer send tasks to Claude Code and Codex on this Mac. Deriba also deleted the previous tasks and their answers.")
	return exitSuccess
}

// endAgents ends the current task and deletes the history. The caller must change the settings first, so that
// the change applies even if this function fails.
func endAgents(invocation *invocation) error {
	return errors.Join(stopAgents(invocation), agentHistory(invocation).Delete())
}
