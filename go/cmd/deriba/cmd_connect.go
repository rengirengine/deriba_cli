package main

// This file implements `deriba connect` and `deriba disconnect`, which add this computer to a company and
// remove it.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"deriba/internal/agents"
	"deriba/internal/company"
	"deriba/internal/repair"
)

const connectUsage = `usage: deriba connect LINK
       deriba connect [--json]

Connect this computer to the dashboard of your company with the LINK that you
received from an administrator. If the LINK is -, the command reads it from the
standard input. Without a LINK, the command prints to which company this
computer is connected. Use sudo if Deriba runs for all users of this Mac.

The people whom your company has invited to the dashboard can see the name, the
model and the macOS version of this computer, your name, the state of the
internet connection and the repairs. While the computer is in an office of the
company, they also see the packet loss and the round-trip times of each minute.
At home, they see only the days on which problems and repairs occurred, except
for repairs that your company started, and a current problem only if Deriba
offers a repair for it. Deriba never transmits the names of networks, and it
transmits the names of websites only if you mention them in a question.

If your company provides Claude or ChatGPT, Deriba sends your questions to
Anthropic or OpenAI through the server of the company. The questions contain the
times of the latest problems and repairs, including those at home. In an office,
Deriba also asks automatically when it detects a problem that it cannot repair.

The administrators and the help desk can start the repairs of Deriba on this
computer, but they cannot run other commands. The administrators can also send
tasks to Claude Code or Codex, but only after you or a configuration profile of
your company has given this permission (see ` + "`deriba help agents`" + `).

options:
  --json  print the current connection as JSON`

const disconnectUsage = `usage: deriba disconnect

End the connection between this computer and your company. Deriba then stops
sending data to the company and no longer follows its rules, but it continues to
measure and repair your internet connection. Use sudo if Deriba runs for all
users of this Mac.

If a configuration profile connected this Mac, only the administrators of your
company can disconnect it.`

type companyDocument struct {
	// Company is empty if the computer is not connected to a company.
	Company string `json:"company"`
	// LastContactUnixSeconds is null if the computer is not connected to a company.
	LastContactUnixSeconds *int64 `json:"last_contact_unix_seconds"`
}

// companyFiles contains the paths of the recorder's files about the company.
type companyFiles struct {
	membership string
	state      string
	// toRecorder changes the owner of a file to the account of the recorder. It is nil if the recorder runs as
	// the current user.
	toRecorder company.ToOwner
}

func ownFilesOfCompany(invocation *invocation) companyFiles {
	return companyFiles{membership: companyPath(invocation), state: companyStatePath(invocation)}
}

// filesOfCompany returns the files of the installed recorder, which runs either for all users or for the
// current user.
func filesOfCompany(invocation *invocation) (companyFiles, error) {
	files := ownFilesOfCompany(invocation)
	if runtime.GOOS != "darwin" {
		return files, nil
	}
	place := systemPlaceOfMac()
	_, err := os.Stat(place.recorderFile)
	isForAllUsers := err == nil
	switch {
	case isForAllUsers && !isRoot():
		return files, errors.New("this command requires administrator rights, because Deriba runs for all users of this Mac. Run it with sudo")
	case !isForAllUsers && isRoot():
		return files, errors.New("this command must not run with administrator rights, because Deriba runs only for your user account. Run it without sudo")
	case !isForAllUsers:
		return files, nil
	}
	owner, err := place.findAccount(recorderAccount)
	if err != nil {
		return files, err
	}
	files.membership = filepath.Join(place.directory, "config", "deriba", filepath.Base(files.membership))
	files.state = filepath.Join(place.directory, "state", "deriba", filepath.Base(files.state))
	files.toRecorder = func(file *os.File) error { return place.changeOwner(file, owner) }
	return files, nil
}

