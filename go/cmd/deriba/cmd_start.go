package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"deriba/internal/paths"
	"deriba/internal/textfmt"
)

const startUsage = `usage: deriba start [--config FILE] [--foreground [--daemon-log]]
                    [--metrics-address IP:PORT]

Start the recorder (deribad), a background program that measures the targets in
your configuration file until you stop it with ` + "`deriba stop`" + ` or turn off the
computer. Use ` + "`deriba status`" + ` to see the latest results.

If the login service is installed (see ` + "`deriba help service`" + `), launchd or
systemd starts the recorder with the options that you selected during the
installation. The options --config, --metrics-address and --foreground start the
recorder without this service.

options:
  --config FILE              use this configuration file
  --foreground               keep the recorder in the terminal and print its log
                             there until you press Ctrl-C
  --daemon-log               with --foreground, write the log to the log file
                             instead of the terminal, as the login service of
                             macOS does
  --metrics-address IP:PORT  serve GET /metrics over TCP for Prometheus. Use
                             127.0.0.1:9375 for access from this computer, or
                             0.0.0.0:9375 for access through all IPv4
                             interfaces. Programs can use the rest of the API
                             only through the local socket.

You can find the log with ` + "`deriba config paths`" + `. When the log exceeds 4 MiB, the
recorder moves its contents to a second file with the suffix .1 and continues
with an empty log.`

type startOptions struct {
	configurationPath string
	foreground        bool
	// toDaemonLog is true in the background and with --foreground --daemon-log.
	toDaemonLog bool
	// metricsAddress has the form 127.0.0.1:9375 or [::1]:9375. If it is empty, the daemon serves GET /metrics
	// only on its socket.
	metricsAddress string
	// givesDaemonOptions is true if --config or --metrics-address is given. The daemon is then started without
	// the installed service, whose file contains its own options.
	givesDaemonOptions bool
}

// ownsDirectory returns true if the current user owns the directory. It always returns false for root.
func ownsDirectory(path string) bool {
	information, err := os.Stat(path)
	if err != nil || isRoot() {
		return false
	}
	owner, isKnown := information.Sys().(*syscall.Stat_t)
	return isKnown && int(owner.Uid) == os.Getuid()
}

func runStart(invocation *invocation, arguments []string) int {
	options, problem := parseStartOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, startUsage, problem)
	}
	if worksForAllUsers(invocation) && !ownsDirectory(invocation.paths.StateDirectory.Path) {
		// The recorder has its own account, which can write to these directories. As root, this command would
		// follow symbolic links and run configured programs that this account controls.
		exitCode := printFailure(invocation, "%s", serviceOfAllUsers)
		if options.foreground && options.toDaemonLog {
			// This is the command of a login service that was installed before the recorder for all users. After any
			// other exit status, launchd would start it again every 10 seconds.
			return exitSuccess
		}
		return exitCode
	}
	// The daemon rereads this path on reload and reports it to commands in other directories, so it must be
	// absolute.
	configurationPath, err := filepath.Abs(options.configurationPath)
	if err != nil {
		return printFailure(invocation, "Deriba cannot determine the absolute path of the configuration file %s: %v", options.configurationPath, err)
	}
	options.configurationPath = configurationPath
	// Only this user may read the socket, the logs and the saved alerts.
	err = os.MkdirAll(invocation.paths.StateDirectory.Path, 0o700)
	if err != nil {
		return printFailure(invocation, "Deriba could not create the directory for the log and the socket of the recorder: %v", err)
	}
	var daemonLog *os.File
	if options.toDaemonLog {
		daemonLog, err = openDaemonLog(invocation.paths.DaemonLogFile.Path)
		if err != nil {
			return printFailure(invocation, "Deriba could not open the log of the recorder: %v", err)
		}
		// The daemon uses its own descriptor. Errors of Close are irrelevant, because the file is only appended to.
		defer daemonLog.Close()
	}
	if options.toDaemonLog && options.foreground {
		// launchd discards standard output and standard error, so the messages of this command go to the daemon log
		// as well.
		invocation = invocationWritingTo(invocation, daemonLog)
	}
	if options.toDaemonLog {
		err = rotateFullDaemonLog(invocation.paths.DaemonLogFile.Path)
		if err != nil {
			fmt.Fprintf(invocation.stderr, "deriba: note: Deriba could not move the full log of the recorder to a second file (%v)\n", err)
		}
	}
	return startDaemon(invocation, options, daemonLog)
}

