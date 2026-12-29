package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/sampler"
	"deriba/internal/system"
	"deriba/internal/system/fakemac"
)

// useFakeMac replaces the real computer with a simulated one until the end of the test.
func useFakeMac(t *testing.T, mac *fakemac.Mac, permission repair.Permission) {
	t.Helper()
	oldEngine, oldSocket, oldTending := newRepairEngine, helperSocket, startTending
	t.Cleanup(func() { newRepairEngine, helperSocket, startTending = oldEngine, oldSocket, oldTending })
	startTending = func(*invocation) error { return nil }
	helperSocket = filepath.Join(t.TempDir(), "no-helper")
	newRepairEngine = func(_ *invocation, directory string) *repair.Engine {
		now := time.Now()
		return &repair.Engine{
			Runner: mac, Checker: mac, Directory: directory, Permission: permission,
			Now: func() time.Time { return now },
			Pause: func(ctx context.Context, duration time.Duration) error {
				now = now.Add(duration)
				return ctx.Err()
			},
		}
	}
}

// talkTo runs `deriba` in a simulated terminal, where the user enters these lines.
func talkTo(t *testing.T, home string, lines string) cliResult {
	t.Helper()
	return talkThrough(t, home, strings.NewReader(lines))
}

func talkThrough(t *testing.T, home string, stdin io.Reader) cliResult {
	t.Helper()
	old := isInteractive
	t.Cleanup(func() { isInteractive = old })
	isInteractive = func(*invocation) bool { return true }
	environment := map[string]string{"HOME": home, "NO_COLOR": "1"}
	var stdout, stderr bytes.Buffer
	exitCode := run(nil, func(name string) string { return environment[name] }, stdin, &stdout, &stderr)
	return cliResult{stdout.String(), stderr.String(), exitCode}
}

// lateAnswer calls before when the program starts to read the input of the user.
type lateAnswer struct {
	before func()
	lines  io.Reader
}

func (answer *lateAnswer) Read(buffer []byte) (int, error) {
	if answer.before != nil {
		answer.before()
		answer.before = nil
	}
	return answer.lines.Read(buffer)
}

func TestAnAnswerKeepsTheRulesOfAnotherWindow(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	path := filepath.Join(home, ".config/deriba/repairs.json")
	readRules := func() repair.Rules {
		rules, err := repair.ReadRules(path, repair.CompanyRules{Level: repair.LevelAlone})
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	order := func(text string) func() { return func() { requireSuccess(t, runCLI(t, home, "ask", text)) } }

	requireSuccess(t, talkThrough(t, home, &lateAnswer{order("never use the dns"), strings.NewReader("y\n")}))
	rules := readRules()
	if rules.Offers(repair.ChangeNameServer) || rules.Agreed[repair.RestartWiFi] != 1 {
		t.Errorf("the repair erased what the user forbade: %+v", rules)
	}

	requireSuccess(t, talkThrough(t, home, &lateAnswer{order("never use the vpn"), strings.NewReader("pause until Monday\n")}))
	if rules = readRules(); rules.Offers(repair.DisconnectVPN) || !rules.IsPaused(time.Now()) {
		t.Errorf("the pause erased what the user forbade: %+v", rules)
	}

	mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
	count := len(mac.ChangeCommands())
	result := talkThrough(t, home, &lateAnswer{order("never restart the wifi"), strings.NewReader("y\n")})
	requireContains(t, result.stderr, "you or your company prohibited this repair")
	if result.exitCode != exitFailure || len(mac.ChangeCommands()) != count {
		t.Errorf("Deriba did what the user had forbidden: %+v", result)
	}
}

func TestCardForPrograms(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{IsStuck: true}, repair.PermissionOfAdministrator)
	result := runCLI(t, t.TempDir())
	if result.exitCode != exitFailure {
		t.Errorf("exit code %d for a broken connection, want 1", result.exitCode)
	}
	want := `Your Mac cannot reach the router over Wi-Fi.
Deriba can restart Wi-Fi. Your Mac will be offline for about 10 seconds.
Run ` + "`deriba fix`" + ` to make this repair.

Reasons:
- The router 192.168.1.1 is not responding to pings.
- This Mac cannot connect to servers on the internet.
`
	if result.stdout != want {
		t.Errorf("got\n%s\nwant\n%s", result.stdout, want)
	}
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	result = runCLI(t, t.TempDir())
	if result.exitCode != exitSuccess || result.stdout != "Your internet connection is working.\n" {
		t.Errorf("got the exit code %d and %q", result.exitCode, result.stdout)
	}
}

