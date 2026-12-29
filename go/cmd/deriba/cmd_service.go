package main

// This file contains `deriba service install` and `deriba service uninstall`, which register the daemon with
// launchd on macOS and with systemd on Linux. The service files are in service_files.go.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const serviceUsage = `usage: deriba service install [--config FILE] [--metrics-address IP:PORT]
                              [--dry-run [--json]]
       deriba service uninstall [--dry-run [--json]]
       deriba service install --system [--metrics-address IP:PORT]
       deriba service uninstall --system

Install or remove the login service, which starts the recorder when you log in
and restarts it after an unexpected end. The recorder is the background program
that measures your connection. Deriba writes the settings of the service to
~/Library/LaunchAgents/org.deriba.plist for launchd on macOS, or to
systemd/user/deriba.service in $XDG_CONFIG_HOME or ~/.config for systemd on
Linux.

Before the installation, Deriba checks your configuration file for errors and
stops a recorder that is running without the service. The service uses the
current locations of Deriba and of the configuration file, and the current
values of PATH, DERIBAD, DERIBA_NOTIFIER, DERIBA_WIFI, XDG_CONFIG_HOME,
XDG_DATA_HOME and XDG_STATE_HOME. Repeat the installation after you have moved
one of these files or changed one of these variables.

With --system, the recorder measures for all users of a Mac and starts before
anybody logs in. It runs under the account ` + "`_deriba`" + ` without administrator
rights. The command also installs the helper, a small background program with
administrator rights that makes repairs. All programs of Deriba must belong to
root, as they do after an installation with the package. A repeated installation
keeps the --metrics-address unless you specify another address or an empty
value.

` + "`deriba service uninstall --system`" + ` undoes the temporary repairs and deletes
this recorder, the helper, their settings and all measurements. Run both
commands with sudo.

