//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"deriba/internal/agents"
	"deriba/internal/assistant"
	"deriba/internal/company"
	"deriba/internal/paths"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

const taskID = "11111111-1111-1111-1111-111111111111"

// companyWithTasks is a server that sends one task to its only Mac.
type companyWithTasks struct {
	*httptest.Server
	mutex     sync.Mutex
	questions []company.TaskQuestion
	results   []company.TaskResult
	paths     []string
	// refusal is the reason with which the server refuses each request. It accepts them if refusal is empty.
	refusal string
}

func startCompanyWithTasks(t *testing.T) *companyWithTasks {
	t.Helper()
	server := &companyWithTasks{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		if request.Header.Get("Authorization") != "Bearer secret-token" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		if server.refusal != "" {
			writer.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(writer).Encode(map[string]string{"detail": server.refusal})
			return
		}
		server.paths = append(server.paths, request.URL.Path)
		if request.URL.Path != company.PathOfNextTask {
			var result company.TaskResult
			_ = json.NewDecoder(request.Body).Decode(&result)
			server.results = append(server.results, result)
			_, _ = writer.Write([]byte(`{"ok": true}`))
			return
		}
		var question company.TaskQuestion
		_ = json.NewDecoder(request.Body).Decode(&question)
		server.questions = append(server.questions, question)
		reply := company.TaskReply{NextSeconds: 1}
		if len(server.questions) == 1 {
			reply.Task = &company.Task{ID: taskID, Agent: "claude", Level: "look", Text: "Why is it slow?"}
		}
		_ = json.NewEncoder(writer).Encode(reply)
	}))
	t.Cleanup(server.Close)
	return server
}

