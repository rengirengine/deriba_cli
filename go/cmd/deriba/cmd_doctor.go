package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"deriba/internal/config"
	"deriba/internal/paths"
	"deriba/internal/textfmt"
)

const doctorUsage = `usage: deriba doctor [--config FILE] [--json]

Determine why Deriba does not measure your connection or does not deliver your
alerts. Deriba checks its files, your configuration, the network, the permission
to send pings, the delivery of the alerts and the recorder, the program that
measures your connection in the background.

Successful checks have the mark [ok]. The mark [!!] stands for a problem and is
usually followed by instructions to solve it. The mark [--] stands for something
that is missing or not running, which is not necessarily a problem. For example,
your network may not support IPv6, or you may have stopped the recorder. The
exit status is 1 if Deriba finds a problem.

options:
  --config FILE  check this configuration file
  --json         print the state of all checks (ok, absent or problem) as JSON`

// doctorStatus is the result of a check. The JSON document contains it as the state of the check.
type doctorStatus string

const (
	doctorOK      doctorStatus = "ok"      // the check passed
	doctorAbsent  doctorStatus = "absent"  // missing or not running, which may be acceptable
	doctorProblem doctorStatus = "problem" // must be fixed
)

func (status doctorStatus) mark() string {
	switch status {
	case doctorAbsent:
		return "--"
	case doctorProblem:
		return "!!"
	default:
		return "ok"
	}
}

// doctorItem is the result of one check. If the check found several problems, text has one line for each.
type doctorItem struct {
	status doctorStatus
	text   string
}

// doctorSection is a section of the report. The notes are printed below the items.
type doctorSection struct {
	kind  doctorSectionKind
	title string
	items []doctorItem
	notes []string
}

func (section doctorSection) hasProblem() bool {
	for _, item := range section.items {
		if item.status == doctorProblem {
			return true
		}
	}
	return false
}

type doctorOptions struct {
	configurationPath string
	outputJSON        bool
}

func runDoctor(invocation *invocation, arguments []string) int {
	options, problem := parseDoctorOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, doctorUsage, problem)
	}
	report := &doctorReport{invocation: invocation, outputJSON: options.outputJSON}
	report.add(checkPlatform(invocation))
	report.add(checkPaths(invocation, options.configurationPath))
	configurationSection, configuration := checkConfiguration(invocation, options.configurationPath)
	report.add(configurationSection)
	report.add(checkNetwork(invocation, configuration))
	report.add(checkICMPSockets(invocation, configuration))
	report.add(checkAlertDelivery(invocation, configuration))
	report.add(checkDaemon(invocation, options.configurationPath))
	if options.outputJSON {
		printStatus := printJSON(invocation, newDoctorDocument(report.sections))
		if printStatus != exitSuccess {
			return printStatus
		}
	}
	if slices.ContainsFunc(report.sections, doctorSection.hasProblem) {
		return exitFailure
	}
	return exitSuccess
}

// doctorReport collects the sections of the report. It prints each section immediately, because some checks
// take several seconds. The JSON document is printed after the last check.
type doctorReport struct {
	invocation *invocation
	outputJSON bool
	sections   []doctorSection
}

// add ignores a section without checks.
func (report *doctorReport) add(section doctorSection) {
	if len(section.items) == 0 {
		return
	}
	report.sections = append(report.sections, section)
	if !report.outputJSON {
		printDoctorSection(report.invocation, section)
	}
}

func parseDoctorOptions(invocation *invocation, arguments []string) (doctorOptions, *usageProblem) {
	flagSet := newFlagSet("doctor")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return doctorOptions{}, problem
	}
	options := doctorOptions{
		configurationPath: *configurationPath,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

// printDoctorSection aligns the additional lines of a check and the notes with the text of the checks.
func printDoctorSection(invocation *invocation, section doctorSection) {
	const indentation = "       "
	fmt.Fprintf(invocation.stdout, "\n%s\n", section.title)
	for _, item := range section.items {
		fmt.Fprintf(invocation.stdout, "  [%s] %s\n", item.status.mark(), strings.Join(doctorLines(item.text), "\n"+indentation))
	}
	for _, note := range section.notes {
		fmt.Fprintf(invocation.stdout, "%s%s\n", indentation, strings.Join(doctorLines(note), "\n"+indentation))
	}
}

// doctorLines completes the sentences of a text, which has one line for each problem, and wraps them.
func doctorLines(text string) []string {
	const width = 93
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, textfmt.Wrap(completeSentence(line), width)...)
	}
	return lines
}

