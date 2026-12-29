package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/paths"
)

func TestWaitForDaemonEndsWithTheStatusOrTheEarlyExit(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	client := newDaemonClient(d.socket)
	// The daemon does not listen yet, so only its exit can end the wait.
	for want, exitError := range map[string]error{
		"the recorder ended during its start (exit status 0)": nil,
		"the recorder ended during its start (exit status 3)": errors.New("exit status 3"),
	} {
		daemonExited := make(chan error, 1)
		daemonExited <- exitError
		_, err := waitForDaemon(client, 4242, daemonExited)
		var earlyExit *earlyDaemonExit
		if !errors.As(err, &earlyExit) || err.Error() != want {
			t.Errorf("waitForDaemon = %v, want the early exit %q", err, want)
		}
	}
	// Deriba cannot observe the exit of a daemon that the service manager started.
	d.listen(t)
	status, err := waitForDaemon(client, 0, nil)
	if err != nil || status.DaemonProcessID != 4242 {
		t.Errorf("waitForDaemon = %+v, %v, want the status of process 4242", status, err)
	}
	status, err = waitForDaemon(client, 4242, make(chan error))
	if err != nil || status.DaemonProcessID != 4242 {
		t.Errorf("waitForDaemon = %+v, %v, want the status of process 4242", status, err)
	}
}

// newFakeDaemonStartedAs returns a fake daemon that does not listen yet. `deriba start` runs daemonProgram.
func newFakeDaemonStartedAs(t *testing.T, daemonProgram string) *fakeDaemon {
	t.Helper()
	d := newFakeDaemon(t, fakeStatus)
	writeConfig(t, d.environment["HOME"], "*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n")
	d.environment["DERIBAD"] = daemonProgram
	return d
}

// If two `deriba start` commands run simultaneously, the second daemon exits because the socket is already in
// use.
func TestStartReportsAnotherDaemonThatStartedAtTheSameMoment(t *testing.T) {
	daemonProgram := writeFakeDaemonProgram(t, "touch \"$0.started\"\nsleep 1\necho 'another recorder is already running' >&2\nexit 1\n")
	d := newFakeDaemonStartedAs(t, daemonProgram)
	listens := make(chan bool)
	go func() {
		waitForFile(daemonProgram + ".started")
		d.listen(t)
		close(listens)
	}()

	result := d.run(t, "start")
	<-listens
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d:\n%s%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	requireContains(t, result.stderr, "deriba: the recorder is already running and uses the socket "+d.socket+".")
}

// `deriba stop` could not reach a daemon without a socket.
func TestStartEndsADaemonThatDoesNotAnswer(t *testing.T) {
	if testing.Short() {
		t.Skipf("the test waits for %d seconds", daemonStartSeconds)
	}
	t.Parallel()
	daemonProgram := writeFakeDaemonProgram(t, "echo $$ > \"$0.pid\"\nexec sleep 60\n")
	result := newFakeDaemonStartedAs(t, daemonProgram).run(t, "start")
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d:\n%s%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	requireContains(t, result.stderr, "the recorder did not respond within 20 seconds and was ended by Deriba (signal: killed). Look for the reason in the log ")
	processText, err := os.ReadFile(daemonProgram + ".pid")
	if err != nil {
		t.Fatal(err)
	}
	processID, err := strconv.Atoi(strings.TrimSpace(string(processText)))
	if err != nil {
		t.Fatal(err)
	}
	err = syscall.Kill(processID, 0)
	if !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the recorder still runs (%v)", err)
	}
}

// DERIBAD can be a script that starts the daemon as a separate process.
func TestStartFindsTheDaemonOfAScript(t *testing.T) {
	if testing.Short() {
		t.Skipf("the test waits for %d seconds", daemonStartSeconds)
	}
	t.Parallel()
	daemonProgram := writeFakeDaemonProgram(t, "echo $$ > \"$0.pid\"\nexec sleep 25\n")
	d := newFakeDaemonStartedAs(t, daemonProgram)
	listens := make(chan bool)
	go func() {
		waitForFile(daemonProgram + ".pid")
		d.listen(t)
		close(listens)
	}()

	result := d.run(t, "start")
	<-listens
	requireSuccess(t, result)
	requireContains(t, result.stdout, "The recorder is now measuring ", " in the background (process ")
}

