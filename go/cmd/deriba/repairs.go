package main

// This file connects the commands to the packages repair and card.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/card"
	"deriba/internal/company"
	"deriba/internal/license"
	"deriba/internal/repair"
)

// repairDesk contains the data that the commands need to display and to repair a problem.
type repairDesk struct {
	invocation *invocation
	crew       *repair.Crew
	rules      repair.Rules
	rulesPath  string
	// isUnlicensed is true if the App Store app reports that the user has neither the trial nor the full version.
	// Only the app knows the purchases.
	isUnlicensed bool
}

// The tests replace newRepairEngine and helperSocket, so that they do not change the real computer.
var (
	newRepairEngine = func(invocation *invocation, directory string) *repair.Engine {
		permission := repair.PresentPermission()
		if _, isSandboxed := appSandboxContainer(invocation); isSandboxed {
			// The App Sandbox blocks changes of the network settings.
			permission = min(permission, repair.PermissionOfEveryone)
		}
		return repair.NewEngine(directory, permission)
	}
	helperSocket = repair.HelperSocket
)

// nameOfRules is the file with the user's settings for repairs.
const nameOfRules = "repairs.json"

// openRepairDesk reads the rules. If the file is damaged, the desk contains only the rules of the company,
// and the error contains the reason.
func openRepairDesk(ctx context.Context, invocation *invocation) (*repairDesk, error) {
	directory := filepath.Join(invocation.paths.OwnStateDirectory.Path, "repairs")
	engine := newRepairEngine(invocation, directory)
	path := filepath.Join(invocation.paths.RulesDirectory.Path, nameOfRules)
	rules, err := readRepairRules(ctx, invocation, engine, path)
	desk := &repairDesk{invocation: invocation, crew: repair.NewCrew(engine, helperSocket), rules: rules, rulesPath: path}
	return desk, err
}

// openDeskOfUser opens the desk for a command of the user. It also undoes interrupted repairs. If no recorder
// monitors the temporary repairs of this user, it starts a process that ends them. The recorder for all users
// does not process the repairs of this user.
func openDeskOfUser(ctx context.Context, invocation *invocation) (*repairDesk, error) {
	desk, err := openRepairDesk(ctx, invocation)
	tendErr := errors.Join(desk.crew.Own.TakeBackInterrupted(ctx, func(repair.Record) {}), desk.tendWithoutDaemon())
	if tendErr != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: %v\n", tendErr)
	}
	return desk, err
}

// readRepairRules combines the user's settings with those that the company enforces. After the trial, Deriba
// does not repair automatically, but it still offers the same repairs. The settings of the user remain in
// their file and apply again with a license.
func readRepairRules(ctx context.Context, invocation *invocation, engine *repair.Engine, path string) (repair.Rules, error) {
	limit := limitOfCompany(ctx, invocation, engine)
	if readLicense(invocation, limit.IsManaged).State == license.StateExpired {
		limit.Level = repair.LevelAsk
	}
	return repair.ReadRules(path, limit)
}

// limitOfCompany combines the settings in the configuration profile with the rules of the company's server.
func limitOfCompany(ctx context.Context, invocation *invocation, engine *repair.Engine) repair.CompanyRules {
	return company.ReadState(companyStatePath(invocation)).Limit(readProfile(ctx, engine))
}

// diagnosedTimeOfCard is the length of the time window that is diagnosed for the card.
const diagnosedTimeOfCard = 5 * time.Minute

// look reads the current state of the computer, the stored repairs and the diagnosis of the recorder.
func (desk *repairDesk) look(ctx context.Context) (card.Input, error) {
	_, isSandboxed := appSandboxContainer(desk.invocation)
	input := card.Input{
		Rules: desk.rules, Permission: desk.crew.Permission(),
		CanInstallHelper: runtime.GOOS == "darwin" && !isSandboxed,
		CanChangeRules:   desk.mayChangeRules(),
		Now:              time.Now(),
	}
	var recordsErr error
	var group sync.WaitGroup
	group.Go(func() { input.Situation = desk.crew.Look(ctx) })
	group.Go(func() { input.Records, recordsErr = desk.crew.Records() })
	group.Go(func() { input.Diagnosis = desk.recentDiagnosis() })
	group.Go(func() {
		input.RecorderIsOff = !isRecorderRunning(desk.invocation)
	})
	input.Recommendations = desk.readRecommendations(input.Now)
	group.Wait()
	return input, recordsErr
}