// startDaemon checks the requirements and starts the daemon. daemonLog is nil if the output goes to the
// terminal.
func startDaemon(invocation *invocation, options startOptions, daemonLog *os.File) int {
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	_, err := client.status()
	if err == nil {
		return printAlreadyRunning(invocation)
	}
	var definition serviceDefinition
	startsWithService := false
	if !options.foreground && !options.givesDaemonOptions {
		definition, startsWithService = installedServiceDefinition(invocation)
	}
	if startsWithService {
		// The service file can name a configuration other than the default one. The checks below must read the
		// configuration that the daemon will use.
		serviceConfigurationPath, hasConfigurationPath := configurationPathOfService(definition)
		if hasConfigurationPath {
			options.configurationPath = serviceConfigurationPath
		}
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return printFailure(invocation, "Deriba did not start the recorder, because %v", err)
	}
	if err != nil {
		fmt.Fprintf(invocation.stderr, "%v\nCorrect these errors in the configuration file before you start the recorder.\n", err)
		return exitFailure
	}
	err = checkDaemonCanStart(invocation, options)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	askForNotificationPermission(invocation, configuration)
	if startsWithService {
		return startDaemonWithService(invocation, definition, client)
	}
	daemonCommand := newDaemonCommand(invocation, options, workerProgram(invocation), daemonLog)
	if options.foreground {
		return runDaemonInForeground(invocation, daemonCommand, daemonLog)
	}
	return startDaemonInBackground(invocation, daemonCommand, daemonLog, client)
}

func printAlreadyRunning(invocation *invocation) int {
	return printFailure(invocation, "the recorder is already running and uses the socket %s. Run `deriba status` to see its latest measurements",
		invocation.paths.DaemonSocket.Path)
}

// checkDaemonCanStart checks the paths and options. startDaemon checks the configuration, because its errors
// are printed in a different form.
func checkDaemonCanStart(invocation *invocation, options startOptions) error {
	err := paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		return fmt.Errorf("Deriba did not start the recorder, because %w", err)
	}
	err = checkDaemonProgramExists(invocation.paths.DaemonProgram)
	if err != nil {
		return err
	}
	if invocation.executable == "" {
		return errors.New("Deriba cannot determine the path of its own program, which the recorder requires for the measurements")
	}
	// launchd and systemd run this command in the foreground without a terminal. They start it in all networks,
	// although the address may belong to only one of them. The daemon also runs without the address and retries
	// later.
	isRunByServiceManager := options.foreground && !isTerminal(invocation.stdout)
	if options.metricsAddress == "" || isRunByServiceManager {
		return nil
	}
	err = checkMetricsAddressIsFree(options.metricsAddress)
	if err != nil {
		return fmt.Errorf("Deriba did not start the recorder, because %w", err)
	}
	return nil
}

func checkDaemonProgramExists(daemonProgram paths.Location) error {
	_, err := os.Stat(daemonProgram.Path)
	if err != nil {
		return fmt.Errorf("the program of the recorder does not exist at %s (%s). Install Deriba again, for example with `make && make install` in the folder of the source code, or set the environment variable DERIBAD to the path of deribad",
			daemonProgram.Path, daemonProgram.ChosenBecause)
	}
	return nil
}

func parseStartOptions(invocation *invocation, arguments []string) (startOptions, *usageProblem) {
	flagSet := newFlagSet("start")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	foreground := flagSet.Bool("foreground", false, "")
	daemonLog := flagSet.Bool("daemon-log", false, "")
	metricsAddress := flagSet.String("metrics-address", "", "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return startOptions{}, problem
	}
	if *daemonLog && !*foreground {
		return startOptions{}, newUsageProblem("--daemon-log requires --foreground, because the recorder always writes to the log file when it runs in the background")
	}
	options := startOptions{
		configurationPath:  *configurationPath,
		foreground:         *foreground,
		toDaemonLog:        !*foreground || *daemonLog,
		givesDaemonOptions: optionIsGiven(flagSet, "config", "metrics-address"),
	}
	if *metricsAddress != "" {
		options.metricsAddress, problem = parseMetricsAddress(*metricsAddress)
		if problem != nil {
			return startOptions{}, problem
		}
	}
	return options, nil
}