func TestTheCardNamesAWebsite(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	computer := computerUntilNow()
	silence := computer.lastMinutes(20)
	computer.changeTargets("Internet.B", func(ping testPing) testPing { return ping.silentIn(silence) })
	home := computer.install(t)
	result := runCLI(t, home)
	requireSuccess(t, result)
	start := card.DayAndTime(silence.start, time.Now())
	requireContains(t, result.stdout, "Your internet connection is working, but B has not responded since "+start+".", "Try again later.", "\nReasons:\n- Internet.B is not responding.")
}

// A device in the local network stopped responding later than the website. The headline does not name it.
func TestTheTimeBelongsToTheWebsiteOfTheHeadline(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	computer := computerUntilNow()
	silence := computer.lastMinutes(30)
	computer.changeTargets("Internet.B", func(ping testPing) testPing { return ping.silentIn(silence) })
	storage := testTarget{identifier: "Local.Storage", host: "storage.local", address: "192.168.1.20", ping: answersAfter(2).silentIn(computer.lastMinutes(8))}
	computer.targets = slices.Insert(computer.targets, 1, storage)
	result := runCLI(t, computer.install(t))
	requireSuccess(t, result)
	requireContains(t, result.stdout, "B has not responded since "+card.DayAndTime(silence.start, time.Now())+".")
}

func TestTheCardSaysThatTheMacBlocksThePings(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	computer := computerNow()
	computer.changeInternet(func(ping testPing) testPing {
		return ping.notSentIn(computer.lastMinutes(60), sampler.ReasonBlocked, "operation not permitted")
	})
	result := runCLI(t, computer.install(t))
	requireSuccess(t, result)
	want := `Deriba cannot measure your internet connection because this Mac blocks the measurements.
Allow Deriba to access the network in the settings of your firewall.

Reasons:
- This computer blocked the pings to Internet.A and Internet.B.
`
	if result.stdout != want {
		t.Errorf("got\n%s\nwant\n%s", result.stdout, want)
	}
}

// A rule of a firewall usually also blocks the pings to the router.
func TestTheCardSaysThatTheMacBlocksAllPings(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	computer := computerNow()
	for index := range computer.targets {
		computer.targets[index].ping = computer.targets[index].ping.notSentIn(computer.lastMinutes(60), sampler.ReasonBlocked, "operation not permitted")
	}
	home := computer.install(t)
	result := runCLI(t, home)
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba cannot measure your internet connection because this Mac blocks the measurements.\nAllow Deriba to access the network in the settings of your firewall.\n")
	requireContains(t, runCLI(t, home, "diagnose").stdout, "Deriba cannot measure your internet connection because this computer blocks the pings.")
}

func TestCardDocument(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfAdministrator)
	result := runCLI(t, home, "--json")
	requireSuccess(t, result)
	requireDocumentedForm(t, result.stdout, "json.md", "The card", 0)
	for range 3 {
		result = runCLI(t, home, "fix", "--json")
		requireSuccess(t, result)
		lines := strings.Split(strings.TrimSpace(result.stdout), "\n")
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want the card during and after the repair:\n%s", len(lines), result.stdout)
		}
		requireDocumentedForm(t, lines[1], "json.md", "The card", 1)
		var during, after card.Card
		if json.Unmarshal([]byte(lines[0]), &during) != nil || json.Unmarshal([]byte(lines[1]), &after) != nil {
			t.Fatal("a line is not a card")
		}
		if during.State != card.StateWorking || after.State != card.StateDone || after.Undo == nil {
			t.Errorf("got the states %s and %s", during.State, after.State)
		}
		requireSuccess(t, runCLI(t, home, "undo", after.Undo.RecordID))
		// The ID of a record contains the time in seconds, so the next repair could have the same ID.
		removeRecords(t, home)
	}
	result = runCLI(t, home, "fix", "--json")
	requireContains(t, result.stdout, `"question":{"about":"change_name_server","text":"May Deriba change the DNS server automatically in the future?"}`)
	requireSuccess(t, runCLI(t, home, "answer", "change_name_server", "yes"))
	result = runCLI(t, home, "log", "--json")
	requireSuccess(t, result)
	requireDocumentedForm(t, result.stdout, "json.md", "`deriba log`", 0)
}

func TestTalk(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	result := talkTo(t, home, "\nwhy\nwhat?\nn\n")
	if result.exitCode != exitFailure || len(mac.ChangeCommands()) > 0 {
		t.Errorf("got the exit code %d and the changes %q after a no", result.exitCode, mac.ChangeCommands())
	}
	if count := strings.Count(result.stdout, "Restart Wi-Fi? Enter y or n: "); count != 4 {
		t.Errorf("got the question %d times, want 4:\n%s", count, result.stdout)
	}
	requireContains(t, result.stdout, "- The router 192.168.1.1 is not responding to pings.")

	result = talkTo(t, home, "y\n")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba is restarting Wi-Fi. The repair can take up to a minute.", "Your internet connection is working again.")
	result = runCLI(t, home, "log")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba restarted Wi-Fi. The connection returned after")
}

