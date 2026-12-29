// Command deriba monitors the internet connection and repairs common problems. Like SmokePing, it pings its
// targets continuously and stores the median, the packet loss and the spread of the round-trip times for each
// minute.
//
// Run `deriba help` for the list of commands.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"deriba/internal/paths"
	"deriba/internal/suggest"
	"deriba/internal/wiki"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "0.9.0-dev"

// licensePublicKey (in Base64) and website (such as example.com) are also set at build time, but only for the
// releases that are sold. Builds without them have no limits (see cmd_license.go).
var licensePublicKey, website string

// invocation contains the environment, the streams and the paths of a command, so that tests can replace
// them. However, os/exec, the programs that Deriba runs and NO_COLOR in internal/chart use the environment of
// the process.
type invocation struct {
	environment func(string) string
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	paths       paths.Paths
	// executable is empty if the system does not provide the path of this program, for example on Linux without
	// /proc.
	executable string
}

// command describes `deriba COMMAND` or a subcommand. If group is not empty, `deriba help` prints it as a
// heading above the command. Subcommands do not have a summary, because the usage of their parent lists them.
// The first paragraph of usage is also printed after a usage problem.
//
// argument determines what the shell completion offers after the command: "targets", "commands",
// "probe-types", "files" or a list of words separated by spaces. `deriba help` omits hidden commands, which
// are intended for other programs, such as deribad.
type command struct {
	name        string
	summary     string
	group       string
	usage       string
	run         func(invocation *invocation, arguments []string) int
	argument    string
	subcommands []command
	hidden      bool
}

const (
	exitSuccess = 0
	exitFailure = 1 // the command ran and failed
	exitUsage   = 2 // the command line was invalid
)

const helpUsage = `usage: deriba help [COMMAND [SUBCOMMAND]]
       deriba help wiki [PAGE]

List all commands, or read the purpose and the options of one COMMAND.
` + "`deriba help wiki`" + ` lists the guides for Deriba. Add a PAGE, such as laptops or
company, to read one of these guides in the terminal.`

