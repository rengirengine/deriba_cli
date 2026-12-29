package main

// This file contains the communication with the server of a company. The recorder performs it within `deriba
// tend`, so it does not require a logged-in user.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/card"
	"deriba/internal/company"
	"deriba/internal/config"
	"deriba/internal/diagnosis"
	"deriba/internal/recorder"
	"deriba/internal/repair"
)

func companyPath(invocation *invocation) string {
	return filepath.Join(invocation.paths.OwnConfigurationDirectory.Path, "company.json")
}

// companyStatePath is in the directory of the measurements, so that the rules also apply to the other users
// of a Mac.
func companyStatePath(invocation *invocation) string {
	return filepath.Join(invocation.paths.StateDirectory.Path, nameOfCompanyState)
}

const nameOfCompanyState = "company-state.json"

func newCompanyClient(invocation *invocation, membership company.Membership) *company.Client {
	return company.NewClient(membership.Server, membership.Token, company.ReadState(companyStatePath(invocation)).Addresses)
}

const (
	// timeBetweenLooks is the time until the next attempt if the computer does not belong to a company or if the
	// contact failed.
	timeBetweenLooks    = time.Minute
	shortestContactTime = 5 * time.Second
	longestContactTime  = time.Hour
	// timeBetweenDetails is the time between two reports that contain minutes and past problems.
	timeBetweenDetails = 5 * time.Minute
	// longestCatchUp limits the period that a report covers after the computer was offline.
	longestCatchUp = 24 * time.Hour
	// timeoutOfGoodbye is short, because the computer may be shutting down.
	timeoutOfGoodbye = 3 * time.Second
	// overlapOfReports is the time by which a report overlaps the previous one. The server recognizes the
	// duplicates.
	overlapOfReports = 10 * time.Minute
	// longestBreak is the time without contact after which the computer may be in another location.
	longestBreak = 5 * time.Minute
	// mostCommandsPerAnswer and mostCommandsPerHour prevent a server from keeping the computer permanently busy.
	mostCommandsPerAnswer = 5
	mostCommandsPerHour   = 20
	// timeBeforeResults is the time between a repair and the report of its result.
	timeBeforeResults = time.Second
)

// companyContact sends reports to the company and performs its commands.
type companyContact struct {
	desk   *repairDesk
	report func(err error)
	// client is nil while the computer does not belong to a company.
	client *company.Client
	// results contains the results of commands that have not been sent yet.
	results []company.Result
	// joinedUnixSeconds is company.State.JoinedUnixSeconds of the latest contact.
	joinedUnixSeconds int64
	commands          hourlyLimit
	// lastProblem prevents repeated log entries while the server is unreachable.
	lastProblem string
}

func newCompanyContact(desk *repairDesk, report func(err error)) *companyContact {
	return &companyContact{desk: desk, report: report}
}

func (contact *companyContact) runUntilEnd(ctx context.Context) {
	if worksForAllUsers(contact.desk.invocation) {
		var group sync.WaitGroup
		defer group.Wait()
		group.Go(func() {
			err := newCompanyQuestions(contact.desk.invocation).serve(ctx)
			if err != nil {
				contact.report(fmt.Errorf("Deriba cannot forward questions to the server of your company: %w", err))
			}
		})
	}
	for {
		wait, err := contact.once(ctx)
		if err != nil && ctx.Err() == nil && err.Error() != contact.lastProblem {
			contact.lastProblem = err.Error()
			contact.report(fmt.Errorf("Deriba could not exchange data with the server of your company: %w", err))
		}
		if err == nil {
			contact.lastProblem = ""
		}
		select {
		case <-ctx.Done():
			if contact.client != nil {
				sayGoodbye(contact.client, contact.desk.crew.Own, contact.nextResults())
			}
			return
		case <-time.After(wait):
		}
	}
}

