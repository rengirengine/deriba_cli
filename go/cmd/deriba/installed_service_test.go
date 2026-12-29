package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeServiceManager replaces launchctl and systemctl in a test. The commands that load or start the service
// also start the fake daemon.
type fakeServiceManager struct {
	daemon   *fakeDaemon
	loaded   bool
	commands []string
	// checksUntilUnloaded is the number of checks after an unload command for which the service is still loaded.
	// If it is positive, the unload command fails, as `launchctl bootout` does while a daemon is stopping.
	checksUntilUnloaded int
	unloading           bool
}

func installFakeServiceManager(t *testing.T, d *fakeDaemon) *fakeServiceManager {
	manager := &fakeServiceManager{daemon: d}
	previousRunner := runServiceCommand
	runServiceCommand = func(command []string) error {
		line := strings.Join(command, " ")
		manager.commands = append(manager.commands, line)
		switch {
		case strings.Contains(line, " print ") || strings.Contains(line, " is-active "):
			if manager.unloading && manager.checksUntilUnloaded > 0 {
				manager.checksUntilUnloaded--
				return nil
			}
			if manager.unloading {
				manager.unloading = false
				manager.loaded = false
			}
			if !manager.loaded {
				return errors.New("the service is not loaded")
			}
		case strings.Contains(line, " bootstrap ") || strings.Contains(line, " enable --now ") ||
			strings.Contains(line, " kickstart ") || strings.Contains(line, " start "):
			manager.loaded = true
			d.listen(t)
		case strings.Contains(line, " bootout ") || strings.Contains(line, " disable --now "):
			if manager.checksUntilUnloaded > 0 {
				manager.unloading = true
				return errors.New(line + ": exit status 36: Boot-out failed: 36: Operation now in progress")
			}
			manager.loaded = false
		}
		return nil
	}
	t.Cleanup(func() { runServiceCommand = previousRunner })
	return manager
}

func TestStartAndStopUseTheInstalledService(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	home := d.environment["HOME"]
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	daemonProgram := filepath.Join(home, "deribad")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	d.environment["DERIBAD"] = daemonProgram
	manager := installFakeServiceManager(t, d)
	environment := func(name string) string { return d.environment[name] }
	installation := newServiceInstallation(&invocation{environment: environment}, "", "")
	definition := newServiceDefinition(installation, "", environment)
	os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	os.WriteFile(definition.filePath, []byte("installed\n"), 0o644)

	r := d.run(t, "start")
	requireSuccess(t, r)
	requireContains(t, r.stdout, definition.managerName+" started the recorder with the service file "+definition.filePath+".", "(process 4242)")
	if !manager.loaded {
		t.Fatalf("the service was not started: %q", manager.commands)
	}
	r = d.run(t, "stop")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba stopped the recorder.", definition.managerName+" starts the recorder again at the next login")

	// A daemon outside the service must be stopped before the service is installed.
	manager.loaded = false
	d.listen(t)
	r = d.run(t, "service", "install")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba stopped the recorder that was running without the login service",
		definition.managerName+" has started the recorder and will also start it whenever you log in or if it ends unexpectedly.")
	if !slices.Contains(d.requests, "POST /v1/stop") || !manager.loaded {
		t.Fatalf("requests %q, service commands %q", d.requests, manager.commands)
	}

	// With --config, `deriba start` must not use the service.
	manager.commands = nil
	d.run(t, "start", "--config", filepath.Join(home, ".config", "deriba", "config"))
	if slices.ContainsFunc(manager.commands, func(command string) bool { return strings.Contains(command, "start") }) {
		t.Fatalf("deriba start --config used the service: %q", manager.commands)
	}
}

// launchd keeps the service loaded after `deriba stop`. The user can then start a daemon outside the service.
// The installation must stop this daemon, because the service could not start its own daemon otherwise.
func TestServiceInstallStopsADaemonOutsideALoadedService(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	home := d.environment["HOME"]
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	d.environment["DERIBAD"] = writeFakeDaemonProgram(t, "exit 1\n")
	manager := installFakeServiceManager(t, d)
	manager.loaded = true
	d.listen(t)

	r := d.run(t, "service", "install")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba stopped the recorder that was running without the login service")
	if !slices.Contains(d.requests, "POST /v1/stop") || !manager.loaded {
		t.Fatalf("requests %q, service commands %q", d.requests, manager.commands)
	}
}

func TestServiceUninstallReportsADaemonThatContinuesToRun(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	manager := installFakeServiceManager(t, d)
	environment := func(name string) string { return d.environment[name] }
	definition := newServiceDefinition(newServiceInstallation(&invocation{environment: environment}, "", ""), "", environment)
	os.MkdirAll(filepath.Dir(definition.filePath), 0o755)

	os.WriteFile(definition.filePath, []byte("installed\n"), 0o644)
	manager.loaded = true
	d.listen(t)
	r := d.run(t, "service", "uninstall")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba removed the login service with the file "+definition.filePath+".",
		"The recorder is still running, because it was started without this service. Run `deriba stop` to stop the recorder.")
	if strings.Contains(r.stdout, "stopped the recorder") || slices.Contains(d.requests, "POST /v1/stop") {
		t.Fatalf("the recorder outside the service was stopped or reported as stopped:\n%s\nrequests %q", r.stdout, d.requests)
	}

	// If no daemon responds after the unload command, the service manager has stopped it.
	requireSuccess(t, d.run(t, "stop"))
	os.WriteFile(definition.filePath, []byte("installed\n"), 0o644)
	manager.loaded = true
	r = d.run(t, "service", "uninstall")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba stopped the recorder and removed the login service with the file "+definition.filePath+".",
		"Run `deriba start` if you want to start the recorder without the login service.")
}

