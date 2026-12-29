package paths

import (
	"runtime"
	"strings"
	"testing"
)

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaultsFollowXDG(t *testing.T) {
	p := resolveBeside("", environment(nil), "/Users/someone", "/opt/deriba/bin/deriba")
	checks := map[string]Location{
		"/Users/someone/.config/deriba/config":                                     p.ConfigurationFile,
		"/Users/someone/.local/share/deriba":                                       p.DataDirectory,
		"/Users/someone/.local/state/deriba":                                       p.StateDirectory,
		"/Users/someone/.local/state/deriba/deribad.sock":                          p.DaemonSocket,
		"/Users/someone/.local/state/deriba/deribad.log":                           p.DaemonLogFile,
		"/Users/someone/.local/state/deriba/events.jsonl":                          p.EventLogFile,
		"/opt/deriba/lib/deriba/deribad/bin/deribad":                               p.DaemonProgram,
		"/opt/deriba/lib/deriba/DeribaNotifier.app/Contents/MacOS/deriba-notifier": p.NotifierProgram,
		"/opt/deriba/lib/deriba/deriba-wifi":                                       p.WiFiProgram,
	}
	for want, got := range checks {
		if got.Path != want {
			t.Errorf("got %q, want %q", got.Path, want)
		}
		if got.ChosenBecause == "" {
			t.Errorf("%s: no reason given", got.Path)
		}
	}
	// Unix socket paths may have at most 103 bytes on macOS.
	if len(p.DaemonSocket.Path) >= 104 {
		t.Fatalf("socket path too long: %d", len(p.DaemonSocket.Path))
	}
}

func TestEnvironmentOverridesSayWhy(t *testing.T) {
	p := resolveBeside("", environment(map[string]string{
		"DERIBA_CONFIG":   "/etc/smokeping/config",
		"XDG_DATA_HOME":   "/data",
		"XDG_STATE_HOME":  "/state",
		"DERIBAD":         "/usr/local/bin/deribad",
		"DERIBA_NOTIFIER": "/Applications/Notifier.app/Contents/MacOS/notifier",
	}), "/home/x", "/usr/bin/deriba")
	if p.NotifierProgram.Path != "/Applications/Notifier.app/Contents/MacOS/notifier" ||
		!strings.Contains(p.NotifierProgram.ChosenBecause, "DERIBA_NOTIFIER") {
		t.Fatalf("notifier: %+v", p.NotifierProgram)
	}
	if p.ConfigurationFile.Path != "/etc/smokeping/config" || !strings.Contains(p.ConfigurationFile.ChosenBecause, "DERIBA_CONFIG") {
		t.Fatalf("config: %+v", p.ConfigurationFile)
	}
	if p.DataDirectory.Path != "/data/deriba" || !strings.Contains(p.DataDirectory.ChosenBecause, "XDG_DATA_HOME") {
		t.Fatalf("data: %+v", p.DataDirectory)
	}
	if p.DaemonSocket.Path != "/state/deriba/deribad.sock" {
		t.Fatalf("socket: %+v", p.DaemonSocket)
	}
	if p.DaemonProgram.Path != "/usr/local/bin/deribad" || !strings.Contains(p.DaemonProgram.ChosenBecause, "DERIBAD") {
		t.Fatalf("recorder: %+v", p.DaemonProgram)
	}
}

func TestReasonsReadWellInsideParentheses(t *testing.T) {
	// Deriba prints a location as "PATH (REASON)", so parentheses in the reason would be nested.
	p := resolveBeside("", func(string) string { return "" }, "/home/u", "/usr/local/bin/deriba")
	for _, l := range []Location{p.ConfigurationFile, p.DataDirectory, p.StateDirectory, p.DaemonSocket, p.DaemonLogFile, p.EventLogFile, p.DaemonProgram, p.NotifierProgram} {
		if strings.ContainsAny(l.ChosenBecause, "()") {
			t.Errorf("%s: reason %q has parentheses", l.Path, l.ChosenBecause)
		}
	}
	if got := p.ConfigurationFile.ChosenBecause; got != "the XDG default, ~/.config" {
		t.Errorf("configuration reason %q", got)
	}
}

