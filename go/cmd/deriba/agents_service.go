package main

// This file runs `deriba agents serve` in the session of the user. Claude Code and Codex must run with the
// account of the user, and the recorder can have a different account.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/template"
	"time"

	"deriba/internal/agents"
	"deriba/internal/company"
	"deriba/internal/textfmt"
)

const agentsLabel = "org.deriba.agents"

func agentSettingsPath(invocation *invocation) string {
	return filepath.Join(invocation.paths.OwnConfigurationDirectory.Path, "agents.json")
}

func agentHistory(invocation *invocation) agents.History {
	return agents.History{Path: filepath.Join(invocation.paths.OwnStateDirectory.Path, "agent-tasks.json")}
}

// processesOfAgents returns the path of a file that exists only during a task or after a crash.
func processesOfAgents(invocation *invocation) string {
	return filepath.Join(invocation.paths.OwnStateDirectory.Path, "agent-processes.json")
}

// variablesOfAgents are the environment variables that the agents and `deriba mcp` need to find their files.
var variablesOfAgents = []string{
	"HOME", "USER", "LOGNAME", "LANG", "TMPDIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "DERIBA_CONFIG",
}

func toolboxOfAgents(invocation *invocation) agents.Toolbox {
	variables := map[string]string{}
	for _, name := range variablesOfAgents {
		if value := invocation.environment(name); value != "" {
			variables[name] = value
		}
	}
	return agents.Toolbox{Deriba: invocation.executable, Variables: variables}
}

// agentPermission returns the current permission for tasks of the company. If the agents cannot use the
// folder, it returns the reason as an error and a permission without a folder.
func agentPermission(ctx context.Context, invocation *invocation, settings agents.Settings, hasAnswered bool) (agents.Permission, error) {
	home := invocation.environment("HOME")
	profile := readProfile(ctx, newRepairEngine(invocation, ""))
	permission := agents.Decide(settings, hasAnswered, profile, company.ReadState(companyStatePath(invocation)).Connection, home)
	if permission.Folder == "" {
		return permission, nil
	}
	err := agents.CheckFolder(permission.Folder, home)
	if err != nil {
		permission.Folder = ""
	}
	return permission, err
}

// presentPermission reads the settings of the user from the file each time.
func presentPermission(ctx context.Context, invocation *invocation) (agents.Permission, error) {
	settings, hasAnswered := agents.ReadSettings(agentSettingsPath(invocation))
	return agentPermission(ctx, invocation, settings, hasAnswered)
}

func runAgentsServe(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("agents serve"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, agentsUsage, problem)
	}
	if err := checkPlaceOfAgents(invocation); err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	permission, _ := presentPermission(ctx, invocation)
	toolbox := toolboxOfAgents(invocation)
	toolbox.Processes = processesOfAgents(invocation)
	_, leftoverErr := os.Stat(toolbox.Processes)
	if permission.Level == agents.LevelNever && leftoverErr != nil {
		// Tasks are not permitted, and no programs of an interrupted task remain.
		return exitSuccess
	}
	lock, err := lockAgents(invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	defer lock.Close()
	account, err := user.Current()
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	worker := agents.Worker{
		Toolbox: toolbox, History: agentHistory(invocation), User: account.Username,
		Permission: func(ctx context.Context) agents.Permission {
			permission, _ := presentPermission(ctx, invocation)
			return permission
		},
		Connect: connectionForTasks(invocation),
		Show:    func(task agents.Task) { go showTask(ctx, invocation, task) },
		Report:  func(err error) { fmt.Fprintf(invocation.stderr, "deriba: %v\n", err) },
		Now:     time.Now,
	}
	worker.Work(ctx)
	return exitSuccess
}

// connectionForTasks connects through the recorder if the user cannot read the token.
func connectionForTasks(invocation *invocation) func() (*company.Client, error) {
	if !worksForAllUsers(invocation) {
		return (&companyConnection{invocation: invocation}).open
	}
	client := &company.Client{Server: addressOfRecorder, HTTP: clientOfRecorder(invocation)}
	return func() (*company.Client, error) { return client, nil }
}

// showTask shows a notification if the notifier app is installed. The output of `deriba agents` also contains
// the task.
func showTask(ctx context.Context, invocation *invocation, task agents.Task) {
	notifier, isInstalled := installedNotifier(invocation)
	if !isInstalled {
		return
	}
	title := task.Agent.Title() + " is performing a task for your company"
	if task.Level == agents.LevelChange {
		title = task.Agent.Title() + " is changing files for your company"
	}
	ctx, stop := context.WithTimeout(ctx, notifierTimeout)
	defer stop()
	command := exec.CommandContext(ctx, notifier, "--title", title)
	// Use standard input for the text, because other users can read the arguments of a process.
	command.Stdin = strings.NewReader(textfmt.Shorten(task.Text, 200))
	_ = command.Run()
}

var errAgentsServe = errors.New("another process of Deriba already receives the tasks for Claude Code and Codex")

