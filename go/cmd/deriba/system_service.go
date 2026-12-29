package main

// This file contains `deriba service install --system`, which installs a recorder for all users of a Mac. It
// also runs while no user is logged in. The installation packages for companies execute this command.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"deriba/internal/paths"
	"deriba/internal/repair"
)

const (
	recorderLabel = "org.deriba.recorder"
	menuLabel     = "org.deriba.menu"
	// recorderAccount is the account of the recorder. It has no password and no special permissions.
	recorderAccount = repair.RecorderAccount
	// firstRoleNumber and lastRoleNumber limit the user IDs that macOS reserves for role accounts.
	firstRoleNumber = 450
	lastRoleNumber  = 499

	dscl        = "/usr/bin/dscl"
	sysadminctl = "/usr/sbin/sysadminctl"
)

type account struct {
	userID  int
	groupID int
}

// systemPlace contains the paths and functions of the installation for all users. Tests replace them.
type systemPlace struct {
	recorderFile string
	menuFile     string
	agentsFile   string
	directory    string
	helper       helperFiles
	// findAccount returns user.UnknownUserError if the account does not exist.
	findAccount func(name string) (account, error)
	// checkProgram returns an error if a user other than root can modify the program.
	checkProgram func(path string) error
	// personAtScreen returns the ID of the user who is logged in at the screen, or false.
	personAtScreen func() (int, bool)
	// changeOwner receives an open file instead of a path, because the path could be replaced with a link in the
	// meantime.
	changeOwner func(file *os.File, owner account) error
}

// systemPlaceOfMac is replaced in tests.
var systemPlaceOfMac = func() systemPlace {
	return systemPlace{
		recorderFile:   paths.SystemLaunchFile,
		menuFile:       "/Library/LaunchAgents/" + menuLabel + ".plist",
		agentsFile:     "/Library/LaunchAgents/" + agentsLabel + ".plist",
		directory:      paths.SystemDirectory,
		helper:         helperPlace(),
		findAccount:    findAccount,
		checkProgram:   checkProgramOfRoot,
		personAtScreen: personAtScreen,
		changeOwner:    func(file *os.File, owner account) error { return file.Chown(owner.userID, owner.groupID) },
	}
}

func findAccount(name string) (account, error) {
	found, err := user.Lookup(name)
	if err != nil {
		return account{}, err
	}
	userID, userErr := strconv.Atoi(found.Uid)
	groupID, groupErr := strconv.Atoi(found.Gid)
	return account{userID: userID, groupID: groupID}, errors.Join(userErr, groupErr)
}

// checkProgramOfRoot also checks all parent directories of the program, because the owner of a directory can
// replace its contents.
func checkProgramOfRoot(path string) error {
	for {
		information, err := os.Stat(path)
		if err != nil {
			return err
		}
		status, isSystem := information.Sys().(*syscall.Stat_t)
		if !isSystem || status.Uid != 0 || information.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("users other than root can change %s. Install the package of Deriba, whose programs in /opt/deriba belong to root", path)
		}
		if path == filepath.Dir(path) {
			return nil
		}
		path = filepath.Dir(path)
	}
}

func personAtScreen() (int, bool) {
	information, err := os.Stat("/dev/console")
	if err != nil {
		return 0, false
	}
	status, isSystem := information.Sys().(*syscall.Stat_t)
	if !isSystem || status.Uid == 0 {
		return 0, false
	}
	return int(status.Uid), true
}

// checkSystemService returns false if the command cannot run. In this case, it has printed the reason.
func checkSystemService(invocation *invocation, name string) (exitCode int, isPossible bool) {
	if runtime.GOOS != "darwin" {
		return printFailure(invocation, "the option --system is available only on macOS"), false
	}
	if !isRoot() {
		return printFailure(invocation, "this command requires administrator rights. Run `sudo deriba service %s --system`", name), false
	}
	return exitSuccess, true
}

func installForAllUsers(invocation *invocation, options serviceInstallOptions) int {
	exitCode, isPossible := checkSystemService(invocation, "install")
	if !isPossible {
		return exitCode
	}
	ctx, stop := repairContext()
	defer stop()
	place := systemPlaceOfMac()
	metricsAddress := options.metricsAddress
	if !options.hasMetricsAddress {
		// The package runs this command without options after each update.
		metricsAddress = place.installedMetricsAddress()
	}
	program, err := filepath.EvalSymlinks(invocation.executable)
	if err == nil {
		err = place.install(ctx, invocation, program, metricsAddress)
	}
	if err != nil {
		return printFailure(invocation, "Deriba could not install the recorder for all users: %v", err)
	}
	fmt.Fprintln(invocation.stdout, "Deriba now measures the connection for all users of this Mac, even before anybody logs in. Run `sudo deriba status` to see the first results.")
	return exitSuccess
}