// isRecorderRunning requests the status of the recorder. Only the owner can use the socket of a recorder for
// all users, so a permission error also shows that it is running.
func isRecorderRunning(invocation *invocation) bool {
	_, err := newDaemonClient(invocation.paths.DaemonSocket.Path).withTimeout(statusTimeoutOfCard).status()
	return err == nil || errors.Is(err, fs.ErrPermission)
}

// statusTimeoutOfCard is short, because the user waits for the result.
const statusTimeoutOfCard = 2 * time.Second

// recentDiagnosis returns nil if the recorder does not have measurements, for example before its first start.
func (desk *repairDesk) recentDiagnosis() *analysis.DiagnoseDocument {
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return nil
	}
	now := time.Now()
	document, err := diagnose(desk.invocation, configuration, timeWindow{start: now.Add(-diagnosedTimeOfCard), end: now})
	if err != nil {
		return nil
	}
	return &document
}

// readRulesAgain loads changes that the user made in another window while this command was waiting. If the
// file is damaged, it keeps the previous rules and returns the reason.
func (desk *repairDesk) readRulesAgain(ctx context.Context) error {
	rules, err := readRepairRules(ctx, desk.invocation, desk.crew.Own, desk.rulesPath)
	if err == nil {
		desk.rules = rules
	}
	return err
}

// perform makes a repair that the user requested. If it succeeds, perform counts the approval in the rules.
func (desk *repairDesk) perform(ctx context.Context, id repair.ID, report func(repair.Record)) error {
	err := desk.readRulesAgain(ctx)
	if err != nil {
		// It is unknown whether the user prohibited this repair.
		return err
	}
	if !desk.rules.Offers(id) {
		return repair.ErrForbidden
	}
	record, err := desk.crew.Perform(ctx, id, repair.OriginAsked, report)
	tendErr := desk.tendWithoutDaemon()
	if err != nil || record.State != repair.StateDone {
		return errors.Join(err, tendErr)
	}
	if desk.mayChangeRules() {
		err = desk.rules.Update(desk.rulesPath, func(rules *repair.Rules) { rules.Agree(id) })
	}
	return errors.Join(err, tendErr)
}

// mayChangeRules returns false if the recorder runs for all users and this user is not root, because the
// recorder does not follow the settings of a single user.
func (desk *repairDesk) mayChangeRules() bool {
	return !rulesApplyToAllUsers(desk.invocation) || isRoot()
}

func rulesApplyToAllUsers(invocation *invocation) bool {
	return invocation.paths.RulesDirectory.Path != invocation.paths.OwnConfigurationDirectory.Path
}

const onlyAdministrators = "Deriba applies the rules for repairs to all users of this Mac. Only an administrator can change these rules, for example with `sudo deriba ask \"pause until Monday\"`"

// repairContext ends when the terminal closes or the user stops the command. The repair then restores the
// previous settings. SIGPIPE is ignored, so the repair continues if only the reader of its output has ended.
func repairContext() (context.Context, context.CancelFunc) {
	signal.Ignore(syscall.SIGPIPE)
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// describeRepairError explains the error and states what the user can do.
func describeRepairError(err error) string {
	switch {
	case errors.Is(err, repair.ErrNotNeeded):
		return "this repair does not match the current state of your internet connection. Run `deriba` to see whether Deriba offers another repair"
	case errors.Is(err, repair.ErrPermission):
		return "this repair requires the helper, a small background program with administrator rights. Install the helper with `sudo deriba helper install`"
	case errors.Is(err, repair.ErrBusy):
		return "Deriba has not finished another repair, which can take up to a minute. Run `deriba` afterwards to check the connection"
	case errors.Is(err, repair.ErrNothingToUndo):
		return "Deriba did not find a repair that it can undo. Run `deriba log` to list all repairs, then `deriba undo RECORD` to undo an older one"
	case errors.Is(err, repair.ErrForbidden):
		return "you or your company prohibited this repair. Run `deriba ask \"what did I allow?\"` to list the rules for repairs"
	case errors.Is(err, repair.ErrOfCompany):
		return "Deriba did not change the setting, because a VPN or your company manages it"
	}
	return err.Error()
}