// `launchctl bootout` fails with "Operation now in progress" while the daemon is stopping. Deriba must then
// wait until the service is unloaded.
func TestServiceUnloadWaitsForAServiceThatIsStillStopping(t *testing.T) {
	previousInterval := serviceUnloadPollInterval
	serviceUnloadPollInterval = time.Millisecond
	t.Cleanup(func() { serviceUnloadPollInterval = previousInterval })
	d := newFakeDaemon(t, fakeStatus)
	manager := installFakeServiceManager(t, d)
	definition := newLaunchdDefinition(serviceInstallation{homeDirectory: d.environment["HOME"], userID: 501}, "")

	manager.loaded = true
	manager.checksUntilUnloaded = 3
	err := unloadService(definition)
	if err != nil || manager.loaded {
		t.Fatalf("unloadService = %v with loaded = %v, want a service that was unloaded without an error\ncommands %q", err, manager.loaded, manager.commands)
	}

	// Any other error must be returned immediately if the service is still loaded.
	previousRunner := runServiceCommand
	runServiceCommand = func(command []string) error {
		if strings.Contains(strings.Join(command, " "), " bootout ") {
			return errors.New("launchctl bootout: exit status 1: not permitted")
		}
		return nil
	}
	err = unloadService(definition)
	runServiceCommand = previousRunner
	if err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("unloadService = %v, want the error of the unload command", err)
	}
}

// The daemon of the service reads the configuration that the service file names. Thus, `deriba start` must
// check this file, and the default file does not need to exist.
func TestStartChecksTheConfigurationOfTheInstalledService(t *testing.T) {
	d := newFakeDaemon(t, fakeStatus)
	home := d.environment["HOME"]
	d.environment["DERIBAD"] = writeFakeDaemonProgram(t, "exit 1\n")
	manager := installFakeServiceManager(t, d)
	environment := func(name string) string { return d.environment[name] }
	serviceConfigurationPath := filepath.Join(home, "R&D <lab>", "100% $HOME config")
	installation := newServiceInstallation(&invocation{environment: environment, executable: "/opt/my tools/bin/deriba"}, serviceConfigurationPath, "127.0.0.1:9375")
	definition := newServiceDefinition(installation, "", environment)
	os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	os.WriteFile(definition.filePath, []byte(definition.fileContent), 0o644)

	got, found := configurationPathOfService(definition)
	if !found || got != serviceConfigurationPath {
		t.Fatalf("configurationPathOfService = %q, %v, want %q\n%s", got, found, serviceConfigurationPath, definition.fileContent)
	}

	r := d.run(t, "start")
	if r.exitCode != exitFailure {
		t.Fatalf("deriba start succeeded although the configuration of the service does not exist:\n%s%s", r.stdout, r.stderr)
	}
	requireContains(t, r.stderr, "Deriba did not start the recorder, because the configuration file "+serviceConfigurationPath+" does not exist")

	os.MkdirAll(filepath.Dir(serviceConfigurationPath), 0o755)
	os.WriteFile(serviceConfigurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	r = d.run(t, "start")
	requireSuccess(t, r)
	requireContains(t, r.stdout, definition.managerName+" started the recorder with the service file "+definition.filePath+".", "(process 4242)")
	if !manager.loaded {
		t.Fatalf("the service was not started: %q", manager.commands)
	}
}

func TestConfigurationPathIsReadFromServiceFiles(t *testing.T) {
	directory := t.TempDir()
	cases := []struct {
		managerName string
		fileContent string
		wantPath    string
		wantFound   bool
	}{
		{"systemd", "[Service]\nExecStart=/usr/local/bin/deriba start --foreground\n", "", false},
		{"systemd", "[Service]\nExecStart=/usr/local/bin/deriba start --foreground --config /etc/deriba/config\n", "/etc/deriba/config", true},
		{"systemd", "[Service]\nExecStart=/usr/local/bin/deriba start --foreground --config=/etc/deriba/config\n", "/etc/deriba/config", true},
		{"systemd", "[Service]\nExecStart=\"/usr/bin/deriba\" \"start\" \"--config\" \"/home/me/a \\\"b\\\" \\\\ 100%% $$HOME\"\n", `/home/me/a "b" \ 100% $HOME`, true},
		{"launchd", "<plist><dict><key>ProgramArguments</key><array><string>/usr/local/bin/deriba</string><string>start</string></array></dict></plist>", "", false},
		{"launchd", "<plist><dict><array><string>deriba</string><string>--config</string><string>/Users/me/R&amp;D &lt;lab&gt;/config</string></array></dict></plist>", "/Users/me/R&D <lab>/config", true},
		{"launchd", "installed\n", "", false},
	}
	for index, testCase := range cases {
		filePath := filepath.Join(directory, fmt.Sprintf("service-%d", index))
		os.WriteFile(filePath, []byte(testCase.fileContent), 0o644)
		gotPath, gotFound := configurationPathOfService(serviceDefinition{managerName: testCase.managerName, filePath: filePath})
		if gotPath != testCase.wantPath || gotFound != testCase.wantFound {
			t.Errorf("%s file %q: got %q, %v, want %q, %v", testCase.managerName, testCase.fileContent, gotPath, gotFound, testCase.wantPath, testCase.wantFound)
		}
	}
	_, found := configurationPathOfService(serviceDefinition{managerName: "launchd", filePath: filepath.Join(directory, "missing")})
	if found {
		t.Errorf("a service file that does not exist has a configuration path")
	}
}
