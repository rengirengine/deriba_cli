package main

// This file defines the login service for launchd and systemd. cmd_service.go writes the service file and
// runs the commands.

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// serviceLabel is the name of the service in launchd.
const serviceLabel = "org.deriba"

const systemdUnitName = "deriba.service"

// serviceInstallation contains the values from which the service file is generated.
type serviceInstallation struct {
	operatingSystem   string
	homeDirectory     string
	userID            int
	executable        string
	configurationPath string
	metricsAddress    string
	// label is the name of the service in launchd. An empty label means serviceLabel.
	label string
	// account is the user account of a service for all users. It is empty for the service of a single user.
	account string
	// environment contains the variables of serviceEnvironmentVariables that are set, in the same order.
	environment []environmentVariable
}

type environmentVariable struct {
	name  string
	value string
}

// serviceDefinition contains the service file and the commands that install or remove the service.
type serviceDefinition struct {
	managerName string // launchd or systemd
	filePath    string
	fileContent string
	// loadedCheck succeeds if launchd has loaded the service or if systemd is running it.
	loadedCheck []string
	// loadCommands run after the file is written.
	loadCommands [][]string
	// startCommands start the daemon of a loaded service, for example after `deriba stop`.
	startCommands [][]string
	// unloadCommands stop the service before its file is replaced or removed.
	unloadCommands [][]string
	// cleanupCommands run after the file is removed.
	cleanupCommands [][]string
	// logAdvice is a sentence that states where the log is.
	logAdvice string
}

func newServiceDefinition(installation serviceInstallation, daemonLogPath string, environment func(string) string) serviceDefinition {
	if installation.operatingSystem == "darwin" {
		return newLaunchdDefinition(installation, daemonLogPath)
	}
	return newSystemdDefinition(installation, environment)
}

// daemonArguments returns the command line with which the service runs the daemon in the foreground.
func (installation serviceInstallation) daemonArguments(extraArguments ...string) []string {
	arguments := []string{installation.executable, "start", "--foreground"}
	arguments = append(arguments, extraArguments...)
	arguments = append(arguments, "--config", installation.configurationPath)
	if installation.metricsAddress != "" {
		arguments = append(arguments, "--metrics-address", installation.metricsAddress)
	}
	return arguments
}

func newLaunchdDefinition(installation serviceInstallation, daemonLogPath string) serviceDefinition {
	domain := "gui/" + strconv.Itoa(installation.userID)
	filePath := filepath.Join(installation.homeDirectory, "Library", "LaunchAgents", serviceLabel+".plist")
	return serviceDefinition{
		managerName:     "launchd",
		filePath:        filePath,
		fileContent:     launchdPropertyList(installation),
		loadedCheck:     []string{"launchctl", "print", domain + "/" + serviceLabel},
		loadCommands:    [][]string{{"launchctl", "bootstrap", domain, filePath}},
		startCommands:   [][]string{{"launchctl", "kickstart", domain + "/" + serviceLabel}},
		unloadCommands:  [][]string{{"launchctl", "bootout", domain + "/" + serviceLabel}},
		cleanupCommands: [][]string{},
		logAdvice:       "The recorder writes its log to " + daemonLogPath + ".",
	}
}

// launchdPropertyList returns the service file for launchd. The service of a single user is a LaunchAgent,
// because only processes in the login session can display desktop notifications. With --daemon-log, the
// daemon writes and rotates its own log file.
//
// ProcessType is Standard, which is also the default. macOS runs Background jobs at the lowest priority and
// throttles their network traffic (see setpriority(2)). This would increase the measured round-trip times
// while the Mac is busy.
//
// ExitTimeOut replaces the default of 5 seconds, because the daemon can need more time to record its stop.
func launchdPropertyList(installation serviceInstallation) string {
	var document strings.Builder
	label := cmp.Or(installation.label, serviceLabel)
	document.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- The command deriba service install created this file. Use deriba service uninstall to remove the login service. -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + label + `</string>
`)
	if installation.account != "" {
		document.WriteString("  <key>UserName</key>\n  <string>" + escapeXML(installation.account) + "</string>\n")
	}
	document.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	for _, argument := range installation.daemonArguments("--daemon-log") {
		document.WriteString("    <string>" + escapeXML(argument) + "</string>\n")
	}
	document.WriteString("  </array>\n")
	if len(installation.environment) > 0 {
		document.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, variable := range installation.environment {
			document.WriteString("    <key>" + escapeXML(variable.name) + "</key>\n")
			document.WriteString("    <string>" + escapeXML(variable.value) + "</string>\n")
		}
		document.WriteString("  </dict>\n")
	}
	document.WriteString(`  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ExitTimeOut</key>
  <integer>20</integer>
  <key>ProcessType</key>
  <string>Standard</string>
</dict>
</plist>
`)
	return document.String()
}

func escapeXML(text string) string {
	var escaped bytes.Buffer
	// xml.EscapeText returns only errors of the writer, and a bytes.Buffer does not return any.
	_ = xml.EscapeText(&escaped, []byte(text))
	return escaped.String()
}

