// Package card creates the card, which shows one problem, its risk and one button. The terminal, the app and
// the server show the same card, so this package contains all of its texts.
package card

import (
	"fmt"
	"slices"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/repair"
	"deriba/internal/textfmt"
)

type State string

const (
	// StateQuiet is a card without a problem.
	StateQuiet State = "quiet"
	// StateOpen is a problem. The card has a button if Deriba can repair it.
	StateOpen    State = "open"
	StateWorking State = "working"
	StateDone    State = "done"
	StateUndone  State = "undone"
)

// Card is the JSON document of `deriba --json`. Its fields are declared in the alphabetical order of their
// JSON names.
type Card struct {
	// Action is the button. It is null if Deriba cannot repair the problem.
	Action *Action `json:"action"`
	// Cause is the cause of an open problem. Only the server of a company uses it.
	Cause diagnosis.Cause `json:"-"`
	// Advice is what the user can do if Deriba cannot repair the problem.
	Advice string `json:"advice"`
	// Copy is a text that the user can send to another person. It is usually null.
	Copy     *Copy  `json:"copy"`
	Headline string `json:"headline"`
	// IsBroken is true if the internet connection is not working normally.
	IsBroken bool `json:"is_broken"`
	// Question is a yes-or-no question. It is usually null.
	Question *Question `json:"question"`
	// RepairedToday contains the repairs since midnight, the latest first. It does not contain the repair that
	// the card shows.
	RepairedToday []Repaired `json:"repaired_today"`
	// Result is the outcome of the repair.
	Result string `json:"result"`
	// Risk describes the possible disadvantages of the action.
	Risk  string `json:"risk"`
	State State  `json:"state"`
	// Tip suggests what the user can enter in the input field. It is usually empty.
	Tip string `json:"tip"`
	// TipKind determines the button that the app shows with the tip. It is empty for a tip without a button.
	TipKind TipKind `json:"tip_kind"`
	// Undo is the button that undoes the shown repair. It is null if the repair cannot be undone.
	Undo *Undo `json:"undo"`
	// Why contains the technical reasons.
	Why []string `json:"why"`
}

// TipKind is the problem that the user must solve before an LLM can respond or before a function becomes
// available.
type TipKind string

const (
	// TipConnect means that no LLM is connected. TipKey means that the current API key is not valid.
	TipConnect TipKind = "connect"
	TipKey     TipKind = "key"
	// TipLimit means that the monthly limit has been reached.
	TipLimit TipKind = "limit"
	// TipSettings means that the file with the API key is damaged.
	TipSettings TipKind = "settings"
	// TipLicense means that the function requires the full version of Deriba.
	TipLicense TipKind = "license"
)

type Action struct {
	Label string `json:"label"`
	// NeedsHelper is true if the helper must be installed first. macOS then asks for the password of an
	// administrator.
	NeedsHelper bool      `json:"needs_helper"`
	Repair      repair.ID `json:"repair"`
}

type Copy struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

type Question struct {
	// About is "recorder", "harmless", "continue", a repair, or "offer_" and a repair.
	About string `json:"about"`
	Text  string `json:"text"`
}

// Values of Question.About.
const (
	// AboutRecorder and AboutHarmless identify the questions of the first start.
	AboutRecorder = "recorder"
	AboutHarmless = "harmless"
	// AboutContinue asks whether to end the pause of automatic repairs.
	AboutContinue = "continue"
	// AboutOffer precedes a repair that Deriba currently does not offer. The question asks whether to allow it
	// again.
	AboutOffer = "offer_"
)

type Repaired struct {
	Text        string `json:"text"`
	UnixSeconds int64  `json:"unix_seconds"`
}

type Undo struct {
	Label    string `json:"label"`
	RecordID string `json:"record_id"`
}