// once performs one contact, including all received commands. It returns the time until the next contact.
func (contact *companyContact) once(ctx context.Context) (time.Duration, error) {
	membership, err := company.ReadMembership(companyPath(contact.desk.invocation))
	switch {
	case errors.Is(err, company.ErrNoMember):
		membership, err = joinWithProfile(ctx, contact.desk.invocation, contact.desk.crew.Own)
	case err == nil:
		membership, err = contact.moveWithProfile(ctx, membership)
	}
	if membership.Token == "" {
		contact.client = nil
		if errors.Is(err, company.ErrNoMember) {
			err = nil
		}
		return timeBetweenLooks, err
	}
	wait, contactErr := contact.with(ctx, membership)
	if errors.Is(contactErr, company.ErrRemoved) && err == nil {
		// After a failed move (err is not nil), the membership must remain. The server may have accepted the move
		// although its response was lost. The old token is then invalid, although no administrator removed this
		// computer. The next contact repeats the move.
		contactErr = forgetCompany(ctx, contact.desk.invocation, contact.desk.crew.Own)
	}
	return wait, errors.Join(err, contactErr)
}

// moveWithProfile joins another server or company if the profile of the Mac contains a new link. The current
// membership remains valid until the new company has accepted the computer. The error refers to the move.
func (contact *companyContact) moveWithProfile(ctx context.Context, present company.Membership) (company.Membership, error) {
	invocation, engine := contact.desk.invocation, contact.desk.crew.Own
	profile := readProfile(ctx, engine)
	if !profile.IsLinkOfMac || present.Link == company.DigestOfLink(profile.Link) {
		return present, nil
	}
	stateBefore := company.ReadState(companyStatePath(invocation))
	client := newCompanyClient(invocation, present)
	next, err := joinWithProfile(ctx, invocation, engine)
	if errors.Is(err, company.ErrNoMember) {
		return present, nil
	}
	if err != nil {
		return present, err
	}
	if isSameCompany(present, stateBefore, next) {
		return next, nil
	}
	sayGoodbye(client, engine, contact.nextResults())
	contact.results = nil
	return next, nil
}

// with performs one contact with the company of this membership.
func (contact *companyContact) with(ctx context.Context, membership company.Membership) (time.Duration, error) {
	invocation := contact.desk.invocation
	state := company.ReadState(companyStatePath(invocation))
	if contact.client != nil && (contact.client.Server != membership.Server || contact.joinedUnixSeconds != state.JoinedUnixSeconds) {
		// The user connected the computer to another company, which must not receive the results of the former one.
		contact.results = nil
	}
	contact.joinedUnixSeconds = state.JoinedUnixSeconds
	if contact.client == nil || contact.client.Server != membership.Server || contact.client.Token != membership.Token {
		contact.client = newCompanyClient(invocation, membership)
	}
	now := time.Now()
	report, next := contact.reportOf(ctx, membership, state, now)
	mayHaveMoved := report.Computer.IsPortable && contact.mayHaveMoved(state, now)
	reply, err := contact.client.Contact(ctx, report)
	if err != nil {
		return timeBetweenLooks, err
	}
	contact.results = contact.results[len(report.Results):]
	next = next.Learn(reply, now, mayHaveMoved)
	next.Addresses, next.Connection = contact.client.Addresses(), membership.Connection()
	if present, readErr := company.ReadMembership(companyPath(invocation)); readErr != nil || present != membership {
		// The membership ended or changed during the contact.
		return 0, nil //nolint:nilerr // The next contact reads the file again.
	}
	err = next.Write(companyStatePath(invocation), nil)
	hasRepaired := false
	for _, command := range reply.Commands[:min(len(reply.Commands), mostCommandsPerAnswer)] {
		result := contact.carryOut(ctx, command)
		contact.results = append(contact.results, result)
		hasRepaired = hasRepaired || result.State != company.StateRefused
	}
	switch {
	case hasRepaired:
		return timeBeforeResults, err
	case len(contact.results) > 0:
		// If the server sends only commands that are refused, it must not receive a contact every second.
		return shortestContactTime, err
	}
	wait := min(max(time.Duration(reply.NextContactSeconds)*time.Second, shortestContactTime), longestContactTime)
	// The random delay distributes the contacts of computers that started at the same time.
	return wait + rand.N(wait/10), err //nolint:gosec // This is no secret.
}

