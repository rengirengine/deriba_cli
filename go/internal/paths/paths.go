// Package paths determines the locations of Deriba's files according to the XDG Base Directory Specification,
// also on macOS. It records why each path was chosen.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Location is a path and the reason for it, which is an environment variable or a default.
type Location struct {
	Path          string
	ChosenBecause string
}

type Paths struct {
	ConfigurationFile Location
	// DataDirectory applies if the configuration does not set datadir.
	DataDirectory  Location
	StateDirectory Location
	// DaemonSocket is the Unix socket of the daemon's HTTP API.
	DaemonSocket  Location
	DaemonLogFile Location
	// EventLogFile contains one JSON object per line.
	EventLogFile Location
	// DaemonProgram is deribad, the C# daemon.
	DaemonProgram Location
	// NotifierProgram is the executable of the notifier app, which shows desktop notifications on macOS under
	// the name of Deriba. If the app is not installed, the daemon uses osascript.
	NotifierProgram Location
	// WiFiProgram reads the Wi-Fi connection on macOS (contrib/macos/wifi). Without it, Deriba does not record
	// the Wi-Fi connection. Linux does not need it.
	WiFiProgram Location
	// OwnConfigurationDirectory and OwnStateDirectory contain the files of the current user, such as the repair
	// settings. They differ from the other directories only on a Mac with a recorder for all users.
	OwnConfigurationDirectory Location
	OwnStateDirectory         Location
	// RulesDirectory contains the repair settings that the recorder follows. If the recorder measures for all
	// users, only an administrator can change them.
	RulesDirectory Location
}

const (
	// SystemDirectory contains the configuration and the measurements of a recorder that was installed with
	// `deriba service install --system`.
	SystemDirectory = "/Library/Application Support/Deriba"
	// SystemLaunchFile exists while this recorder is installed.
	SystemLaunchFile = "/Library/LaunchDaemons/org.deriba.recorder.plist"
)

// SystemEnvironment returns the environment variables that select the directories of the recorder for all
// users.
func SystemEnvironment(directory string) map[string]string {
	return map[string]string{
		"HOME":            directory,
		"XDG_CONFIG_HOME": filepath.Join(directory, "config"),
		"XDG_DATA_HOME":   filepath.Join(directory, "data"),
		"XDG_STATE_HOME":  filepath.Join(directory, "state"),
	}
}

// Resolve determines all paths. executable is the path of the running Deriba program. The locations of the
// other programs depend on it unless DERIBAD, DERIBA_NOTIFIER and DERIBA_WIFI are set.
func Resolve(environment func(string) string, homeDirectory string, executable string) Paths {
	systemDirectory := ""
	_, err := os.Stat(SystemLaunchFile)
	if runtime.GOOS == "darwin" && err == nil {
		systemDirectory = SystemDirectory
	}
	return resolveBeside(systemDirectory, environment, homeDirectory, executable)
}

// resolveBeside is Resolve with the directory of the recorder for all users, which is empty if this recorder
// is not installed. The App Store app always has its own recorder, because its sandbox blocks the files of the
// other one.
func resolveBeside(systemDirectory string, environment func(string) string, homeDirectory string, executable string) Paths {
	own := resolve(runtime.GOOS, environment, homeDirectory, executable)
	if systemDirectory == "" || environment(appGroupVariable) != "" {
		return own
	}
	variables := SystemEnvironment(systemDirectory)
	shared := resolve(runtime.GOOS, func(name string) string {
		if value := environment(name); value != "" && name != "HOME" {
			return value
		}
		return variables[name]
	}, homeDirectory, executable)
	for _, location := range []*Location{
		&shared.ConfigurationFile, &shared.DataDirectory, &shared.StateDirectory, &shared.DaemonSocket, &shared.DaemonLogFile, &shared.EventLogFile,
	} {
		if strings.HasPrefix(location.Path, systemDirectory+"/") {
			location.ChosenBecause = "the recorder runs for all users of this Mac"
		}
	}
	shared.OwnConfigurationDirectory = own.OwnConfigurationDirectory
	shared.OwnStateDirectory = own.OwnStateDirectory
	if shared.StateDirectory.Path == own.OwnStateDirectory.Path {
		shared.RulesDirectory = own.OwnConfigurationDirectory
	}
	return shared
}

// resolve is Resolve for the given operating system and without a recorder for all users.
func resolve(operatingSystem string, environment func(string) string, homeDirectory string, executable string) Paths {
	defaults := defaultDirectories(operatingSystem, environment, homeDirectory)
	configurationFile := fromXDGVariable(environment, "XDG_CONFIG_HOME", "deriba/config", defaults.configurationFile)
	stateDirectory := fromXDGVariable(environment, "XDG_STATE_HOME", "deriba", defaults.stateDirectory)
	daemonDirectory, helperDirectory := programDirectories(operatingSystem, executable)
	daemonProgram := daemonDirectory.join("deribad/bin/deribad")
	notifierProgram := helperDirectory.join("DeribaNotifier.app/Contents/MacOS/deriba-notifier")
	wifiProgram := helperDirectory.join("deriba-wifi")
	configurationDirectory := Location{Path: filepath.Dir(configurationFile.Path), ChosenBecause: configurationFile.ChosenBecause}
	return Paths{
		ConfigurationFile:         fromVariable(environment, "DERIBA_CONFIG", configurationFile),
		DataDirectory:             fromXDGVariable(environment, "XDG_DATA_HOME", "deriba", defaults.dataDirectory),
		StateDirectory:            stateDirectory,
		DaemonSocket:              insideStateDirectory(stateDirectory, "deribad.sock"),
		DaemonLogFile:             insideStateDirectory(stateDirectory, "deribad.log"),
		EventLogFile:              insideStateDirectory(stateDirectory, "events.jsonl"),
		DaemonProgram:             fromVariable(environment, "DERIBAD", daemonProgram),
		NotifierProgram:           fromVariable(environment, "DERIBA_NOTIFIER", notifierProgram),
		WiFiProgram:               fromVariable(environment, "DERIBA_WIFI", wifiProgram),
		OwnConfigurationDirectory: configurationDirectory,
		OwnStateDirectory:         stateDirectory,
		RulesDirectory:            configurationDirectory,
	}
}