func (server *companyWithTasks) firstResult(t *testing.T) company.TaskResult {
	t.Helper()
	for range 1000 {
		server.mutex.Lock()
		results := server.results
		server.mutex.Unlock()
		if len(results) > 0 {
			return results[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the company got no result")
	return company.TaskResult{}
}

// homeWithClaude returns a home directory that contains a fake Claude Code and the folder Shop.
func homeWithClaude(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := `#!/bin/sh
if [ "$1" = auth ]; then echo '{"loggedIn": true, "authMethod": "api_key"}'; exit; fi
cat > "$HOME/order"
echo '{"is_error": false, "structured_output": {"answer": "The disk is full.", "proposal": "Delete the cache."}}'
`
	bin := filepath.Join(home, ".local", "bin")
	err = errors.Join(os.MkdirAll(bin, 0o755), os.Mkdir(filepath.Join(home, "Shop"), 0o755), os.WriteFile(filepath.Join(bin, "claude"), []byte(program), 0o755))
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// useFakeLaunchd records the commands instead of running them. The service is never loaded.
func useFakeLaunchd(t *testing.T) *[]string {
	t.Helper()
	commands := &[]string{}
	old, oldPause := runServiceCommand, serviceUnloadPollInterval
	t.Cleanup(func() { runServiceCommand, serviceUnloadPollInterval = old, oldPause })
	serviceUnloadPollInterval = 10 * time.Millisecond
	runServiceCommand = func(command []string) error {
		if command[1] == "print" {
			return errors.New("not loaded")
		}
		*commands = append(*commands, strings.Join(command, " "))
		return nil
	}
	return commands
}

func TestAUserAllowsTasksAndForbidsThem(t *testing.T) {
	startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfEveryone)
	commands := useFakeLaunchd(t)
	home := homeWithClaude(t)
	launchFile := filepath.Join(home, "Library", "LaunchAgents", "org.deriba.agents.plist")
	const advice = "The background program that receives the tasks is not running. Start it with `deriba agents allow"
	settingsFile := filepath.Join(home, ".config", "deriba", "agents.json")
	allow := []string{"agents", "allow", "--folder", filepath.Join(home, "Shop"), "--changes"}

	requireContains(t, runCLI(t, home, append(allow, "--yes")...).stderr, "is not connected to a company")
	server := startCompanyWithTasks(t)
	err := errors.Join(
		company.Membership{Server: server.URL, Token: "secret-token", Company: "Example"}.Write(filepath.Join(home, ".config", "deriba", "company.json"), nil),
		company.State{Company: "Example", Connection: "connection"}.Write(filepath.Join(home, ".local", "state", "deriba", "company-state.json"), nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	requireContains(t, runCLI(t, home, "agents").stdout, "Your company cannot send tasks")
	requireContains(t, runCLI(t, home, allow...).stderr, "--yes")
	refused := strings.Join(strings.Fields(talkToAgents(t, home, "n\n", allow...).stdout), " ")
	requireContains(t, refused, "Codex", "without asking you again", "Do you want to give this permission?", "Deriba did not change the current permission.")
	if _, err = os.Stat(settingsFile); err == nil || len(*commands) > 0 {
		t.Fatalf("without a yes, the command stored settings or ran %q", *commands)
	}
	requireSuccess(t, runCLI(t, home, "agents", "serve"))
	if len(server.questions) > 0 {
		t.Fatal("the Mac asked for tasks without a yes")
	}

	allowed := talkToAgents(t, home, "yes\n", allow...)
	requireSuccess(t, allowed)
	requireContains(t, allowed.stdout, "Claude Code can receive tasks.", "The administrators of Example can now send tasks to Claude Code and Codex on this Mac.")
	requireContains(t, readFile(t, launchFile), "<string>serve</string>")
	information, err := os.Stat(settingsFile)
	if err != nil || information.Mode().Perm() != 0o600 || !slices.ContainsFunc(*commands, func(command string) bool { return strings.HasSuffix(command, launchFile) }) {
		t.Fatalf("%v, %v, %q", information, err, *commands)
	}

	// The recommended command must not withdraw a part of the permission.
	requireContains(t, runCLI(t, home, "agents").stdout, advice+" --folder '"+filepath.Join(home, "Shop")+"' --changes`.\n")

	served := make(chan cliResult, 1)
	go func() { served <- runCLI(t, home, "agents", "serve") }()
	if result := server.firstResult(t); result.State != "done" || result.Answer != "The disk is full." || result.Proposal != "Delete the cache." {
		t.Errorf("the company got %+v", result)
	}
	server.mutex.Lock()
	question := server.questions[0]
	server.mutex.Unlock()
	if question.Level != "change" || !slices.Contains(question.Agents, "claude") {
		t.Errorf("the Mac asked with %+v", question)
	}
	shown := runCLI(t, home, "agents")
	requireContains(t, shown.stdout, "Example can send tasks", filepath.Join(home, "Shop"), "Task: Why is it slow?", "Answer: The disk is full.", "Proposal: Delete the cache.")
	if strings.Contains(shown.stdout, advice) {
		t.Errorf("the command does not notice the program: %s", shown.stdout)
	}

	requireSuccess(t, runCLI(t, home, "agents", "forbid"))
	requireSuccess(t, <-served)
	forbidden := runCLI(t, home, "agents")
	requireContains(t, forbidden.stdout, "Your company cannot send tasks")
	if _, err = os.Stat(launchFile); err == nil || strings.Contains(forbidden.stdout, "Why is it slow?") {
		t.Errorf("after the no, something is still there: %s", forbidden.stdout)
	}
}

// launchd sends SIGKILL to the program after this time. The program could then not end the agent.
func TestLaunchdWaitsForTheEndOfATask(t *testing.T) {
	want := fmt.Sprintf("<key>ExitTimeOut</key>\n  <integer>%d</integer>", secondsToEndTask)
	requireContains(t, agentsPropertyList("/opt/deriba/bin/deriba", nil, ""), want)
	if needed := 2 * agents.LongestGoodbye; needed > secondsToEndTask*time.Second || secondsToEndTask >= serviceUnloadSeconds {
		t.Errorf("launchd waits %d seconds, and Deriba can need half of %v", secondsToEndTask, needed)
	}
}

func TestANoEndsAnAgentThatACrashLeft(t *testing.T) {
	startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfEveryone)
	useFakeLaunchd(t)
	home := homeWithClaude(t)
	path := filepath.Join(home, ".local", "state", "deriba", "agent-processes.json")
	for _, command := range []string{"forbid", "serve"} {
		agent := exec.Command("sleep", "60")
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		table, err := unix.SysctlKinfoProc("kern.proc.pid", agent.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		content := fmt.Sprintf(`[{"number": %d, "started_microseconds": %d}]`, agent.Process.Pid, table.Proc.P_starttime.Nano()/1000)
		err = errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600))
		if err != nil {
			t.Fatal(err)
		}
		// The user has withdrawn the permission, so `deriba agents serve` must exit immediately.
		requireSuccess(t, runCLI(t, home, "agents", command))
		ended := make(chan error, 1)
		go func() { ended <- agent.Wait() }()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Errorf("the agent works on after `deriba agents %s`", command)
			_ = agent.Process.Kill()
		}
	}
}

// Other users can read the arguments of a process, so the text of the task must not be among them.
func TestTheNotificationOfATaskIsPrivate(t *testing.T) {
	home := t.TempDir()
	called := filepath.Join(home, "called")
	notifier := writeFakeNotifier(t, fmt.Sprintf("echo \"$@\" > '%s'\ncat >> '%s'\n", called, called))
	environment := func(name string) string { return map[string]string{"HOME": home, "DERIBA_NOTIFIER": notifier}[name] }
	invocation := &invocation{environment: environment, paths: paths.Resolve(environment, home, "")}
	showTask(t.Context(), invocation, agents.Task{Agent: agents.Claude, Level: agents.LevelChange, Text: "Write 443 into config.txt."})
	want := "--title Claude Code is changing files for your company\nWrite 443 into config.txt."
	if got := readFile(t, called); got != want {
		t.Errorf("the notifier got the arguments and the input %q, want %q", got, want)
	}
}

func TestTheQuestionSaysWhatTheAgentsCanDo(t *testing.T) {
	const programs, server = "Codex can also run programs on this Mac", "People who control the server of your company can change all files"
	withCodex := map[agents.Name]string{agents.Claude: "/bin/claude", agents.Codex: "/bin/codex"}
	look := describePermission(agents.Permission{Level: agents.LevelLook, Folder: "/Shop", Programs: withCodex})
	requireContains(t, look, programs, "read all files of your account.", "Neither Claude Code nor Codex can change files.")
	change := describePermission(agents.Permission{Level: agents.LevelChange, Folder: "/Shop", Programs: withCodex})
	requireContains(t, change, programs, "and change files in this folder.", server, "programs that run later")
	if text := describePermission(agents.Permission{Level: agents.LevelLook, Folder: "/Shop"}); strings.Contains(text, programs) || strings.Contains(text, server) {
		t.Errorf("a Mac without Codex and without changes reads: %s", text)
	}
}

func talkToAgents(t *testing.T, home string, input string, arguments ...string) cliResult {
	t.Helper()
	old := isInteractive
	defer func() { isInteractive = old }()
	isInteractive = func(*invocation) bool { return true }
	return runWithInput(home, input, arguments...)
}

func TestTheYesEndsWithTheCompany(t *testing.T) {
	server := startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfEveryone)
	useFakeLaunchd(t)
	home := homeWithClaude(t)
	settingsFile := filepath.Join(home, ".config", "deriba", "agents.json")
	link := server.URL + "/join/GOOD-CODE"
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireSuccess(t, runCLI(t, home, "agents", "allow", "--yes"))
	requireContains(t, runCLI(t, home, "agents").stdout, "Example can send tasks", "they cannot read files", "Start it with `deriba agents allow`.\n")
	contactOnce(t, newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) }))
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireContains(t, runCLI(t, home, "agents").stdout, "Example can send tasks")

	// The server of another company can use the same name, but the permission must not apply to it.
	other := startTestCompany(t)
	answer := readFile(t, settingsFile)
	requireSuccess(t, runCLI(t, home, "connect", other.URL+"/join/GOOD-CODE"))
	requireContains(t, runCLI(t, home, "agents").stdout, "Your company cannot send tasks")

	requireSuccess(t, runCLI(t, home, "disconnect"))
	if _, err := os.Stat(settingsFile); err == nil {
		t.Error("the answer is still there after the company")
	}
	// `sudo deriba disconnect` cannot delete the settings of the users. The old permission must not apply after
	// the next connection.
	if err := os.WriteFile(settingsFile, []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireContains(t, runCLI(t, home, "agents").stdout, "Your company cannot send tasks")
}

