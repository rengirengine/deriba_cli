package paths

import (
	"runtime"
	"strings"
	"testing"
)

func TestAppSandboxContainer(t *testing.T) {
	container := "/Users/ada/Library/Containers/org.deriba.app/Data"
	for _, testCase := range []struct {
		operatingSystem string
		home            string
		want            string
	}{
		{"darwin", container, container},
		{"darwin", container + "/", container},
		{"darwin", "/Users/ada", ""},
		{"darwin", "/Users/ada/Library/Containers/Data", ""},
		{"darwin", "/Users/ada/Library/Group Containers/group.org.deriba/Data", ""},
		{"darwin", "Library/Containers/org.deriba.app/Data", ""},
		{"darwin", "", ""},
		{"linux", container, ""},
	} {
		got, isSandboxed := AppSandboxContainer(testCase.operatingSystem, testCase.home)
		if got != testCase.want || isSandboxed != (testCase.want != "") {
			t.Fatalf("AppSandboxContainer(%q, %q) = %q, %v, want %q", testCase.operatingSystem, testCase.home, got, isSandboxed, testCase.want)
		}
	}
}

// agentBundle is the login agent inside the App Store app.
const agentBundle = "/Applications/Deriba.app/Contents/Helpers/DeribaAgent.app"

func TestAppBundleContents(t *testing.T) {
	for _, testCase := range []struct {
		operatingSystem string
		executable      string
		want            string
	}{
		{"darwin", "/Applications/Deriba.app/Contents/Helpers/deriba", "/Applications/Deriba.app/Contents"},
		{"darwin", "/Applications/Deriba.app/Contents/MacOS/deriba", "/Applications/Deriba.app/Contents"},
		{"darwin", agentBundle + "/Contents/MacOS/deriba-agent", agentBundle + "/Contents"},
		{"darwin", agentBundle + "/Contents/Helpers/deriba", agentBundle + "/Contents"},
		{"darwin", "/Applications/Deriba.app/Contents/Resources/deriba", ""},
		{"darwin", "/Applications/Deriba/Contents/Helpers/deriba", ""},
		{"darwin", "/Applications/.app/Contents/Helpers/deriba", ""},
		{"darwin", "/usr/local/bin/deriba", ""},
		{"darwin", "Deriba.app/Contents/Helpers/deriba", ""},
		{"darwin", "", ""},
		{"linux", "/Applications/Deriba.app/Contents/Helpers/deriba", ""},
	} {
		got, isBundled := appBundleContents(testCase.operatingSystem, testCase.executable)
		if got != testCase.want || isBundled != (testCase.want != "") {
			t.Fatalf("AppBundleContents(%q, %q) = %q, %v, want %q", testCase.operatingSystem, testCase.executable, got, isBundled, testCase.want)
		}
	}
	worker, isBundled := AppBundleWorkerProgram("darwin", agentBundle+"/Contents/MacOS/deriba-agent")
	if worker != agentBundle+"/Contents/Helpers/deriba" || !isBundled {
		t.Fatalf("worker program %q, %v", worker, isBundled)
	}
	if worker, isBundled := AppBundleWorkerProgram("darwin", "/usr/local/bin/deriba"); worker != "" || isBundled {
		t.Fatalf("worker program outside an app bundle: %q, %v", worker, isBundled)
	}
}

