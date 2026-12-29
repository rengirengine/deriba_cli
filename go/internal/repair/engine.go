package repair

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"deriba/internal/system"
)

// Engine runs the repairs. Several processes can use the same Directory, in which a lock file prevents
// parallel repairs.
type Engine struct {
	Runner     system.Runner
	Checker    system.Checker
	Directory  string
	Permission Permission
	Now        func() time.Time
	Pause      func(ctx context.Context, duration time.Duration) error
	// Patience is the maximum wait for the lock of another process. Tend usually holds the lock only briefly.
	Patience time.Duration
}

func NewEngine(directory string, permission Permission) *Engine {
	return &Engine{
		Runner:     system.Commands{},
		Checker:    system.NewChecks(),
		Directory:  directory,
		Permission: permission,
		Now:        time.Now,
		Pause:      pause,
		Patience:   15 * time.Second,
	}
}

func (engine *Engine) lock(ctx context.Context) (release func(), err error) {
	deadline := time.Now().Add(engine.Patience)
	for {
		release, err = engine.store().lock()
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			return release, err
		}
		if pause(ctx, timeBetweenLocks) != nil {
			return nil, err
		}
	}
}

const timeBetweenLocks = 50 * time.Millisecond

func pause(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

const (
	// checkingTime is the time limit within which the problem must disappear after a repair. Otherwise, the
	// previous settings are restored.
	checkingTime = 60 * time.Second
	// timeBetweenChecks also separates the two consecutive checks that must succeed.
	timeBetweenChecks = 2 * time.Second
	// undoTime is the time limit for restoring the settings after an interruption.
	undoTime = 30 * time.Second
	// mostFailedUndos is the number of attempts to restore the previous settings. Tend runs every 10 seconds, so
	// the attempts take about two minutes.
	mostFailedUndos = 12
	// timeBetweenUndos is the pause between two attempts in TakeBackAll.
	timeBetweenUndos = 2 * time.Second
	// detourTime is the time after which Deriba tests the previous settings of a temporary repair without
	// oldWayWorks.
	detourTime = time.Hour
)

// ErrNotNeeded is returned if the repair does not match the current state, for example because the connection
// works again.
var ErrNotNeeded = errors.New("this repair does not match the current state of the internet connection")

// ErrPermission is returned if the repair requires an administrator or the helper.
var ErrPermission = errors.New("this repair requires an administrator or the helper of Deriba")

var ErrUnknown = errors.New("Deriba does not have a repair with this name")

// Look reads the state of the computer without changing it.
func (engine *Engine) Look(ctx context.Context) Situation {
	settings := system.ReadSettings(ctx, engine.Runner)
	situation := Situation{Settings: settings, Reachability: engine.Checker.Check(ctx, settings)}
	for _, repair := range Fitting(situation, PermissionOfRoot) {
		_, err := repair.save(ctx, engine.Runner, situation)
		if err != nil {
			situation.Impossible = append(situation.Impossible, repair.ID)
		}
	}
	return situation
}

// Records returns the latest repair first.
func (engine *Engine) Records() ([]Record, error) {
	return engine.store().read()
}

func (engine *Engine) store() store { return store{directory: engine.Directory} }

// Perform changes the settings and checks whether the problem is gone. If the problem persists or the context
// is canceled, it restores the previous settings. It calls report after each change of the record.
func (engine *Engine) Perform(ctx context.Context, id ID, origin Origin, report func(Record)) (Record, error) {
	repair, isKnown := Find(id)
	if !isKnown {
		return Record{}, fmt.Errorf("%w: %q", ErrUnknown, id)
	}
	if repair.Needs > engine.Permission {
		return Record{}, ErrPermission
	}
	release, err := engine.lock(ctx)
	if err != nil {
		return Record{}, err
	}
	defer release()
	situation := engine.Look(ctx)
	if !repair.fits(situation) {
		return Record{}, ErrNotNeeded
	}
	saved, err := repair.save(ctx, engine.Runner, situation)
	if err != nil {
		return Record{}, err
	}
	record := Record{
		ID: newRecordID(engine.Now(), id), Repair: id, State: StateWorking, Origin: origin,
		Saved: saved, StartedUnixSeconds: engine.Now().Unix(),
	}
	// Write the record before the change. Otherwise, the previous settings would be lost after a crash.
	err = engine.store().write(record)
	if err != nil {
		return Record{}, fmt.Errorf("Deriba did not start the repair, because it could not save the current settings: %w", err)
	}
	report(record)
	return engine.changeAndCheck(ctx, repair, record, situation.Settings, report)
}

func (engine *Engine) changeAndCheck(ctx context.Context, repair Repair, record Record, before system.Settings, report func(Record)) (Record, error) {
	err := repair.change(ctx, hands{runner: engine.Runner, pause: engine.Pause}, record.Saved)
	switch {
	case ctx.Err() != nil:
		return engine.takeBack(ctx, repair, record, StateUndone, ReasonInterrupted, report)
	case err != nil:
		record.Problem = oneLine(err)
		if reflect.DeepEqual(before, system.ReadSettings(ctx, engine.Runner)) {
			// macOS refused the first command and would also refuse the undo.
			return engine.finish(record, StateNotDone, ReasonFailed, report)
		}
		return engine.takeBack(ctx, repair, record, StateNotDone, ReasonFailed, report)
	case repair.EndsAtOnce || engine.waitForHelp(ctx, repair):
		return engine.finish(record, StateDone, "", report)
	case ctx.Err() != nil:
		return engine.takeBack(ctx, repair, record, StateUndone, ReasonInterrupted, report)
	case repair.staysAnyway != nil && repair.staysAnyway(engine.Look(ctx)):
		return engine.finish(record, StateDone, ReasonStays, report)
	}
	return engine.takeBack(ctx, repair, record, StateNotDone, ReasonDidNotHelp, report)
}

// waitForHelp returns true after two consecutive checks without the problem.
func (engine *Engine) waitForHelp(ctx context.Context, repair Repair) bool {
	deadline := engine.Now().Add(checkingTime)
	successes := 0
	for engine.Now().Before(deadline) && ctx.Err() == nil {
		if repair.helped(engine.Look(ctx)) {
			successes++
		} else {
			successes = 0
		}
		if successes == 2 {
			return true
		}
		if engine.Pause(ctx, timeBetweenChecks) != nil {
			return false
		}
	}
	return false
}

// takeBack restores the previous settings. It ignores the cancellation of ctx, because an interrupted repair
// must also be undone.
func (engine *Engine) takeBack(ctx context.Context, repair Repair, record Record, state State, reason Reason, report func(Record)) (Record, error) {
	if repair.undo != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTime)
		defer cancel()
		err := repair.undo(ctx, engine.Runner, record.Saved)
		if err != nil {
			return engine.undoLater(record, reason, err, report)
		}
	}
	return engine.finish(record, state, reason, report)
}