func TestMetricsAddressIsAnIPAddressWithAPort(t *testing.T) {
	addresses := map[string]string{
		"127.0.0.1:9375":          "127.0.0.1:9375",
		"0.0.0.0:9375":            "0.0.0.0:9375",
		"[::1]:9375":              "[::1]:9375",
		"[0:0:0:0:0:0:0:1]:9375":  "[::1]:9375",
		"[::ffff:127.0.0.1]:9375": "127.0.0.1:9375",
	}
	for address, want := range addresses {
		got, problem := parseMetricsAddress(address)
		if problem != nil || got != want {
			t.Fatalf("--metrics-address %s: got %q, %v, want %q", address, got, problem, want)
		}
	}
	problems := map[string]string{
		"localhost:9375":     `Replace "localhost" with an IP address, such as 127.0.0.1 for local access`,
		":9375":              `Replace "" with an IP address`,
		"9375":               "Use an IP address and port, such as 127.0.0.1:9375",
		"127.0.0.1":          "Use an IP address and port",
		"127.0.0.1:0":        "requires a port from 1 to 65535",
		"127.0.0.1:65536":    "requires a port from 1 to 65535",
		"[fe80::1%en0]:9375": `Replace "fe80::1%en0" with an IP address`,
	}
	for address, want := range problems {
		result := runCLI(t, t.TempDir(), "start", "--metrics-address", address)
		if result.exitCode != exitUsage || !strings.Contains(result.stderr, want) {
			t.Fatalf("--metrics-address %s: exit code %d, want %d with %q:\n%s", address, result.exitCode, exitUsage, want, result.stderr)
		}
	}
}

// The daemon may open a TCP port only if --metrics-address is given, even if the environment contains
// DERIBA_METRICS_ADDRESS.
func TestTheDaemonGetsTheMetricsAddressOnlyFromTheOption(t *testing.T) {
	t.Setenv("DERIBA_METRICS_ADDRESS", "0.0.0.0:9375")
	home := t.TempDir()
	environment := func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	}
	invocation := &invocation{environment: environment, paths: paths.Resolve(environment, home, "/usr/local/bin/deriba")}

	daemonCommand := newDaemonCommand(invocation, startOptions{configurationPath: "/c"}, "/w", nil)
	if got := lastValueOf(daemonCommand.Env, "DERIBA_METRICS_ADDRESS"); got != "" {
		t.Fatalf("without --metrics-address, the recorder gets the address %q", got)
	}
	options := startOptions{configurationPath: "/c", metricsAddress: "127.0.0.1:9375"}
	daemonCommand = newDaemonCommand(invocation, options, "/w", nil)
	if got := lastValueOf(daemonCommand.Env, "DERIBA_METRICS_ADDRESS"); got != "127.0.0.1:9375" {
		t.Fatalf("with --metrics-address 127.0.0.1:9375, the recorder gets the address %q", got)
	}
}

// lastValueOf returns the last value of a variable. exec.Cmd also uses the last one if a variable is listed
// twice.
func lastValueOf(environment []string, name string) string {
	value := ""
	for _, variable := range environment {
		variableName, variableValue, _ := strings.Cut(variable, "=")
		if variableName == name {
			value = variableValue
		}
	}
	return value
}

func TestStartRefusesAMetricsAddressInUse(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\ntouch \"$0.started\"\n"), 0o755)
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "DERIBAD": daemonProgram}
	busyPort := localTCPListener(t)

	result := runWithEnvironment(environment, "start", "--config", configurationPath, "--metrics-address", fmt.Sprintf("127.0.0.1:%d", busyPort))
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	requireContains(t, result.stderr, fmt.Sprintf("cannot serve GET /metrics on 127.0.0.1:%d (--metrics-address)", busyPort),
		"address already in use", "Deriba did not start the recorder")
	if _, err := os.Stat(daemonProgram + ".started"); err == nil {
		t.Fatalf("the recorder was started although its metrics address is in use")
	}
}