// parseMetricsAddress returns the address in the form that the daemon expects, such as 127.0.0.1:9375 or
// [::1]:9375. It rejects host names, because the IP address determines which computers can access the
// metrics. 127.0.0.1 restricts access to this computer, whereas 0.0.0.0 also permits other computers.
func parseMetricsAddress(address string) (string, *usageProblem) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return "", newUsageProblem("invalid --metrics-address %q. Use an IP address and port, such as 127.0.0.1:9375", address)
	}
	ipAddress := net.ParseIP(host)
	if ipAddress == nil {
		return "", newUsageProblem("invalid --metrics-address %q. Replace %q with an IP address, such as 127.0.0.1 for local access or 0.0.0.0 for all IPv4 interfaces",
			address, host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", newUsageProblem("--metrics-address %q requires a port from 1 to 65535", address)
	}
	return net.JoinHostPort(ipAddress.String(), strconv.Itoa(port)), nil
}

// checkMetricsAddressIsFree listens briefly on the address. Thus, this command reports an unavailable
// address, which would otherwise appear only in the daemon log.
func checkMetricsAddressIsFree(metricsAddress string) error {
	listener, err := net.Listen("tcp", metricsAddress)
	if err != nil {
		return fmt.Errorf("the recorder cannot serve GET /metrics on %s (--metrics-address): %w", metricsAddress, err)
	}
	return listener.Close()
}

func invocationWritingTo(invocation *invocation, file *os.File) *invocation {
	redirected := *invocation
	redirected.stdout = file
	redirected.stderr = file
	return &redirected
}

// workerProgram returns the program that the daemon runs as `deriba worker`. The bundle of the App Store app
// contains a separate copy of Deriba for this purpose (see paths.AppBundleWorkerProgram).
func workerProgram(invocation *invocation) string {
	bundledWorker, isBundled := paths.AppBundleWorkerProgram(runtime.GOOS, installedExecutable(invocation.executable))
	if isBundled {
		return bundledWorker
	}
	return invocation.executable
}

// newDaemonCommand returns the command that runs `deribad start`. The daemon reads its paths and options from
// DERIBA_* variables. DERIBA_DAEMON_LOG is set only if the output goes to the daemon log, which the daemon
// then rotates.
func newDaemonCommand(invocation *invocation, options startOptions, workerProgram string, daemonLog *os.File) *exec.Cmd {
	daemonCommand := exec.Command(invocation.paths.DaemonProgram.Path, "start")
	daemonCommand.Env = append(os.Environ(),
		"DERIBA_CONFIG="+options.configurationPath,
		"DERIBA_DEFAULT_DATA_DIRECTORY="+invocation.paths.DataDirectory.Path,
		"DERIBA_DAEMON_SOCKET="+invocation.paths.DaemonSocket.Path,
		"DERIBA_EVENT_LOG="+invocation.paths.EventLogFile.Path,
		"DERIBA_STATE_DIRECTORY="+invocation.paths.StateDirectory.Path,
		"DERIBA_WORKER_PROGRAM="+workerProgram,
	)
	if daemonLog != nil {
		daemonCommand.Env = append(daemonCommand.Env, "DERIBA_DAEMON_LOG="+invocation.paths.DaemonLogFile.Path)
	}
	if notifierProgram, isInstalled := installedNotifier(invocation); isInstalled {
		daemonCommand.Env = append(daemonCommand.Env, "DERIBA_NOTIFIER_PROGRAM="+notifierProgram)
	}
	// DERIBA_METRICS_ADDRESS is set even if the address is empty. This overrides a value in the environment, so
	// that the daemon listens on TCP only if --metrics-address is given.
	repairs := ""
	if runtime.GOOS == "darwin" {
		repairs = "tend"
	}
	daemonCommand.Env = append(daemonCommand.Env, "DERIBA_METRICS_ADDRESS="+options.metricsAddress, "DERIBA_REPAIRS="+repairs)
	return daemonCommand
}

