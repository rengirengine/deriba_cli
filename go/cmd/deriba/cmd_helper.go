package main

// This file contains `deriba helper`, which manages the program that performs repairs as root.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deriba/internal/repair"
	"deriba/internal/system"
)

const helperUsage = `usage: deriba helper install
       deriba helper uninstall
       deriba helper status

macOS allows only programs with administrator rights to request a new IP address
or to clear the DNS cache. The helper is a small background program that makes
these repairs and cannot run other commands. If your user account does not have
administrator rights, the helper is required for all repairs except opening the
sign-in page and disconnecting the VPN.

Run install and uninstall with sudo, and install the helper again after each
update of Deriba. During the uninstallation, Deriba undoes the temporary repairs
of the helper before it deletes the program. The exit status of
` + "`deriba helper status`" + ` is 1 if the helper is not installed or not responding.`

// The tests replace these variables.
var (
	isRoot      = func() bool { return os.Geteuid() == 0 }
	helperPlace = installedHelper
)

func helperSubcommands() []command {
	return []command{
		{name: "install", usage: helperUsage, run: runHelperInstall},
		{name: "uninstall", usage: helperUsage, run: runHelperUninstall},
		{name: "status", usage: helperUsage, run: runHelperStatus},
		{name: "run", usage: helperUsage, run: runHelper, hidden: true},
	}
}

func runHelperCommand(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "helper", helperUsage, helperSubcommands(), arguments)
}

// checkHelperCommand returns false if the command cannot run. It has then already printed the reason.
func checkHelperCommand(invocation *invocation, arguments []string, name string, needsRoot bool) (exitCode int, isPossible bool) {
	problem := parseFlagsWithoutArguments(newFlagSet("helper "+name), arguments)
	if problem != nil {
		return printUsageProblem(invocation, helperUsage, problem), false
	}
	if runtime.GOOS != "darwin" {
		return printFailure(invocation, "the helper is available only on macOS"), false
	}
	if needsRoot && !isRoot() {
		return printFailure(invocation, "this command requires administrator rights. Run `sudo deriba helper %s`", name), false
	}
	return exitSuccess, true
}

func runHelperInstall(invocation *invocation, arguments []string) int {
	exitCode, isPossible := checkHelperCommand(invocation, arguments, "install", true)
	if !isPossible {
		return exitCode
	}
	source, err := filepath.EvalSymlinks(invocation.executable)
	if err != nil {
		return printFailure(invocation, "Deriba could not find its own program: %v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	err = helperPlace().install(ctx, source)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintln(invocation.stdout, "Deriba installed the helper and can now make all repairs on this Mac.")
	return exitSuccess
}

func runHelperUninstall(invocation *invocation, arguments []string) int {
	exitCode, isPossible := checkHelperCommand(invocation, arguments, "uninstall", true)
	if !isPossible {
		return exitCode
	}
	ctx, stop := repairContext()
	defer stop()
	files := helperPlace()
	if !files.isInstalled() {
		fmt.Fprintln(invocation.stdout, "The helper is not installed on this Mac.")
		return exitSuccess
	}
	err := files.uninstall(ctx, newRepairEngine(invocation, files.directory))
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintln(invocation.stdout, "Deriba removed the helper and undid its temporary repairs.")
	return exitSuccess
}

func runHelperStatus(invocation *invocation, arguments []string) int {
	exitCode, isPossible := checkHelperCommand(invocation, arguments, "status", false)
	if !isPossible {
		return exitCode
	}
	files := helperPlace()
	client := repair.HelperClient{SocketPath: files.socket}
	switch {
	case !files.isInstalled():
		fmt.Fprintln(invocation.stdout, "The helper is not installed on this Mac. If Deriba should also request a new IP address or clear the DNS cache, run `sudo deriba helper install`.")
		return exitFailure
	case !client.IsRunning():
		fmt.Fprintf(invocation.stdout, "The helper is installed but not responding. Install it again with `sudo deriba helper install`, or look for the reason in the log file %s.\n", files.log)
		return exitFailure
	}
	helperVersion := files.version(context.Background())
	if helperVersion != version {
		fmt.Fprintf(invocation.stdout, "The helper has version %s, while Deriba has version %s. Update the helper with `sudo deriba helper install`.\n", helperVersion, version)
		return exitSuccess
	}
	fmt.Fprintln(invocation.stdout, "The helper is running.")
	return exitSuccess
}

// version runs the installed program, which does not require root, and returns its version.
func (files helperFiles) version(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	text, err := files.run(ctx, files.program, "version")
	fields := strings.Fields(text)
	if err != nil || len(fields) < 2 {
		return "unknown"
	}
	return fields[1]
}

// runHelper processes requests until launchd stops it.
func runHelper(invocation *invocation, arguments []string) int {
	exitCode, isPossible := checkHelperCommand(invocation, arguments, "run", true)
	if !isPossible {
		return exitCode
	}
	ctx, stop := repairContext()
	defer stop()
	files := helperPlace()
	listener, err := repair.ListenAsHelper(files.socket)
	if err != nil {
		return printFailure(invocation, "the helper cannot receive requests on the socket %s: %v", files.socket, err)
	}
	helper := repair.Helper{
		Engine: newRepairEngine(invocation, files.directory),
		CompanyRules: func(ctx context.Context) repair.CompanyRules {
			return files.limits(ctx, system.Commands{})
		},
		MayAsk: repair.MayAsk,
		PeerOf: repair.PeerOf,
		Log: func(format string, values ...any) {
			fmt.Fprintf(invocation.stderr, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, values...))
		},
	}
	err = helper.Serve(ctx, listener)
	if err != nil {
		return printFailure(invocation, "the helper stopped after an error: %v", err)
	}
	return exitSuccess
}