// The address of a laptop is available only in one network, but launchd and systemd start the daemon in all
// networks. They run the command in the foreground without a terminal.
func TestServicesStartWithAMetricsAddressThatIsNotAvailable(t *testing.T) {
	environment, _ := serviceEnvironment(t)
	writeConfig(t, environment["HOME"], "*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n")
	daemonProgram := writeFakeDaemonProgram(t, "echo \"$DERIBA_METRICS_ADDRESS\" > \"$0.started\"\n")
	environment["DERIBAD"] = daemonProgram
	metricsAddress := fmt.Sprintf("127.0.0.1:%d", localTCPListener(t))
	// isTerminal treats the null device as a terminal, because both are character devices.
	terminal, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()

	cases := []struct {
		name         string
		options      []string
		stdout       io.Writer
		wantExitCode int
	}{
		{"launchd", []string{"--foreground", "--daemon-log"}, terminal, exitSuccess},
		{"systemd", []string{"--foreground"}, &bytes.Buffer{}, exitSuccess},
		{"a terminal", []string{"--foreground"}, terminal, exitFailure},
	}
	for _, testCase := range cases {
		os.Remove(daemonProgram + ".started")
		arguments := append([]string{"start", "--metrics-address", metricsAddress}, testCase.options...)
		var stderr bytes.Buffer
		exitCode := run(arguments, func(name string) string { return environment[name] }, strings.NewReader(""), testCase.stdout, &stderr)
		if exitCode != testCase.wantExitCode {
			t.Errorf("%s: exit code %d, want %d:\n%s", testCase.name, exitCode, testCase.wantExitCode, stderr.String())
		}
		receivedAddress, _ := os.ReadFile(daemonProgram + ".started")
		if started := string(receivedAddress) == metricsAddress+"\n"; started != (testCase.wantExitCode == exitSuccess) {
			t.Errorf("%s: the recorder received the address %q:\n%s", testCase.name, receivedAddress, stderr.String())
		}
	}
}

func TestStartReportsADaemonThatExitsDuringItsStart(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\necho 'deribad: cannot listen on the socket' >&2\nexit 1\n"), 0o755)
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "DERIBAD": daemonProgram}

	started := time.Now()
	result := runWithEnvironment(environment, "start", "--config", configurationPath)
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("deriba start waited %v for a recorder that had exited", elapsed)
	}
	requireContains(t, result.stderr, "the recorder ended during its start (exit status 1)", "deribad: cannot listen on the socket")
}

// The socket file remains after a crash or a power failure. The commands must explain this instead of
// printing the connection error.
func TestSocketOfADaemonThatDidNotStopIsExplained(t *testing.T) {
	home := t.TempDir()
	state := shortStateDirectory(t)
	socketPath := filepath.Join(state, "deriba", "deribad.sock")
	os.MkdirAll(filepath.Dir(socketPath), 0o700)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	listener.Close()
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": state}

	stopped := runWithEnvironment(environment, "stop")
	requireSuccess(t, stopped)
	requireContains(t, stopped.stdout, "The recorder is not running.")
	for _, command := range []string{"status", "reload"} {
		result := runWithEnvironment(environment, command)
		if result.exitCode != exitFailure {
			t.Fatalf("deriba %s: exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", command, result.exitCode, exitFailure, result.stdout, result.stderr)
		}
		requireContains(t, result.stderr, "deriba: the recorder ended unexpectedly, for example after a power failure (its socket "+socketPath+
			" still exists). Start the recorder with `deriba start`")
		if strings.Contains(result.stderr, "connection refused") || strings.Contains(result.stderr, "http://") {
			t.Fatalf("deriba %s shows the error of the failed connection:\n%s", command, result.stderr)
		}
	}
}