// runDaemonInForeground runs the daemon until it stops. The output goes to the daemon log if daemonLog is not
// nil, and otherwise to the terminal.
//
// On SIGINT (Ctrl-C), SIGHUP (closed terminal) or SIGTERM (launchd and systemd), the command stops the daemon
// and waits for its exit. launchd sends SIGTERM to this process only, so the daemon would otherwise continue
// to run. It could also end before it records the stop and removes its socket.
func runDaemonInForeground(invocation *invocation, daemonCommand *exec.Cmd, daemonLog *os.File) int {
	daemonCommand.Stdin = invocation.stdin
	daemonCommand.Stdout = invocation.stdout
	daemonCommand.Stderr = invocation.stderr
	if daemonLog != nil {
		// The daemon does not read from standard input.
		daemonCommand.Stdin = nil
		daemonCommand.Stdout = daemonLog
		daemonCommand.Stderr = daemonLog
	}
	stopSignals := make(chan os.Signal, 1)
	signalsToReceive := foregroundStopSignals()
	// With an empty list, signal.Notify would relay all signals.
	if len(signalsToReceive) > 0 {
		signal.Notify(stopSignals, signalsToReceive...)
		defer signal.Stop(stopSignals)
	}
	err := runUntilExitOrStopSignal(daemonCommand, stopSignals)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return exitSuccess
}

// foregroundStopSignals returns the signals on which `deriba start --foreground` stops the daemon. Signals
// that were ignored when the command started remain ignored. For example, nohup ignores SIGHUP, and shell
// scripts ignore SIGINT for background commands.
func foregroundStopSignals() []os.Signal {
	var stopSignals []os.Signal
	for _, stopSignal := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(stopSignal) {
			stopSignals = append(stopSignals, stopSignal)
		}
	}
	return stopSignals
}

// runUntilExitOrStopSignal starts the daemon and waits until it exits. When a signal arrives on stopSignals,
// it sends SIGTERM to the daemon, which then stops its services in order.
func runUntilExitOrStopSignal(daemonCommand *exec.Cmd, stopSignals <-chan os.Signal) error {
	err := daemonCommand.Start()
	if err != nil {
		return fmt.Errorf("Deriba could not start the program %s: %w", daemonCommand.Path, err)
	}
	daemonExited := make(chan error, 1)
	go func() {
		daemonExited <- daemonCommand.Wait()
	}()
	stopRequested := false
	for {
		select {
		case exitError := <-daemonExited:
			if exitError == nil || (stopRequested && endedByStopSignal(exitError)) {
				return nil
			}
			return fmt.Errorf("the recorder ended unexpectedly (%w)", exitError)
		case <-stopSignals:
			stopRequested = true
			// This fails if the daemon has just exited. The result then arrives on daemonExited.
			_ = daemonCommand.Process.Signal(syscall.SIGTERM)
		}
	}
}

// endedByStopSignal returns true if SIGTERM, SIGINT or SIGHUP terminated the daemon. This happens shortly
// after the start, when the daemon has not installed its signal handlers yet. After a stop request, it is not
// an error.
func endedByStopSignal(exitError error) bool {
	var processExit *exec.ExitError
	if !errors.As(exitError, &processExit) {
		return false
	}
	waitStatus, isWaitStatus := processExit.Sys().(syscall.WaitStatus)
	if !isWaitStatus || !waitStatus.Signaled() {
		return false
	}
	endSignal := waitStatus.Signal()
	return endSignal == syscall.SIGTERM || endSignal == syscall.SIGINT || endSignal == syscall.SIGHUP
}

// daemonStartSeconds limits how long `deriba start` waits for a response of the daemon.
const daemonStartSeconds = 20

// earlyDaemonExit is the error for a daemon that exits before it responds.
type earlyDaemonExit struct {
	exitError error // nil for exit status 0
}

func (exit *earlyDaemonExit) Error() string {
	if exit.exitError == nil {
		return "the recorder ended during its start (exit status 0)"
	}
	return fmt.Sprintf("the recorder ended during its start (%v)", exit.exitError)
}

// waitForDaemon waits until the daemon with this process ID responds and returns its status. It compares the
// ID because the daemon of a simultaneous `deriba start` may respond on the same socket. If the daemon exits
// first, the error is an *earlyDaemonExit. For a daemon that is not a child process of this program,
// processID is 0 and daemonExited is nil.
func waitForDaemon(client *daemonClient, processID int, daemonExited <-chan error) (daemonStatus, error) {
	deadline := time.Now().Add(daemonStartSeconds * time.Second)
	for time.Now().Before(deadline) {
		status, err := client.status()
		if err == nil && (processID == 0 || status.DaemonProcessID == processID) {
			return status, nil
		}
		select {
		case exitError := <-daemonExited:
			return daemonStatus{}, &earlyDaemonExit{exitError: exitError}
		case <-time.After(200 * time.Millisecond):
		}
	}
	return daemonStatus{}, fmt.Errorf("the recorder did not respond within %d seconds", daemonStartSeconds)
}