// newSystemdDefinition uses ~/.config if XDG_CONFIG_HOME is empty or relative. The XDG base directory
// specification requires programs to ignore relative paths.
func newSystemdDefinition(installation serviceInstallation, environment func(string) string) serviceDefinition {
	configurationHome := environment("XDG_CONFIG_HOME")
	if !filepath.IsAbs(configurationHome) {
		configurationHome = filepath.Join(installation.homeDirectory, ".config")
	}
	return serviceDefinition{
		managerName: "systemd",
		filePath:    filepath.Join(configurationHome, "systemd", "user", systemdUnitName),
		fileContent: systemdUnit(installation),
		loadedCheck: []string{"systemctl", "--user", "is-active", "--quiet", systemdUnitName},
		loadCommands: [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", "--now", systemdUnitName},
		},
		startCommands:   [][]string{{"systemctl", "--user", "start", systemdUnitName}},
		unloadCommands:  [][]string{{"systemctl", "--user", "disable", "--now", systemdUnitName}},
		cleanupCommands: [][]string{{"systemctl", "--user", "daemon-reload"}},
		logAdvice:       "You can read the log of the recorder with `journalctl --user -u deriba`.",
	}
}

// systemdUnit omits --daemon-log. The daemon then writes its log to standard output, and systemd stores it in
// the journal.
func systemdUnit(installation serviceInstallation) string {
	var unit strings.Builder
	unit.WriteString(`# The command deriba service install created this file. Use deriba service uninstall to remove the login service.
[Unit]
Description=Deriba recorder

[Service]
`)
	unit.WriteString("ExecStart=" + systemdCommandLine(installation.daemonArguments()) + "\n")
	unit.WriteString("ExecReload=" + systemdCommandLine([]string{installation.executable, "reload"}) + "\n")
	for _, variable := range installation.environment {
		unit.WriteString("Environment=" + quoteForSystemd(variable.name+"="+variable.value, false) + "\n")
	}
	// The daemon stops within a few seconds. TimeoutStopSec replaces the default of 90 seconds.
	unit.WriteString(`Restart=on-failure
RestartSec=10
TimeoutStopSec=20

[Install]
WantedBy=default.target
`)
	return unit.String()
}

func systemdCommandLine(arguments []string) string {
	var quoted []string
	for _, argument := range arguments {
		quoted = append(quoted, quoteForSystemd(argument, true))
	}
	return strings.Join(quoted, " ")
}

// quoteForSystemd quotes text for a unit file. systemd expands specifiers such as %h in all settings and
// variables such as $HOME in command lines, so both are escaped.
func quoteForSystemd(text string, inCommandLine bool) string {
	escaped := strings.ReplaceAll(text, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "%", "%%")
	if inCommandLine {
		escaped = strings.ReplaceAll(escaped, "$", "$$")
	}
	return `"` + escaped + `"`
}

// configurationPathOfService returns the value of --config in the installed service file. It returns false if
// the file cannot be read or does not contain the option, which is possible in manually written files.
func configurationPathOfService(definition serviceDefinition) (string, bool) {
	fileContent, err := os.ReadFile(definition.filePath)
	if err != nil {
		return "", false
	}
	arguments := systemdExecStartArguments(string(fileContent))
	if definition.managerName == "launchd" {
		arguments = launchdStrings(string(fileContent))
	}
	return valueOfOption(arguments, "--config")
}

// valueOfOption returns the value of an option in a command line. It returns false if the option is missing.
func valueOfOption(arguments []string, option string) (string, bool) {
	for index, argument := range arguments {
		if argument == option && index+1 < len(arguments) {
			return arguments[index+1], true
		}
		value, isOption := strings.CutPrefix(argument, option+"=")
		if isOption {
			return value, true
		}
	}
	return "", false
}

// launchdStrings returns the text of all string elements of a property list in their order. These include the
// program arguments. For a malformed list, it returns the elements before the error.
func launchdStrings(propertyList string) []string {
	decoder := xml.NewDecoder(strings.NewReader(propertyList))
	var texts []string
	var text strings.Builder
	insideString := false
	for {
		token, err := decoder.Token()
		if err != nil {
			return texts
		}
		switch element := token.(type) {
		case xml.StartElement:
			insideString = element.Name.Local == "string"
			text.Reset()
		case xml.CharData:
			if insideString {
				text.Write(element)
			}
		case xml.EndElement:
			if insideString {
				texts = append(texts, text.String())
			}
			insideString = false
		}
	}
}

// systemdExecStartArguments returns the arguments of ExecStart in a unit file. It reverses quoteForSystemd
// and also accepts arguments without quotes, which are possible in manually written units.
func systemdExecStartArguments(unit string) []string {
	for line := range strings.SplitSeq(unit, "\n") {
		commandLine, isExecStart := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
		if isExecStart {
			return splitSystemdCommandLine(commandLine)
		}
	}
	return nil
}

// splitSystemdCommandLine splits a command line into its arguments. A backslash escapes the next character,
// and %% and $$ represent a single character.
func splitSystemdCommandLine(commandLine string) []string {
	var arguments []string
	var argument strings.Builder
	insideQuotes := false
	insideArgument := false
	characters := []rune(commandLine)
	for index := 0; index < len(characters); index++ {
		character := characters[index]
		hasNext := index+1 < len(characters)
		switch {
		case character == '\\' && hasNext:
			index++
			argument.WriteRune(characters[index])
			insideArgument = true
		case (character == '%' || character == '$') && hasNext && characters[index+1] == character:
			index++
			argument.WriteRune(character)
			insideArgument = true
		case character == '"':
			insideQuotes = !insideQuotes
			insideArgument = true
		case (character == ' ' || character == '\t') && !insideQuotes:
			if insideArgument {
				arguments = append(arguments, argument.String())
			}
			argument.Reset()
			insideArgument = false
		default:
			argument.WriteRune(character)
			insideArgument = true
		}
	}
	if insideArgument {
		arguments = append(arguments, argument.String())
	}
	return arguments
}