// mayHaveMoved returns true if a portable computer may have been in another location since the last contact,
// for example at home without an internet connection. A computer that stays in an office during an outage
// usually keeps its network and does not sleep, so the company still receives the times of this outage.
func (contact *companyContact) mayHaveMoved(state company.State, now time.Time) bool {
	if now.Sub(time.Unix(state.LastContactUnixSeconds, 0)) < longestBreak {
		return false
	}
	follower := &eventLogFollower{path: contact.desk.invocation.paths.EventLogFile.Path}
	defer follower.close()
	events, err := follower.readHistory(state.LastContactUnixSeconds)
	return err != nil || slices.ContainsFunc(events, func(event map[string]any) bool {
		kind, _ := event["event_kind"].(string)
		return slices.Contains([]string{"computer_woke", "network_changed", "daemon_started"}, kind)
	})
}

// carryOut performs one command. The rules of the company also apply to its own commands.
func (contact *companyContact) carryOut(ctx context.Context, command company.Command) company.Result {
	result := company.Result{Command: command.ID, State: company.StateRefused}
	if !contact.commands.isNextAllowed(time.Now(), mostCommandsPerHour) {
		result.Reason = "too_many"
		return result
	}
	desk := contact.desk
	ignore := func(repair.Record) {}
	var record repair.Record
	var err error
	switch command.Kind {
	case company.KindRepair:
		entry, isKnown := repair.Find(command.Repair)
		rules, rulesErr := readRepairRules(ctx, desk.invocation, desk.crew.Own, desk.rulesPath)
		if !isKnown || rulesErr != nil || !rules.Offers(entry.ID) {
			result.Reason = "forbidden"
			return result
		}
		record, err = desk.crew.Perform(ctx, entry.ID, repair.OriginCompany, ignore)
	case company.KindUndo:
		if !desk.isOfCompany(command.Record) {
			result.Reason = "nothing_to_undo"
			return result
		}
		record, err = desk.crew.Undo(ctx, command.Record, ignore)
	default:
		result.Reason = "unknown"
		return result
	}
	result.Record, result.State, result.Reason = record.ID, string(record.State), string(record.Reason)
	if err != nil {
		result.State, result.Reason = string(repair.StateNotDone), reasonOf(err)
	}
	return result
}

// isOfCompany returns true if the present company ordered the repair (see company.State.Ordered).
func (desk *repairDesk) isOfCompany(recordID string) bool {
	state := company.ReadState(companyStatePath(desk.invocation))
	records, err := desk.crew.Records()
	return err == nil && slices.ContainsFunc(records, func(record repair.Record) bool {
		return record.ID == recordID && state.Ordered(record)
	})
}

// reasonOf returns a fixed word for the server, because the error message of the system can contain names.
func reasonOf(err error) string {
	switch {
	case errors.Is(err, repair.ErrNotNeeded):
		return "not_needed"
	case errors.Is(err, repair.ErrPermission):
		return "no_permission"
	case errors.Is(err, repair.ErrBusy):
		return "busy"
	case errors.Is(err, repair.ErrOfCompany):
		return "of_company"
	case errors.Is(err, repair.ErrNothingToUndo):
		return "nothing_to_undo"
	case errors.Is(err, repair.ErrForbidden):
		return "forbidden"
	case errors.Is(err, repair.ErrTooMany):
		return "too_many"
	}
	return "failed"
}

// sayGoodbye informs the server that this computer intentionally stops sending reports. The argument results
// contains the results that have not been reported yet, because the server waits for them.
func sayGoodbye(client *company.Client, engine *repair.Engine, results []company.Result) {
	ctx, stop := context.WithTimeout(context.Background(), timeoutOfGoodbye)
	defer stop()
	_, _ = client.Contact(ctx, company.Report{
		Computer: describeComputer(ctx, engine), Sign: "stop",
		Problems: []company.PastProblem{}, Repairs: []company.PastRepair{}, Minutes: []company.Minute{}, Results: results,
	})
}