// lockAgents ensures that only one process per user performs tasks. It returns errAgentsServe if another
// process has the lock.
func lockAgents(invocation *invocation) (*os.File, error) {
	directory := invocation.paths.OwnStateDirectory.Path
	err := os.MkdirAll(directory, 0o700)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(directory, "agents.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = lock.Close()
		return nil, errAgentsServe
	}
	return lock, nil
}

// waitUntilAgentsEnd waits until the process for the tasks ends. It then ends programs of the task that are
// still running, for example after a crash.
func waitUntilAgentsEnd(invocation *invocation) error {
	deadline := time.Now().Add(serviceUnloadSeconds * time.Second)
	for {
		lock, err := lockAgents(invocation)
		if err == nil {
			return errors.Join(agents.EndLeftovers(processesOfAgents(invocation)), lock.Close())
		}
		if !errors.Is(err, errAgentsServe) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(serviceUnloadPollInterval)
	}
}

// --- The LaunchAgent ------------------------------------------------------------------------

// If tasks are not permitted, the program ends successfully after the login, and launchd does not restart it.
// The LaunchAgent for all users also starts the program when the configuration profile of the company
// changes.
var agentsFileTemplate = template.Must(template.New("agents").Funcs(template.FuncMap{"xml": escapeXML}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + agentsLabel + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>{{xml .Program}}</string>
    <string>agents</string>
    <string>serve</string>
  </array>
{{- if .Variables}}
  <key>EnvironmentVariables</key>
  <dict>
{{- range $name, $value := .Variables}}
    <key>{{xml $name}}</key>
    <string>{{xml $value}}</string>
{{- end}}
  </dict>
{{- end}}
{{- if .Profile}}
  <key>WatchPaths</key>
  <array>
    <string>{{xml .Profile}}</string>
  </array>
{{- end}}
  <key>LimitLoadToSessionType</key>
  <string>Aqua</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ExitTimeOut</key>
  <integer>{{.SecondsToEnd}}</integer>
</dict>
</plist>
`))

// secondsToEndTask is the time that launchd gives the program to end the current task. The default in a user
// session is only 5 seconds.
const secondsToEndTask = 20

// agentsPropertyList returns the property list of the LaunchAgent. variables is nil and profile is set only
// in the LaunchAgent for all users.
func agentsPropertyList(program string, variables map[string]string, profile string) string {
	var content bytes.Buffer
	// Ignore the error, because the template is constant and writing to a buffer does not fail.
	_ = agentsFileTemplate.Execute(&content, map[string]any{
		"Program": program, "Variables": variables, "Profile": profile, "SecondsToEnd": secondsToEndTask,
	})
	return content.String()
}

// agentsService returns the LaunchAgent for the tasks. If it is installed for all users, this user can only
// start and stop it.
func agentsService(invocation *invocation) (definition serviceDefinition, isForAllUsers bool) {
	domain := "gui/" + strconv.Itoa(os.Getuid())
	filePath := systemPlaceOfMac().agentsFile
	_, err := os.Stat(filePath)
	isForAllUsers = err == nil
	if !isForAllUsers {
		filePath = filepath.Join(invocation.environment("HOME"), "Library", "LaunchAgents", agentsLabel+".plist")
	}
	variables := toolboxOfAgents(invocation).Variables
	for _, name := range []string{"HOME", "USER", "LOGNAME", "TMPDIR"} {
		// launchd sets these variables itself.
		delete(variables, name)
	}
	return serviceDefinition{
		managerName: "launchd", filePath: filePath, fileContent: agentsPropertyList(invocation.executable, variables, ""),
		loadedCheck:    []string{"launchctl", "print", domain + "/" + agentsLabel},
		loadCommands:   [][]string{{"launchctl", "bootstrap", domain, filePath}},
		unloadCommands: [][]string{{"launchctl", "bootout", domain + "/" + agentsLabel}},
	}, isForAllUsers
}

// startAgents restarts the program, so that it receives the current environment variables.
func startAgents(invocation *invocation) error {
	err := stopAgents(invocation)
	if err != nil {
		return err
	}
	definition, isForAllUsers := agentsService(invocation)
	if isForAllUsers {
		return runServiceCommands(definition.loadCommands)
	}
	return writeAndLoadService(definition)
}

// stopAgents ends the current task. It removes the LaunchAgent of the user, but not the one for all users.
func stopAgents(invocation *invocation) error {
	definition, isForAllUsers := agentsService(invocation)
	if runServiceCommand(definition.loadedCheck) == nil {
		err := unloadService(definition)
		if err != nil {
			return err
		}
	}
	if !isForAllUsers {
		err := removeFile(definition.filePath)
		if err != nil {
			return err
		}
	}
	return waitUntilAgentsEnd(invocation)
}

// checkPlaceOfAgents returns an error if this installation or this user cannot perform tasks.
func checkPlaceOfAgents(invocation *invocation) error {
	_, isSandboxed := appSandboxContainer(invocation)
	switch {
	case runtime.GOOS != "darwin":
		return errors.New("tasks for Claude Code and Codex are available only on macOS")
	case isSandboxed:
		return errors.New("the App Store version of Deriba cannot start Claude Code or Codex. Install the package that your company provides")
	case isRoot():
		return errors.New("the permission for tasks applies only to one user account. Run the command without sudo")
	}
	return nil
}