// The App Store edition does not have the permission for automatic repairs.
func TestNoTipAboutAutomaticRepairsWithoutThem(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{NeedsSignIn: true}, repair.PermissionOfEveryone)
	result := talkTo(t, t.TempDir(), "n\n")
	requireContains(t, result.stdout, "Enter y or n: ")
	if strings.Contains(result.stdout, card.TipAboutPause) {
		t.Errorf("the command gives a tip about automatic repairs:\n%s", result.stdout)
	}
}

func TestCtrlCEndsAQuestion(t *testing.T) {
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	hasEnded := make(chan struct{})
	pressCtrlC := func() {
		err := syscall.Kill(os.Getpid(), syscall.SIGINT)
		if err != nil {
			t.Error(err)
		}
		// After Ctrl-C, a terminal does not return a line.
		select {
		case <-hasEnded:
		case <-time.After(10 * time.Second):
			t.Error("the question ignores Ctrl-C")
		}
	}
	talkThrough(t, t.TempDir(), &lateAnswer{pressCtrlC, strings.NewReader("")})
	close(hasEnded)
	if len(mac.ChangeCommands()) != 0 {
		t.Errorf("Deriba ran %q after Ctrl-C", mac.ChangeCommands())
	}
}

// stoppableRunner does not run commands after its context has ended, like the real runner.
type stoppableRunner struct{ system.Runner }

func (runner stoppableRunner) Run(ctx context.Context, program string, arguments ...string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return runner.Runner.Run(ctx, program, arguments...)
}

func TestTheCardAfterCtrlCIsTrue(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{IsStuck: true}, repair.PermissionOfAdministrator)
	newEngine := newRepairEngine
	newRepairEngine = func(invocation *invocation, directory string) *repair.Engine {
		engine := newEngine(invocation, directory)
		engine.Runner = stoppableRunner{engine.Runner}
		return engine
	}
	desk := openTestDesk(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	present, err := desk.printResult(ctx, false)
	if err != nil || present.Headline != "Your Mac cannot reach the router over Wi-Fi." {
		t.Errorf("got the headline %q and the error %v", present.Headline, err)
	}
}

func TestTalkWithoutAnAnswer(t *testing.T) {
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	result := talkTo(t, t.TempDir(), "")
	if result.exitCode != exitFailure || len(mac.ChangeCommands()) > 0 {
		t.Errorf("got the exit code %d and the changes %q", result.exitCode, mac.ChangeCommands())
	}
}

func TestTalkTriesTheNextRepair(t *testing.T) {
	mac := &fakemac.Mac{NeedsNewAddress: true, StaysStuck: true}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	result := talkTo(t, t.TempDir(), "y\ny\n")
	if result.exitCode != exitFailure || mac.WiFiIsOff {
		t.Errorf("got the exit code %d, and the Wi-Fi is off: %v", result.exitCode, mac.WiFiIsOff)
	}
	requireContains(t, result.stdout, "Request a new IP address?", "The repair did not solve the problem. The settings of your Mac are the same as before.", "Restart Wi-Fi?", "Restart your router by unplugging its power cable")
}

func TestFixRefuses(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the helper is available only on macOS")
	}
	useFakeMac(t, &fakemac.Mac{StuckNames: true}, repair.PermissionOfAdministrator)
	home := t.TempDir()
	tests := []struct {
		arguments []string
		exitCode  int
		message   string
	}{
		{[]string{"fix"}, exitFailure, "sudo deriba helper install"},
		{[]string{"fix", "clear_name_cache"}, exitFailure, "sudo deriba helper install"},
		{[]string{"fix", "restart_wifi"}, exitFailure, "does not match"},
		{[]string{"fix", "restart_wfi"}, exitUsage, `did you mean "restart_wifi"`},
		{[]string{"fix", "restart_wifi", "turn_on_wifi"}, exitUsage, "one REPAIR"},
		{[]string{"undo"}, exitFailure, "did not find a repair that it can undo"},
		{[]string{"answer", "everything", "yes"}, exitUsage, "unknown repair"},
		{[]string{"answer", "harmless", "maybe"}, exitUsage, "yes or no"},
	}
	for _, test := range tests {
		result := runCLI(t, home, test.arguments...)
		if result.exitCode != test.exitCode || !strings.Contains(result.stderr, test.message) {
			t.Errorf("%q: got the exit code %d and %q, want %d and %q", test.arguments, result.exitCode, result.stderr, test.exitCode, test.message)
		}
	}
	requireContains(t, runCLI(t, home).stdout, "Install the helper with `sudo deriba helper install`, then run `deriba fix`.")
	requireContains(t, runCLI(t, home, "ask", "fix it").stdout, "then run `deriba fix clear_name_cache`.")
	result := talkTo(t, home, "y\n")
	requireContains(t, wordsOf(result.stdout), "Deriba can clear the DNS cache if you install the helper, a small background program with administrator rights. The repair does not change any settings.", "with `sudo deriba helper install`")
}