// takeBackLater undoes a repair whose process has exited or whose previous undo failed. In the second case,
// record.Reason contains the original reason.
func (engine *Engine) takeBackLater(ctx context.Context, repair Repair, record Record, report func(Record)) (Record, error) {
	switch record.Reason {
	case ReasonDidNotHelp, ReasonFailed:
		return engine.takeBack(ctx, repair, record, StateNotDone, record.Reason, report)
	case "":
	default:
		return engine.takeBack(ctx, repair, record, StateUndone, record.Reason, report)
	}
	if repair.staysAnyway != nil {
		situation := engine.Look(ctx)
		if repair.staysAnyway(situation) {
			return engine.finishInterrupted(record, repair.helped(situation), report)
		}
	}
	return engine.takeBack(ctx, repair, record, StateUndone, ReasonInterrupted, report)
}

// finishInterrupted keeps the change of a process that has exited. The user may be using the connection now,
// so an undo would interrupt it. The recorded end is at most checkingTime after the start.
func (engine *Engine) finishInterrupted(record Record, hasHelped bool, report func(Record)) (Record, error) {
	reason := ReasonStays
	if hasHelped {
		reason = ReasonInterrupted
	}
	ended := min(engine.Now().Unix(), record.StartedUnixSeconds+int64(checkingTime.Seconds()))
	return engine.finishAt(ended, record, StateDone, reason, report)
}