// On these signals, the command must stop the daemon with SIGTERM and wait for its exit.
func TestForegroundStartStopsTheDaemonInOrderOnASignal(t *testing.T) {
	daemonProgram := writeFakeDaemonProgram(t, "trap 'echo stopped > \"$0.stopped\"; exit 0' TERM\n"+
		"echo started > \"$0.started\"\nwhile :; do sleep 0.05; done\n")
	for _, stopSignal := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		os.Remove(daemonProgram + ".started")
		os.Remove(daemonProgram + ".stopped")
		stopSignals := make(chan os.Signal, 1)
		go sendWhenFileExists(daemonProgram+".started", stopSignals, stopSignal)

		err := runUntilExitOrStopSignal(exec.Command(daemonProgram), stopSignals)
		if err != nil {
			t.Fatalf("%v: got the error %v for a recorder that stopped in order", stopSignal, err)
		}
		_, err = os.Stat(daemonProgram + ".stopped")
		if err != nil {
			t.Fatalf("%v: the command returned before the recorder had stopped in order: %v", stopSignal, err)
		}
	}
}

// `deriba stop` does not find the daemon while it is starting, because the socket does not exist yet. A stop of
// the container must work nevertheless.
func TestTheContainerStopsWhileTheDaemonIsStarting(t *testing.T) {
	program := writeFakeProgram(t, "deriba", "[ \"$1\" = start ] || exit 1\n"+
		"trap 'echo stopped > \"$0.stopped\"; exit 0' TERM\n"+
		"sleep 0.3\necho started > \"$0.started\"\nfor step in $(seq 60); do sleep 0.05; done\n")
	script := exec.Command("sh", "../../../contrib/docker/entrypoint.sh")
	// The script only checks that the configuration exists.
	script.Env = append(os.Environ(), "DERIBA_CONFIG="+program, "PATH="+filepath.Dir(program)+":"+os.Getenv("PATH"))
	stopSignals := make(chan os.Signal, 1)
	go sendWhenFileExists(program+".started", stopSignals, syscall.SIGTERM)

	err := runUntilExitOrStopSignal(script, stopSignals)
	if err != nil {
		t.Fatalf("got the error %v for a container that was stopped", err)
	}
	_, err = os.Stat(program + ".stopped")
	if err != nil {
		t.Fatalf("deriba start did not receive the signal: %v", err)
	}
}

// The user presses Ctrl-C again while the recorder is stopping. The container must continue to wait, because its
// end would kill the recorder before it records that it was stopped.
func TestTheContainerWaitsAfterASecondSignal(t *testing.T) {
	program := writeFakeProgram(t, "deriba",
		"trap 'echo > \"$0.stopping\"; sleep 0.5; echo stopped > \"$0.stopped\"; exit 0' TERM\n"+
			"echo started > \"$0.started\"\nfor step in $(seq 60); do sleep 0.05; done\n")
	script := exec.Command("sh", "../../../contrib/docker/entrypoint.sh")
	script.Env = append(os.Environ(), "DERIBA_CONFIG="+program, "PATH="+filepath.Dir(program)+":"+os.Getenv("PATH"))
	err := script.Start()
	if err != nil {
		t.Fatal(err)
	}
	for _, reached := range []string{".started", ".stopping"} {
		waitForFile(program + reached)
		err = script.Process.Signal(syscall.SIGTERM)
		if err != nil {
			t.Fatal(err)
		}
	}
	err = script.Wait()
	if err != nil {
		t.Fatalf("got the error %v for a container that was stopped twice", err)
	}
	_, err = os.Stat(program + ".stopped")
	if err != nil {
		t.Fatalf("the container ended before deriba start: %v", err)
	}
}