func TestFixWithoutAProblem(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	result := runCLI(t, t.TempDir(), "fix")
	if result.exitCode != exitSuccess || result.stdout != "Your internet connection is working.\n" {
		t.Errorf("got the exit code %d and %q", result.exitCode, result.stdout)
	}
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfRoot)
	result = runCLI(t, t.TempDir(), "fix")
	if result.exitCode != exitFailure {
		t.Errorf("got the exit code %d for a problem that Deriba cannot repair", result.exitCode)
	}
	requireContains(t, result.stdout, "Your internet provider has a problem.", "Call your internet provider")
}

func TestAnswers(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	result := runCLI(t, home, "answer", "harmless", "no")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba will ask for your permission before it restarts Wi-Fi, requests a new IP address or clears the DNS cache.")
	result = runCLI(t, home, "answer", "harmless", "yes")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba will restart Wi-Fi, request a new IP address and clear the DNS cache automatically. Run `deriba log` to list all repairs.")
	result = runCLI(t, home, "--json")
	if strings.Contains(result.stdout, `"about": "harmless"`) {
		t.Error("Deriba asks again after the answer")
	}
	path := filepath.Join(home, ".config/deriba/repairs.json")
	rules, err := repair.ReadRules(path, repair.CompanyRules{Level: repair.LevelAlone})
	if err != nil || rules.HarmlessAlone == nil || !*rules.HarmlessAlone {
		t.Errorf("got the rules %+v and the error %v", rules, err)
	}
}

// removeRecords deletes the records of all repairs.
func removeRecords(t *testing.T, home string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, ".local/state/deriba/repairs/*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("got the records %q and the error %v", files, err)
	}
	for _, file := range files {
		err = os.Remove(file)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestDocumentationContainsTheTextsOfRepairs(t *testing.T) {
	lineOf := func(id repair.ID) string {
		return card.Line(repair.Record{Repair: id, State: repair.StateDone, StartedUnixSeconds: 1_798_354_386, EndedUnixSeconds: 1_798_354_400})
	}
	requireContains(t, readDocumentedExamples(t, "json.md", "The card")[1], lineOf(repair.RestartWiFi))
	requireContains(t, readDocumentedExamples(t, "json.md", "`deriba log`")[0], lineOf(repair.ChangeNameServer))
}

// The README and the page "Getting started" show the dialog with a user who agrees to a repair.
func TestDocumentationShowsTheRealDialog(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfAdministrator)
	result := talkTo(t, t.TempDir(), "y\n")
	requireSuccess(t, result)
	for _, path := range []string{"README.md", "wiki/getting-started.md"} {
		content := readFile(t, filepath.Join("../../..", path))
		_, example, _ := strings.Cut(content, "$ deriba\n")
		example, _, _ = strings.Cut(example, "```")
		// The terminal contains the answer of the user, but the output does not.
		example = strings.Replace(example, "Enter y or n: y\n", "Enter y or n: ", 1)
		// Afterwards, deriba asks whether the user wants to describe another problem.
		if example == "" || !strings.HasPrefix(wordsOf(result.stdout), wordsOf(example)) {
			t.Errorf("%s shows\n%s\nbut deriba prints\n%s", path, example, result.stdout)
		}
	}
}

func TestDocumentationListsEveryRepair(t *testing.T) {
	content, err := os.ReadFile("../../../wiki/repairs.md")
	if err != nil {
		t.Fatal(err)
	}
	rights := map[repair.Permission]string{
		repair.PermissionOfEveryone: "everyone", repair.PermissionOfAdministrator: "administrators", repair.PermissionOfRoot: "the helper",
	}
	for _, entry := range repair.Table {
		requireContains(t, fixUsage, "  "+string(entry.ID)+" ")
		isListed := false
		for line := range strings.Lines(string(content)) {
			if strings.HasPrefix(line, "| `"+string(entry.ID)+"` |") {
				isListed = strings.HasSuffix(strings.TrimSpace(line), "| "+rights[entry.Needs]+" |")
			}
		}
		if !isListed {
			t.Errorf("wiki/repairs.md does not list %s with the right permission", entry.ID)
		}
	}
}

func TestAWrongOptionOfTheCard(t *testing.T) {
	result := runCLI(t, t.TempDir(), "--json", "--nope")
	requireContains(t, result.stderr, "deriba: unknown option --nope", "Run `deriba --json --help` to see all options.")
	if strings.Contains(result.stderr, "deriba card") {
		t.Errorf("the message names a command that does not exist: %s", result.stderr)
	}
}