type Input struct {
	Situation repair.Situation
	// Diagnosis is the result of the recorded measurements. It is nil if this result is not available.
	Diagnosis *analysis.DiagnoseDocument
	// SilentSince is the time since which the targets in the headline have not responded (see FailingTargets). It
	// is zero if this time is unknown.
	SilentSince time.Time
	// Records contains the repairs, the latest first.
	Records []repair.Record
	Rules   repair.Rules
	// CanChangeRules is false if an administrator determines the rules for this user.
	CanChangeRules bool
	// Permission determines which repairs Deriba can currently make. CanInstallHelper is true if the user can
	// add the helper.
	Permission       repair.Permission
	CanInstallHelper bool
	// Recommendations contains the advice of an LLM about problems that Deriba cannot repair. The key is the
	// headline of the problem without the time since which a website has not responded.
	Recommendations map[string]Recommendation
	RecorderIsOff   bool
	Now             time.Time
}

type Recommendation struct {
	// Text is empty if the LLM did not return a usable answer.
	Text string `json:"text"`
	// UnixSeconds is the time of the request.
	UnixSeconds int64 `json:"unix_seconds"`
}

// TipAboutPause appears after the user rejected or undid a repair.
const TipAboutPause = "To stop all automatic repairs until Monday, enter: pause until Monday"

// timeOfResult is the time for which a card shows the result of a repair.
const timeOfResult = 10 * time.Minute

func New(input Input) Card {
	card := Card{State: StateQuiet, RepairedToday: repairedToday(input.Records, input.Now), Why: []string{}}
	action, next := chooseRepair(input)
	byHand, isByHand := input.repairByHand()
	cause := input.cause()
	switch {
	case action != nil:
		card.State, card.IsBroken = StateOpen, true
		card.Action, card.Headline, card.Risk = action, next.problem, next.risk
		card.Cause = next.cause
	case isByHand:
		card.State, card.IsBroken = StateOpen, true
		card.Cause = byHand.cause
		card.Headline, card.Advice = byHand.problem, byHand.byHand
	case !input.Situation.Reachability.Works():
		card.State, card.IsBroken = StateOpen, true
		card.Headline, card.Advice, card.Cause = input.wordsOfBroken(cause)
	case input.isPoor() && cause == diagnosis.CauseTarget:
		// If only individual websites fail, the internet connection is not broken.
		card.State, card.Cause = StateOpen, cause
		card.Headline, card.Advice = input.wordsOfTarget("")
	case cause == diagnosis.CausePingsBlocked:
		// The internet connection is working, but Deriba cannot measure it.
		card.State, card.Cause = StateOpen, cause
		card.Headline, card.Advice = wordsOfCauses[cause].headline, wordsOfCauses[cause].advice
	case input.isPoor():
		card.State, card.IsBroken, card.Cause = StateOpen, true, cause
		card.Headline, card.Advice = wordsOfCauses[cause].headline, wordsOfCauses[cause].advice
	default:
		card.Headline = wordsOfCauses[diagnosis.CauseNone].headline
		if input.isMeasuring() {
			card.Advice = wordsOfCauses[diagnosis.CauseNotMeasured].advice
		}
	}
	if advice := input.Recommendations[card.Headline].Text; card.State == StateOpen && card.Action == nil && advice != "" {
		card.Advice = advice
	}
	if card.State == StateOpen && card.Cause == diagnosis.CauseTarget && !input.SilentSince.IsZero() {
		// The time is added last, because Recommendations uses the headline without the time as its key.
		card.Headline, _ = input.wordsOfTarget(DayAndTime(input.SilentSince, input.Now))
	}
	card.Why = append(card.Why, input.reasons()...)
	card.addLastRepair(input)
	switch {
	case card.State != StateQuiet:
	case input.RecorderIsOff:
		card.Question = &Question{About: AboutRecorder, Text: "Deriba is not recording problems with your internet connection at the moment. Do you want to start the recording?"}
	case input.CanChangeRules && input.Rules.AsksAboutHarmless() && CanRepairAlone(input.Permission):
		card.Question = &Question{About: AboutHarmless, Text: "May Deriba restart Wi-Fi, request a new IP address and clear the DNS cache automatically? Before Deriba changes any settings, it will still ask for your permission."}
	}
	return card
}