// Tests replace describeComputer and machineOf.
var (
	describeComputer = func(ctx context.Context, engine *repair.Engine) company.Computer {
		return company.Describe(ctx, engine.Runner, version)
	}
	machineOf = func(ctx context.Context, engine *repair.Engine) (string, error) {
		return company.MachineOf(ctx, engine.Runner)
	}
)

// --- The report ---------------------------------------------------------------------------

const (
	mostOfReport  = 200
	mostOfResults = 50
)

// nextResults returns the results for the next report. The list must not be nil, because the server requires
// a list even if it is empty.
func (contact *companyContact) nextResults() []company.Result {
	return append([]company.Result{}, contact.results[:min(len(contact.results), mostOfResults)]...)
}

// reportOf returns the report and the state that applies after the server has accepted it.
//
// The report covers the time before the last contact, because only the response to a contact shows whether
// the computer is in an office (see company.State.Learn).
func (contact *companyContact) reportOf(ctx context.Context, membership company.Membership, state company.State, now time.Time) (company.Report, company.State) {
	desk := *contact.desk
	report := company.Report{
		Computer: describeComputer(ctx, desk.crew.Own), Problems: []company.PastProblem{}, Minutes: []company.Minute{},
		Results: contact.nextResults(), Repairs: []company.PastRepair{},
	}
	rules, err := readRepairRules(ctx, desk.invocation, desk.crew.Own, desk.rulesPath)
	if err == nil {
		desk.rules = rules
	}
	input, err := desk.look(ctx)
	if err != nil {
		contact.report(fmt.Errorf("the report to your company does not contain the state of the internet connection, because Deriba could not read the list of repairs: %w", err))
		return report, state
	}
	end := time.Unix(state.LastContactUnixSeconds, 0)
	// If the clock was ahead during an earlier contact, the stored times are later than the end and the present
	// time. If they are later only than the end, the clock was behind during the last contact. An earlier time
	// would then reveal to the company what happened before the Mac arrived in the office.
	latest := max(end.Unix(), now.Unix())
	state.OfficeSinceUnixSeconds = min(state.OfficeSinceUnixSeconds, latest)
	state.ProblemsUntilUnixSeconds = min(state.ProblemsUntilUnixSeconds, latest)
	state.MinutesUntilUnixSeconds = min(state.MinutesUntilUnixSeconds, latest)
	report.Problem = presentProblem(card.New(input), isInOffice(state, now))
	report.Repairs = repairsBetween(membership, state, input.Records, startOf(state.RepairsUntilUnixSeconds, end), end)
	state.RepairsUntilUnixSeconds = end.Unix()
	if end.Unix()-state.ProblemsUntilUnixSeconds < int64(timeBetweenDetails.Seconds()) {
		return report, state
	}
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return report, state
	}
	problems, err := desk.pastProblems(membership, state, configuration, timeWindow{start: startOf(state.ProblemsUntilUnixSeconds, end), end: end})
	if err != nil {
		return report, state
	}
	report.Problems = problems
	state.ProblemsUntilUnixSeconds = end.Unix()
	start := max(state.MinutesUntilUnixSeconds, state.OfficeSinceUnixSeconds, end.Add(-longestCatchUp).Unix())
	// The time in the office can have begun at the last contact. The window is then empty.
	if state.WantsDetails && end.Unix()-start >= int64(time.Minute.Seconds()) {
		report.Minutes, state.MinutesUntilUnixSeconds = desk.minutesBetween(configuration, timeWindow{start: time.Unix(start, 0), end: end})
	}
	return report, state
}

// startOf returns the start of the period for the next report.
func startOf(until int64, end time.Time) time.Time {
	start := time.Unix(until, 0).Add(-overlapOfReports)
	if earliest := end.Add(-longestCatchUp); start.Before(earliest) {
		return earliest
	}
	return start
}

