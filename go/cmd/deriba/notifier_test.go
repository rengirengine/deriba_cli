package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deriba/internal/paths"
)

// writeFakeNotifier writes a shell script that replaces the notifier app, which would request a permission on
// the computer of the developer.
func writeFakeNotifier(t *testing.T, body string) string {
	t.Helper()
	return writeFakeProgram(t, "deriba-notifier", body)
}

func configurationWithAlertsTo(recipient string) string {
	return "*** Alerts ***\nto = " + recipient + "\n+ anyloss\ntype = loss\npattern = >0%\n" +
		"*** Targets ***\nprobe = ICMP\nalerts = anyloss\n+ Loopback\nhost = 127.0.0.1\n"
}

// openFakeTerminal opens the null device, which isTerminal treats as a terminal. It discards the output of
// the command.
func openFakeTerminal(t *testing.T) *os.File {
	t.Helper()
	terminal, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	return terminal
}

func TestStartInATerminalAsksForThePermissionToShowNotifications(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("notifications need a permission on macOS alone")
	}
	terminal := openFakeTerminal(t)
	const refusal = "echo 'deriba-notifier: the notifications are turned off' >&2\nexit 1\n"

	cases := []struct {
		name         string
		recipient    string
		notifierBody string
		stdout       io.Writer
		wantCalls    string
		wantStderr   string
	}{
		{"allowed", "notification", "exit 0\n", terminal, "--ask\nrecorder\n", ""},
		{"denied", "notification", refusal, terminal, "--ask\nrecorder\n",
			"deriba: note: macOS does not show the notifications of Deriba: the notifications are turned off\n"},
		{"without a terminal", "notification", refusal, &bytes.Buffer{}, "recorder\n", ""},
		{"without desktop notifications", "|/usr/bin/true", refusal, terminal, "recorder\n", ""},
	}
	for _, testCase := range cases {
		environment, _ := serviceEnvironment(t)
		writeConfig(t, environment["HOME"], configurationWithAlertsTo(testCase.recipient))
		calls := filepath.Join(t.TempDir(), "calls")
		environment["DERIBA_NOTIFIER"] = writeFakeNotifier(t, fmt.Sprintf("echo \"$@\" >> '%s'\n", calls)+testCase.notifierBody)
		environment["DERIBAD"] = writeFakeDaemonProgram(t, fmt.Sprintf("echo recorder >> '%s'\n", calls))

		var stderr bytes.Buffer
		exitCode := run([]string{"start", "--foreground"}, func(name string) string { return environment[name] },
			strings.NewReader(""), testCase.stdout, &stderr)
		if exitCode != exitSuccess || stderr.String() != testCase.wantStderr {
			t.Errorf("%s: exit code %d and standard error %q, want 0 and %q", testCase.name, exitCode, stderr.String(), testCase.wantStderr)
		}
		if got := readFile(t, calls); got != testCase.wantCalls {
			t.Errorf("%s: deriba start ran these programs:\n%s\nwant:\n%s", testCase.name, got, testCase.wantCalls)
		}
	}
}

// The user can install the service without running `deriba start` first. A dry run must not request the
// permission.
func TestServiceInstallAsksForThePermissionToShowNotifications(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("notifications need a permission on macOS alone")
	}
	calls := filepath.Join(t.TempDir(), "calls")
	d := newFakeDaemon(t, fakeStatus)
	installFakeServiceManager(t, d)
	writeConfig(t, d.environment["HOME"], configurationWithAlertsTo("notification"))
	d.environment["DERIBA_NOTIFIER"] = writeFakeNotifier(t, fmt.Sprintf("echo \"$@\" >> '%s'\n", calls))
	d.environment["DERIBAD"] = writeFakeDaemonProgram(t, "exit 0\n")
	readEnvironment := func(name string) string { return d.environment[name] }

	for _, testCase := range []struct {
		arguments []string
		wantCalls string
	}{
		{[]string{"service", "install", "--dry-run"}, ""},
		{[]string{"service", "install"}, "--ask\n"},
	} {
		var stderr bytes.Buffer
		exitCode := run(testCase.arguments, readEnvironment, strings.NewReader(""), openFakeTerminal(t), &stderr)
		if exitCode != exitSuccess {
			t.Errorf("%v: exit code %d and standard error %q", testCase.arguments, exitCode, stderr.String())
		}
		content, _ := os.ReadFile(calls)
		if got := string(content); got != testCase.wantCalls {
			t.Errorf("%v: the notifier was called with %q, want %q", testCase.arguments, got, testCase.wantCalls)
		}
	}
}

// The dialog of macOS appears outside the terminal. The app prints a line about it, which the user must see.
func TestTheOutputOfTheNotifierIsPassedOn(t *testing.T) {
	var output bytes.Buffer
	err := runNotifier(writeFakeNotifier(t, "echo \"macOS asks because of $1\"\n"), "--ask", &output)
	if err != nil || output.String() != "macOS asks because of --ask\n" {
		t.Errorf("got the error %v and the output %q", err, output.String())
	}
}

func TestDoctorChecksThePermissionToShowNotifications(t *testing.T) {
	cases := []struct {
		name         string
		notifierBody string
		wantStatus   doctorStatus
		wantText     string
	}{
		{"allowed", "[ \"$*\" = --check ]\n", doctorOK, "macOS displays the alerts as notifications, which the notifier app at "},
		{"denied", "echo 'deriba-notifier: the notifications are turned off' >&2\nexit 1\n", doctorProblem,
			"macOS does not show the notifications of Deriba: the notifications are turned off"},
		{"a program that ends without a reason", "exit 3\n", doctorProblem, "deriba-notifier failed: exit status 3"},
	}
	for _, testCase := range cases {
		item := checkNotifier(paths.Location{Path: writeFakeNotifier(t, testCase.notifierBody)})
		if item.status != testCase.wantStatus || !strings.Contains(item.text, testCase.wantText) {
			t.Errorf("%s: got %+v, want the state %s and %q", testCase.name, item, testCase.wantStatus, testCase.wantText)
		}
	}
	item := checkNotifier(paths.Location{Path: filepath.Join(t.TempDir(), "missing")})
	if item.status != doctorAbsent {
		t.Errorf("without the app: got %+v, want the state %s", item, doctorAbsent)
	}
}
