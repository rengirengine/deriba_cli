package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type cliResult struct {
	stdout, stderr string
	exitCode       int
}

// runCLI runs a command within the test process, with a separate home directory.
func runCLI(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	return runWithEnvironment(map[string]string{"HOME": home, "NO_COLOR": "1"}, arguments...)
}

// runWithEnvironment runs a command within the test process and replaces its environment (see invocation for
// the exceptions).
func runWithEnvironment(environment map[string]string, arguments ...string) cliResult {
	return runWithInputAndEnvironment("", environment, arguments...)
}

func runWithInput(home string, input string, arguments ...string) cliResult {
	return runWithInputAndEnvironment(input, map[string]string{"HOME": home, "NO_COLOR": "1"}, arguments...)
}

func runWithInputAndEnvironment(input string, environment map[string]string, arguments ...string) cliResult {
	var stdout, stderr bytes.Buffer
	exitCode := run(arguments, func(name string) string { return environment[name] }, strings.NewReader(input), &stdout, &stderr)
	return cliResult{stdout.String(), stderr.String(), exitCode}
}

// shortStateDirectory creates a temporary state directory below /tmp. On macOS, the path of a Unix socket is
// limited to 103 bytes, and paths below t.TempDir() are longer.
func shortStateDirectory(t *testing.T) string {
	t.Helper()
	state, err := os.MkdirTemp("/tmp", "spd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	return state
}

func requireSuccess(t *testing.T, r cliResult) {
	t.Helper()
	if r.exitCode != 0 {
		t.Fatalf("exit code %d\nstdout:\n%s\nstderr:\n%s", r.exitCode, r.stdout, r.stderr)
	}
}

// decodeDocument decodes the JSON output of a command. It fails if the command also wrote to standard error.
func decodeDocument(t *testing.T, r cliResult, document any) {
	t.Helper()
	err := json.Unmarshal([]byte(r.stdout), document)
	if err != nil || r.stderr != "" {
		t.Fatalf("%v\nstdout:\n%s\nstderr:\n%s", err, r.stdout, r.stderr)
	}
}

func requireContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
}

// requireRow fails unless the text contains a table row with exactly these cells. The first cell identifies
// the row.
func requireRow(t *testing.T, text string, cells ...string) {
	t.Helper()
	for line := range strings.SplitSeq(text, "\n") {
		found := regexp.MustCompile(" {2,}").Split(strings.TrimSpace(line), -1)
		if found[0] != cells[0] {
			continue
		}
		if !slices.Equal(found, cells) {
			t.Fatalf("got the row %q, want %q", found, cells)
		}
		return
	}
	t.Fatalf("output lacks a row for %q:\n%s", cells[0], text)
}

func replaceLocalTimeZone(t *testing.T, location *time.Location) {
	t.Helper()
	previous := time.Local
	time.Local = location
	t.Cleanup(func() { time.Local = previous })
}

func localTCPListener(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

// ---------------------------------------------------------------- basics

func TestUnknownCommandSuggestsTheIntendedOne(t *testing.T) {
	r := runCLI(t, t.TempDir(), "pnig", "1.1.1.1")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `unknown command "pnig" (did you mean "ping"?)`) {
		t.Fatalf("%+v", r)
	}
}

func TestSuggestionsOmitHiddenCommands(t *testing.T) {
	for _, arguments := range [][]string{{"trend"}, {"work"}, {"help", "trend"}, {"helper", "runs"}, {"help", "helper", "runs"}, {"agents", "serves"}} {
		r := runCLI(t, t.TempDir(), arguments...)
		if r.exitCode != exitUsage || strings.Contains(r.stderr, "did you mean") {
			t.Errorf("%q: got the exit code %d and %q", arguments, r.exitCode, r.stderr)
		}
	}
}

func TestHelpListsEveryCommandWithASummary(t *testing.T) {
	r := runCLI(t, t.TempDir(), "help")
	requireSuccess(t, r)
	for _, command := range allCommands() {
		if command.hidden {
			if strings.Contains(r.stdout, command.summary) {
				t.Fatalf("the hidden command %s is listed:\n%s", command.name, r.stdout)
			}
			continue
		}
		requireContains(t, r.stdout, command.name, command.summary)
	}
	r = runCLI(t, t.TempDir(), "help", "show")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "deriba show TARGET", "--last")
	r = runCLI(t, t.TempDir(), "help", "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "usage: deriba config check", "--strict")
	if r := runCLI(t, t.TempDir(), "help", "confg"); r.exitCode != 2 || !strings.Contains(r.stderr, `did you mean "config"?`) {
		t.Fatalf("help with a misspelled command: %+v", r)
	}
}