func TestTheProfileLimitsTheTasks(t *testing.T) {
	server := startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfEveryone)
	useFakeLaunchd(t)
	home := homeWithClaude(t)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	profile := repair.CompanyRules{IsManaged: true, Level: repair.LevelAlone}
	readProfile = func(context.Context, *repair.Engine) repair.CompanyRules { return profile }
	requireContains(t, runCLI(t, home, "agents", "allow", "--yes").stderr, "your company does not allow tasks")
	profile.AgentTasks, profile.AgentFolder = "look", "~/Shop"
	requireContains(t, runCLI(t, home, "agents").stdout, "Example can send tasks", filepath.Join(home, "Shop"), "Start it with `deriba agents allow`.\n")
	help := strings.Join(strings.Fields(runCLI(t, home, "help", "agents").stdout), " ")
	requireContains(t, help, "until you or a configuration profile of your company gives this permission", "even if a configuration profile allows them")
	requireContains(t, runCLI(t, home, "agents", "allow", "--yes", "--changes").stderr, "does not allow changes to files")
	requireContains(t, runCLI(t, home, "agents", "allow", "--yes", "--folder", home).stderr, "your company selects the folder")
	profile.AgentTasks = "change"
	requireContains(t, runCLI(t, home, "agents").stdout, "Start it with `deriba agents allow --changes`.\n")
	profile.AgentFolder = ""
	for _, folder := range [][]string{nil, {"--folder", home}} {
		allow := append([]string{"agents", "allow", "--yes", "--changes"}, folder...)
		requireContains(t, runCLI(t, home, allow...).stderr, "Claude Code and Codex cannot change files, because your company has not selected a folder on this Mac")
	}
	requireContains(t, runCLI(t, home, "agents").stdout, "Example can send tasks", "Start it with `deriba agents allow`.\n")
	profile.AgentTasks, profile.AgentFolder = "look", "~/Shop"
	requireSuccess(t, runCLI(t, home, "agents", "forbid"))
	requireContains(t, runCLI(t, home, "agents").stdout, "Your company cannot send tasks")
	requireSuccess(t, runCLI(t, home, "agents", "allow", "--yes"))
	requireContains(t, runCLI(t, home, "agents").stdout, "Example can send tasks")
}