func uninstallForAllUsers(invocation *invocation) int {
	exitCode, isPossible := checkSystemService(invocation, "uninstall")
	if !isPossible {
		return exitCode
	}
	ctx, stop := repairContext()
	defer stop()
	err := systemPlaceOfMac().uninstall(ctx, invocation)
	if err != nil {
		return printFailure(invocation, "Deriba could not remove the recorder for all users: %v", err)
	}
	fmt.Fprintln(invocation.stdout, "Deriba undid its temporary repairs and deleted the recorder for all users, the helper, their settings and all measurements.")
	return exitSuccess
}

// installedMetricsAddress returns the address of the present installation, or an empty string.
func (place systemPlace) installedMetricsAddress() string {
	content, err := os.ReadFile(place.recorderFile)
	if err != nil {
		return ""
	}
	address, _ := valueOfOption(launchdStrings(string(content)), "--metrics-address")
	return address
}

// install can be repeated after an update. It keeps the configuration and the measurements.
func (place systemPlace) install(ctx context.Context, invocation *invocation, program string, metricsAddress string) error {
	daemonProgram := invocation.paths.DaemonProgram.Path
	for _, path := range []string{program, daemonProgram} {
		err := place.checkProgram(path)
		if err != nil {
			return err
		}
	}
	owner, err := place.ensureAccount(ctx)
	if err != nil {
		return err
	}
	configurationPath, err := place.prepareDirectories(owner)
	if err != nil {
		return err
	}
	recorder := serviceInstallation{
		operatingSystem: "darwin", executable: program, configurationPath: configurationPath,
		metricsAddress: metricsAddress, label: recorderLabel, account: recorderAccount,
	}
	variables := paths.SystemEnvironment(place.directory)
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		recorder.environment = append(recorder.environment, environmentVariable{name: name, value: variables[name]})
	}
	recorder.environment = append(recorder.environment, environmentVariable{name: "DERIBAD", value: daemonProgram})
	err = place.helper.install(ctx, program)
	if err != nil {
		return err
	}
	// The recorder of the user at the screen would measure at the same time. Its service file remains, because
	// root must not delete files in a directory that a user can replace with a link. After the next login, the
	// service of the user ends immediately (see runStart).
	place.stopForUser(ctx, serviceLabel)
	place.helper.unload(ctx, "system/"+recorderLabel)
	err = place.helper.write(place.recorderFile, []byte(launchdPropertyList(recorder)), 0o644)
	if err != nil {
		return err
	}
	_, err = place.helper.run(ctx, launchctl, "bootstrap", "system", place.recorderFile)
	if err != nil {
		return fmt.Errorf("launchd did not start the recorder: %w", err)
	}
	err = place.installMenu(ctx, invocation, program)
	if err != nil {
		return err
	}
	// The program of this LaunchAgent exits immediately if the tasks are not allowed.
	return place.startForUsers(ctx, agentsLabel, place.agentsFile, agentsPropertyList(program, nil, repair.ProfileOfMac()))
}

// ensureAccount returns the account of the recorder and creates it if necessary.
func (place systemPlace) ensureAccount(ctx context.Context) (account, error) {
	owner, err := place.findAccount(recorderAccount)
	var unknown user.UnknownUserError
	if !errors.As(err, &unknown) {
		return owner, err
	}
	list, err := place.helper.run(ctx, dscl, ".", "-list", "/Users", "UniqueID")
	if err != nil {
		return account{}, fmt.Errorf("macOS did not list its user accounts: %w", err)
	}
	number, err := freeRoleNumber(list)
	if err != nil {
		return account{}, err
	}
	_, err = place.helper.run(ctx, sysadminctl, "-addUser", recorderAccount, "-roleAccount", "-UID", strconv.Itoa(number),
		"-fullName", "Deriba", "-shell", "/usr/bin/false", "-home", place.directory)
	if err != nil {
		return account{}, fmt.Errorf("macOS did not create the account %s for the recorder: %w", recorderAccount, err)
	}
	// sysadminctl also exits with status 0 after some errors.
	owner, err = place.findAccount(recorderAccount)
	if err != nil {
		return account{}, fmt.Errorf("macOS did not create the account %s for the recorder: %w", recorderAccount, err)
	}
	return owner, nil
}

// freeRoleNumber returns an unused user ID. The list is the output of `dscl . -list /Users UniqueID`.
func freeRoleNumber(list string) (int, error) {
	var used []string
	for line := range strings.Lines(list) {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			used = append(used, fields[len(fields)-1])
		}
	}
	for number := lastRoleNumber; number >= firstRoleNumber; number-- {
		if !slices.Contains(used, strconv.Itoa(number)) {
			return number, nil
		}
	}
	return 0, fmt.Errorf("the account of the recorder requires a user ID from %d to %d, but other accounts of this Mac use all of these IDs", firstRoleNumber, lastRoleNumber)
}

