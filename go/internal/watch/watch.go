// Package watch performs automatic repairs that the rules allow. It also undoes temporary repairs that are no
// longer necessary and adds all repairs to the event log.
package watch

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/system"
)

// Watcher checks the connection periodically while the recorder is running.
type Watcher struct {
	Crew *repair.Crew
	// Rules reads the current rules, which the user can change at any time.
	Rules   func(ctx context.Context) (repair.Rules, error)
	Logbook *Logbook
	// Report writes an error to the log of the daemon.
	Report func(err error)

	ReceivedBytes func(ctx context.Context, device string, duration time.Duration) float64
	RandomDelay   func() time.Duration

	// present is the current problem, or nil.
	present *problem
	// lookedAt is the time at which the latest check ended.
	lookedAt time.Time
	// remembered contains the repairs of the last 24 hours, because the records of the helper are temporarily
	// unavailable during its update.
	remembered []repair.Record
}

// problem is a period in which the connection, or only IPv6, is not working.
type problem struct {
	since time.Time
	// isHalf is true if only IPv6 is not working, which delays the loading of websites.
	isHalf bool
	// delay is an additional random waiting time before a repair.
	delay time.Duration
	// tried contains the automatic repairs of this problem. Each repair runs only once per problem.
	tried []repair.ID
	// triesAgainAt is set after a repair that could not start.
	triesAgainAt time.Time
}

const (
	// timeBetweenLooks is the time between two checks while the connection is working.
	timeBetweenLooks = 30 * time.Second
	// timeBeforeRepair allows the connection to recover without a repair.
	timeBeforeRepair = 60 * time.Second
	// longestGap is the maximum time between two checks of the same problem. A longer gap means that the
	// computer slept.
	longestGap = 45 * time.Second
	// longestCompanyDelay is the maximum random delay, which prevents all computers of an office from restarting
	// Wi-Fi at the same time.
	longestCompanyDelay = 60 * time.Second

	// timeBeforeSecondStart is the waiting time after a repair could not start, for example because another one
	// was running.
	timeBeforeSecondStart = 5 * time.Minute

	// silenceBeforeRepair is the time for which the received traffic is measured before a repair that interrupts
	// all connections.
	silenceBeforeRepair = 10 * time.Second
	// almostNothingBytes is the maximum traffic of an unused connection. It is above zero because of broadcasts
	// from other devices.
	almostNothingBytes = 10_000
)

func New(crew *repair.Crew, rules func(ctx context.Context) (repair.Rules, error), logbook *Logbook, report func(err error)) *Watcher {
	return &Watcher{
		Crew: crew, Rules: rules, Logbook: logbook, Report: report,
		ReceivedBytes: system.ReceivedBytes,
		RandomDelay:   func() time.Duration { return rand.N(longestCompanyDelay) },
	}
}

// Run checks the connection until ctx ends.
func (watcher *Watcher) Run(ctx context.Context) {
	engine := watcher.Crew.Own
	for ctx.Err() == nil {
		watcher.Crew.FindHelper()
		watcher.reportIf(engine.Tend(ctx, func(repair.Record) {}))
		watcher.reportIf(watcher.Logbook.Update(watcher.Crew, engine.Now()))
		if watcher.present != nil || engine.Now().Sub(watcher.lookedAt) >= timeBetweenLooks {
			watcher.reportIf(watcher.look(ctx))
		}
		_ = engine.Pause(ctx, repair.TimeBetweenTends)
	}
}

func (watcher *Watcher) reportIf(err error) {
	if err != nil {
		watcher.Report(err)
	}
}