// isInOffice returns true if the last contact came from an office and is more recent than longestBreak.
func isInOffice(state company.State, now time.Time) bool {
	return state.WantsDetails && now.Sub(time.Unix(state.LastContactUnixSeconds, 0)) < longestBreak
}

// presentProblem returns nil if there is no problem. Outside an office, the company receives only problems
// for which Deriba offers a repair.
func presentProblem(present card.Card, wantsDetails bool) *company.PresentProblem {
	if present.State != card.StateOpen || !present.IsBroken || present.Cause == "" {
		return nil
	}
	problem := company.PresentProblem{Cause: string(present.Cause)}
	if present.Action != nil && !present.Action.NeedsHelper {
		problem.Repair = present.Action.Repair
	}
	if problem.Repair == "" && !wantsDetails {
		return nil
	}
	return &problem
}

// dayOf returns noon of a day. Outside an office, the company receives this time instead of the actual one.
func dayOf(moment time.Time) time.Time {
	year, month, day := moment.Local().Date()
	return time.Date(year, month, day, 12, 0, 0, 0, time.UTC)
}

func repairsBetween(membership company.Membership, state company.State, records []repair.Record, start time.Time, end time.Time) []company.PastRepair {
	repairs := []company.PastRepair{}
	for _, record := range records {
		if record.State == repair.StateWorking || record.EndedUnixSeconds < start.Unix() || len(repairs) == mostOfReport {
			continue
		}
		at, id := time.Unix(record.StartedUnixSeconds, 0), record.ID
		// The company already knows the time of its own repairs and waits for their results.
		isOfCompany := state.Ordered(record)
		if !isOfCompany && record.Origin == repair.OriginCompany {
			// Another company ordered this repair before the computer joined the present one.
			continue
		}
		if !isOfCompany && record.EndedUnixSeconds > end.Unix() {
			continue
		}
		if !isOfCompany {
			// The name is the same in an office and at home, so the server recognizes a repair that two reports
			// contain.
			id = membership.NameOf(record)
		}
		seconds := record.Seconds()
		isPrivate := !isOfCompany && state.IsPrivate(at)
		if isPrivate {
			at = dayOf(at)
			if record.State != repair.StateDone {
				// This duration includes the time until the undo, which could reveal when the user left a location.
				seconds = 0
			}
		}
		repairs = append(repairs, company.PastRepair{
			Record: id, Repair: record.Repair, Origin: record.Origin, State: record.State, Reason: record.Reason,
			AtUnixSeconds: at.Unix(), Seconds: seconds, IsPrivate: isPrivate,
		})
	}
	return repairs
}

func (desk *repairDesk) pastProblems(
	membership company.Membership, state company.State, configuration *config.Configuration, window timeWindow,
) ([]company.PastProblem, error) {
	incidents, err := desk.incidentsOf(configuration, window)
	if err != nil {
		return nil, err
	}
	problems := []company.PastProblem{}
	for _, incident := range slices.Backward(incidents) {
		if incident.DurationSeconds < secondsOfShortTrouble || len(problems) == mostOfReport {
			continue
		}
		started := time.Unix(int64(incident.StartUnixSeconds), 0)
		// The location at the start of a problem determines whether the problem is private.
		isPrivate := state.IsPrivate(started)
		problem := company.PastProblem{Key: membership.KeyOf(started), Cause: string(incident.Cause), IsPrivate: isPrivate}
		if isPrivate {
			problem.StartedUnixSeconds = dayOf(started).Unix()
		} else {
			problem.StartedUnixSeconds, problem.EndedUnixSeconds = started.Unix(), int64(incident.EndUnixSeconds)
		}
		problems = append(problems, problem)
	}
	return problems, nil
}

// longestLookBack limits how far incidentsOf searches for the actual start of a problem.
const longestLookBack = 4 * 24 * time.Hour

// longestPauseOfLoss is longer than the pauses within one problem of lost pings. If a problem begins sooner
// after the start of a window, it may belong to an earlier problem.
const longestPauseOfLoss = 15 * time.Minute

