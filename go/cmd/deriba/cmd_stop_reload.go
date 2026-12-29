package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"

	"deriba/internal/textfmt"
)

const stopUsage = `usage: deriba stop

Stop the recorder and all of its measurements. Until you start the recorder
again with ` + "`deriba start`" + `, Deriba cannot record outages or make automatic
repairs.

If the login service is installed, launchd or systemd starts the recorder again
at the next login, unless you remove the service with
` + "`deriba service uninstall`" + `.`

const reloadUsage = `usage: deriba reload [--json]

After you have edited the configuration file, use deriba reload to apply your
changes without restarting the recorder. The recorder continues to measure the
unchanged targets without an interruption.

If the file contains errors, Deriba prints them, and the recorder keeps its
previous settings. Run ` + "`deriba config check`" + ` to find the errors before the
reload.

options:
  --json  print the response of the recorder as JSON`

func runStop(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printUsageProblem(invocation, stopUsage, newUsageProblem("stop does not take arguments"))
	}
	err := stopDaemonAndWait(newDaemonClient(invocation.paths.DaemonSocket.Path))
	var notRunning notRunningError
	if errors.As(err, &notRunning) {
		fmt.Fprintln(invocation.stdout, "The recorder is not running.")
		return exitSuccess
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	definition, installed := installedServiceDefinition(invocation)
	if installed {
		fmt.Fprintf(invocation.stdout, "Deriba stopped the recorder. %s starts the recorder again at the next login, unless you remove the login service with `deriba service uninstall`. "+
			"Run `deriba start` to continue the measurements now.\n", definition.managerName)
	} else {
		fmt.Fprintln(invocation.stdout, "Deriba stopped the recorder. Run `deriba start` to continue the measurements.")
	}
	tendAfterRecorder(context.Background(), invocation)
	return exitSuccess
}

// daemonStopSeconds is the maximum time that `deriba stop` waits until the daemon has exited.
const daemonStopSeconds = 15

// stopDaemonAndWait stops the daemon and waits until its process has exited. The daemon removes its socket
// before it evaluates the last minute and records its stop.
func stopDaemonAndWait(client *daemonClient) error {
	answer, err := client.stop()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(daemonStopSeconds * time.Second)
	for time.Now().Before(deadline) {
		if !processExists(answer.DaemonProcessID) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("the recorder accepted the request to stop but is still running after %d seconds", daemonStopSeconds)
}

// processExists returns true if the process is running. It returns false if the ID is not positive.
func processExists(processID int) bool {
	if processID <= 0 {
		return false
	}
	// Signal 0 only checks whether the process exists. The error is EPERM if it exists but belongs to another
	// user.
	err := syscall.Kill(processID, 0)
	return !errors.Is(err, syscall.ESRCH)
}

func runReload(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("reload")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, reloadUsage, problem)
	}
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	if *outputJSON {
		document, err := client.reloadDocument()
		if err != nil {
			return printReloadFailure(invocation, err)
		}
		return printJSON(invocation, document)
	}
	answer, err := client.reload()
	if err != nil {
		return printReloadFailure(invocation, err)
	}
	fmt.Fprintf(invocation.stdout, "The recorder loaded the configuration file %s and now measures %s with %s.\n",
		answer.ConfigurationPath, textfmt.Count(answer.MeasuredTargetCount, "target"), textfmt.Count(answer.ProbeCount, "probe"))
	if len(answer.AddedTargetIdentifiers) > 0 {
		fmt.Fprintf(invocation.stdout, "Added targets: %s.\n", strings.Join(answer.AddedTargetIdentifiers, ", "))
	}
	if len(answer.RemovedTargetIdentifiers) > 0 {
		fmt.Fprintf(invocation.stdout, "Removed targets: %s.\n", strings.Join(answer.RemovedTargetIdentifiers, ", "))
	}
	for _, warning := range answer.Warnings {
		fmt.Fprintf(invocation.stdout, "warning: %s\n", warning)
	}
	return exitSuccess
}

// printReloadFailure prints the reason why the configuration was not reloaded, for example an error in the
// configuration.
func printReloadFailure(invocation *invocation, err error) int {
	var refusal *daemonRefusal
	if errors.As(err, &refusal) && refusal.errorMessage != "" {
		return printFailure(invocation, "the recorder did not load the changed configuration: %s", refusal.errorMessage)
	}
	return printFailure(invocation, "%v", err)
}