func TestSocketPathsAreLimitedByTheOperatingSystem(t *testing.T) {
	path := "/" + strings.Repeat("s", 102)
	if err := CheckSocketPath(path, "darwin"); err != nil {
		t.Fatalf("103 bytes are allowed on macOS: %v", err)
	}
	err := CheckSocketPath(path+"s", "darwin")
	if err == nil || !strings.Contains(err.Error(), "104 bytes") || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Fatalf("104 bytes are too long on macOS: %v", err)
	}
	if err := CheckSocketPath(path+"ssss", "linux"); err != nil {
		t.Fatalf("107 bytes are allowed on Linux: %v", err)
	}
	if err := CheckSocketPath(path+"sssss", "linux"); err == nil {
		t.Fatal("108 bytes are too long on Linux")
	}
}

func TestRelativeXDGDirectoriesAreIgnored(t *testing.T) {
	// The XDG Base Directory Specification requires programs to ignore relative paths.
	p := resolveBeside("", environment(map[string]string{
		"XDG_CONFIG_HOME": "config",
		"XDG_DATA_HOME":   "./data",
		"XDG_STATE_HOME":  "~/state",
	}), "/home/x", "/usr/bin/deriba")
	checks := []struct {
		location   Location
		path       string
		variable   string
		defaultDir string
	}{
		{p.ConfigurationFile, "/home/x/.config/deriba/config", "XDG_CONFIG_HOME", "~/.config"},
		{p.DataDirectory, "/home/x/.local/share/deriba", "XDG_DATA_HOME", "~/.local/share"},
		{p.StateDirectory, "/home/x/.local/state/deriba", "XDG_STATE_HOME", "~/.local/state"},
	}
	for _, check := range checks {
		if check.location.Path != check.path {
			t.Errorf("%s: got %q, want %q", check.variable, check.location.Path, check.path)
		}
		reason := check.location.ChosenBecause
		if !strings.Contains(reason, check.defaultDir) || !strings.Contains(reason, check.variable+" is not an absolute path") {
			t.Errorf("%s: reason %q does not explain why the variable is ignored", check.variable, reason)
		}
		if strings.ContainsAny(reason, "()") {
			t.Errorf("%s: reason %q has parentheses", check.variable, reason)
		}
	}
	if p.DaemonSocket.Path != "/home/x/.local/state/deriba/deribad.sock" {
		t.Errorf("socket: %+v", p.DaemonSocket)
	}
}

func TestAllUsersOfAMacShareOneRecorder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has this recorder")
	}
	p := resolveBeside(SystemDirectory, environment(nil), "/Users/someone", "/opt/deriba/bin/deriba")
	checks := map[string]Location{
		"/Library/Application Support/Deriba/config/deriba/config":      p.ConfigurationFile,
		"/Library/Application Support/Deriba/data/deriba":               p.DataDirectory,
		"/Library/Application Support/Deriba/state/deriba/deribad.sock": p.DaemonSocket,
		"/Library/Application Support/Deriba/state/deriba/events.jsonl": p.EventLogFile,
		"/Users/someone/.config/deriba":                                 p.OwnConfigurationDirectory,
		"/Users/someone/.local/state/deriba":                            p.OwnStateDirectory,
		"/Library/Application Support/Deriba/config/deriba":             p.RulesDirectory,
		"/opt/deriba/lib/deriba/deribad/bin/deribad":                    p.DaemonProgram,
	}
	for want, got := range checks {
		if got.Path != want {
			t.Errorf("got %q, want %q", got.Path, want)
		}
	}
	// For the recorder itself, the rules are in the same directory as its configuration.
	variables := SystemEnvironment(SystemDirectory)
	p = resolveBeside(SystemDirectory, environment(variables), variables["HOME"], "/opt/deriba/bin/deriba")
	if p.OwnConfigurationDirectory.Path != SystemDirectory+"/config/deriba" || p.OwnStateDirectory.Path != p.StateDirectory.Path ||
		p.RulesDirectory != p.OwnConfigurationDirectory {
		t.Errorf("the recorder has its own files in %q and %q", p.OwnConfigurationDirectory.Path, p.OwnStateDirectory.Path)
	}
}