// directoryDefaults contains the locations that apply if the XDG environment variables are not set.
type directoryDefaults struct {
	configurationFile Location
	dataDirectory     Location
	stateDirectory    Location
}

// defaultDirectories returns the XDG defaults in the home directory. If DERIBA_APP_GROUP is set on macOS, the
// defaults are in the container of this app group.
func defaultDirectories(operatingSystem string, environment func(string) string, homeDirectory string) directoryDefaults {
	groupContainer, problem := appGroupContainer(operatingSystem, environment(appGroupVariable), homeDirectory)
	if groupContainer != "" {
		container := Location{Path: groupContainer, ChosenBecause: "inside the container of the app group from the environment variable " + appGroupVariable}
		return directoryDefaults{
			configurationFile: container.join("config"),
			dataDirectory:     container.join("data"),
			stateDirectory:    container.join("state"),
		}
	}
	return directoryDefaults{
		configurationFile: Location{
			Path:          filepath.Join(homeDirectory, ".config/deriba/config"),
			ChosenBecause: "the XDG default, ~/.config" + problem,
		},
		dataDirectory: Location{
			Path:          filepath.Join(homeDirectory, ".local/share/deriba"),
			ChosenBecause: "the XDG default, ~/.local/share" + problem,
		},
		stateDirectory: Location{
			Path:          filepath.Join(homeDirectory, ".local/state/deriba"),
			ChosenBecause: "the XDG default, ~/.local/state" + problem,
		},
	}
}

// programDirectories returns the directories of the daemon and of the helper programs for macOS. Both are
// inside the app bundle if it contains the Deriba program. Otherwise, they are PREFIX/lib/deriba for a
// program at PREFIX/bin/deriba, where make install puts them.
func programDirectories(operatingSystem string, executable string) (Location, Location) {
	bundleContents, isBundled := appBundleContents(operatingSystem, executable)
	if isBundled {
		contents := Location{Path: bundleContents, ChosenBecause: "inside the app bundle that contains the Deriba program"}
		return contents.join("Resources"), contents.join("Helpers")
	}
	prefix := filepath.Dir(filepath.Dir(executable))
	directory := filepath.Join(prefix, "lib", "deriba")
	return Location{Path: directory, ChosenBecause: "the directory in which make install stores it, in the same prefix as the Deriba program"},
		Location{Path: directory, ChosenBecause: "the directory in which make install stores it on macOS, in the same prefix as the Deriba program"}
}

func (directory Location) join(name string) Location {
	return Location{Path: filepath.Join(directory.Path, name), ChosenBecause: directory.ChosenBecause}
}

func insideStateDirectory(stateDirectory Location, name string) Location {
	return Location{Path: filepath.Join(stateDirectory.Path, name), ChosenBecause: "inside the state directory"}
}

func fromVariable(environment func(string) string, variable string, fallback Location) Location {
	path := environment(variable)
	if path == "" {
		return fallback
	}
	return Location{Path: path, ChosenBecause: "the environment variable " + variable + " is set"}
}

// fromXDGVariable returns the item in the directory that variable names. It returns fallback if the variable
// is not set or contains a relative path, because the XDG Base Directory Specification requires programs to
// ignore relative paths.
func fromXDGVariable(environment func(string) string, variable string, name string, fallback Location) Location {
	directory := environment(variable)
	if directory == "" {
		return fallback
	}
	if !filepath.IsAbs(directory) {
		return Location{Path: fallback.Path, ChosenBecause: fallback.ChosenBecause + ", because " + variable + " is not an absolute path"}
	}
	return Location{Path: filepath.Join(directory, name), ChosenBecause: "the environment variable " + variable + " is set"}
}

// longestSocketPathBytes returns the size of sun_path in struct sockaddr_un (104 bytes on macOS, 108 on
// Linux) minus the terminating zero byte.
func longestSocketPathBytes(operatingSystem string) int {
	if operatingSystem == "linux" {
		return 107
	}
	return 103
}

// CheckSocketPath returns an error if the path is too long for a Unix socket on the operating system. The
// error explains how to shorten it.
func CheckSocketPath(path string, operatingSystem string) error {
	limit := longestSocketPathBytes(operatingSystem)
	if len(path) <= limit {
		return nil
	}
	return fmt.Errorf("the path of its socket, %s, has %d bytes, although %s permits at most %d bytes. "+
		"Set the environment variable XDG_STATE_HOME to a directory with a shorter path", path, len(path), SystemName(operatingSystem), limit)
}

// SystemName returns the name of the operating system for people, such as macOS for darwin.
func SystemName(operatingSystem string) string {
	if operatingSystem == "linux" {
		return "Linux"
	}
	return "macOS"
}
