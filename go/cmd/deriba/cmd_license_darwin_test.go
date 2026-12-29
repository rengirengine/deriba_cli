package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The recorder for all users has a separate account. Its trial and its license do not belong to a single
// user.
func TestTheLicenseOfAllUsers(t *testing.T) {
	key := sellLicenses(t)
	place, _ := useTestMac(t)
	home := t.TempDir()
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	run := func(asRoot bool, run func(*invocation, []string) int, arguments ...string) cliResult {
		t.Helper()
		isRoot = func() bool { return asRoot }
		var stdout, stderr strings.Builder
		user := openTestDesk(t, home).invocation
		user.stdout, user.stderr = &stdout, &stderr
		user.paths.RulesDirectory.Path = filepath.Join(place.directory, "config", "deriba")
		user.paths.StateDirectory.Path = filepath.Join(place.directory, "state", "deriba")
		exitCode := run(user, arguments)
		return cliResult{stdout.String(), stderr.String(), exitCode}
	}
	trial := filepath.Join(place.directory, "state", "deriba", "trial.json")
	requireSuccess(t, run(false, runLicense))
	if _, err := os.Stat(trial); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a user began the trial of all users (%v)", err)
	}
	requireSuccess(t, run(false, runTend))
	requireContains(t, run(false, runLicense).stdout, "You can use all features free of charge until ")

	refused := run(false, runLicense, "add", key)
	if refused.exitCode != exitFailure || !strings.Contains(refused.stderr, "Run it with sudo") {
		t.Errorf("a user added a license for all users: %+v", refused)
	}
	requireSuccess(t, run(true, runLicense, "add", key))
	requireContains(t, run(false, runLicense).stdout, "You have the full version of Deriba, which was purchased with the e-mail address anna@example.com.")
}

// Otherwise, files of a user would belong to root.
func TestRootAddsNoLicenseForAUser(t *testing.T) {
	key := sellLicenses(t)
	useTestHelper(t)
	home := t.TempDir()
	isRoot = func() bool { return true }
	if result := runCLI(t, home, "license", "add", key); result.exitCode != exitFailure || !strings.Contains(result.stderr, "without sudo") {
		t.Errorf("got %+v", result)
	}
	requireSuccess(t, runCLI(t, home, "license"))
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) > 0 {
		t.Errorf("root created %v (%v)", entries, err)
	}
}