// completeSentence capitalizes the first letter and adds a missing period at the end, because the messages of
// errors have neither.
func completeSentence(message string) string {
	firstLetter, length := utf8.DecodeRuneInString(message)
	sentence := string(unicode.ToUpper(firstLetter)) + message[length:]
	return strings.TrimSuffix(sentence, ".") + "."
}

// checkPlatform reports the system and the version of Deriba. In the App Sandbox, it also reports the
// container of the app.
func checkPlatform(invocation *invocation) doctorSection {
	platform := doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("This is version %s of Deriba, compiled with %s for %s on %s.", version, runtime.Version(), paths.SystemName(runtime.GOOS), runtime.GOARCH),
	}
	section := doctorSection{
		kind:  doctorSectionPlatform,
		title: "Platform",
		items: []doctorItem{platform},
	}
	container, isSandboxed := appSandboxContainer(invocation)
	if isSandboxed {
		section.items = append(section.items, doctorItem{status: doctorOK, text: "Deriba runs inside the App Sandbox of macOS with the container " + container + "."})
	}
	return section
}

// checkPaths checks the configuration file, the state directory and the length of the socket path.
func checkPaths(invocation *invocation, configurationPath string) doctorSection {
	configurationFile := invocation.paths.ConfigurationFile
	configurationAdvice := "create it with `deriba config init`"
	if configurationPath != configurationFile.Path {
		configurationFile = paths.Location{Path: configurationPath, ChosenBecause: "--config is given"}
		configurationAdvice = "create it with `deriba config init --config " + configurationPath + "`"
	}
	section := doctorSection{
		kind:  doctorSectionPaths,
		title: "Paths",
		items: []doctorItem{
			checkPath("configuration file", configurationFile, configurationAdvice),
			checkPath("state directory", invocation.paths.StateDirectory, "create it with `deriba start`"),
		},
	}
	err := paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		section.items = append(section.items, doctorItem{status: doctorProblem, text: fmt.Sprintf("The recorder cannot start, because %v.", err)})
	}
	return section
}

// checkPath checks whether the file or directory exists. Its text states why this path was chosen and, if
// nothing exists there, how to create it.
func checkPath(name string, location paths.Location, adviceWhenMissing string) doctorItem {
	_, err := os.Stat(location.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("The %s %s (%s) does not exist yet. You can %s.", name, location.Path, location.ChosenBecause, adviceWhenMissing),
		}
	}
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("Deriba cannot access the %s %s (%s): %v.", name, location.Path, location.ChosenBecause, err),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("Deriba uses the %s %s (%s).", name, location.Path, location.ChosenBecause),
	}
}

// checkConfiguration loads the configuration and returns nil in its place if this fails. The warnings of the
// configuration become the notes of the section.
func checkConfiguration(invocation *invocation, configurationPath string) (doctorSection, *config.Configuration) {
	section := doctorSection{
		kind:  doctorSectionConfiguration,
		title: "Configuration",
	}
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		section.items = append(section.items, doctorItem{status: doctorProblem, text: err.Error()})
		return section, nil
	}
	summary := fmt.Sprintf("The configuration file %s does not contain errors", configurationPath)
	if len(configuration.Warnings) > 0 {
		summary += fmt.Sprintf(", but Deriba found %s", textfmt.Count(len(configuration.Warnings), "warning"))
	}
	summary += fmt.Sprintf(". With this file, the recorder measures %s and stores the measurements in %s.",
		textfmt.Count(len(configuration.MeasuredTargets()), "target"), configuration.General.DataDirectory)
	section.items = append(section.items, doctorItem{status: doctorOK, text: summary})
	for _, warning := range configuration.Warnings {
		section.notes = append(section.notes, warning.WarningString())
	}
	if worksForAllUsers(invocation) && !isRoot() {
		// Only the account of the recorder can write to this directory.
		return section, configuration
	}
	err = checkWritableDirectory(configuration.General.DataDirectory)
	if err != nil {
		notWritable := doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("Deriba cannot write to the directory %s, in which the recorder stores the measurements: %v.", configuration.General.DataDirectory, err),
		}
		section.items = append(section.items, notWritable)
	}
	return section, configuration
}

// checkWritableDirectory creates the directory if it is missing, and then creates and removes a temporary
// file in it.
func checkWritableDirectory(directory string) error {
	err := os.MkdirAll(directory, 0o755)
	if err != nil {
		return err
	}
	testFile, err := os.CreateTemp(directory, ".write-check-*")
	if err != nil {
		return err
	}
	closeError := testFile.Close()
	removeError := os.Remove(testFile.Name())
	return errors.Join(closeError, removeError)
}