// SIGTERM terminates a daemon that has not installed its signal handlers yet. This is an error only without a
// stop request.
func TestForegroundStartReportsADaemonThatEndsWithoutARequest(t *testing.T) {
	endedBySignal := writeFakeDaemonProgram(t, "echo started > \"$0.started\"\nexec sleep 30\n")
	stopSignals := make(chan os.Signal, 1)
	go sendWhenFileExists(endedBySignal+".started", stopSignals, syscall.SIGTERM)
	err := runUntilExitOrStopSignal(exec.Command(endedBySignal), stopSignals)
	if err != nil {
		t.Fatalf("got the error %v for a recorder that SIGTERM ended after a stop request", err)
	}

	cases := []struct {
		body      string
		wantError string
	}{
		{"kill -TERM $$\nsleep 30\n", "the recorder ended unexpectedly (signal: terminated)"},
		{"exit 3\n", "the recorder ended unexpectedly (exit status 3)"},
	}
	for _, testCase := range cases {
		daemonProgram := writeFakeDaemonProgram(t, testCase.body)
		err := runUntilExitOrStopSignal(exec.Command(daemonProgram), make(chan os.Signal, 1))
		if err == nil || err.Error() != testCase.wantError {
			t.Fatalf("recorder %q: got the error %v, want %q", testCase.body, err, testCase.wantError)
		}
	}

	err = runUntilExitOrStopSignal(exec.Command(filepath.Join(t.TempDir(), "missing")), make(chan os.Signal, 1))
	if err == nil || !strings.HasPrefix(err.Error(), "Deriba could not start the program ") {
		t.Fatalf("got the error %v for a recorder program that does not exist, want one that names the program", err)
	}
}

func TestForegroundStartReturnsTheResultOfTheDaemon(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	cases := []struct {
		body         string
		wantExitCode int
		wantStderr   string
	}{
		{"echo 'the recorder ran'\nexit 0\n", exitSuccess, ""},
		{"exit 3\n", exitFailure, "deriba: the recorder ended unexpectedly (exit status 3)"},
	}
	for _, testCase := range cases {
		daemonProgram := writeFakeDaemonProgram(t, testCase.body)
		environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "DERIBAD": daemonProgram}

		result := runWithEnvironment(environment, "start", "--foreground", "--config", configurationPath)
		if result.exitCode != testCase.wantExitCode {
			t.Fatalf("recorder %q: exit code %d, want %d\nstdout:\n%s\nstderr:\n%s",
				testCase.body, result.exitCode, testCase.wantExitCode, result.stdout, result.stderr)
		}
		requireContains(t, result.stderr, testCase.wantStderr)
	}
}

// The daemon rereads this path on reload and reports it to commands in other directories, so it must be
// absolute.
func TestStartPassesAnAbsoluteConfigurationPath(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "config"), []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\nprintf %s \"$DERIBA_CONFIG\" > \"$0.config\"\nexit 1\n"), 0o755)
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "DERIBAD": daemonProgram}
	t.Chdir(home)

	result := runWithEnvironment(environment, "start", "--config", "config")
	requireContains(t, result.stderr, "the recorder ended during its start")
	passed, err := os.ReadFile(daemonProgram + ".config")
	if err != nil {
		t.Fatalf("the recorder was not started: %v\n%s", err, result.stderr)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(home, "config"))
	got, _ := filepath.EvalSymlinks(string(passed))
	if !filepath.IsAbs(string(passed)) || got != want {
		t.Fatalf("the recorder got the configuration path %q, want the absolute path of %s", passed, want)
	}
}

func TestStartRefusesASocketPathThatIsTooLong(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\ntouch \"$0.started\"\n"), 0o755)
	state := filepath.Join(home, strings.Repeat("s", 120))
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": state, "DERIBAD": daemonProgram}

	result := runWithEnvironment(environment, "start", "--config", configurationPath)
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstderr:\n%s", result.exitCode, exitFailure, result.stderr)
	}
	requireContains(t, result.stderr, "Deriba did not start the recorder", "XDG_STATE_HOME")
	if _, err := os.Stat(daemonProgram + ".started"); err == nil {
		t.Fatalf("the recorder was started although its socket path is too long")
	}
}
