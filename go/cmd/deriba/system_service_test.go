//go:build darwin

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// useTestMac redirects `deriba service install --system` to a temporary directory.
func useTestMac(t *testing.T) (place *systemPlace, helper *testHelper) {
	t.Helper()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	helper = useTestHelper(t)
	oldPlace := systemPlaceOfMac
	t.Cleanup(func() { systemPlaceOfMac = oldPlace })
	root := filepath.Dir(helper.socket)
	hasAccount := false
	place = &systemPlace{
		recorderFile: filepath.Join(root, "recorders", recorderLabel+".plist"),
		menuFile:     filepath.Join(root, "agents", menuLabel+".plist"),
		agentsFile:   filepath.Join(root, "agents", agentsLabel+".plist"),
		directory:    filepath.Join(root, "support"),
		helper:       helper.helperFiles,
		findAccount: func(name string) (account, error) {
			hasAccount = hasAccount || slices.ContainsFunc(helper.commands, func(command string) bool {
				return strings.HasPrefix(command, "sysadminctl -addUser "+name)
			})
			if !hasAccount {
				return account{}, user.UnknownUserError(name)
			}
			return account{userID: 498, groupID: 20}, nil
		},
		checkProgram:   func(string) error { return nil },
		personAtScreen: func() (int, bool) { return 501, true },
		changeOwner: func(file *os.File, _ account) error {
			helper.givenAway = append(helper.givenAway, file.Name())
			return nil
		},
	}
	err := os.MkdirAll(filepath.Dir(place.menuFile), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	systemPlaceOfMac = func() systemPlace { return *place }
	return place, helper
}

func TestTheRecorderForAllUsersIsInstalledAndRemoved(t *testing.T) {
	place, helper := useTestMac(t)
	home := t.TempDir()
	installed := runCLI(t, home, "service", "install", "--system")
	requireSuccess(t, installed)
	requireContains(t, installed.stdout, "Deriba now measures the connection for all users of this Mac")

	recorder := readFile(t, place.recorderFile)
	for _, want := range []string{
		"<string>org.deriba.recorder</string>", "<key>UserName</key>\n  <string>_deriba</string>",
		filepath.Join(place.directory, "state"), filepath.Join(place.directory, "config", "deriba", "config"),
	} {
		requireContains(t, recorder, want)
	}
	configuration := readFile(t, filepath.Join(place.directory, "config", "deriba", "config"))
	if strings.Contains(configuration, "\nto = notification") {
		t.Error("the recorder of all users sends notifications that nobody sees")
	}
	requireContains(t, readFile(t, place.agentsFile), "<string>agents</string>\n    <string>serve</string>", "/Library/Managed Preferences/org.deriba.plist")
	commands := strings.Join(helper.commands, "\n")
	for _, want := range []string{
		"sysadminctl -addUser _deriba -roleAccount -UID 499", "launchctl bootstrap system " + place.recorderFile,
		"launchctl bootstrap gui/501 " + place.agentsFile,
	} {
		requireContains(t, commands, want)
	}

	// An update must keep the configuration of the administrator and the account.
	changed := filepath.Join(place.directory, "config", "deriba", "config")
	err := os.WriteFile(changed, []byte("changed"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	helper.commands = nil
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	if readFile(t, changed) != "changed" || strings.Contains(strings.Join(helper.commands, "\n"), "-addUser") {
		t.Error("the second installation changed the configuration or the account")
	}

	requireSuccess(t, runCLI(t, home, "service", "uninstall", "--system"))
	requireContains(t, strings.Join(helper.commands, "\n"), "launchctl bootout gui/501/"+agentsLabel)
	for _, path := range []string{place.recorderFile, place.menuFile, place.agentsFile, place.directory, helper.launchFile} {
		_, err = os.Stat(path)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists", path)
		}
	}
	requireContains(t, strings.Join(helper.commands, "\n"), "sysadminctl -deleteUser _deriba -keepHome")
}

// The recorder does not have root permissions. An attacker who controls the recorder must not obtain them
// when an administrator runs the next command.
func TestTheRecorderCannotLeadRootToOtherFiles(t *testing.T) {
	place, helper := useTestMac(t)
	home, victim := t.TempDir(), t.TempDir()
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	inner := filepath.Join(place.directory, "config", "deriba")
	want := []string{
		inner, filepath.Join(place.directory, "data", "deriba"), filepath.Join(place.directory, "state", "deriba"), filepath.Join(inner, "config"),
	}
	if !slices.Equal(helper.givenAway, want) {
		t.Errorf("the recorder got %v, want %v", helper.givenAway, want)
	}

	helper.givenAway = nil
	err := errors.Join(os.Chmod(victim, 0o700), os.Rename(inner, inner+"-old"), os.Symlink(victim, inner))
	if err != nil {
		t.Fatal(err)
	}
	refused := runCLI(t, home, "service", "install", "--system")
	if refused.exitCode != exitFailure || len(helper.givenAway) > 0 {
		t.Errorf("the installation followed a link and gave %v away: %s", helper.givenAway, refused.stderr)
	}
	information, err := os.Stat(victim)
	if err != nil || information.Mode().Perm() != 0o700 {
		t.Errorf("the other directory changed: %v, %v", information, err)
	}
}

// The recorder can modify its log directory. Therefore, root must not open the log.
func TestRootDoesNotStartTheRecorderOfAllUsers(t *testing.T) {
	place, _ := useTestMac(t)
	victim := filepath.Join(t.TempDir(), "program-of-root")
	state := filepath.Join(place.directory, "state", "deriba")
	requireSuccess(t, runCLI(t, t.TempDir(), "service", "install", "--system"))
	log := filepath.Join(state, "deribad.log")
	err := errors.Join(
		os.WriteFile(victim, []byte("important"), 0o600), os.Symlink(victim, log+".1"),
		os.WriteFile(log, make([]byte, maximumDaemonLogBytes+1), 0o600),
	)
	if err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": filepath.Dir(state)}
	refused := runWithEnvironment(environment, "start")
	if refused.exitCode != exitFailure || !strings.Contains(refused.stderr, "sudo deriba service install --system") || readFile(t, victim) != "important" {
		t.Errorf("root wrote %q: %+v", readFile(t, victim)[:9], refused)
	}
	// The account of the recorder can start the recorder, but it must not follow the link either.
	isRoot = func() bool { return false }
	requireContains(t, runWithEnvironment(environment, "start").stderr, "Deriba could not move the full log of the recorder to a second file")
	if readFile(t, victim) != "important" {
		t.Error("the rotation of the log followed a link")
	}
}

func TestAnAdministratorDecidesForAllUsers(t *testing.T) {
	// Even if the shell of the administrator has a strict umask, the recorder must be able to read the rules.
	defer syscall.Umask(syscall.Umask(0o077))
	place, helper := useTestMac(t)
	systemPlace := systemPlaceOfMac
	server := startTestCompany(t)
	systemPlaceOfMac = systemPlace
	home := t.TempDir()
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	helper.givenAway = nil

	// The recorder becomes the owner of the token file before the file is renamed to its final name. The file
	// cannot be replaced in between.
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	inner := filepath.Join(place.directory, "config", "deriba")
	if len(helper.givenAway) != 2 || !strings.HasSuffix(helper.givenAway[0], ".unfinished") || !strings.Contains(helper.givenAway[1], "unfinished_file") {
		t.Errorf("the recorder got %v", helper.givenAway)
	}
	information, err := os.Stat(filepath.Join(inner, "company.json"))
	if err != nil || information.Mode().Perm() != 0o600 {
		t.Errorf("everybody can read the token: %v, %v", information, err)
	}

	desk := openTestDesk(t, home)
	desk.invocation.paths.RulesDirectory.Path = inner
	desk.rulesPath = filepath.Join(inner, "repairs.json")
	pause := assistant.Choice{Action: assistant.ActionPause, Until: "2099-01-01T08:00", Source: assistant.SourceWords}
	isRoot = func() bool { return false }
	refused, err := desk.cardOf(t.Context(), card.Input{}, pause)
	if err != nil || refused.Headline != onlyAdministrators {
		t.Errorf("a user hears %q, but the recorder does not follow this order (%v)", refused.Headline, err)
	}
	if tip := tipForShell(desk.invocation, "To end the pause, enter: continue"); tip != `To end the pause, run: sudo deriba ask "continue"` {
		t.Errorf("unexpected tip: %q", tip)
	}
	var printed bytes.Buffer
	desk.invocation.stdout = &printed
	printAnswer(desk.invocation, card.Card{Question: &card.Question{About: card.AboutHarmless, Text: "Do you agree?"}})
	requireContains(t, printed.String(), "Run `sudo deriba answer "+card.AboutHarmless+" yes` to agree or `sudo deriba answer "+card.AboutHarmless+" no` to refuse.")
	if exitCode := desk.answer(card.AboutHarmless, true); exitCode != exitFailure {
		t.Error("the answer of a user looks stored")
	}
	_, err = os.Stat(desk.rulesPath)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a user changed the rules of all users: %v", err)
	}
	isRoot = func() bool { return true }
	accepted, err := desk.cardOf(t.Context(), card.Input{}, pause)
	if err != nil || !strings.Contains(accepted.Headline, "does not make automatic repairs until") || !strings.Contains(readFile(t, desk.rulesPath), "4070") {
		t.Errorf("root hears %q (%v)", accepted.Headline, err)
	}
	for _, name := range []string{"", "config", "config/deriba", "config/deriba/repairs.json", "state", "state/deriba", "state/deriba/company-state.json"} {
		information, err := os.Stat(filepath.Join(place.directory, name))
		if err != nil || information.Mode().Perm()&0o044 != 0o044 {
			t.Errorf("the recorder cannot read %q: %v, %v", name, information, err)
		}
	}
}

func TestTheRecorderForAllUsersNeedsProgramsOfRoot(t *testing.T) {
	place, helper := useTestMac(t)
	place.checkProgram = checkProgramOfRoot
	result := runCLI(t, t.TempDir(), "service", "install", "--system")
	if result.exitCode != exitFailure {
		t.Fatal("the installation accepted a program that a user can replace")
	}
	requireContains(t, result.stderr, "users other than root can change ")
	if len(helper.commands) > 0 {
		t.Errorf("the refused installation ran %v", helper.commands)
	}
	err := checkProgramOfRoot("/usr/bin/true")
	if err != nil {
		t.Errorf("a program of macOS is not safe: %v", err)
	}
}

// The package runs `deriba service install --system` without options after each update.
func TestAnUpdateKeepsTheAddressOfTheMetrics(t *testing.T) {
	place, _ := useTestMac(t)
	home := t.TempDir()
	const argument = "<string>--metrics-address</string>\n    <string>127.0.0.1:9375</string>"
	requireSuccess(t, runCLI(t, home, "service", "install", "--system", "--metrics-address", "127.0.0.1:9375"))
	requireContains(t, readFile(t, place.recorderFile), argument)
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	requireContains(t, readFile(t, place.recorderFile), argument)
	requireSuccess(t, runCLI(t, home, "service", "install", "--system", "--metrics-address", ""))
	if content := readFile(t, place.recorderFile); strings.Contains(content, "metrics-address") {
		t.Errorf("an empty value does not remove the address: %s", content)
	}
}

// A user can have installed the login service before the recorder for all users.
func TestTheRecorderForAllUsersReplacesTheLoginService(t *testing.T) {
	place, helper := useTestMac(t)
	home := t.TempDir()
	loginService := filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
	err := errors.Join(os.MkdirAll(filepath.Dir(loginService), 0o755), os.WriteFile(loginService, []byte("<plist/>"), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, runCLI(t, home, "service", "install", "--system"))
	stop := slices.Index(helper.commands, "launchctl bootout gui/501/"+serviceLabel)
	start := slices.Index(helper.commands, "launchctl bootstrap system "+place.recorderFile)
	if stop < 0 || start < stop {
		t.Errorf("the recorder of the user was not stopped first: %q", helper.commands)
	}

	// The simulated user is still root, because this test owns the directory of the recorder (see ownsDirectory).
	environment := map[string]string{"HOME": home, "XDG_STATE_HOME": filepath.Join(place.directory, "state")}
	configuration := filepath.Join(place.directory, "config", "deriba", "config")
	started := runWithEnvironment(environment, "start", "--foreground", "--daemon-log", "--config", configuration)
	if started.exitCode != exitSuccess || !strings.Contains(started.stderr, serviceOfAllUsers) {
		t.Errorf("launchd starts the login service again and again: %+v", started)
	}
	if refused := runWithEnvironment(environment, "start"); refused.exitCode != exitFailure {
		t.Errorf("the user does not notice the refusal: %+v", refused)
	}
	requireContains(t, wordsOf(runWithEnvironment(environment, "doctor").stdout),
		"The recorder runs for all users of this Mac. Therefore, your login service in "+loginService+" no longer has an effect. "+
			"Run `deriba service uninstall` to remove this service.")

	oldCommand := runServiceCommand
	t.Cleanup(func() { runServiceCommand = oldCommand })
	// The installation for all users has already stopped the login service.
	runServiceCommand = func([]string) error { return errors.New("the service is not loaded") }
	removed := runWithEnvironment(environment, "service", "uninstall")
	requireSuccess(t, removed)
	want := "Deriba removed your login service with the file " + loginService + ". The recorder for all users of this Mac remains installed.\n"
	if removed.stdout != want {
		t.Errorf("got %q, want %q", removed.stdout, want)
	}
}

func TestAFreeRoleNumber(t *testing.T) {
	number, err := freeRoleNumber("_oahd  441\n_other 499\n_third   498\nada 501\n")
	if err != nil || number != 497 {
		t.Errorf("got %d (%v), want 497", number, err)
	}
	var all strings.Builder
	for used := firstRoleNumber; used <= lastRoleNumber; used++ {
		fmt.Fprintf(&all, "_x %d\n", used)
	}
	_, err = freeRoleNumber(all.String())
	if err == nil {
		t.Error("a Mac without a free number got one")
	}
}

func TestAUserCannotStartASecondRecorder(t *testing.T) {
	place, _ := useTestMac(t)
	requireSuccess(t, runCLI(t, t.TempDir(), "service", "install", "--system"))
	isRoot = func() bool { return false }
	environment := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": filepath.Join(place.directory, "state")}
	refused := runWithEnvironment(environment, "service", "install")
	if refused.exitCode != exitFailure || !strings.Contains(refused.stderr, serviceOfAllUsers) {
		t.Errorf("a second recorder was installed: %+v", refused)
	}
}