// checkAlertDelivery checks the programs that deliver the alerts. The section is empty if no alert has a
// recipient.
func checkAlertDelivery(invocation *invocation, configuration *config.Configuration) doctorSection {
	section := doctorSection{
		kind:  doctorSectionAlertDelivery,
		title: "Alert delivery",
	}
	if configuration == nil {
		return section
	}
	sendsMail := false
	runsPrograms := false
	for _, recipient := range configuration.AlertRecipients() {
		switch recipient.Kind {
		case config.RecipientDesktopNotification:
			section.items = append(section.items, checkDesktopNotifications(invocation))
		case config.RecipientEmail:
			sendsMail = true
		case config.RecipientProgram:
			runsPrograms = true
			section.items = append(section.items, checkAlertProgram(recipient.ProgramPath))
		}
	}
	if sendsMail {
		section.items = append(section.items, checkSendmail(configuration.General.SendmailProgram))
	}
	if len(section.items) > 0 {
		section.notes = append(section.notes, "Run `deriba alerts send-test` to send a test message to all recipients.")
	}
	if _, isSandboxed := appSandboxContainer(invocation); isSandboxed && runsPrograms {
		section.notes = append(section.notes, sandboxProgramNote)
	}
	return section
}

// checkDesktopNotifications checks the program that shows desktop notifications: the notifier app on macOS
// and notify-send on Linux.
func checkDesktopNotifications(invocation *invocation) doctorItem {
	if runtime.GOOS == "darwin" {
		return checkNotifier(invocation.paths.NotifierProgram)
	}
	notifySendPath, err := exec.LookPath("notify-send")
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text: "Deriba cannot display the alerts as notifications, because the program notify-send is not installed. " +
				"Install the package libnotify-bin on Debian or Ubuntu, or libnotify on other distributions.",
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "Deriba displays the alerts as notifications with the program " + notifySendPath + ".",
	}
}

// checkNotifier checks whether the notifier app is installed and whether macOS shows its notifications.
// Without the app, the daemon uses osascript.
func checkNotifier(notifierProgram paths.Location) doctorItem {
	_, err := os.Stat(notifierProgram.Path)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text: fmt.Sprintf("The notifier app of Deriba does not exist at %s (%s). Therefore, macOS displays the alerts as notifications of Script Editor. "+
				"Run `make install` in the folder of the source code to build the app, which requires the command line tools of Xcode.",
				notifierProgram.Path, notifierProgram.ChosenBecause),
		}
	}
	err = runNotifier(notifierProgram.Path, "--check", io.Discard)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text:   err.Error(),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "macOS displays the alerts as notifications, which the notifier app at " + notifierProgram.Path + " sends.",
	}
}

func checkAlertProgram(programPath string) doctorItem {
	err := config.CheckProgramCanRun(programPath)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("Deriba cannot run the alert program %s, because %v.", programPath, err),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "Deriba can run the alert program " + programPath + ".",
	}
}

// checkSendmail checks the program that sends alert mail. On macOS, /usr/sbin/sendmail passes the mail to
// Postfix, which keeps it in a local queue unless a relay host is configured.
func checkSendmail(sendmailProgram string) doctorItem {
	program := sendmailProgram
	if program == "" {
		program = config.DefaultSendmailProgram
	}
	err := config.CheckProgramCanRun(program)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text: fmt.Sprintf("Deriba cannot send the alerts by e-mail with the program %s, because %v. "+
				"Set sendmail in the section *** General *** of the configuration file to the full path of a program such as msmtp.", program, err),
		}
	}
	if runtime.GOOS == "darwin" && program == config.DefaultSendmailProgram {
		return doctorItem{
			status: doctorAbsent,
			text: "On macOS, /usr/sbin/sendmail keeps the e-mails with the alerts in a local queue unless a relay host is configured for Postfix. " +
				"If you want to send them through your e-mail provider, set sendmail in the section *** General *** of the configuration file " +
				"to the full path of a program such as msmtp.",
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "Deriba sends the alerts by e-mail with the program " + program + ".",
	}
}

