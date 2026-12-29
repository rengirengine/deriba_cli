package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runServiceCLI runs Deriba with PATH set as in a shell. DERIBAD contains the path of an existing file, which
// replaces the daemon.
func runServiceCLI(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\n"), 0o755)
	environment := map[string]string{
		"HOME":     home,
		"NO_COLOR": "1",
		"PATH":     "/usr/local/bin:/usr/bin:/bin",
		"DERIBAD":  daemonProgram,
	}
	return runWithEnvironment(environment, arguments...)
}

func TestServiceInstallDryRunChangesNothing(t *testing.T) {
	home := t.TempDir()
	configurationPath := writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Cloudflare\nhost = 1.1.1.1\n")

	result := runServiceCLI(t, home, "service", "install", "--dry-run")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "If the login service is running, Deriba would first stop it with this command:\n", configurationPath, "/usr/local/bin:/usr/bin:/bin")
	for _, serviceDirectory := range []string{filepath.Join(home, "Library"), filepath.Join(home, ".config", "systemd")} {
		if _, err := os.Stat(serviceDirectory); err == nil {
			t.Fatalf("--dry-run must not write the service file, but %s exists", serviceDirectory)
		}
	}

	result = runServiceCLI(t, home, "service", "uninstall", "--dry-run")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Deriba would then delete the service file ")
}

func TestServiceInstallChecksTheConfigurationFirst(t *testing.T) {
	home := t.TempDir()
	result := runServiceCLI(t, home, "service", "install", "--dry-run")
	if result.exitCode != exitFailure || !strings.Contains(result.stderr, "deriba config init") ||
		!strings.Contains(result.stderr, "Deriba did not install the login service, because the configuration file ") {
		t.Fatalf("a missing configuration must stop install: %+v", result)
	}

	writeConfig(t, home, "*** Targets ***\nprobe = ICPM\n+ A\nhost = 192.0.2.1\n")
	result = runServiceCLI(t, home, "service", "install", "--dry-run")
	if result.exitCode != exitFailure || !strings.Contains(result.stderr, `unknown probe "ICPM"`) ||
		!strings.Contains(result.stderr, "Correct these errors in the configuration file before you install the login service.") {
		t.Fatalf("a faulty configuration must stop install: %+v", result)
	}

	result = runServiceCLI(t, home, "service", "instal")
	if result.exitCode != exitUsage || !strings.Contains(result.stderr, `did you mean "install"`) {
		t.Fatalf("typo: %+v", result)
	}
}

// If the service does not start, the user must still learn that the daemon was stopped.
func TestServiceInstallReportsAStoppedDaemonBeforeALaterFailure(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	writeConfig(t, d.environment["HOME"], fmt.Sprintf(exampleConfig, 9))
	d.environment["DERIBAD"] = writeFakeDaemonProgram(t, "exit 1\n")
	previousRunner := runServiceCommand
	t.Cleanup(func() { runServiceCommand = previousRunner })
	runServiceCommand = func([]string) error { return errors.New("exit status 5") }
	d.listen(t)

	r := d.run(t, "service", "install")
	if r.exitCode != exitFailure {
		t.Fatalf("deriba service install succeeded although the service did not start:\n%s%s", r.stdout, r.stderr)
	}
	requireContains(t, r.stdout, "Deriba stopped the recorder that was running without the login service")
	requireContains(t, r.stderr, " could not start the login service with the file ", ": exit status 5")
}

func TestServiceUninstallWithoutALoadedService(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	installFakeServiceManager(t, d)
	environment := func(name string) string { return d.environment[name] }
	definition := newServiceDefinition(newServiceInstallation(&invocation{environment: environment}, "", ""), "", environment)

	r := d.run(t, "service", "uninstall")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba did not find a login service to remove, because the file "+definition.filePath+" does not exist.")

	os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	os.WriteFile(definition.filePath, []byte("installed\n"), 0o644)
	r = d.run(t, "service", "uninstall")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba removed the login service with the file "+definition.filePath+". The recorder was not running.",
		"Run `deriba start` if you want to start the recorder without the login service.")
	_, err := os.Stat(definition.filePath)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the service file must not exist any longer: %v", err)
	}
}

func TestTheServiceUsesTheStablePathOfHomebrew(t *testing.T) {
	prefix := t.TempDir()
	version := filepath.Join(prefix, "Cellar", "deriba", "1.2.3")
	program := filepath.Join(version, "bin", "deriba")
	err := errors.Join(
		os.MkdirAll(filepath.Dir(program), 0o755), os.WriteFile(program, []byte("program"), 0o755), os.MkdirAll(filepath.Join(prefix, "opt"), 0o755),
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := stablePathOfHomebrew(program); got != program {
		t.Errorf("without the link, got %s", got)
	}
	err = os.Symlink(version, filepath.Join(prefix, "opt", "deriba"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stablePathOfHomebrew(program), filepath.Join(prefix, "opt", "deriba", "bin", "deriba"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
