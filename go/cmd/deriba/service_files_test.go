package main

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// unusualInstallation contains characters that have a special meaning in XML and in systemd units.
var unusualInstallation = serviceInstallation{
	homeDirectory:     "/Users/me",
	userID:            501,
	executable:        "/opt/my tools/bin/deriba",
	configurationPath: "/Users/me/R&D <lab>/100% $HOME config",
	metricsAddress:    "127.0.0.1:9375",
	environment: []environmentVariable{
		{name: "PATH", value: "/opt/homebrew/bin:/usr/bin:/bin"},
		{name: "XDG_STATE_HOME", value: "/Users/me/state \"quoted\""},
	},
}

// plistStrings returns the text of the <string> elements in document order. It fails if the document is not
// well-formed XML.
func plistStrings(t *testing.T, document string) []string {
	t.Helper()
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	var texts []string
	inString := false
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return texts
			}
			t.Fatalf("the property list is not well-formed: %v\n%s", err, document)
		}
		switch element := token.(type) {
		case xml.StartElement:
			inString = element.Name.Local == "string"
			if inString {
				texts = append(texts, "")
			}
		case xml.CharData:
			if inString {
				texts[len(texts)-1] += string(element)
			}
		case xml.EndElement:
			inString = false
		}
	}
}

func TestLaunchdServiceRunsThisProgramWithTheConfigurationAndEnvironment(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "darwin"
	definition := newServiceDefinition(installation, "/Users/me/state/deribad.log", func(string) string { return "" })
	if definition.filePath != "/Users/me/Library/LaunchAgents/org.deriba.plist" {
		t.Fatalf("file path %s", definition.filePath)
	}
	wantedStrings := []string{
		"org.deriba",
		"/opt/my tools/bin/deriba", "start", "--foreground", "--daemon-log",
		"--config", "/Users/me/R&D <lab>/100% $HOME config",
		"--metrics-address", "127.0.0.1:9375",
		"/opt/homebrew/bin:/usr/bin:/bin",
		"/Users/me/state \"quoted\"",
		"Standard",
	}
	if got := plistStrings(t, definition.fileContent); !slices.Equal(got, wantedStrings) {
		t.Fatalf("the strings of the property list are\n%q\nwant\n%q\n%s", got, wantedStrings, definition.fileContent)
	}
	requireContains(t, definition.fileContent, "<key>PATH</key>", "<key>XDG_STATE_HOME</key>", "<key>RunAtLoad</key>",
		"<key>ExitTimeOut</key>\n  <integer>20</integer>")
	wantedLoad := [][]string{{"launchctl", "bootstrap", "gui/501", definition.filePath}}
	if !slices.EqualFunc(definition.loadCommands, wantedLoad, slices.Equal) {
		t.Fatalf("load commands %q", definition.loadCommands)
	}
	if !slices.Equal(definition.loadedCheck, []string{"launchctl", "print", "gui/501/org.deriba"}) {
		t.Fatalf("loaded check %q", definition.loadedCheck)
	}
}

func TestLaunchdServiceWithoutEnvironmentHasNoEnvironmentKey(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "darwin"
	installation.environment = nil
	installation.metricsAddress = ""
	definition := newServiceDefinition(installation, "/log", func(string) string { return "" })
	if strings.Contains(definition.fileContent, "EnvironmentVariables") || strings.Contains(definition.fileContent, "--metrics-address") {
		t.Fatalf("unset values must be left out:\n%s", definition.fileContent)
	}
	plistStrings(t, definition.fileContent)
}

func TestSystemdServiceIgnoresARelativeConfigurationHome(t *testing.T) {
	// The XDG base directory specification requires programs to ignore relative paths. The unit belongs in the
	// default directory.
	installation := unusualInstallation
	installation.operatingSystem = "linux"
	environment := func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return "cfg"
		}
		return ""
	}
	definition := newServiceDefinition(installation, "/log", environment)
	if definition.filePath != "/Users/me/.config/systemd/user/deriba.service" {
		t.Fatalf("file path %s", definition.filePath)
	}
}

func TestSystemdServiceQuotesSpecifiersAndVariables(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "linux"
	environment := func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return "/home/me/.cfg"
		}
		return ""
	}
	definition := newServiceDefinition(installation, "/log", environment)
	if definition.filePath != "/home/me/.cfg/systemd/user/deriba.service" {
		t.Fatalf("file path %s", definition.filePath)
	}
	requireContains(t, definition.fileContent,
		`ExecStart="/opt/my tools/bin/deriba" "start" "--foreground" "--config" "/Users/me/R&D <lab>/100%% $$HOME config" "--metrics-address" "127.0.0.1:9375"`,
		`ExecReload="/opt/my tools/bin/deriba" "reload"`,
		`Environment="PATH=/opt/homebrew/bin:/usr/bin:/bin"`,
		`Environment="XDG_STATE_HOME=/Users/me/state \"quoted\""`,
		"Restart=on-failure",
		"TimeoutStopSec=20",
		"WantedBy=default.target")
	if strings.Contains(definition.fileContent, "--daemon-log") {
		t.Fatalf("under systemd, the log goes to the journal:\n%s", definition.fileContent)
	}
	wantedLoad := [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "--now", "deriba.service"},
	}
	if !slices.EqualFunc(definition.loadCommands, wantedLoad, slices.Equal) {
		t.Fatalf("load commands %q", definition.loadCommands)
	}
}
