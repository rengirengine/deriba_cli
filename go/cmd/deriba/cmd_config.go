package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deriba/internal/config"
	"deriba/internal/paths"
	"deriba/internal/textfmt"
)

const configUsage = `usage: deriba config SUBCOMMAND [options]

In the configuration file, you select the routers, servers and websites that the
recorder measures in the background, the time between the pings, and the alerts.
The recorder loads your changes when you run ` + "`deriba reload`" + `.

subcommands:
  check [--config FILE] [--strict]
      list the errors and the warnings in the file with their line numbers
  explain [--config FILE] [TARGET...]
      print the settings of the targets, and the lines that define them
  paths
      print the paths of the configuration, the measurements and the log
  init [--config FILE]
      create a configuration file with your router and public servers

Enter a TARGET with its groups, such as Internet.Cloudflare or
/Internet/Cloudflare, or only its name if this name is unique. The subcommands
check, explain and paths print JSON with --json.`

const configCheckUsage = `usage: deriba config check [--config FILE] [--strict] [--json]

Check the configuration file before you load it with ` + "`deriba start`" + ` or
` + "`deriba reload`" + `. Deriba lists the errors and the warnings with their line
numbers. The exit status is 1 if the file contains errors, which prevent the
recorder from loading it.

Warnings concern settings that Deriba ignores or cannot verify, such as the path
of an alert program that does not exist yet.

options:
  --config FILE  check this configuration file
  --strict       treat unknown settings as errors
  --json         print the errors, the warnings and the number of targets,
                 probes and alerts as JSON`

const configExplainUsage = `usage: deriba config explain [--config FILE] [--json] [TARGET...]

Targets inherit settings from their groups, their probes and the defaults of
Deriba. Use deriba config explain to print the settings that apply to the
targets, together with the file and the line that define them.

The output also contains the alerts of the targets, the files with their
measurements, and the time for which Deriba keeps these measurements.

Enter a TARGET with its groups, such as Internet.Cloudflare or
/Internet/Cloudflare, or only its name if this name is unique. Without a TARGET,
Deriba explains all targets.

options:
  --config FILE  explain the targets of this configuration file
  --json         print the settings and their origins as JSON`

const configPathsUsage = `usage: deriba config paths [--json]

Print the paths of the configuration file, the measurements, the log and the
programs of Deriba. In the last two columns, you can see whether the files exist
and why Deriba uses these paths, for example because an environment variable is
set.

options:
  --json  print the paths as JSON`

const configInitUsage = `usage: deriba config init [--config FILE]

Create a configuration file with comments that explain the settings. The targets
in this file are your router, the DNS servers of Cloudflare, Google and Quad9,
and the website of Apple. Two alerts notify you about packet loss and long
round-trip times. Deriba does not replace a file that already exists.

options:
  --config FILE  create this file instead of the default configuration file`

func configSubcommands() []command {
	return []command{
		{name: "check", usage: configCheckUsage, run: runConfigCheck},
		{name: "explain", usage: configExplainUsage, run: runConfigExplain},
		{name: "paths", usage: configPathsUsage, run: runConfigPaths},
		{name: "init", usage: configInitUsage, run: runConfigInit},
	}
}

func runConfig(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "config", configUsage, configSubcommands(), arguments)
}

type configCheckOptions struct {
	configurationPath string
	strict            bool
	outputJSON        bool
}

func runConfigCheck(invocation *invocation, arguments []string) int {
	options, problem := parseConfigCheckOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configCheckUsage, problem)
	}
	loadOptions := config.LoadOptions{
		DefaultDataDirectory: invocation.paths.DataDirectory.Path,
		Strict:               options.strict,
	}
	configuration, err := config.Load(options.configurationPath, loadOptions)
	if errors.Is(err, os.ErrNotExist) {
		return printFailure(invocation, "%v", newMissingConfiguration(invocation, options.configurationPath))
	}
	if options.outputJSON {
		return printConfigCheckDocument(invocation, options.configurationPath, configuration, err)
	}
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	printConfigurationCheck(invocation, options.configurationPath, configuration)
	return exitSuccess
}