// The login agent has its own App Sandbox container, but its files are in the container of the app group,
// which the app can also access. The daemon and the notifier are in the bundle of the agent.
func TestPathsInsideTheAppStoreApp(t *testing.T) {
	agentHome := "/Users/ada/Library/Containers/org.deriba.agent/Data"
	groupContainer := "/Users/ada/Library/Group Containers/ABCDE12345.org.deriba"
	p := resolve("darwin", environment(map[string]string{appGroupVariable: "ABCDE12345.org.deriba"}), agentHome,
		agentBundle+"/Contents/MacOS/deriba-agent")
	checks := map[string]Location{
		groupContainer + "/config":                              p.ConfigurationFile,
		groupContainer + "/data":                                p.DataDirectory,
		groupContainer + "/state":                               p.StateDirectory,
		groupContainer + "/state/deribad.sock":                  p.DaemonSocket,
		groupContainer + "/state/deribad.log":                   p.DaemonLogFile,
		groupContainer + "/state/events.jsonl":                  p.EventLogFile,
		agentBundle + "/Contents/Resources/deribad/bin/deribad": p.DaemonProgram,
		agentBundle + "/Contents/Helpers/DeribaNotifier.app/Contents/MacOS/deriba-notifier": p.NotifierProgram,
		agentBundle + "/Contents/Helpers/deriba-wifi":                                       p.WiFiProgram,
	}
	for want, got := range checks {
		if got.Path != want {
			t.Errorf("got %q, want %q", got.Path, want)
		}
		if got.ChosenBecause == "" || strings.ContainsAny(got.ChosenBecause, "()") {
			t.Errorf("%s: reason %q", got.Path, got.ChosenBecause)
		}
	}
	if err := CheckSocketPath(p.DaemonSocket.Path, "darwin"); err != nil {
		t.Fatal(err)
	}
	// During development, the app runs outside the sandbox, and HOME is the home directory of the user.
	p = resolve("darwin", environment(map[string]string{appGroupVariable: "ABCDE12345.org.deriba"}), "/Users/ada", "/usr/local/bin/deriba")
	if p.ConfigurationFile.Path != groupContainer+"/config" {
		t.Fatalf("configuration outside the sandbox: %+v", p.ConfigurationFile)
	}
	// Explicit variables take precedence over the app group.
	p = resolve("darwin", environment(map[string]string{appGroupVariable: "ABCDE12345.org.deriba", "XDG_STATE_HOME": "/state"}),
		agentHome, "/usr/local/bin/deriba")
	if p.StateDirectory.Path != "/state/deriba" || p.DataDirectory.Path != groupContainer+"/data" {
		t.Fatalf("state %+v, data %+v", p.StateDirectory, p.DataDirectory)
	}
}

// The sandbox of the App Store app blocks the files of the recorder for all users.
func TestTheAppStoreAppHasItsOwnRecorder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has this recorder")
	}
	variables := environment(map[string]string{appGroupVariable: "ABCDE12345.org.deriba"})
	home, executable := "/Users/ada/Library/Containers/org.deriba.agent/Data", agentBundle+"/Contents/MacOS/deriba-agent"
	got, want := resolveBeside(SystemDirectory, variables, home, executable), resolveBeside("", variables, home, executable)
	if got != want {
		t.Errorf("beside a recorder for all users, the app uses %+v, want %+v", got, want)
	}
}

func TestInvalidAppGroupsAreIgnored(t *testing.T) {
	for _, testCase := range []struct {
		operatingSystem string
		group           string
		problem         string
	}{
		{"linux", "ABCDE12345.org.deriba", "DERIBA_APP_GROUP applies only to macOS"},
		{"darwin", "../Containers", "DERIBA_APP_GROUP is not the identifier of an app group"},
		{"darwin", "..", "DERIBA_APP_GROUP is not the identifier of an app group"},
	} {
		p := resolve(testCase.operatingSystem, environment(map[string]string{appGroupVariable: testCase.group}), "/home/x", "/usr/bin/deriba")
		if p.ConfigurationFile.Path != "/home/x/.config/deriba/config" || !strings.Contains(p.ConfigurationFile.ChosenBecause, testCase.problem) {
			t.Fatalf("%s %q: %+v", testCase.operatingSystem, testCase.group, p.ConfigurationFile)
		}
		if strings.ContainsAny(p.StateDirectory.ChosenBecause, "()") {
			t.Fatalf("reason %q has parentheses", p.StateDirectory.ChosenBecause)
		}
	}
}