// CanRepairAlone returns true if this permission suffices for at least one low-risk repair. Without it, as in
// the App Store edition, Deriba does not make automatic repairs, and the permission of the user would not have
// an effect.
func CanRepairAlone(permission repair.Permission) bool {
	return slices.ContainsFunc(repair.Table, func(entry repair.Repair) bool {
		return entry.IsHarmless && entry.Needs <= permission
	})
}

func (input Input) cause() diagnosis.Cause {
	if input.Diagnosis == nil {
		return diagnosis.CauseNotMeasured
	}
	return input.Diagnosis.Cause
}

// isPoor returns true if the connection was slow or lost data in the last minutes. Problems that have ended
// do not count.
func (input Input) isPoor() bool {
	return input.Diagnosis != nil && input.Diagnosis.Severity == diagnosis.SeverityDegraded
}

// isMeasuring returns true if the recorder is running but does not have enough measurements yet. Without a target
// outside this computer, it never measures the connection.
func (input Input) isMeasuring() bool {
	if input.Diagnosis == nil || input.Diagnosis.Cause != diagnosis.CauseNotMeasured || input.RecorderIsOff {
		return false
	}
	return slices.ContainsFunc(input.Diagnosis.Targets, func(target analysis.DiagnoseTargetDocument) bool {
		return target.Layer != diagnosis.LayerThisComputer
	})
}

// wordsOfBroken returns the texts for a connection that is not working and that Deriba cannot repair. The
// current checks take precedence over the diagnosis of the recorder, which can be a minute old.
func (input Input) wordsOfBroken(cause diagnosis.Cause) (headline string, advice string, better diagnosis.Cause) {
	reachability, settings := input.Situation.Reachability, input.Situation.Settings
	switch {
	case settings.Address == "" && !settings.HasOwnAddress && !reachability.Router:
		cause = diagnosis.CauseNoNetwork
	case !reachability.Internet && reachability.InternetPastVPN:
		return wordsOfRepairs[repair.DisconnectVPN].problem, openVPNApp, diagnosis.CauseSlowVPN
	case reachability.Internet && !reachability.Names:
		cause = diagnosis.CauseNameServer
	case !reachability.Internet && reachability.Router:
		cause = diagnosis.CauseProvider
	case reachability.NothingAnswers() && settings.Address != "" && !settings.IsWiFi():
		cause = diagnosis.CauseCable
	case cause == diagnosis.CauseNone || cause == diagnosis.CauseNotMeasured:
		cause = diagnosis.CauseRouterSilent
	}
	words := wordsOfCauses[cause]
	return words.headline, words.advice, cause
}

// timeBeforeSameRepair is the time after which Deriba offers an unsuccessful repair again.
const timeBeforeSameRepair = 10 * time.Minute

// Choose returns the repair that Deriba currently recommends. The second result is false if no repair can
// help.
func Choose(input Input) (repair.Repair, bool) {
	candidates := Candidates(input)
	if len(candidates) == 0 {
		return repair.Repair{}, false
	}
	return candidates[0], true
}

// Candidates returns all repairs that can currently help, the best one first.
func Candidates(input Input) []repair.Repair {
	return slices.DeleteFunc(repair.Fitting(input.Situation, input.Permission), func(candidate repair.Repair) bool {
		return !input.Rules.Offers(candidate.ID) || input.failedRecently(candidate.ID) || slices.Contains(input.Situation.Impossible, candidate.ID)
	})
}

func chooseRepair(input Input) (*Action, repairWords) {
	chosen, isFound := Choose(input)
	needsHelper := false
	if !isFound && input.CanInstallHelper {
		withHelper := input
		withHelper.Permission = repair.PermissionOfRoot
		chosen, isFound = Choose(withHelper)
		needsHelper = true
	}
	if !isFound {
		return nil, repairWords{}
	}
	words := wordsOfRepairs[chosen.ID]
	return &Action{Label: words.button, NeedsHelper: needsHelper, Repair: chosen.ID}, words
}