func TestVersionFlagIsTheVersionCommand(t *testing.T) {
	version := runCLI(t, t.TempDir(), "version")
	requireSuccess(t, version)
	flag := runCLI(t, t.TempDir(), "--version")
	requireSuccess(t, flag)
	if flag.stdout != version.stdout || !strings.HasPrefix(flag.stdout, "deriba ") {
		t.Fatalf("--version printed %q, version printed %q", flag.stdout, version.stdout)
	}
}

// Deriba is often started through a symbolic link in PATH. On macOS, os.Executable then returns the path of
// the link.
func TestInstalledExecutableFollowsSymbolicLinks(t *testing.T) {
	// On macOS, the path of t.TempDir contains a symbolic link.
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(prefix, "bin", "deriba")
	if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "deriba")
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	if got := installedExecutable(link); got != program {
		t.Fatalf("installedExecutable(%q) = %q, want %q", link, got, program)
	}
	if got := installedExecutable(program); got != program {
		t.Fatalf("installedExecutable(%q) = %q, want the same path", program, got)
	}
	missing := filepath.Join(prefix, "missing", "deriba")
	if got := installedExecutable(missing); got != missing {
		t.Fatalf("installedExecutable(%q) = %q, want the same path", missing, got)
	}
	if got := installedExecutable(""); got != "" {
		t.Fatalf(`installedExecutable("") = %q, want ""`, got)
	}
}

func TestHelpFlagAfterEveryCommand(t *testing.T) {
	for _, command := range allCommands() {
		for _, helpFlag := range []string{"--help", "-h"} {
			r := runCLI(t, t.TempDir(), command.name, helpFlag)
			if r.exitCode != 0 || r.stdout != command.usage+"\n" || r.stderr != "" {
				t.Fatalf("deriba %s %s: %+v", command.name, helpFlag, r)
			}
		}
	}
	r := runCLI(t, t.TempDir(), "show", "Cloudflare", "--last", "1h", "--help")
	if r.exitCode != 0 || !strings.Contains(r.stdout, "deriba show TARGET") || r.stderr != "" {
		t.Fatalf("show with --help among other flags: %+v", r)
	}
	for _, command := range allCommands() {
		for _, subcommand := range command.subcommands {
			r = runCLI(t, t.TempDir(), command.name, subcommand.name, "--help")
			if r.exitCode != 0 || r.stdout != subcommand.usage+"\n" || !strings.HasPrefix(r.stdout, "usage: deriba "+command.name) {
				t.Fatalf("deriba %s %s --help: %+v", command.name, subcommand.name, r)
			}
		}
	}
}

func TestBadFlagNamesTheCommand(t *testing.T) {
	r := runCLI(t, t.TempDir(), "ping", "--cuont", "3", "x")
	if r.exitCode != 2 || !strings.Contains(r.stderr, "deriba ping: unknown option --cuont (did you mean \"--count\"?)") {
		t.Fatalf("%+v", r)
	}
	// The synopsis follows the problem. The complete usage would move the problem off the screen.
	requireContains(t, r.stderr, "usage: deriba ping [options] HOST...", "Run `deriba help ping` to see all options.")
	if strings.Contains(r.stderr, "examples:") {
		t.Fatalf("the whole usage follows the problem:\n%s", r.stderr)
	}
	r = runCLI(t, t.TempDir(), "ping", "--count", "x", "y")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `"x" is not a valid value for --count. Use a whole number`) {
		t.Fatalf("%+v", r)
	}
	r = runCLI(t, t.TempDir(), "show", "Cloudflare", "--last")
	if r.exitCode != 2 || !strings.Contains(r.stderr, "--last requires a value") {
		t.Fatalf("%+v", r)
	}
	r = runCLI(t, t.TempDir(), "report", "--sort", "wrost")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `--sort must be worst, name, median, loss or jitter (did you mean "worst"?)`) {
		t.Fatalf("%+v", r)
	}
}