func checkDaemon(invocation *invocation, configurationPath string) doctorSection {
	section := doctorSection{
		kind:  doctorSectionDaemon,
		title: "Recorder (deribad)",
		items: []doctorItem{
			checkDaemonInstalled(invocation.paths.DaemonProgram),
		},
	}
	section.items = append(section.items, checkDaemonRunning(invocation.paths.DaemonSocket.Path, configurationPath)...)
	if item, supported := checkServiceInstalled(invocation); supported {
		section.items = append(section.items, item)
	}
	return section
}

func checkDaemonInstalled(daemonProgram paths.Location) doctorItem {
	err := checkDaemonProgramExists(daemonProgram)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   err.Error(),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "The program of the recorder is installed at " + daemonProgram.Path + ".",
	}
}

// checkDaemonRunning checks whether the daemon responds and measures. It also checks whether the daemon has
// the same version as this program and uses the same configuration.
func checkDaemonRunning(socketPath string, configurationPath string) []doctorItem {
	status, err := newDaemonClient(socketPath).status()
	if errors.Is(err, fs.ErrPermission) {
		return []doctorItem{{status: doctorOK, text: "The recorder is running for all users of this Mac. Your account does not have permission to read its status."}}
	}
	var notRunning notRunningError
	if errors.As(err, &notRunning) {
		return []doctorItem{{status: doctorAbsent, text: err.Error()}}
	}
	if err != nil {
		return []doctorItem{{status: doctorProblem, text: err.Error()}}
	}
	text := fmt.Sprintf("The recorder is running (process %d). Other programs can access its API through the socket %s.", status.DaemonProcessID, socketPath)
	if status.MetricsAddress != nil && status.IsServingMetrics {
		text += " " + describeMetricsAddress(*status.MetricsAddress)
	}
	items := []doctorItem{{status: doctorOK, text: text}}
	if status.MetricsAddress != nil && !status.IsServingMetrics {
		items = append(items, doctorItem{
			status: doctorProblem,
			text:   metricsProblem(*status.MetricsAddress),
		})
	}
	if problem := describeWorkerProblem(status); problem != "" {
		items = append(items, doctorItem{status: doctorProblem, text: problem})
	}
	if mismatch := describeVersionMismatch(status); mismatch != "" {
		items = append(items, doctorItem{status: doctorProblem, text: mismatch})
	}
	if !isSameFile(status.ConfigurationPath, configurationPath) {
		items = append(items, doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("The recorder uses the configuration file %s, while this check examined the file %s.", status.ConfigurationPath, configurationPath),
		})
	}
	return items
}

// isSameFile returns true if both paths refer to the same file. The daemon reports an absolute path, whereas
// --config can contain a relative path or a symbolic link. If a file does not exist, the absolute paths are
// compared.
func isSameFile(firstPath string, secondPath string) bool {
	firstInformation, firstError := os.Stat(firstPath)
	secondInformation, secondError := os.Stat(secondPath)
	if firstError == nil && secondError == nil {
		return os.SameFile(firstInformation, secondInformation)
	}
	firstAbsolutePath, firstError := filepath.Abs(firstPath)
	secondAbsolutePath, secondError := filepath.Abs(secondPath)
	return firstError == nil && secondError == nil && firstAbsolutePath == secondAbsolutePath
}

// checkServiceInstalled checks whether the login service is installed. The second result is false in the App
// Sandbox, where this is unknown.
func checkServiceInstalled(invocation *invocation) (doctorItem, bool) {
	// In the App Sandbox, the app registers the login service. This program cannot read that registration.
	if _, isSandboxed := appSandboxContainer(invocation); isSandboxed {
		return doctorItem{}, false
	}
	definition, isInstalled := installedServiceDefinition(invocation)
	if worksForAllUsers(invocation) && isInstalled {
		return doctorItem{
			status: doctorProblem,
			text: fmt.Sprintf("The recorder runs for all users of this Mac. Therefore, your login service in %s no longer has an effect. "+
				"Run `deriba service uninstall` to remove this service.", definition.filePath),
		}, true
	}
	if worksForAllUsers(invocation) {
		return doctorItem{
			status: doctorOK,
			text:   fmt.Sprintf("With the file %s, launchd starts the recorder for all users of this Mac before anybody logs in.", paths.SystemLaunchFile),
		}, true
	}
	if !isInstalled {
		return doctorItem{
			status: doctorAbsent,
			text: fmt.Sprintf("The recorder does not start when you log in, because the login service of %s is not installed. "+
				"Run `deriba service install` to install the service.", definition.managerName),
		}, true
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("With the login service in %s, %s starts the recorder whenever you log in.", definition.filePath, definition.managerName),
	}, true
}
