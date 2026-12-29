package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// sandboxHome returns a home folder with the path of an App Sandbox container. Deriba detects the sandbox by
// this path.
func sandboxHome(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the App Sandbox exists on macOS alone")
	}
	home := filepath.Join(t.TempDir(), "Library", "Containers", "org.deriba.test", "Data")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestServiceIsRefusedInsideTheAppSandbox(t *testing.T) {
	home := sandboxHome(t)
	for subcommand, verb := range map[string]string{"install": "install", "uninstall": "remove"} {
		r := runCLI(t, home, "service", subcommand, "--dry-run")
		if r.exitCode != exitFailure {
			t.Fatalf("service %s: %+v", subcommand, r)
		}
		requireContains(t, r.stderr, "cannot "+verb+" the login service inside the App Sandbox",
			"where the app registers the service itself")
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents")); !os.IsNotExist(err) {
		t.Fatalf("service install wrote into the container: %v", err)
	}
}

// `deriba doctor` cannot detect whether the sandbox blocks an alert program. It adds a general note instead.
func TestDoctorNotesTheAlertProgramsInsideTheAppSandbox(t *testing.T) {
	home := sandboxHome(t)
	writeConfig(t, home, strings.Replace(starterConfiguration, "to = notification", "to = |/no/such/alert-program", 1))
	r := runCLIWithShortState(t, home, "doctor")
	requireContains(t, wordsOf(r.stdout), "[!!] Deriba cannot run the alert program /no/such/alert-program, because it does not exist. ", sandboxProgramNote)

	// Without alert programs, the note does not appear.
	writeConfig(t, home, starterConfiguration)
	r = runCLIWithShortState(t, home, "doctor")
	if strings.Contains(wordsOf(r.stdout), sandboxProgramNote) {
		t.Fatalf("doctor notes alert programs without them:\n%s", r.stdout)
	}
}

func TestDoctorReportsTheAppSandbox(t *testing.T) {
	home := sandboxHome(t)
	writeConfig(t, home, starterConfiguration)
	r := runCLIWithShortState(t, home, "doctor")
	requireContains(t, wordsOf(r.stdout), "[ok] Deriba runs inside the App Sandbox of macOS with the container "+home+".")
	if strings.Contains(r.stdout, "deriba service install") {
		t.Fatalf("doctor suggests deriba service install inside the App Sandbox:\n%s", r.stdout)
	}
}
