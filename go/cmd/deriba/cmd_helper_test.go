//go:build darwin

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/company"
	"deriba/internal/repair"
	"deriba/internal/system"
	"deriba/internal/system/fakemac"
)

// testHelper is a helper that is installed in a temporary directory without launchd.
type testHelper struct {
	helperFiles
	commands []string
	// refusal contains the errors to return for commands. The key is the beginning of the command.
	refusal map[string]error
	// unloading is the number of times that `launchctl print` still finds the service after bootout. Until then,
	// bootstrap fails, as with the real launchd.
	unloading int
	// givenAway contains the files whose owner was changed to the account of the recorder.
	givenAway []string
	stop      context.CancelFunc
	// rules returns the rules of the company. If it is nil, all repairs are allowed.
	rules func(ctx context.Context) repair.CompanyRules
}

// useTestHelper makes `deriba helper` install the helper into a temporary directory. A fake launchctl runs
// the actual service in this process.
func useTestHelper(t *testing.T) *testHelper {
	t.Helper()
	oldRoot, oldPlace, oldPause := isRoot, helperPlace, serviceUnloadPollInterval
	t.Cleanup(func() { isRoot, helperPlace, serviceUnloadPollInterval = oldRoot, oldPlace, oldPause })
	serviceUnloadPollInterval = 0
	directory, err := os.MkdirTemp("/tmp", "deriba")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	helper := &testHelper{refusal: map[string]error{}}
	helper.helperFiles = helperFiles{
		program:    filepath.Join(directory, "tools", helperLabel),
		launchFile: filepath.Join(directory, "recorders", helperLabel+".plist"),
		socket:     filepath.Join(directory, "s"),
		directory:  filepath.Join(directory, "support", "repairs"),
		log:        filepath.Join(directory, "log"),
		owner:      os.Getuid(),
		run: func(_ context.Context, program string, arguments ...string) (string, error) {
			command := strings.Join(append([]string{filepath.Base(program)}, arguments...), " ")
			helper.commands = append(helper.commands, command)
			for beginning, refusal := range helper.refusal {
				if strings.HasPrefix(command, beginning) {
					return "", refusal
				}
			}
			switch {
			case strings.HasPrefix(command, "launchctl bootstrap") && helper.unloading > 0:
				return "", errors.New("the old service is still loaded")
			case strings.HasPrefix(command, "launchctl bootstrap"):
				helper.start(t)
			case strings.HasPrefix(command, "launchctl bootout"):
				helper.unloading = 2
				if helper.stop != nil {
					helper.stop()
				}
			case strings.HasPrefix(command, "launchctl print") && helper.unloading == 0:
				return "", errors.New("not found")
			case strings.HasPrefix(command, "launchctl print"):
				helper.unloading--
			case strings.HasSuffix(command, " version"):
				return "deriba " + version + " (darwin/arm64, go1.27)\n", nil
			}
			return "", nil
		},
	}
	helperSocket = helper.socket
	isRoot = func() bool { return true }
	helperPlace = func() helperFiles { return helper.helperFiles }
	return helper
}

func (helper *testHelper) start(t *testing.T) {
	listener, err := repair.ListenAsHelper(helper.socket)
	if err != nil {
		t.Error(err)
		return
	}
	ctx, cancel := context.WithCancel(t.Context())
	hasEnded := make(chan struct{})
	helper.stop = func() {
		cancel()
		<-hasEnded
	}
	t.Cleanup(helper.stop)
	rules := helper.rules
	if rules == nil {
		rules = func(context.Context) repair.CompanyRules { return repair.CompanyRules{Level: repair.LevelAlone} }
	}
	engine := newRepairEngine(nil, helper.directory)
	// Allow the request to wait while the helper checks for interrupted repairs, as in production.
	engine.Patience = 15 * time.Second
	service := repair.Helper{
		Engine:       engine,
		CompanyRules: rules,
		MayAsk:       func(uint32) bool { return true }, PeerOf: repair.PeerOf, Log: t.Logf,
	}
	go func() {
		defer close(hasEnded)
		err := service.Serve(ctx, listener)
		if err != nil {
			t.Error(err)
		}
	}()
}

func TestTheHelperIsInstalledUsedAndRemoved(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true, StuckNames: true}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	helper := useTestHelper(t)
	home := t.TempDir()
	result := runCLI(t, home, "helper", "status")
	if result.exitCode != exitFailure || !strings.Contains(result.stdout, "sudo deriba helper install") {
		t.Fatalf("the status before the installation is %+v", result)
	}

	requireSuccess(t, runCLI(t, home, "helper", "install"))
	information, err := os.Stat(helper.program)
	if err != nil || information.Mode().Perm() != 0o755 {
		t.Fatalf("the program is %v, %v", information, err)
	}
	launchFile, err := os.ReadFile(helper.launchFile)
	if err != nil {
		t.Fatal(err)
	}
	requireContains(t, string(launchFile), "<string>"+helper.program+"</string>", "<string>run</string>", "<key>KeepAlive</key>")
	isVerified := slices.ContainsFunc(helper.commands, func(command string) bool { return strings.HasPrefix(command, "codesign --verify") })
	if !isVerified {
		t.Errorf("the commands %q do not check the program", helper.commands)
	}
	result = runCLI(t, home, "helper", "status")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "The helper is running.")

	// `deriba fix` now runs without root, so it must use the helper to change the DNS servers.
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	helperSocket = helper.socket
	mac.Set(func(mac *fakemac.Mac) { mac.StuckNames = false })
	requireSuccess(t, runCLI(t, home, "fix"))
	if !slices.Equal(mac.TypedNameServers, []string{"1.1.1.1", "9.9.9.9"}) {
		t.Fatalf("the servers after the repair are %v", mac.TypedNameServers)
	}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "helper", "uninstall"))
	if len(mac.TypedNameServers) != 0 {
		t.Errorf("the uninstallation left the servers %v", mac.TypedNameServers)
	}
	for _, path := range []string{helper.program, helper.launchFile, helper.socket, helper.directory} {
		_, err = os.Lstat(path)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the uninstallation left %s: %v", path, err)
		}
	}
	result = runCLI(t, home, "helper", "uninstall")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "not installed")
}