func parseConfigCheckOptions(invocation *invocation, arguments []string) (configCheckOptions, *usageProblem) {
	flagSet := newFlagSet("config check")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	strict := flagSet.Bool("strict", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(positionals) > 0 {
		problem = newUsageProblem("config check does not take positional arguments (%s). Specify the file with --config FILE", quotedArguments(positionals))
	}
	if problem != nil {
		return configCheckOptions{}, problem
	}
	options := configCheckOptions{
		configurationPath: *configurationPath,
		strict:            *strict,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

func printConfigurationCheck(invocation *invocation, configurationPath string, configuration *config.Configuration) {
	for _, warning := range configuration.Warnings {
		fmt.Fprintln(invocation.stdout, warning.WarningString())
	}
	fmt.Fprintf(invocation.stdout, "The configuration file %s does not contain errors. With this file, the recorder would measure %s with %s, evaluate %s and store the measurements in %s.\n",
		configurationPath,
		textfmt.Count(len(configuration.MeasuredTargets()), "target"),
		textfmt.Count(countProbesInUse(configuration), "probe"),
		textfmt.Count(len(configuration.Alerts.Definitions), "alert"),
		configuration.General.DataDirectory)
}

// countProbesInUse counts the probes with at least one measured target.
func countProbesInUse(configuration *config.Configuration) int {
	probesInUse := 0
	for _, probeName := range configuration.ProbeNames() {
		if len(configuration.TargetsOfProbe(probeName)) > 0 {
			probesInUse++
		}
	}
	return probesInUse
}

type configExplainOptions struct {
	configurationPath string
	targetQueries     []string
	outputJSON        bool
}

func runConfigExplain(invocation *invocation, arguments []string) int {
	options, problem := parseConfigExplainOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configExplainUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	if options.outputJSON {
		return printConfigExplainDocument(invocation, configuration, options.targetQueries)
	}
	if len(options.targetQueries) == 0 {
		printEveryTargetExplained(invocation, configuration)
		return exitSuccess
	}
	for _, targetQuery := range options.targetQueries {
		target, err := configuration.FindTarget(targetQuery)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		fmt.Fprint(invocation.stdout, configuration.Explain(target))
	}
	return exitSuccess
}

func parseConfigExplainOptions(invocation *invocation, arguments []string) (configExplainOptions, *usageProblem) {
	flagSet := newFlagSet("config explain")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	outputJSON := flagSet.Bool("json", false, "")
	targetQueries, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return configExplainOptions{}, problem
	}
	options := configExplainOptions{
		configurationPath: *configurationPath,
		targetQueries:     targetQueries,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

func printEveryTargetExplained(invocation *invocation, configuration *config.Configuration) {
	for targetIndex, target := range configuration.MeasuredTargets() {
		if targetIndex > 0 {
			fmt.Fprintln(invocation.stdout, strings.Repeat("─", 72))
		}
		fmt.Fprint(invocation.stdout, configuration.Explain(target))
	}
}

type configPathsRow struct {
	kind     pathKind
	what     string
	location paths.Location
	note     string // appended to the reason for the location
}

func (row configPathsRow) chosenBecause() string {
	return row.location.ChosenBecause + row.note
}

func runConfigPaths(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("config paths")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configPathsUsage, problem)
	}
	pathsRows := configPathsRows(invocation)
	socketProblem := ""
	err := paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		socketProblem = fmt.Sprintf("The recorder cannot start, because %v.", err)
	}
	if *outputJSON {
		return printJSON(invocation, newConfigPathsDocument(pathsRows, socketProblem))
	}
	var rows [][]string
	for _, pathsRow := range pathsRows {
		state := "missing"
		if pathExists(pathsRow.location.Path) {
			state = "exists"
		}
		rows = append(rows, []string{pathsRow.what, pathsRow.location.Path, state, pathsRow.chosenBecause()})
	}
	columns := []textfmt.Column{
		{Title: "file or directory"},
		{Title: "path"},
		{Title: "state"},
		{Title: "reason for the path"},
	}
	textfmt.Table(invocation.stdout, columns, rows)
	if socketProblem != "" {
		fmt.Fprintf(invocation.stdout, "\n%s\n", socketProblem)
	}
	return exitSuccess
}

func configPathsRows(invocation *invocation) []configPathsRow {
	pathsRows := []configPathsRow{
		{kind: pathConfigurationFile, what: "configuration file", location: invocation.paths.ConfigurationFile},
		{
			kind:     pathDataDirectory,
			what:     "data directory",
			location: invocation.paths.DataDirectory,
			note:     ", unless the configuration file contains datadir",
		},
		{kind: pathStateDirectory, what: "state directory", location: invocation.paths.StateDirectory},
		{kind: pathDaemonSocket, what: "recorder socket", location: invocation.paths.DaemonSocket},
		{kind: pathDaemonLog, what: "recorder log", location: invocation.paths.DaemonLogFile},
		{kind: pathEventLog, what: "event log", location: invocation.paths.EventLogFile},
		{kind: pathDaemonProgram, what: "recorder program", location: invocation.paths.DaemonProgram},
	}
	// The notifier app and the Wi-Fi program exist only on macOS. On Linux, Deriba uses notify-send and iw
	// instead.
	if runtime.GOOS == "darwin" {
		notifierRow := configPathsRow{
			kind:     pathNotifierApp,
			what:     "notifier app",
			location: invocation.paths.NotifierProgram,
			note:     " (without this app, macOS shows the notifications as those of Script Editor)",
		}
		pathsRows = append(pathsRows, notifierRow)
		wifiRow := configPathsRow{
			kind:     pathWiFiProgram,
			what:     "Wi-Fi program",
			location: invocation.paths.WiFiProgram,
			note:     " (without this program, Deriba cannot read the signal and the channel of the Wi-Fi connection)",
		}
		pathsRows = append(pathsRows, wifiRow)
	}
	return pathsRows
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || errors.Is(err, fs.ErrPermission)
}

const starterConfiguration = `# Configuration file of Deriba, in the format of SmokePing.
# Only the section *** Targets *** is required. Use "deriba config explain" to
# print all settings of the targets and the lines that define them.

*** Alerts ***
# Deriba sends the alerts to these recipients, separated by commas. The word
# "notification" stands for desktop notifications (in Notification Center on
# macOS, with notify-send on Linux). You can also enter e-mail addresses, or
# programs in the form |/path/to/program.
to = notification

# With "edgetrigger = yes", you receive a notification when the pattern starts
# to match and another one when it stops matching. Without this setting, Deriba
# sends a notification every minute while the pattern matches.
#
# The elements of the pattern stand for consecutive minutes. The element *15* at
# the end keeps the alert active for up to 15 more minutes, which prevents a
# separate notification for every failure of an unstable connection.
+ packetloss
type = loss
pattern = >=10%,*1*,>=10%,*1*,>=10%,*15*
edgetrigger = yes
comment = at least 10% packet loss in three minutes with at most one other minute between two of them

+ latency
type = rtt
pattern = >100,>100,>100,>100,>100,*10*
edgetrigger = yes
comment = median round-trip time above 100 ms in five consecutive minutes

*** Probes ***
# Deriba pings the targets every second, or every 5 seconds on battery power,
# and loads web pages every minute. If you want to change the time between two
# measurements to 10 seconds, write "interval = 10" in the section of a probe or
# of a target.
#
# Some networks, such as those of many mobile providers, support only IPv6. With
# "ipversion = auto", the ICMP and Traceroute probes measure over IPv6 in these
# networks, whose NAT64 gateways forward the pings to the IPv4 addresses of the
# targets.
+ ICMP
ipversion = auto

+ Traceroute
ipversion = auto

*** Targets ***
probe = ICMP
alerts = packetloss, latency

+ Local
title = Your own network

# _gateway stands for the router of the network to which your computer is
# connected, such as your Wi-Fi router. Deriba determines the address of the
# router again whenever you change to another network. If the pings to the router
# and to the other targets are lost at the same time, the problem is in your own
# network and not at your internet provider (ISP).
++ Gateway
host = _gateway

+ Internet
title = Public DNS servers

# If you want to find the router that slows down your connection, remove the "#"
# before "probe". The Traceroute probe then also pings all routers (hops) along
# the path to this target. Use "deriba hops Internet.Cloudflare" to compare the
# round-trip times and the packet loss of the routers. On Linux, the pings to
# the routers require a raw socket, which "deriba doctor" checks.
++ Cloudflare
host = 1.1.1.1
#probe = Traceroute

++ Google
host = 8.8.8.8

++ Quad9
host = 9.9.9.9

# The time to load a web page includes the TLS handshake and often exceeds 100
# ms. Therefore, these targets use only the alert for packet loss.
+ Web
probe = Curl
urlformat = https://%host%/
title = Time to load a web page over HTTPS
alerts = packetloss

++ Apple
host = www.apple.com
`

type configInitOptions struct {
	configurationPath string
}

func runConfigInit(invocation *invocation, arguments []string) int {
	options, problem := parseConfigInitOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configInitUsage, problem)
	}
	err := writeNewFile(options.configurationPath, starterConfiguration)
	selection := ""
	if options.configurationPath != invocation.paths.ConfigurationFile.Path {
		selection = fmt.Sprintf(" --config %q", options.configurationPath)
	}
	if errors.Is(err, fs.ErrExist) {
		return printFailure(invocation, "the file %s already exists, and Deriba does not replace it. Run `deriba config check%s` to check this file for errors",
			options.configurationPath, selection)
	}
	if err != nil {
		return printFailure(invocation, "Deriba could not create the configuration file: %v", err)
	}
	fmt.Fprintf(invocation.stdout, "Deriba created the configuration file %s. If you want to measure other targets, edit this file and check it with `deriba config check%s`. Start the recorder with `deriba start%s`.\n",
		options.configurationPath, selection, selection)
	return exitSuccess
}

// writeNewFile creates the file and its parent directories. If the file already exists, it returns
// fs.ErrExist and does not change the file.
func writeNewFile(path string, content string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeError := file.WriteString(content)
	closeError := file.Close()
	return errors.Join(writeError, closeError)
}

func parseConfigInitOptions(invocation *invocation, arguments []string) (configInitOptions, *usageProblem) {
	flagSet := newFlagSet("config init")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return configInitOptions{}, problem
	}
	options := configInitOptions{
		configurationPath: *configurationPath,
	}
	return options, nil
}