options:
  --config FILE              measure with this configuration file
  --metrics-address IP:PORT  serve GET /metrics at this address for Prometheus
                             (see ` + "`deriba help start`" + `)
  --dry-run                  print the service file and the commands without
                             writing the file or running the commands
  --json                     print the result of --dry-run as JSON
  --system                   install or remove the recorder for all users`

// serviceEnvironmentVariables are copied from the environment of `deriba service install` into the service
// file if they are set. They determine the paths of the daemon and the programs that it finds in PATH, such
// as notify-send. The path of the configuration is passed with --config instead.
var serviceEnvironmentVariables = []string{
	"PATH",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_STATE_HOME",
	"DERIBAD",
	"DERIBA_NOTIFIER",
	"DERIBA_WIFI",
}

func serviceSubcommands() []command {
	return []command{
		{name: "install", usage: serviceUsage, run: runServiceInstall},
		{name: "uninstall", usage: serviceUsage, run: runServiceUninstall},
	}
}

func runService(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "service", serviceUsage, serviceSubcommands(), arguments)
}

type serviceInstallOptions struct {
	configurationPath string
	metricsAddress    string
	// hasMetricsAddress is true if --metrics-address is given, even with an empty value.
	hasMetricsAddress bool
	dryRun            bool
	outputJSON        bool // only with dryRun
	isForAllUsers     bool
}

// serviceOfAllUsers is the error message if a user tries to start a second recorder.
const serviceOfAllUsers = "Deriba is installed for all users of this Mac, who share one recorder. If this recorder is not running, repeat the installation with `sudo deriba service install --system`"

func runServiceInstall(invocation *invocation, arguments []string) int {
	options, problem := parseServiceInstallOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, serviceUsage, problem)
	}
	if status, isRefused := refuseServiceInsideAppSandbox(invocation, "install"); isRefused {
		return status
	}
	if options.isForAllUsers {
		return installForAllUsers(invocation, options)
	}
	if worksForAllUsers(invocation) {
		return printFailure(invocation, "%s", serviceOfAllUsers)
	}
	configurationPath, err := filepath.Abs(options.configurationPath)
	if err != nil {
		return printFailure(invocation, "Deriba cannot determine the absolute path of the configuration file %s: %v", options.configurationPath, err)
	}
	configuration, err := loadConfiguration(invocation, configurationPath)
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return printFailure(invocation, "Deriba did not install the login service, because %v", err)
	}
	if err != nil {
		fmt.Fprintf(invocation.stderr, "%v\nCorrect these errors in the configuration file before you install the login service.\n", err)
		return exitFailure
	}
	err = checkDaemonProgramExists(invocation.paths.DaemonProgram)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if invocation.executable == "" {
		return printFailure(invocation, "Deriba cannot determine the path of its own program, which the login service requires to start the recorder")
	}
	installation := newServiceInstallation(invocation, configurationPath, options.metricsAddress)
	definition := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if options.outputJSON {
		return printJSON(invocation, newServiceDryRunDocument(definition, &definition.fileContent, definition.loadCommands))
	}
	if options.dryRun {
		printServiceDryRun(invocation, definition, "write", definition.loadCommands)
		return exitSuccess
	}
	askForNotificationPermission(invocation, configuration)
	stoppedStandaloneDaemon, err := installService(definition, newDaemonClient(invocation.paths.DaemonSocket.Path))
	if stoppedStandaloneDaemon {
		fmt.Fprintln(invocation.stdout, "Deriba stopped the recorder that was running without the login service, because two recorders cannot run at the same time.")
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stdout, "Deriba installed the login service with the file %s. %s has started the recorder and will also start it whenever you log in or if it ends unexpectedly. %s\n",
		definition.filePath, definition.managerName, definition.logAdvice)
	fmt.Fprintln(invocation.stdout, "Run `deriba status` to see the first results, or `deriba service uninstall` to remove the service.")
	return exitSuccess
}

// installService writes the service file and starts the service. The first result is true if it stopped a
// daemon that was running outside the service, even if a later step failed.
func installService(definition serviceDefinition, client *daemonClient) (bool, error) {
	isLoaded := runServiceCommand(definition.loadedCheck) == nil
	if isLoaded {
		err := unloadService(definition)
		if err != nil {
			return false, fmt.Errorf("Deriba could not stop the current login service: %w", err)
		}
	}
	// A daemon that still responds is running outside the service and would prevent the service from starting.
	// This also happens while the service is loaded: launchd keeps the service loaded after `deriba stop`, and
	// the user may then have run `deriba start --config`.
	stoppedStandaloneDaemon := false
	_, err := client.status()
	if err == nil {
		err = stopDaemonAndWait(client)
		if err != nil {
			return false, fmt.Errorf("Deriba could not stop the recorder that is running without the login service: %w", err)
		}
		stoppedStandaloneDaemon = true
	}
	return stoppedStandaloneDaemon, writeAndLoadService(definition)
}

func writeAndLoadService(definition serviceDefinition) error {
	err := os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	if err != nil {
		return fmt.Errorf("Deriba could not create the folder of the service file: %w", err)
	}
	err = os.WriteFile(definition.filePath, []byte(definition.fileContent), 0o644)
	if err != nil {
		return fmt.Errorf("Deriba could not write the service file: %w", err)
	}
	err = runServiceCommands(definition.loadCommands)
	if err != nil {
		return fmt.Errorf("%s could not start the login service with the file %s: %w", definition.managerName, definition.filePath, err)
	}
	return nil
}

func parseServiceInstallOptions(invocation *invocation, arguments []string) (serviceInstallOptions, *usageProblem) {
	flagSet := newFlagSet("service install")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	metricsAddress := flagSet.String("metrics-address", "", "")
	dryRun := flagSet.Bool("dry-run", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	isForAllUsers := flagSet.Bool("system", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem == nil && *outputJSON && !*dryRun {
		problem = newServiceDocumentProblem("install")
	}
	if problem == nil && *isForAllUsers && (*dryRun || *configurationPath != invocation.paths.ConfigurationFile.Path) {
		problem = newUsageProblem("service install --system does not accept --config or --dry-run. The recorder for all users has its own configuration file")
	}
	if problem != nil {
		return serviceInstallOptions{}, problem
	}
	options := serviceInstallOptions{
		configurationPath: *configurationPath,
		hasMetricsAddress: optionIsGiven(flagSet, "metrics-address"),
		dryRun:            *dryRun,
		outputJSON:        *outputJSON,
		isForAllUsers:     *isForAllUsers,
	}
	if *metricsAddress != "" {
		options.metricsAddress, problem = parseMetricsAddress(*metricsAddress)
		if problem != nil {
			return serviceInstallOptions{}, problem
		}
	}
	return options, nil
}

// stablePathOfHomebrew returns the link in PREFIX/opt/deriba for a program in PREFIX/Cellar/deriba/VERSION,
// because the next `brew upgrade` deletes the directory of the version.
func stablePathOfHomebrew(executable string) string {
	prefix, rest, isOfHomebrew := strings.Cut(executable, "/Cellar/deriba/")
	_, inVersion, hasVersion := strings.Cut(rest, "/")
	if !isOfHomebrew || !hasVersion {
		return executable
	}
	link := filepath.Join(prefix, "opt", "deriba", inVersion)
	program, err := os.Stat(executable)
	linked, linkErr := os.Stat(link)
	if err != nil || linkErr != nil || !os.SameFile(program, linked) {
		return executable
	}
	return link
}

func newServiceInstallation(invocation *invocation, configurationPath string, metricsAddress string) serviceInstallation {
	installation := serviceInstallation{
		operatingSystem:   runtime.GOOS,
		homeDirectory:     invocation.environment("HOME"),
		userID:            os.Getuid(),
		executable:        stablePathOfHomebrew(invocation.executable),
		configurationPath: configurationPath,
		metricsAddress:    metricsAddress,
	}
	for _, name := range serviceEnvironmentVariables {
		value := invocation.environment(name)
		if value != "" {
			installation.environment = append(installation.environment, environmentVariable{name: name, value: value})
		}
	}
	return installation
}

func runServiceUninstall(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("service uninstall")
	dryRun := flagSet.Bool("dry-run", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	isForAllUsers := flagSet.Bool("system", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem == nil && *outputJSON && !*dryRun {
		problem = newServiceDocumentProblem("uninstall")
	}
	if problem == nil && *isForAllUsers && *dryRun {
		problem = newUsageProblem("service uninstall --system does not accept --dry-run")
	}
	if problem != nil {
		return printUsageProblem(invocation, serviceUsage, problem)
	}
	if status, isRefused := refuseServiceInsideAppSandbox(invocation, "remove"); isRefused {
		return status
	}
	if *isForAllUsers {
		return uninstallForAllUsers(invocation)
	}
	installation := newServiceInstallation(invocation, "", "")
	definition := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if *outputJSON {
		return printJSON(invocation, newServiceDryRunDocument(definition, nil, definition.cleanupCommands))
	}
	if *dryRun {
		printServiceDryRun(invocation, definition, "remove", definition.cleanupCommands)
		return exitSuccess
	}
	removal, err := uninstallService(definition, newDaemonClient(invocation.paths.DaemonSocket.Path))
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	printServiceRemoval(invocation, definition, removal)
	tendAfterRecorder(context.Background(), invocation)
	return exitSuccess
}

type serviceRemoval struct {
	wasInstalled bool
	wasLoaded    bool
	// daemonStillRuns is true if a daemon still responds after the removal. It was started outside the service.
	daemonStillRuns bool
}

func uninstallService(definition serviceDefinition, client *daemonClient) (serviceRemoval, error) {
	isLoaded := runServiceCommand(definition.loadedCheck) == nil
	_, err := os.Stat(definition.filePath)
	fileExists := err == nil
	if !isLoaded && !fileExists {
		return serviceRemoval{}, nil
	}
	err = unloadService(definition)
	// If the service is not loaded, the service manager may report an unknown service. Removing the file is then
	// sufficient.
	if err != nil && isLoaded {
		return serviceRemoval{}, fmt.Errorf("Deriba could not stop the login service: %w", err)
	}
	err = os.Remove(definition.filePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return serviceRemoval{}, fmt.Errorf("Deriba could not delete the service file: %w", err)
	}
	err = runServiceCommands(definition.cleanupCommands)
	if err != nil {
		return serviceRemoval{}, fmt.Errorf("Deriba deleted the service file, but %s did not update its list of services: %w", definition.managerName, err)
	}
	_, err = client.status()
	removal := serviceRemoval{
		wasInstalled:    true,
		wasLoaded:       isLoaded,
		daemonStillRuns: err == nil,
	}
	return removal, nil
}

func printServiceRemoval(invocation *invocation, definition serviceDefinition, removal serviceRemoval) {
	switch {
	case !removal.wasInstalled:
		fmt.Fprintf(invocation.stdout, "Deriba did not find a login service to remove, because the file %s does not exist.\n", definition.filePath)
		return
	case worksForAllUsers(invocation):
		fmt.Fprintf(invocation.stdout, "Deriba removed your login service with the file %s. The recorder for all users of this Mac remains installed.\n", definition.filePath)
		return
	case removal.daemonStillRuns:
		// Do not stop a daemon that the user started outside the service.
		fmt.Fprintf(invocation.stdout, "Deriba removed the login service with the file %s. The recorder is still running, because it was started without this service. Run `deriba stop` to stop the recorder.\n",
			definition.filePath)
		return
	case removal.wasLoaded:
		fmt.Fprintf(invocation.stdout, "Deriba stopped the recorder and removed the login service with the file %s.\n", definition.filePath)
	default:
		fmt.Fprintf(invocation.stdout, "Deriba removed the login service with the file %s. The recorder was not running.\n", definition.filePath)
	}
	fmt.Fprintln(invocation.stdout, "Run `deriba start` if you want to start the recorder without the login service.")
}

// serviceUnloadSeconds is the time limit for stopping the service. launchd kills a service that is still
// running 20 seconds after the request to stop.
const serviceUnloadSeconds = 30

// unloadService stops the service and waits until the service manager no longer runs it. While the daemon is
// stopping, launchctl bootout can return the error "Operation now in progress". unloadService ignores this
// error and continues to wait. It returns any other error immediately if the service is still loaded.
func unloadService(definition serviceDefinition) error {
	unloadError := runServiceCommands(definition.unloadCommands)
	deadline := time.Now().Add(serviceUnloadSeconds * time.Second)
	for runServiceCommand(definition.loadedCheck) == nil {
		if unloadError != nil && !isOperationInProgress(unloadError) {
			return unloadError
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the recorder is still running %d seconds after Deriba asked %s to stop it", serviceUnloadSeconds, definition.managerName)
		}
		time.Sleep(serviceUnloadPollInterval)
	}
	return nil
}

// serviceUnloadPollInterval is a variable so that tests can shorten it.
var serviceUnloadPollInterval = 200 * time.Millisecond

// isOperationInProgress returns true if launchctl bootout reports that the service is still stopping
// (EINPROGRESS, 36).
func isOperationInProgress(unloadError error) bool {
	var commandExit *exec.ExitError
	if errors.As(unloadError, &commandExit) && commandExit.ExitCode() == int(syscall.EINPROGRESS) {
		return true
	}
	return strings.Contains(unloadError.Error(), "Operation now in progress")
}

// printServiceDryRun prints the steps of install or uninstall without performing them. fileAction is "write"
// or "remove". commands run after the file action.
func printServiceDryRun(invocation *invocation, definition serviceDefinition, fileAction string, commands [][]string) {
	fmt.Fprintln(invocation.stdout, "If the login service is running, Deriba would first stop it with this command:")
	for _, command := range definition.unloadCommands {
		fmt.Fprintf(invocation.stdout, "  %s\n", strings.Join(command, " "))
	}
	lastStep := "start the login service"
	if fileAction == "write" {
		fmt.Fprintf(invocation.stdout, "Deriba would then write the service file %s:\n\n%s\n", definition.filePath, definition.fileContent)
	} else {
		lastStep = "update the list of services in " + definition.managerName
		fmt.Fprintf(invocation.stdout, "Deriba would then delete the service file %s.\n", definition.filePath)
	}
	if len(commands) > 0 {
		fmt.Fprintf(invocation.stdout, "Finally, Deriba would %s:\n", lastStep)
		for _, command := range commands {
			fmt.Fprintf(invocation.stdout, "  %s\n", strings.Join(command, " "))
		}
	}
}

// runServiceCommands stops at the first command that fails.
func runServiceCommands(commands [][]string) error {
	for _, command := range commands {
		err := runServiceCommand(command)
		if err != nil {
			return err
		}
	}
	return nil
}

// installedServiceDefinition returns the service definition of this system. The second result is true if the
// service file exists.
func installedServiceDefinition(invocation *invocation) (serviceDefinition, bool) {
	installation := newServiceInstallation(invocation, "", "")
	definition := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	_, err := os.Stat(definition.filePath)
	return definition, err == nil
}

// startInstalledService starts the daemon through the service manager, which then restarts it after a
// failure. It loads the service if necessary.
func startInstalledService(definition serviceDefinition) error {
	if runServiceCommand(definition.loadedCheck) == nil {
		return runServiceCommands(definition.startCommands)
	}
	return runServiceCommands(definition.loadCommands)
}

// runServiceCommand runs a command of the service manager. Tests replace it. The error contains the command
// and its output.
var runServiceCommand = runServiceManagerCommand

func runServiceManagerCommand(command []string) error {
	output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
	if err != nil {
		trimmedOutput := strings.TrimSpace(string(output))
		if trimmedOutput == "" {
			return fmt.Errorf("%s: %w", strings.Join(command, " "), err)
		}
		return fmt.Errorf("%s: %w: %s", strings.Join(command, " "), err, trimmedOutput)
	}
	return nil
}