// Users can connect to the socket of the helper directly, so the helper must check the rules of the company
// and the administrator itself.
func TestTheHelperFollowsAllRulesItself(t *testing.T) {
	forbid := func(rules *repair.Rules) { rules.Forbid(repair.ChangeNameServer) }
	tests := []struct {
		name    string
		prepare func(helper *testHelper, rulesPath string) error
		isRight bool
	}{
		{"no rules", func(*testHelper, string) error { return nil }, true},
		{"the level of the company", func(helper *testHelper, _ string) error {
			return company.State{Company: "Example", Rules: repair.ServerRules{Level: repair.LevelAdvise}}.Write(helper.companyState(), nil)
		}, false},
		{"the administrator", func(_ *testHelper, rulesPath string) error { return (&repair.Rules{}).Update(rulesPath, forbid) }, false},
		{"damaged rules", func(_ *testHelper, rulesPath string) error {
			return errors.Join(os.MkdirAll(filepath.Dir(rulesPath), 0o755), os.WriteFile(rulesPath, []byte("{"), 0o600))
		}, false},
		{"a pipe instead of the rules", func(_ *testHelper, rulesPath string) error {
			return errors.Join(os.MkdirAll(filepath.Dir(rulesPath), 0o755), syscall.Mkfifo(rulesPath, 0o600))
		}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mac := &fakemac.Mac{BrokenNameServer: true}
			useFakeMac(t, mac, repair.PermissionOfRoot)
			helper := useTestHelper(t)
			err := test.prepare(helper, filepath.Join(filepath.Dir(helper.directory), "config", "deriba", nameOfRules))
			if err != nil {
				t.Fatal(err)
			}
			helper.rules = func(ctx context.Context) repair.CompanyRules { return helper.limits(ctx, system.Commands{}) }
			helper.start(t)
			crew := repair.NewCrew(repair.NewEngine(t.TempDir(), repair.PermissionOfEveryone), helper.socket)
			_, err = crew.Perform(t.Context(), repair.ChangeNameServer, repair.OriginAsked, func(repair.Record) {})
			if test.isRight != (err == nil) || !test.isRight && (!errors.Is(err, repair.ErrForbidden) || len(mac.ChangeCommands()) > 0) {
				t.Errorf("the helper did %q (%v)", mac.ChangeCommands(), err)
			}
		})
	}
}

func TestTheInstallationOfTheHelperRefuses(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	tests := []struct {
		name    string
		prepare func(helper *testHelper)
		message string
	}{
		{"a user without rights", func(*testHelper) { isRoot = func() bool { return false } }, "sudo deriba helper install"},
		{"a damaged program", func(helper *testHelper) { helper.refusal["codesign"] = errors.New("invalid signature") }, "the program is damaged"},
		{"a directory of other users", func(helper *testHelper) {
			directory := filepath.Dir(helper.program)
			err := errors.Join(os.MkdirAll(directory, 0o755), os.Chmod(directory, 0o777))
			if err != nil {
				t.Fatal(err)
			}
		}, "other users can change"},
		{"a link instead of the directory", func(helper *testHelper) {
			err := os.Symlink(t.TempDir(), filepath.Dir(helper.program))
			if err != nil {
				t.Fatal(err)
			}
		}, "other users can change"},
		{"launchd refuses", func(helper *testHelper) { helper.refusal["launchctl bootstrap"] = errors.New("denied") }, "macOS could not start the helper: denied"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			helper := useTestHelper(t)
			test.prepare(helper)
			result := runCLI(t, t.TempDir(), "helper", "install")
			if result.exitCode != exitFailure || !strings.Contains(result.stderr, test.message) {
				t.Errorf("got %+v, want %q", result, test.message)
			}
		})
	}
}

// The installation must not follow a symbolic link at the path of the temporary file, because it would
// overwrite another file as root.
func TestTheHelperDoesNotWriteThroughALink(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	helper := useTestHelper(t)
	victim := filepath.Join(t.TempDir(), "victim")
	err := errors.Join(
		os.WriteFile(victim, []byte("important"), 0o600),
		os.MkdirAll(filepath.Dir(helper.program), 0o755),
		os.Symlink(victim, helper.program+".new"),
	)
	if err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, runCLI(t, t.TempDir(), "helper", "install"))
	content, err := os.ReadFile(victim)
	if err != nil || string(content) != "important" {
		t.Errorf("the other file contains %d bytes, %v", len(content), err)
	}
}