func TestTheRecorderPassesTasksOnForThePersonAtTheScreen(t *testing.T) {
	var isRefused atomic.Bool
	_, questions, employee := startRecorderOfCompany(t, &isRefused)
	server := startCompanyWithTasks(t)
	var person atomic.Int64
	person.Store(int64(os.Getuid()) + 1)
	place := systemPlaceOfMac()
	place.personAtScreen = func() (int, bool) { return int(person.Load()), true }
	systemPlaceOfMac = func() systemPlace { return place }
	membershipFile := companyPath(questions.invocation)
	err := company.Membership{Server: server.URL, Token: "secret-token", Company: "Example"}.Write(membershipFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	client, err := connectionForTasks(employee)()
	if err != nil {
		t.Fatal(err)
	}

	reply, err := client.NextTask(ctx, company.TaskQuestion{User: "boss", Level: "look"})
	if err != nil || reply.Task != nil || len(server.paths) > 0 {
		t.Errorf("a user who is not at the screen got %+v (%v)", reply.Task, err)
	}
	person.Store(int64(os.Getuid()))
	reply, err = client.NextTask(ctx, company.TaskQuestion{User: "boss", Level: "look"})
	account, userErr := user.Current()
	if err != nil || userErr != nil || reply.Task == nil || server.questions[0].User != account.Username {
		t.Errorf("the person at the screen got %+v (%v), and the server the questions %+v", reply, err, server.questions)
	}

	// During the task, another user becomes active at the screen. An administrator must still be able to stop
	// the task, and the company must receive its result.
	person.Store(int64(os.Getuid()) + 1)
	isRefused.Store(true)
	client.HTTP.CloseIdleConnections()
	if _, err = client.NextTask(ctx, company.TaskQuestion{Running: taskID, Level: "look"}); err != nil || server.questions[1].Running != taskID {
		t.Errorf("the task goes on without a sign to the company: %v, %+v", err, server.questions)
	}
	request := assistant.Request{Now: time.Now(), Names: &assistant.Names{}}
	if _, err = throughRecorder(employee, assistant.ServiceClaude).Recommend(ctx, request); err == nil || slices.Contains(server.paths, pathToClaude) {
		t.Errorf("a user who left the screen asked the LLM of the company (%v)", err)
	}
	err = client.EndTask(ctx, taskID, company.TaskResult{State: "done", Answer: "Good."})
	if err != nil || server.firstResult(t).Answer != "Good." || server.paths[2] != company.PathOfTaskResult(taskID) {
		t.Errorf("the server got %q (%v)", server.paths, err)
	}
	server.refusal = "This Mac sends too many results."
	err = client.EndTask(ctx, taskID, company.TaskResult{State: "done"})
	if err == nil || err.Error() != server.refusal {
		t.Errorf("the server refused the result, but the user reads %v", err)
	}
	server.refusal = ""
	// The task identifier must not lead to another path on the server.
	_ = client.EndTask(ctx, "../contact", company.TaskResult{})
	if slices.Contains(server.paths, "/mac/contact") {
		t.Error("a user reached another address of the server")
	}
	if err = os.Remove(membershipFile); err != nil {
		t.Fatal(err)
	}
	_, err = client.NextTask(ctx, company.TaskQuestion{Level: "look"})
	if !errors.Is(err, company.ErrRemoved) {
		t.Errorf("after the company removed the Mac, the user hears %v", err)
	}
}

func TestATaskProgramRunsOnlyOnce(t *testing.T) {
	home := homeWithClaude(t)
	environment := func(name string) string { return map[string]string{"HOME": home}[name] }
	invocation := &invocation{environment: environment}
	invocation.paths.OwnStateDirectory.Path = filepath.Join(home, "state")
	first, err := lockAgents(invocation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lockAgents(invocation); !errors.Is(err, errAgentsServe) {
		t.Errorf("a second program got %v", err)
	}
	err = first.Close()
	second, secondErr := lockAgents(invocation)
	if err != nil || secondErr != nil {
		t.Fatal(err, secondErr)
	}
	_ = second.Close()
}