// undoLater keeps the record in the state "working" after a failed undo, so that Tend tries again. After
// mostFailedUndos attempts, it gives up, because the VPN or the network service may no longer exist. LeftToDo
// then tells the user what to do, and new repairs are possible again.
func (engine *Engine) undoLater(record Record, reason Reason, problem error, report func(Record)) (Record, error) {
	record.Problem = oneLine(problem)
	record.FailedUndos++
	if record.FailedUndos >= mostFailedUndos {
		record, err := engine.finish(record, StateUndone, ReasonNotRestored, report)
		return record, errors.Join(fmt.Errorf("Deriba could not restore the previous setting in %d attempts: %w", mostFailedUndos, problem), err)
	}
	record.State, record.Reason = StateWorking, reason
	err := engine.store().write(record)
	return record, errors.Join(fmt.Errorf("Deriba could not restore the previous setting and will try again: %w", problem), err)
}

func (engine *Engine) finish(record Record, state State, reason Reason, report func(Record)) (Record, error) {
	return engine.finishAt(engine.Now().Unix(), record, state, reason, report)
}

func (engine *Engine) finishAt(endedUnixSeconds int64, record Record, state State, reason Reason, report func(Record)) (Record, error) {
	record.State, record.Reason, record.EndedUnixSeconds = state, reason, endedUnixSeconds
	if record.IsDetour() {
		record.TriesOldWayUnixSeconds = engine.Now().Add(detourTime).Unix()
	}
	err := engine.store().write(record)
	if err != nil {
		return record, fmt.Errorf("Deriba could not store the result of the repair: %w", err)
	}
	engine.store().removeOld()
	report(record)
	return record, nil
}

var ErrNothingToUndo = errors.New("Deriba did not find a repair that it can undo")

// Undo undoes the repair with this record ID. If the ID is empty, it undoes the repair that Undoable returns.
func (engine *Engine) Undo(ctx context.Context, recordID string, report func(Record)) (Record, error) {
	release, err := engine.lock(ctx)
	if err != nil {
		return Record{}, err
	}
	defer release()
	records, err := engine.Records()
	if err != nil {
		return Record{}, err
	}
	record, isFound := Undoable(records)
	if recordID != "" {
		index := slices.IndexFunc(records, func(record Record) bool {
			return record.ID == recordID && (record.CanBeUndone() || record.waitsForItsUndo())
		})
		isFound = index >= 0
		if isFound {
			record = records[index]
		}
	}
	if !isFound {
		return Record{}, ErrNothingToUndo
	}
	repair, _ := Find(record.Repair)
	if repair.Needs > engine.Permission {
		return Record{}, ErrPermission
	}
	// If this process exits early or macOS refuses the undo, Tend finds this record and continues the undo with
	// the right reason.
	record.State, record.Reason = StateWorking, ReasonAsked
	err = engine.store().write(record)
	if err != nil {
		return Record{}, err
	}
	report(record)
	return engine.takeBack(ctx, repair, record, StateUndone, ReasonAsked, report)
}

// HasOpenRepairs returns true if Tend has to undo a repair now or later.
func (engine *Engine) HasOpenRepairs() (bool, error) {
	records, err := engine.Records()
	return slices.ContainsFunc(records, func(record Record) bool {
		return record.State == StateWorking || record.IsDetour()
	}), err
}

// Tend undoes interrupted repairs and temporary repairs that are no longer necessary. The recorder and the
// helper call it every few seconds. It returns nil without any action while another repair is running.
func (engine *Engine) Tend(ctx context.Context, report func(Record)) error {
	return engine.tend(ctx, func(Record) bool { return true }, report)
}

// TakeBackInterrupted undoes only the repairs whose process has exited. Each command of the user can call it
// first, because it is fast and the recorder may not be running.
func (engine *Engine) TakeBackInterrupted(ctx context.Context, report func(Record)) error {
	isWorking := func(record Record) bool { return record.State == StateWorking }
	records, err := engine.Records()
	if err != nil || !slices.ContainsFunc(records, isWorking) {
		return err
	}
	return engine.tend(ctx, isWorking, report)
}

// LockTending returns ErrBusy if another process already monitors the temporary repairs. The lock is held
// until release is called or the process exits.
func (engine *Engine) LockTending() (release func(), err error) {
	return engine.store().lockFile("tending")
}