// repairByHand returns the texts for a problem that Deriba recognizes but is not permitted to repair.
func (input Input) repairByHand() (repairWords, bool) {
	fitting := repair.Fitting(input.Situation, repair.PermissionOfRoot)
	if len(fitting) == 0 {
		return repairWords{}, false
	}
	return wordsOfRepairs[fitting[0].ID], true
}

func (input Input) failedRecently(id repair.ID) bool {
	for _, record := range input.Records {
		isRecent := input.Now.Unix()-record.EndedUnixSeconds < int64(timeBeforeSameRepair.Seconds())
		if record.Repair == id && isRecent && record.State == repair.StateNotDone {
			return true
		}
	}
	return false
}

// addLastRepair adds the state of the latest repair to the card until timeOfResult has passed.
func (card *Card) addLastRepair(input Input) {
	if len(input.Records) == 0 {
		return
	}
	last := input.Records[0]
	if last.State == repair.StateWorking {
		*card = OfRecord(last, input.Rules, input.Now)
		card.RepairedToday = repairedToday(input.Records, input.Now)
		return
	}
	if input.Now.Unix()-last.EndedUnixSeconds > int64(timeOfResult.Seconds()) {
		return
	}
	shown := OfRecord(last, input.Rules, input.Now)
	if !CanRepairAlone(input.Permission) {
		// The only tip of a record is TipAboutPause.
		shown.Tip = ""
	}
	// If this Mac only blocks the pings, the connection is working.
	isWorking := card.State == StateQuiet || card.Cause == diagnosis.CausePingsBlocked
	switch {
	case !isWorking && last.State != repair.StateDone:
		// The problem still exists, so the card only adds the outcome of the repair and the next step.
		card.Result, card.Tip = shown.Result, shown.Tip
	case isWorking && last.State != repair.StateNotDone:
		card.Cause = ""
		card.State, card.Headline, card.Result, card.Advice = shown.State, shown.Headline, shown.Result, shown.Advice
		card.Undo, card.Question, card.Tip = shown.Undo, shown.Question, shown.Tip
		card.RepairedToday = repairedToday(input.Records[1:], input.Now)
	}
}

// OfRecord returns the card of a repair during and after its execution.
func OfRecord(record repair.Record, rules repair.Rules, now time.Time) Card {
	words := wordsOfRepairs[record.Repair]
	card := Card{Headline: words.problem, IsBroken: true, RepairedToday: []Repaired{}, State: State(record.State), Why: []string{}}
	switch record.State {
	case repair.StateWorking:
		card.Headline = words.working
	case repair.StateDone:
		// addLastRepair shows this result only if the connection is working now.
		card.Headline, card.Result, card.IsBroken = words.past, words.done, false
	case repair.StateNotDone:
		card.Result = wordsOfReasons[record.Reason]
	case repair.StateUndone:
		card.Headline, card.IsBroken = words.past, false
		card.Result = wordsOfReasons[record.Reason]
		if record.Reason == repair.ReasonAsked {
			card.Result = words.undone
			if record.Origin != repair.OriginCompany {
				card.Tip = TipAboutPause
			}
		}
	}
	if record.Problem != "" {
		card.Why = append(card.Why, "Message from macOS: "+record.Problem)
	}
	if record.CanBeUndone() {
		card.Undo = &Undo{Label: "Undo", RecordID: record.ID}
	}
	done, isKnown := repair.Find(record.Repair)
	if record.State == repair.StateDone && record.Origin == repair.OriginAsked && isKnown && rules.AsksAboutAlone(done, now) {
		card.Question = &Question{About: string(record.Repair), Text: QuestionAboutAlone(record.Repair)}
	}
	return card
}