// incidentsOf returns the problems of a window with their actual start. Otherwise, a problem that began
// before the window would appear as a new one with another key.
func (desk *repairDesk) incidentsOf(configuration *config.Configuration, window timeWindow) ([]analysis.OutageIncidentDocument, error) {
	for lead := time.Duration(0); ; lead = max(time.Hour, 4*lead) {
		wider := timeWindow{start: window.start.Add(-lead), end: window.end}
		facts, err := readFacts(desk.invocation, configuration, wider, recorder.Unrecorded{})
		if err != nil {
			return nil, err
		}
		incidents := analysis.Outages(facts).Incidents
		isCut := slices.ContainsFunc(incidents, func(incident analysis.OutageIncidentDocument) bool {
			return int64(incident.StartUnixSeconds) < wider.start.Add(longestPauseOfLoss).Unix() && int64(incident.EndUnixSeconds) >= window.start.Unix()
		})
		if !isCut || lead >= longestLookBack {
			return slices.DeleteFunc(incidents, func(incident analysis.OutageIncidentDocument) bool {
				return int64(incident.EndUnixSeconds) < window.start.Unix()
			}), nil
		}
	}
}

// knownServers contains the names of common targets. Other hosts receive a number, because their names can
// reveal information about the company or the user.
var knownServers = map[string]string{
	"1.1.1.1": "Cloudflare", "1.0.0.1": "Cloudflare", "8.8.8.8": "Google", "8.8.4.4": "Google", "9.9.9.9": "Quad9",
	"2606:4700:4700::1111": "Cloudflare over IPv6", "2001:4860:4860::8888": "Google over IPv6",
}

// mostMinutesInReport is the limit of the server for one report.
const mostMinutesInReport = 10_000

// firstMinutes shortens a list that is too long for one report. It returns the time at which the next report
// must continue. The minutes of all targets end at the same time, so that no minute is omitted.
func firstMinutes(minutes []company.Minute, latest int64) ([]company.Minute, int64) {
	if len(minutes) <= mostMinutesInReport {
		return minutes, latest
	}
	slices.SortStableFunc(minutes, func(first, second company.Minute) int { return cmp.Compare(first.Minute, second.Minute) })
	end := minutes[mostMinutesInReport].Minute
	count := slices.IndexFunc(minutes, func(minute company.Minute) bool { return minute.Minute >= end })
	return minutes[:count], end * 60
}

// minutesBetween returns the complete minutes and the end of the latest one.
func (desk *repairDesk) minutesBetween(configuration *config.Configuration, window timeWindow) ([]company.Minute, int64) {
	const rowsPerHour = 60
	minutes, latest := []company.Minute{}, window.start.Unix()
	names := map[string]bool{}
	for number, target := range configuration.MeasuredTargets() {
		measured, err := readTargetSeries(configuration, target, comparablePart{window: window}, seriesSelection{
			window: window, rowCount: int(math.Ceil(window.end.Sub(window.start).Hours() * rowsPerHour)),
		})
		if err != nil || measured.series.RowLength != time.Minute {
			continue
		}
		name := nameOfTarget(target, number+1)
		if names[name] {
			name = fmt.Sprintf("Target %d", number+1)
		}
		names[name] = true
		for _, row := range measured.series.Rows {
			if math.IsNaN(row.LossPercent) {
				continue
			}
			minute := company.Minute{Target: name, Minute: row.StartedAt.Unix() / 60, LostPercent: row.LossPercent}
			if !math.IsNaN(row.MedianMilliseconds) {
				minute.Milliseconds = &row.MedianMilliseconds
			}
			minutes = append(minutes, minute)
			latest = max(latest, row.StartedAt.Add(time.Minute).Unix())
		}
	}
	return firstMinutes(minutes, latest)
}

func nameOfTarget(target *config.TargetSection, number int) string {
	if name := knownServers[target.Host]; name != "" {
		return name
	}
	if diagnosis.LayerOf(target.Host, "", nil) == diagnosis.LayerRouter {
		return "Router"
	}
	return fmt.Sprintf("Target %d", number)
}