// look checks the connection and performs a repair if necessary.
func (watcher *Watcher) look(ctx context.Context) error {
	engine := watcher.Crew.Own
	// The monotonic clock of Go stops while the computer sleeps. Round(0) removes its value, so that the
	// differences below include the time of sleep.
	now := engine.Now().Round(0)
	hasSlept := now.Sub(watcher.lookedAt) > longestGap
	// If the clock was set back, the stored times of the problem are no longer valid.
	hasSlept = hasSlept || now.Before(watcher.lookedAt.Round(0))
	// Use the time after the repair, because a repair can take longer than longestGap.
	defer func() { watcher.lookedAt = engine.Now() }()
	if system.IsHalfAwake(ctx, engine.Runner) {
		watcher.present = nil
		return nil
	}
	situation := watcher.Crew.Look(ctx)
	isHalf := situation.Reachability.Works() && situation.Reachability.BrokenIPv6
	if situation.Reachability.Works() && !isHalf || ctx.Err() != nil {
		watcher.present = nil
		return nil
	}
	rules, err := watcher.Rules(ctx)
	if err != nil {
		return err
	}
	if watcher.present == nil || hasSlept || watcher.present.isHalf != isHalf {
		watcher.present = &problem{since: now, isHalf: isHalf}
		if rules.IsManaged() {
			watcher.present.delay = watcher.RandomDelay()
		}
	}
	present := watcher.present
	if now.Sub(present.since) < timeBeforeRepair+present.delay || now.Before(present.triesAgainAt) {
		return nil
	}
	chosen, isFound, err := watcher.choose(ctx, situation, rules)
	if err != nil || !isFound {
		return err
	}
	// Read the rules again, because the user may have changed them during the previous steps, which take several
	// seconds.
	rules, err = watcher.Rules(ctx)
	if err != nil || !rules.AllowsAlone(chosen, engine.Now()) {
		return err
	}
	record, err := watcher.Crew.Perform(ctx, chosen.ID, repair.OriginAlone, func(repair.Record) {})
	if record.ID == "" {
		present.triesAgainAt = engine.Now().Add(timeBeforeSecondStart)
	} else {
		present.tried = append(present.tried, chosen.ID)
	}
	return err
}

// choose returns the best repair if Deriba may perform it automatically, and false otherwise.
func (watcher *Watcher) choose(ctx context.Context, situation repair.Situation, rules repair.Rules) (repair.Repair, bool, error) {
	engine := watcher.Crew.Own
	now := engine.Now()
	records, err := watcher.recordsOfToday(now)
	if err != nil || repair.CountAlone(records, now) >= repair.MostAlonePerDay {
		return repair.Repair{}, false, err
	}
	candidates := card.Candidates(card.Input{
		Situation: situation, Records: records, Rules: rules, Permission: watcher.Crew.Permission(), Now: now,
	})
	candidates = slices.DeleteFunc(candidates, func(candidate repair.Repair) bool {
		return slices.Contains(watcher.present.tried, candidate.ID)
	})
	if len(candidates) == 0 {
		return repair.Repair{}, false, nil
	}
	// Do not fall back to the second-best repair. If the best one requires permission, the user must decide.
	best := candidates[0]
	isAllowed := rules.AllowsAlone(best, now) && !wasRejected(records, best.ID, now)
	if !isAllowed || best.CutsConnections && watcher.isInUse(ctx, situation.Settings) {
		return repair.Repair{}, false, nil
	}
	return best, true, nil
}

// recordsOfToday returns the repairs of the last 24 hours, including those of a helper that is currently not
// responding. Otherwise, the watcher could repeat a repair that the user undid.
func (watcher *Watcher) recordsOfToday(now time.Time) ([]repair.Record, error) {
	records, err := watcher.Crew.Records()
	if err != nil {
		return nil, err
	}
	for _, known := range watcher.remembered {
		if !slices.ContainsFunc(records, func(record repair.Record) bool { return record.ID == known.ID }) {
			records = append(records, known)
		}
	}
	records = slices.DeleteFunc(records, func(record repair.Record) bool {
		return record.State != repair.StateWorking && now.Sub(time.Unix(record.EndedUnixSeconds, 0)) > timeAfterUndo
	})
	slices.SortStableFunc(records, func(one repair.Record, other repair.Record) int { return strings.Compare(other.ID, one.ID) })
	watcher.remembered = records
	return records, nil
}

// timeAfterUndo is the time for which Deriba does not automatically repeat a repair that the user undid.
const timeAfterUndo = 24 * time.Hour

func wasRejected(records []repair.Record, id repair.ID, now time.Time) bool {
	return slices.ContainsFunc(records, func(record repair.Record) bool {
		isUndone := record.State == repair.StateUndone && record.Reason == repair.ReasonAsked
		return record.Repair == id && isUndone && now.Sub(time.Unix(record.EndedUnixSeconds, 0)) < timeAfterUndo
	})
}

// isInUse returns true if the user may be using a connection that still works although the checks failed.
func (watcher *Watcher) isInUse(ctx context.Context, settings system.Settings) bool {
	runner := watcher.Crew.Own.Runner
	if system.UsesMicrophone(ctx, runner) || system.HasRemoteSession(ctx, runner) {
		return true
	}
	receivedBytes := watcher.ReceivedBytes(ctx, settings.Device, silenceBeforeRepair)
	// This condition is also true if the counters are unknown, because comparisons with NaN are false.
	return !(receivedBytes <= almostNothingBytes)
}