// TestCommandsWithoutArgumentsRejectThem checks that unexpected arguments cause a usage error instead of
// being ignored.
func TestCommandsWithoutArgumentsRejectThem(t *testing.T) {
	commandLines := map[string][]string{
		"config check does not take positional arguments (\"/etc/smokeping/config\"). Specify the file with --config FILE": {
			"config", "check", "/etc/smokeping/config"},
		"config paths does not take positional arguments":                        {"config", "paths", "extra"},
		"config init does not take positional arguments":                         {"config", "init", "extra"},
		"status does not take positional arguments":                              {"status", "Cloudflare"},
		"report does not take positional arguments":                              {"report", "Cloudflare"},
		"start does not take positional arguments":                               {"start", "extra"},
		"doctor does not take positional arguments":                              {"doctor", "extra"},
		"version does not take positional arguments":                             {"version", "extra"},
		"alerts list does not take positional arguments":                         {"alerts", "list", "extra"},
		"alerts test does not take positional arguments":                         {"alerts", "test", "--pattern", ">0%", "--history", "0%", "extra"},
		"completion targets does not take positional arguments":                  {"completion", "targets", "extra"},
		"stop does not take arguments":                                           {"stop", "extra"},
		"reload does not take positional arguments":                              {"reload", "extra"},
		"events does not take positional arguments":                              {"events", "extra"},
		"service install does not take positional arguments":                     {"service", "install", "--dry-run", "extra"},
		"service uninstall does not take positional arguments":                   {"service", "uninstall", "--dry-run", "extra"},
		"worker does not take arguments":                                         {"worker", "extra"},
		"show does not have subcommands. Run `deriba help show`":                 {"help", "show", "x"},
		"config check does not have subcommands. Run `deriba help config check`": {"help", "config", "check", "x"},
	}
	for want, arguments := range commandLines {
		r := runCLI(t, t.TempDir(), arguments...)
		if r.exitCode != exitUsage || !strings.Contains(r.stderr, want) {
			t.Fatalf("deriba %s: exit code %d, want %d with %q:\n%s", strings.Join(arguments, " "), r.exitCode, exitUsage, want, r.stderr)
		}
	}
}

// ---------------------------------------------------------------- config

func writeConfig(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".config", "deriba", "config")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(body), 0o644)
	return path
}

const exampleConfig = `*** Database ***
step = 300
pings = 5

*** Alerts ***
to = notification
+ someloss
type = loss
pattern = >0%%,*2*,>0%%

*** Targets ***
probe = TCPPing
port = %d
+ Internet
++ Cloudflare
host = 127.0.0.1
alerts = someloss
++ Quad9
host = 127.0.0.1
`

// ---------------------------------------------------------------- doctor

func runCLIWithShortState(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t)}
	return runWithEnvironment(environment, arguments...)
}

func TestDoctorReportsEverySection(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLIWithShortState(t, home, "doctor")
	requireContains(t, r.stdout, "Platform", "Paths", "Configuration", "ICMP", "Alert delivery", "Recorder")
	// The result depends on the test computer, for example on its ICMP sockets and on notify-send.
	wantExitCode := exitSuccess
	if strings.Contains(r.stdout, "[!!]") {
		wantExitCode = exitFailure
	}
	if r.exitCode != wantExitCode {
		t.Fatalf("exit code %d, want %d:\n%s", r.exitCode, wantExitCode, r.stdout)
	}
}

func TestAFileInALockedFolderIsNotMissing(t *testing.T) {
	if isRoot() {
		t.Skip("root can read every folder")
	}
	home := t.TempDir()
	folder := filepath.Dir(writeConfig(t, home, fmt.Sprintf(exampleConfig, 9)))
	err := os.Chmod(folder, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	r := runCLI(t, home, "doctor")
	requireContains(t, wordsOf(r.stdout), "[!!] Deriba cannot access the configuration file "+filepath.Join(folder, "config")+" (the XDG default, ~/.config): ", "permission denied")
	r = runCLI(t, home, "config", "paths")
	requireRow(t, r.stdout, "configuration file", filepath.Join(folder, "config"), "exists", "the XDG default, ~/.config")
}

func TestDoctorFailsOnProblemsThatMustBeFixed(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, strings.Replace(fmt.Sprintf(exampleConfig, 9), "to = notification", "to = |/no/such/alert-program", 1))
	r := runCLI(t, home, "doctor")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d:\n%s", r.exitCode, exitFailure, r.stdout)
	}
	requireContains(t, r.stdout,
		"[!!] Deriba cannot run the alert program /no/such/alert-program, because it does not exist.\n",
		"deriba alerts send-test")
}