// repairedToday returns a line for each successful repair since midnight.
func repairedToday(records []repair.Record, now time.Time) []Repaired {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	lines := []Repaired{}
	for _, record := range records {
		helped := record.State == repair.StateDone ||
			record.State == repair.StateUndone && (record.Reason == repair.ReasonOldWayWorks || record.Reason == repair.ReasonOtherNetwork)
		if !helped || record.StartedUnixSeconds < midnight || record.Repair == repair.OpenSignInPage {
			continue
		}
		lines = append(lines, Repaired{Text: Line(record), UnixSeconds: record.StartedUnixSeconds})
	}
	return lines
}

// Line describes a repair in one line for the list of repairs and for the log.
func Line(record repair.Record) string {
	words := wordsOfRepairs[record.Repair]
	switch record.State {
	case repair.StateWorking:
		return words.working
	case repair.StateNotDone:
		return "Deriba tried to " + orderOf(record.Repair) + ". " + wordsOfReasons[record.Reason]
	case repair.StateUndone:
		switch {
		case record.Reason != repair.ReasonAsked:
			return words.did + " " + wordsOfReasons[record.Reason]
		case record.Origin == repair.OriginCompany:
			// The company can undo only the repairs that it requested.
			return words.did + " You or your company undid the repair."
		}
		return words.did + " You undid the repair."
	}
	if record.Reason == repair.ReasonStays {
		return words.did + " " + wordsOfReasons[record.Reason]
	}
	if record.Repair == repair.OpenSignInPage {
		return words.did
	}
	// The duration of an interrupted repair is unknown.
	if record.IsDetour() || record.Reason == repair.ReasonInterrupted {
		return words.did + " " + words.done
	}
	return fmt.Sprintf("%s The connection returned after %s.", words.did, seconds(record.Seconds()))
}

func seconds(count int64) string {
	if count == 1 {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", count)
}

// reasons returns the technical facts for Card.Why.
func (input Input) reasons() []string {
	settings, reachability := input.Situation.Settings, input.Situation.Reachability
	servers := textfmt.JoinWithConjunction(settings.NameServers, "and")
	var reasons []string
	add := func(condition bool, format string, values ...any) {
		if condition {
			reasons = append(reasons, fmt.Sprintf(format, values...))
		}
	}
	add(settings.WiFiDevice != "" && !settings.WiFiIsOn, "Wi-Fi is turned off.")
	add(settings.HasOwnAddress, "This Mac did not receive an IP address from the router.")
	add(settings.Router != "" && !reachability.Router, "The router %s is not responding to pings.", settings.Router)
	add(settings.Router != "" && reachability.Router && !reachability.Works(), "The router %s responds to pings.", settings.Router)
	add(!reachability.Internet, "This Mac cannot connect to servers on the internet.")
	add(!reachability.Internet && reachability.InternetPastVPN, "This Mac can connect to the same servers without the VPN.")
	add(reachability.NeedsSignIn, "The network returned its own web page instead of the page that Deriba requested.")
	add(reachability.Internet && !reachability.NameServers && len(settings.NameServers) == 1, "The DNS server %s is not responding.", servers)
	add(reachability.Internet && !reachability.NameServers && len(settings.NameServers) > 1, "The DNS servers %s are not responding.", servers)
	add(reachability.Internet && reachability.NameServers && !reachability.Names, "The DNS server responds, but macOS cannot translate the names of websites into IP addresses.")
	add(reachability.BrokenIPv6, "Servers on the internet respond over IPv4 but not over IPv6.")
	for _, proxy := range settings.Proxies {
		add(!reachability.Proxies, "The proxy %s:%d is turned on, but it is not responding.", proxy.Host, proxy.Port)
	}
	if input.Diagnosis == nil {
		return reasons
	}
	if input.Diagnosis.Location != diagnosis.LocationNotMeasured {
		reasons = append(reasons, input.Diagnosis.Explanation...)
	}
	return append(reasons, input.Diagnosis.Observations...)
}