// startDaemonInBackground starts the daemon in its own session, so that it continues to run after the
// terminal is closed. It kills a daemon that does not respond, because `deriba stop` could not reach it.
func startDaemonInBackground(invocation *invocation, daemonCommand *exec.Cmd, daemonLog *os.File, client *daemonClient) int {
	logPath := invocation.paths.DaemonLogFile.Path
	logOffsetBytes := fileSizeBytes(daemonLog)
	daemonCommand.Stdout = daemonLog
	daemonCommand.Stderr = daemonLog
	daemonCommand.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := daemonCommand.Start()
	if err != nil {
		return printFailure(invocation, "Deriba could not start the program %s: %v", invocation.paths.DaemonProgram.Path, err)
	}
	// Wait returns only if the daemon exits during startup. Otherwise, this command ends first.
	daemonExited := make(chan error, 1)
	go func() {
		daemonExited <- daemonCommand.Wait()
	}()
	status, err := waitForDaemon(client, daemonCommand.Process.Pid, daemonExited)
	if err != nil {
		var earlyExit *earlyDaemonExit
		hasExited := errors.As(err, &earlyExit)
		runningStatus, statusError := client.status()
		switch {
		case hasExited && statusError == nil:
			return printAlreadyRunning(invocation)
		case hasExited:
			return printEarlyExit(invocation, earlyExit, logPath, logOffsetBytes)
		case statusError != nil:
			return endSilentDaemon(invocation, daemonCommand, daemonExited, err)
		}
		// The child process is still running, but another process responds. DERIBAD is therefore a script that has
		// started the daemon as a separate process.
		status = runningStatus
	}
	fmt.Fprintf(invocation.stdout, "The recorder is now measuring %s in the background (process %d) and writes its log to %s.\n",
		textfmt.Count(status.MeasuredTargetCount, "target"), status.DaemonProcessID, logPath)
	printMetricsAddress(invocation, status)
	return exitSuccess
}

// endSilentDaemon kills a daemon that does not respond and reports waitError. It waits for at most 5 seconds,
// because a process that is blocked by an unresponsive disk can exit much later.
func endSilentDaemon(invocation *invocation, daemonCommand *exec.Cmd, daemonExited <-chan error, waitError error) int {
	logPath := invocation.paths.DaemonLogFile.Path
	// Kill fails only if the daemon has just exited.
	_ = daemonCommand.Process.Kill()
	select {
	case exitError := <-daemonExited:
		return printFailure(invocation, "%v and was ended by Deriba (%v). Look for the reason in the log %s", waitError, exitError, logPath)
	case <-time.After(5 * time.Second):
		return printFailure(invocation, "%v and could not be ended by Deriba (process %d). Look for the reason in the log %s",
			waitError, daemonCommand.Process.Pid, logPath)
	}
}

func startDaemonWithService(invocation *invocation, definition serviceDefinition, client *daemonClient) int {
	err := startInstalledService(definition)
	if err != nil {
		return printFailure(invocation, "%s did not start the login service of Deriba: %v", definition.managerName, err)
	}
	status, err := waitForDaemon(client, 0, nil)
	if err != nil {
		return printFailure(invocation, "%s started the login service, but %v. %s", definition.managerName, err, definition.logAdvice)
	}
	fmt.Fprintf(invocation.stdout, "%s started the recorder with the service file %s. The recorder is now measuring %s in the background (process %d).\n",
		definition.managerName, definition.filePath, textfmt.Count(status.MeasuredTargetCount, "target"), status.DaemonProcessID)
	printMetricsAddress(invocation, status)
	return exitSuccess
}

// printEarlyExit reports a daemon that exited before it responded. It prints the log lines after
// logOffsetBytes, which contain the reason.
func printEarlyExit(invocation *invocation, earlyExit *earlyDaemonExit, logPath string, logOffsetBytes int64) int {
	fmt.Fprintf(invocation.stderr, "deriba: %v.\n", earlyExit)
	lines := lastLogLines(logPath, logOffsetBytes)
	if len(lines) == 0 {
		fmt.Fprintf(invocation.stderr, "The log %s does not contain an entry about the reason.\n", logPath)
		return exitFailure
	}
	fmt.Fprintf(invocation.stderr, "Latest entries of the log %s\n", logPath)
	for _, line := range lines {
		fmt.Fprintf(invocation.stderr, "  %s\n", line)
	}
	return exitFailure
}