// allCommands returns the commands in the order of `deriba help`.
func allCommands() []command {
	return []command{
		{
			name:    "fix",
			group:   "Repairs and questions",
			summary: "repair the internet connection without asking you first",
			usage:   fixUsage,
			run:     runFix,
		},
		{
			name:    "undo",
			summary: "undo the latest repair or an older one",
			usage:   undoUsage,
			run:     runUndo,
		},
		{
			name:    "log",
			summary: "list the repairs with their times and results",
			usage:   logUsage,
			run:     runLog,
		},
		{
			name:        "helper",
			summary:     "install the helper for repairs that require administrator rights",
			usage:       helperUsage,
			run:         runHelperCommand,
			subcommands: helperSubcommands(),
		},
		{
			name:    "ask",
			summary: "ask questions about your connection, or give Deriba instructions",
			usage:   askUsage,
			run:     runAsk,
		},
		{
			name:        "llm",
			summary:     "connect Claude or ChatGPT with your own API key",
			usage:       llmUsage,
			run:         runLLM,
			subcommands: llmSubcommands(),
		},
		{
			name:    "mcp",
			summary: "give the apps of Claude and ChatGPT access to your measurements",
			usage:   mcpUsage,
			run:     runMCP,
		},
		{
			name:    "answer",
			summary: "answer a question that Deriba asked",
			usage:   answerUsage,
			run:     runAnswer,
			hidden:  true,
		},
		{
			name:    "tend",
			summary: "make the automatic repairs for the recorder",
			usage:   tendUsage,
			run:     runTend,
			hidden:  true,
		},
		{
			name:    "connect",
			group:   "Connection to your company",
			summary: "connect this computer to the dashboard of your company",
			usage:   connectUsage,
			run:     runConnect,
		},
		{
			name:    "disconnect",
			summary: "disconnect this computer from your company",
			usage:   disconnectUsage,
			run:     runDisconnect,
		},
		{
			name:        "agents",
			summary:     "allow your company to send tasks to Claude Code or Codex",
			usage:       agentsUsage,
			run:         runAgents,
			subcommands: agentsSubcommands(),
		},
		{
			name:    "ping",
			group:   "Current measurements",
			summary: "ping hosts and print their packet loss and round-trip times",
			usage:   pingUsage,
			run:     runPing,
		},
		{
			name:    "live",
			summary: "ping hosts continuously and update the results every second",
			usage:   liveUsage,
			run:     runLive,
		},
		{
			name:     "show",
			group:    "Recorded measurements",
			summary:  "draw a chart of the round-trip times and the packet loss",
			usage:    showUsage,
			run:      runShow,
			argument: "targets",
		},
		{
			name:    "diagnose",
			summary: "determine whether Wi-Fi, the router or the provider has a problem",
			usage:   diagnoseUsage,
			run:     runDiagnose,
		},
		{
			name:    "outages",
			summary: "list the outages, or write a report for your internet provider",
			usage:   outagesUsage,
			run:     runOutages,
		},
		{
			name:    "report",
			summary: "compare the packet loss and the round-trip times of all targets",
			usage:   reportUsage,
			run:     runReport,
		},
		{
			name:     "hops",
			summary:  "list the routers along the path to a target, and route changes",
			usage:    hopsUsage,
			run:      runHops,
			argument: "targets",
		},
		{
			name:    "link",
			summary: "show the traffic and the Wi-Fi signal of this computer",
			usage:   linkUsage,
			run:     runLink,
		},
		{
			name:     "load",
			summary:  "compare the round-trip times with and without heavy traffic",
			usage:    loadUsage,
			run:      runLoad,
			argument: "targets",
		},
		{
			name:     "export",
			summary:  "save the measurements of a target as a CSV, JSON or SVG file",
			usage:    exportUsage,
			run:      runExport,
			argument: "targets",
		},
		{
			name:        "config",
			group:       "Configuration",
			summary:     "create, check, explain or locate the configuration file",
			usage:       configUsage,
			run:         runConfig,
			subcommands: configSubcommands(),
		},
		{
			name:        "alerts",
			summary:     "list, explain or test the alerts that notify you of problems",
			usage:       alertsUsage,
			run:         runAlerts,
			subcommands: alertsSubcommands(),
		},
		{
			name:     "probes",
			summary:  "list the measurement methods (probes) and their settings",
			usage:    probesUsage,
			run:      runProbes,
			argument: "probe-types",
		},
		{
			name:    "start",
			group:   "Recorder",
			summary: "start the recorder, which measures the targets in the background",
			usage:   startUsage,
			run:     runStart,
		},
		{
			name:    "stop",
			summary: "stop the recorder",
			usage:   stopUsage,
			run:     runStop,
		},
		{
			name:    "reload",
			summary: "apply the changed configuration without restarting the recorder",
			usage:   reloadUsage,
			run:     runReload,
		},
		{
			name:    "status",
			summary: "show the results of the latest minute and the active alerts",
			usage:   statusUsage,
			run:     runStatus,
		},
		{
			name:    "events",
			summary: "list recorded events, such as alerts, network changes and sleep",
			usage:   eventsUsage,
			run:     runEvents,
		},
		{
			name:    "records",
			summary: "print the recorded measurements as JSON for other programs",
			usage:   recordsUsage,
			run:     runRecords,
		},
		{
			name:    "note",
			summary: "add a note to the charts and to the list of events",
			usage:   noteUsage,
			run:     runNote,
		},
		{
			name:        "service",
			summary:     "start the recorder automatically when you log in",
			usage:       serviceUsage,
			run:         runService,
			subcommands: serviceSubcommands(),
		},
		{
			name:    "doctor",
			summary: "find problems with the configuration, the network or the recorder",
			usage:   doctorUsage,
			run:     runDoctor,
		},
		{
			name:    "worker",
			summary: "run the measurements for the recorder",
			usage:   workerUsage,
			run:     runWorker,
			hidden:  true,
		},
		{
			name:     "completion",
			group:    "Other commands",
			summary:  "complete commands and targets with the Tab key in your shell",
			usage:    completionUsage,
			run:      runCompletion,
			argument: strings.Join(completionShells, " "),
		},
		{
			name:        "license",
			summary:     "show the state of your license, or add a license key",
			usage:       licenseUsage,
			run:         runLicense,
			subcommands: licenseSubcommands(),
		},
		{
			name:    "version",
			summary: "print the version of Deriba",
			usage:   versionUsage,
			run:     runVersion,
		},
		{
			name:     "help",
			summary:  "show this overview, or the options of a command",
			usage:    helpUsage,
			run:      runHelp,
			argument: "commands",
		},
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

// run executes the command. Tests call it with their own environment and streams.
func run(arguments []string, environment func(string) string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	// os.Executable fails if the system does not provide the path. The default path of the daemon program is
	// then relative to the current directory, and `deriba config paths` prints this relative path.
	executable, _ := os.Executable()
	invocation := &invocation{
		environment: environment,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		paths:       paths.Resolve(environment, environment("HOME"), installedExecutable(executable)),
		executable:  executable,
	}
	if len(arguments) == 0 || arguments[0] == "--json" {
		return runCard(invocation, arguments)
	}
	commandName := arguments[0]
	commandArguments := arguments[1:]
	switch commandName {
	case "--help", "-h":
		commandName = "help"
	case "--version":
		commandName = "version"
	}
	command, found := findCommand(allCommands(), commandName)
	if !found {
		return printUnknownCommand(invocation, commandName)
	}
	// Commands without options, such as stop, would reject --help as an unexpected argument.
	if isHelpRequest(commandArguments) {
		fmt.Fprintln(stdout, command.usage)
		return exitSuccess
	}
	return command.run(invocation, commandArguments)
}

// installedExecutable resolves symbolic links, because os.Executable returns the path of the link on macOS.
// The daemon program and the notifier app are installed in the prefix of the actual program, which can differ
// from that of a link such as /usr/local/bin/deriba. If the links cannot be resolved, the path remains
// unchanged.
func installedExecutable(executable string) string {
	if executable == "" {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return executable
	}
	return resolved
}

func isHelpRequest(arguments []string) bool {
	return len(arguments) == 1 && (arguments[0] == "--help" || arguments[0] == "-h")
}

func findCommand(commands []command, name string) (command, bool) {
	for _, candidate := range commands {
		if candidate.name == name {
			return candidate, true
		}
	}
	return command{}, false
}

// commandNames returns the names that a suggestion can contain. It omits hidden commands.
func commandNames(commands []command) []string {
	var names []string
	for _, command := range commands {
		if !command.hidden {
			names = append(names, command.name)
		}
	}
	return names
}

func printUnknownCommand(invocation *invocation, commandName string) int {
	suggestion := suggest.DidYouMean(commandName, commandNames(allCommands()))
	fmt.Fprintf(invocation.stderr, "deriba: unknown command %q%s. Run `deriba help` to list all commands\n", commandName, suggestion)
	return exitUsage
}

// runSubcommand runs the subcommand that the first argument names.
func runSubcommand(invocation *invocation, parentName string, parentUsage string, subcommands []command, arguments []string) int {
	if len(arguments) == 0 {
		return printSubcommandProblem(invocation, parentUsage, newUsageProblem("%s requires a subcommand", parentName))
	}
	subcommandName := arguments[0]
	if subcommandName == "--help" || subcommandName == "-h" {
		fmt.Fprintln(invocation.stdout, parentUsage)
		return exitSuccess
	}
	subcommand, found := findCommand(subcommands, subcommandName)
	if !found {
		suggestion := suggest.DidYouMean(subcommandName, commandNames(subcommands))
		return printSubcommandProblem(invocation, parentUsage, newUsageProblem("unknown %s subcommand %q%s", parentName, subcommandName, suggestion))
	}
	if isHelpRequest(arguments[1:]) {
		fmt.Fprintln(invocation.stdout, subcommand.usage)
		return exitSuccess
	}
	return subcommand.run(invocation, arguments[1:])
}

func runHelp(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printCommandUsage(invocation, arguments)
	}
	fmt.Fprintf(invocation.stdout, "Deriba %s finds the cause of connection problems and repairs them with\n"+
		"your permission. Run `deriba` without a command to check the connection.\n", version)
	for _, command := range allCommands() {
		if command.hidden {
			continue
		}
		if command.group != "" {
			fmt.Fprintf(invocation.stdout, "\n%s:\n", command.group)
		}
		fmt.Fprintf(invocation.stdout, "  %-12s %s\n", command.name, command.summary)
	}
	fmt.Fprint(invocation.stdout, "\nRun `deriba help COMMAND` to see the options of a command, or `deriba help wiki`\n"+
		"to read the guides in the terminal.\n")
	fmt.Fprintf(invocation.stdout, "\nThe targets are the routers and servers that you list in the configuration file\n%s.\n",
		invocation.paths.ConfigurationFile.Path)
	return exitSuccess
}

// printCommandUsage prints the usage of a command, the usage of a subcommand (`deriba help config check`) or
// a wiki page (`deriba help wiki laptops`).
func printCommandUsage(invocation *invocation, names []string) int {
	if names[0] == "wiki" {
		return printWiki(invocation, names[1:])
	}
	command, found := findCommand(allCommands(), names[0])
	if !found && wiki.Find(names[0]) != nil {
		return printWiki(invocation, names)
	}
	if !found {
		return printUnknownCommand(invocation, names[0])
	}
	if len(names) == 1 {
		fmt.Fprintln(invocation.stdout, command.usage)
		return exitSuccess
	}
	if len(command.subcommands) == 0 {
		return printExtraHelpNames(invocation, command.name)
	}
	subcommand, found := findCommand(command.subcommands, names[1])
	if !found {
		suggestion := suggest.DidYouMean(names[1], commandNames(command.subcommands))
		fmt.Fprintf(invocation.stderr, "deriba: unknown %s subcommand %q%s. Run `deriba help %s` to list all subcommands\n",
			command.name, names[1], suggestion, command.name)
		return exitUsage
	}
	if len(names) > 2 {
		return printExtraHelpNames(invocation, command.name+" "+subcommand.name)
	}
	fmt.Fprintln(invocation.stdout, subcommand.usage)
	return exitSuccess
}

func printExtraHelpNames(invocation *invocation, commandName string) int {
	fmt.Fprintf(invocation.stderr, "deriba: %s does not have subcommands. Run `deriba help %s` to see its options\n", commandName, commandName)
	return exitUsage
}