func runConnect(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("connect")
	outputJSON := flagSet.Bool("json", false, "")
	words, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(words) > 1 {
		problem = newUsageProblem("connect accepts only one LINK")
	}
	if problem == nil && len(words) == 1 && *outputJSON {
		problem = newUsageProblem("--json prints the current connection and cannot be combined with a LINK")
	}
	if problem != nil {
		return printUsageProblem(invocation, connectUsage, problem)
	}
	if len(words) == 0 {
		return printCompany(invocation, *outputJSON)
	}
	files, err := filesOfCompany(invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	link, err := argumentOrInput(invocation, words[0])
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	engine := newRepairEngine(invocation, "")
	earlier, earlierErr := company.ReadMembership(files.membership)
	earlierState := company.ReadState(files.state)
	membership, err := joinCompany(ctx, engine, files, link)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if earlierErr == nil && !isSameCompany(earlier, earlierState, membership) {
		sayGoodbye(company.NewClient(earlier.Server, earlier.Token, earlierState.Addresses), engine, []company.Result{})
	}
	disconnect, start := "deriba disconnect", "deriba start"
	if files.toRecorder != nil {
		disconnect, start = "sudo deriba disconnect", "sudo deriba service install --system"
	}
	fmt.Fprintf(invocation.stdout, "This computer is now connected to %s. Run `%s` if you want to end this connection.\n", membership.Company, disconnect)
	if !isRecorderRunning(invocation) {
		printWrapped(invocation, "The recorder, which measures your connection in the background and contacts the company, is not running. Start it with `"+start+"`.")
	}
	return exitSuccess
}

// isSameCompany returns true if only the link is new. The state contains the present name of the company, which
// can have changed since the computer joined.
func isSameCompany(earlier company.Membership, earlierState company.State, next company.Membership) bool {
	return earlier.Server == next.Server && earlierState.Company == next.Company
}

func joinCompany(ctx context.Context, engine *repair.Engine, files companyFiles, link string) (company.Membership, error) {
	server, code, err := company.ParseLink(link)
	if err != nil {
		return company.Membership{}, err
	}
	machine, err := machineOf(ctx, engine)
	if err != nil {
		return company.Membership{}, err
	}
	earlier, err := company.ReadMembership(files.membership)
	if err != nil || earlier.Server != server {
		// The token must not be sent to another server.
		earlier = company.Membership{}
	}
	membership, addresses, err := company.Join(ctx, server, code, earlier.Token, machine, describeComputer(ctx, engine))
	if err != nil {
		return company.Membership{}, err
	}
	membership.Link = company.DigestOfLink(link)
	before := company.ReadState(files.state)
	now := time.Now().Unix()
	state := company.State{
		Company: membership.Company, Addresses: addresses, LastContactUnixSeconds: now, JoinedUnixSeconds: now,
		// The server sends its rules in response to the first report. Until then, Deriba asks before each repair.
		Rules: repair.ServerRules{Level: repair.LevelAsk},
	}
	if isSameCompany(earlier, before, membership) {
		state.JoinedUnixSeconds = before.JoinedUnixSeconds
	}
	if before.RefusedLink != membership.Link {
		// The company of the refused link removed the computer, so its configuration profile must not add it again.
		state.RefusedLink = before.RefusedLink
	}
	if earlier.Salt != "" {
		// Names in the reports depend on the salt. With a new salt, the server would store earlier entries twice.
		membership.Salt = earlier.Salt
		state.RepairsUntilUnixSeconds, state.ProblemsUntilUnixSeconds = before.RepairsUntilUnixSeconds, before.ProblemsUntilUnixSeconds
	}
	state.Connection = membership.Connection()
	return membership, errors.Join(membership.Write(files.membership, files.toRecorder), state.Write(files.state, files.toRecorder))
}

// joinWithProfile uses the link in the configuration profile of the company. It returns company.ErrNoMember
// if there is no link or if the company of this link removed the computer.
func joinWithProfile(ctx context.Context, invocation *invocation, engine *repair.Engine) (company.Membership, error) {
	link := readProfile(ctx, engine).Link
	files := ownFilesOfCompany(invocation)
	if link == "" || company.ReadState(files.state).RefusedLink == company.DigestOfLink(link) {
		return company.Membership{}, company.ErrNoMember
	}
	membership, err := joinCompany(ctx, engine, files, link)
	if err != nil {
		return company.Membership{}, fmt.Errorf("Deriba could not use the link in the configuration profile of your company: %w", err)
	}
	return membership, nil
}

// readProfile returns the settings that the company enforces with a configuration profile. The tests replace
// it.
var readProfile = func(ctx context.Context, engine *repair.Engine) repair.CompanyRules {
	if runtime.GOOS != "darwin" {
		return repair.CompanyRules{Level: repair.LevelAlone}
	}
	return repair.ReadCompanyRules(ctx, engine.Runner)
}

// forgetCompany deletes the membership after the company removed the computer.
func forgetCompany(ctx context.Context, invocation *invocation, engine *repair.Engine) error {
	files := ownFilesOfCompany(invocation)
	err := removeFile(files.membership)
	link := readProfile(ctx, engine).Link
	if link == "" {
		return errors.Join(err, removeFile(files.state))
	}
	// The configuration profile still exists, but it must not add the computer again. The latest rules still
	// apply, but without the repairs that the company allowed to run automatically.
	rules := company.ReadState(files.state).Rules
	rules.Alone = nil
	return errors.Join(err, company.State{RefusedLink: company.DigestOfLink(link), Rules: rules}.Write(files.state, nil))
}

func removeFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func printCompany(invocation *invocation, outputJSON bool) int {
	state := company.ReadState(companyStatePath(invocation))
	if state.IsDamaged {
		return printFailure(invocation, "Deriba cannot determine the connection to your company, because the file %s is damaged. The recorder replaces this file after its next contact with the company",
			companyStatePath(invocation))
	}
	document := companyDocument{Company: state.Company}
	if state.Company != "" {
		document.LastContactUnixSeconds = &state.LastContactUnixSeconds
	}
	if outputJSON {
		return printJSON(invocation, document)
	}
	if state.Company == "" {
		fmt.Fprintln(invocation.stdout, "This computer is not connected to a company. If you received a link from an administrator, run `deriba connect LINK`.")
		return exitSuccess
	}
	fmt.Fprintf(invocation.stdout, "This computer is connected to %s and last contacted the server of the company at %s.\n", state.Company, localClock(state.LastContactUnixSeconds))
	return exitSuccess
}

func runDisconnect(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("disconnect"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, disconnectUsage, problem)
	}
	files, err := filesOfCompany(invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := repairContext()
	defer stop()
	engine := newRepairEngine(invocation, "")
	if readProfile(ctx, engine).Link != "" {
		return printFailure(invocation, "only the administrators of your company can disconnect this Mac, because a configuration profile connects it to the company")
	}
	state := company.ReadState(files.state)
	name := state.Company
	if state.IsDamaged {
		name = "your company"
	}
	if name == "" {
		return printFailure(invocation, "this computer is not connected to a company")
	}
	membership, membershipErr := company.ReadMembership(files.membership)
	err = errors.Join(removeFile(files.membership), removeFile(files.state))
	if _, hasAnswered := agents.ReadSettings(agentSettingsPath(invocation)); hasAnswered {
		err = errors.Join(err, removeFile(agentSettingsPath(invocation)), endAgents(invocation))
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if membershipErr == nil {
		// After this message, the server accepts the computer again immediately, because no other computer has
		// taken its place.
		sayGoodbye(company.NewClient(membership.Server, membership.Token, state.Addresses), engine, []company.Result{})
	}
	fmt.Fprintf(invocation.stdout, "This computer is no longer connected to %s, which does not receive any more data from Deriba.\n", name)
	return exitSuccess
}