func (engine *Engine) tend(ctx context.Context, isChosen func(Record) bool, report func(Record)) error {
	release, err := engine.store().lock()
	if errors.Is(err, ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	records, err := engine.Records()
	if err != nil {
		return err
	}
	var problems []error
	for _, record := range records {
		repair, isKnown := Find(record.Repair)
		if !isKnown || !isChosen(record) {
			continue
		}
		var err error
		switch {
		case record.State == StateWorking:
			// This process holds the lock, so the process of this repair has exited.
			_, err = engine.takeBackLater(ctx, repair, record, report)
		case record.IsDetour():
			err = engine.tendDetour(ctx, repair, record, report)
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// TakeBackAll undoes all temporary and interrupted repairs. It is called before the helper is removed.
func (engine *Engine) TakeBackAll(ctx context.Context, report func(Record)) error {
	release, err := engine.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	records, err := engine.Records()
	if err != nil {
		return err
	}
	var problems []error
	for _, record := range records {
		repair, isKnown := Find(record.Repair)
		if !isKnown || record.State != StateWorking && !record.IsDetour() {
			continue
		}
		for {
			record, err = engine.takeBack(ctx, repair, record, StateUndone, ReasonAsked, report)
			if err == nil || record.State != StateWorking || engine.Pause(ctx, timeBetweenUndos) != nil {
				break
			}
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// tendDetour undoes a temporary repair if the computer has joined another network or if the previous settings
// work again.
func (engine *Engine) tendDetour(ctx context.Context, repair Repair, record Record, report func(Record)) error {
	settings := system.ReadSettings(ctx, engine.Runner)
	if settings.Router == "" {
		// While IPv6 is turned off, the computer cannot connect to a network that supports only IPv6. The waiting
		// time ensures that a restart of the router does not end the repair.
		if repair.ID != TurnOffIPv6 || record.Saved.Router == "" || engine.Now().Unix() < record.TriesOldWayUnixSeconds ||
			!system.HasOwnAddress(ctx, engine.Runner, record.Saved.Service) {
			return nil
		}
		_, err := engine.takeBack(ctx, repair, record, StateUndone, ReasonOtherNetwork, report)
		return err
	}
	if settings.Router != record.Saved.Router || settings.Service != record.Saved.Service {
		_, err := engine.takeBack(ctx, repair, record, StateUndone, ReasonOtherNetwork, report)
		return err
	}
	isInEffect, err := repair.isInEffect(ctx, engine.Runner, record.Saved)
	if err != nil {
		return err
	}
	if !isInEffect {
		// The user has already changed the setting, so Deriba must not overwrite it.
		_, err := engine.finish(record, StateUndone, ReasonAsked, report)
		return err
	}
	if repair.oldWayWorks != nil {
		if !repair.oldWayWorks(ctx, engine.Checker, record.Saved) {
			return nil
		}
		_, err := engine.takeBack(ctx, repair, record, StateUndone, ReasonOldWayWorks, report)
		return err
	}
	if engine.Now().Unix() < record.TriesOldWayUnixSeconds {
		return nil
	}
	return engine.tryOldWay(ctx, repair, record, report)
}

// timeForOldWay is the time that macOS needs to apply the previous settings.
const timeForOldWay = 10 * time.Second

// tryOldWay restores the previous settings and applies the repair again if the problem returns. Without an
// internet connection, the test would be meaningless, so tryOldWay does nothing.
func (engine *Engine) tryOldWay(ctx context.Context, repair Repair, record Record, report func(Record)) error {
	if !engine.Look(ctx).Reachability.Internet {
		return nil
	}
	err := repair.undo(ctx, engine.Runner, record.Saved)
	if err != nil {
		_, err = engine.undoLater(record, ReasonInterrupted, err, report)
		return err
	}
	err = engine.Pause(ctx, timeForOldWay)
	if err != nil {
		_, err = engine.finish(record, StateUndone, ReasonInterrupted, report)
		return err
	}
	situation := engine.Look(ctx)
	if situation.Reachability.Internet && !repair.fits(situation) {
		_, err = engine.finish(record, StateUndone, ReasonOldWayWorks, report)
		return err
	}
	record.TriesOldWayUnixSeconds = engine.Now().Add(detourTime).Unix()
	err = engine.store().write(record)
	if err != nil {
		return err
	}
	err = repair.change(ctx, hands{runner: engine.Runner, pause: engine.Pause}, record.Saved)
	if err == nil {
		return nil
	}
	// The change can be incomplete. Without this undo, the next Tend would conclude that the user undid the
	// repair.
	_, undoErr := engine.takeBack(ctx, repair, record, StateUndone, ReasonInterrupted, report)
	if ctx.Err() != nil {
		return undoErr
	}
	return errors.Join(err, undoErr)
}