// prepareDirectories creates the directories of the recorder and its first configuration.
//
// Only the innermost directories belong to the recorder. All parent directories belong to root. Otherwise,
// the recorder could replace a directory with a link and cause this program, which runs as root, to modify
// other files.
func (place systemPlace) prepareDirectories(owner account) (configurationPath string, err error) {
	err = place.prepareDirectoryOfRoot(place.directory)
	if err != nil {
		return "", err
	}
	for _, name := range []string{"config", "data", "state"} {
		outer := filepath.Join(place.directory, name)
		err = place.prepareDirectoryOfRoot(outer)
		if err == nil {
			err = place.prepareDirectoryOfRecorder(filepath.Join(outer, "deriba"), owner)
		}
		if err != nil {
			return "", err
		}
	}
	configurationPath = filepath.Join(place.directory, "config", "deriba", "config")
	return configurationPath, place.writeFirstConfiguration(configurationPath, owner)
}

// readableDirectory permits all users of this Mac to read the measurements.
const readableDirectory = 0o755

func (place systemPlace) prepareDirectoryOfRoot(path string) error {
	err := place.helper.checkDirectory(path)
	if err != nil {
		return err
	}
	// The directory can have stricter permissions if the helper created it or if the shell of the administrator
	// has a strict umask.
	return os.Chmod(path, readableDirectory) //nolint:gosec // The recorder must be able to enter.
}

func (place systemPlace) prepareDirectoryOfRecorder(path string, owner account) error {
	err := os.Mkdir(path, readableDirectory) //nolint:gosec // As above.
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	directory, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("the path %s must be a directory that Deriba can open: %w", path, err)
	}
	return errors.Join(directory.Chmod(readableDirectory), place.changeOwner(directory, owner), directory.Close())
}

// writeFirstConfiguration does not overwrite an existing configuration.
func (place systemPlace) writeFirstConfiguration(path string, owner account) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // As above.
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Notifications are removed from the configuration, because this account does not have a screen session. The
	// menu of the user displays the problems.
	_, err = file.WriteString(strings.Replace(starterConfiguration, "\nto = notification\n", "\n", 1))
	return errors.Join(err, place.changeOwner(file, owner), file.Close())
}

// installMenu installs the menu for each user who logs in. On servers without a screen, it never starts.
func (place systemPlace) installMenu(ctx context.Context, invocation *invocation, program string) error {
	notifier := invocation.paths.NotifierProgram.Path
	_, err := os.Stat(notifier)
	if err != nil {
		return nil //nolint:nilerr // A build without the menu also works.
	}
	err = place.checkProgram(notifier)
	if err != nil {
		return err
	}
	content := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + menuLabel + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + escapeXML(notifier) + `</string>
    <string>--menu</string>
    <string>` + escapeXML(program) + `</string>
  </array>
  <key>LimitLoadToSessionType</key>
  <string>Aqua</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
`
	return place.startForUsers(ctx, menuLabel, place.menuFile, content)
}

// startForUsers installs a LaunchAgent for all users who log in and starts it immediately for the user at the
// screen.
func (place systemPlace) startForUsers(ctx context.Context, label string, path string, content string) error {
	place.stopForUser(ctx, label)
	err := place.helper.write(path, []byte(content), 0o644)
	if err != nil {
		return err
	}
	person, isThere := place.personAtScreen()
	if !isThere {
		return nil
	}
	_, err = place.helper.run(ctx, launchctl, "bootstrap", "gui/"+strconv.Itoa(person), path)
	if err != nil {
		return fmt.Errorf("launchd did not start the background program %s: %w", label, err)
	}
	return nil
}

func (place systemPlace) stopForUser(ctx context.Context, label string) {
	person, isThere := place.personAtScreen()
	if isThere {
		place.helper.unload(ctx, "gui/"+strconv.Itoa(person)+"/"+label)
	}
}

// uninstall undoes the repairs first and stops if this fails. Otherwise, temporary settings would remain on
// the Mac.
func (place systemPlace) uninstall(ctx context.Context, invocation *invocation) error {
	place.stopForUser(ctx, menuLabel)
	place.stopForUser(ctx, agentsLabel)
	place.helper.unload(ctx, "system/"+recorderLabel)
	if place.helper.isInstalled() {
		err := place.helper.uninstall(ctx, newRepairEngine(invocation, place.helper.directory))
		if err != nil {
			return err
		}
	}
	var problems []error
	for _, path := range []string{place.menuFile, place.agentsFile, place.recorderFile} {
		err := os.Remove(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
	}
	problems = append(problems, os.RemoveAll(place.directory))
	_, err := place.findAccount(recorderAccount)
	if err == nil {
		_, err = place.helper.run(ctx, sysadminctl, "-deleteUser", recorderAccount, "-keepHome")
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}
