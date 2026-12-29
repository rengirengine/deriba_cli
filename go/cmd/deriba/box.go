package main

// This file responds to texts of the user, for example from `deriba ask`. Each response is a card.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/company"
	"deriba/internal/recorder"
	"deriba/internal/repair"
	"deriba/internal/system"
	"deriba/internal/watch"
)

// errNoAssistant is returned if no LLM is available.
var errNoAssistant = errors.New("neither Claude nor ChatGPT is connected")

// findAssistants returns the available LLMs in the order in which they are asked. The error concerns only the
// settings of the user, and the result can contain other LLMs nevertheless. Tests replace this function.
//
// If isAutomatic is true, the question was not asked by the user. Such questions describe a current problem.
// Therefore, the server of the company receives them only from an office (see presentProblem).
var findAssistants = func(invocation *invocation, isAutomatic bool) ([]assistant.Assistant, error) {
	settings, settingsErr := assistant.ReadSettings(llmSettingsPath(invocation))
	var assistants []assistant.Assistant
	membership, err := company.ReadMembership(companyPath(invocation))
	state := company.ReadState(companyStatePath(invocation))
	service := assistant.Service(state.Service)
	switch {
	case service == "":
		// The company does not have an API key.
	case isAutomatic && !isInOffice(state, time.Now()):
	case err == nil:
		client := newCompanyClient(invocation, membership)
		assistants = append(assistants, assistant.NewCompany(service, membership.Server, membership.Token, client.HTTP))
	case worksForAllUsers(invocation) && state.Company != "":
		assistants = append(assistants, throughRecorder(invocation, service))
	}
	if key := settings.Key(); key != "" {
		assistants = append(assistants, assistant.New(key, llmLedger(invocation, settings)))
	}
	model := modelProgram(invocation)
	if model != "" {
		assistants = append(assistants, assistant.Apple{Program: model})
	}
	return assistants, settingsErr
}

// modelProgram returns the path of the program that sends requests to Apple's model. It is empty if the
// program is not installed.
func modelProgram(invocation *invocation) string {
	path := filepath.Join(filepath.Dir(invocation.paths.WiFiProgram.Path), "deriba-model")
	_, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return path
}

func llmSettingsPath(invocation *invocation) string {
	return filepath.Join(invocation.paths.OwnConfigurationDirectory.Path, "llm.json")
}

func llmLedger(invocation *invocation, settings assistant.Settings) assistant.Ledger {
	return assistant.Ledger{Directory: invocation.paths.OwnStateDirectory.Path, LimitDollars: settings.MonthlyLimitDollars}
}

// consult asks the LLMs one after another until one of them returns a usable response.
func consult(ctx context.Context, invocation *invocation, request assistant.Request) (assistant.Choice, error) {
	assistants, settingsErr := findAssistants(invocation, request.IsAutomatic)
	problem := cmp.Or(settingsErr, errNoAssistant)
	for _, present := range assistants {
		choice, err := recommendInTime(ctx, present, request)
		switch {
		case err == nil:
			return choice, nil
		case errors.Is(err, assistant.ErrUnavailable):
			// It is not an error if a Mac does not provide Apple's model.
		case errors.Is(problem, errNoAssistant) || !hasOwnTip(problem) || tipKindOf(err) != "":
			problem = err
		}
	}
	return assistant.Choice{}, problem
}

// hasOwnTip returns true if the user receives a specific message for the error instead of the message that
// Deriba did not receive a usable answer.
func hasOwnTip(err error) bool {
	return tipKindOf(err) != "" || errors.Is(err, assistant.ErrCompanyLimit) || isAboutAccount(err)
}

// isAboutAccount returns true if the account of the user at Anthropic or OpenAI does not have credit or has
// reached a limit.
func isAboutAccount(err error) bool {
	var accountError assistant.AccountError
	return errors.As(err, &accountError)
}

func recommendInTime(ctx context.Context, present assistant.Assistant, request assistant.Request) (assistant.Choice, error) {
	ctx, stop := context.WithTimeout(ctx, assistant.LongestQuestion)
	defer stop()
	return present.Recommend(ctx, request)
}

// respond returns the card for a text of the user.
func (desk *repairDesk) respond(ctx context.Context, text string) (card.Card, error) {
	input, err := desk.look(ctx)
	if err != nil {
		return card.Card{}, err
	}
	choice, isOrder := assistant.ReadWords(text, input.Now)
	if !isOrder && desk.needsLicense() {
		answer, err := desk.cardOf(ctx, input, assistant.Choice{})
		return withoutLicense(answer, "Asking questions in your own words"), err
	}
	if !isOrder {
		request := desk.requestOf(input, desk.newCard(input), text)
		request.Case.Previous = desk.lastExchange(input.Now)
		choice, err = consult(ctx, desk.invocation, request)
		if err == nil {
			// If this fails, only the context for the next question is missing.
			_ = desk.rememberExchange(input.Now, text, choice)
		}
	}
	if err != nil {
		present := desk.newCard(input)
		present.Question = nil
		present.Tip, present.TipKind = tipWithoutAssistant(err), tipKindOf(err)
		return present, nil
	}
	return desk.cardOf(ctx, input, choice)
}

func tipKindOf(err error) card.TipKind {
	switch {
	case errors.Is(err, assistant.ErrLimit):
		return card.TipLimit
	case errors.Is(err, assistant.ErrKey):
		return card.TipKey
	case errors.Is(err, assistant.ErrSettings):
		return card.TipSettings
	case errors.Is(err, errNoAssistant):
		return card.TipConnect
	}
	return ""
}

func tipWithoutAssistant(err error) string {
	switch tipKindOf(err) {
	case card.TipLimit:
		return "The costs of your questions to Claude and ChatGPT have reached your limit for this month. Increase the limit with `deriba llm limit DOLLARS`."
	case card.TipKey:
		return "Anthropic or OpenAI rejected your API key. Connect Claude or ChatGPT again with `deriba llm connect`."
	case card.TipSettings:
		return "The file with your API key is damaged. Connect Claude or ChatGPT again with `deriba llm connect`."
	case card.TipConnect:
		return "Without Claude or ChatGPT, Deriba understands only instructions such as \"pause until Monday\". If you want to ask questions in your own words, connect one of them with `deriba llm connect`."
	}
	if errors.Is(err, assistant.ErrCompanyLimit) {
		return "Your company has reached its monthly spending limit for questions to Claude and ChatGPT. Deriba shows the results of its own checks instead."
	}
	var accountError assistant.AccountError
	if errors.As(err, &accountError) {
		return accountError.Error() + ". Deriba shows the results of its own checks instead."
	}
	return "Deriba did not receive a usable answer to your question and shows the results of its own checks instead."
}

// cardOf returns the card for a choice. A change that an LLM proposes becomes a button or a question, unless
// it only restricts Deriba.
func (desk *repairDesk) cardOf(ctx context.Context, input card.Input, choice assistant.Choice) (card.Card, error) {
	present := desk.newCard(input)
	answer := card.Card{
		Headline: choice.Answer, IsBroken: present.IsBroken, RepairedToday: present.RepairedToday, State: card.StateQuiet, Why: present.Why,
	}
	if present.IsBroken {
		answer.State = card.StateOpen
	}
	label, risk := card.ButtonOf(choice.Repair)
	isOfUser := choice.Source == assistant.SourceWords
	switch choice.Action {
	case assistant.ActionRepair:
		if isOfUser {
			present.Question = nil
			return present, nil
		}
		answer.Action = &card.Action{Label: label, NeedsHelper: desk.needsHelper(input, choice.Repair), Repair: choice.Repair}
		answer.Risk = risk
	case assistant.ActionUndo:
		return desk.undoFromBox(ctx, input, answer, isOfUser)
	case assistant.ActionReport:
		return desk.reportFromBox(answer), nil
	case assistant.ActionRules:
		answer.Headline = strings.Join(card.SentencesOfRules(desk.rules, input.Now), "\n")
		answer.Tip = tipAboutProhibitions(desk.rules)
	case assistant.ActionAlone, assistant.ActionPause, assistant.ActionContinue, assistant.ActionNever, assistant.ActionOffer:
		if !desk.mayChangeRules() {
			answer.Headline = onlyAdministrators
			return answer, nil
		}
		return desk.decideAboutRules(input, answer, choice)
	}
	return answer, nil
}

// tipAboutProhibitions explains how to remove a rule of the user, or how to add one if there is none. Such rules
// have no effect if the company does not allow any repairs.
func tipAboutProhibitions(rules repair.Rules) string {
	if rules.OnlyAdvises() {
		return ""
	}
	for _, id := range rules.Never {
		// The file can contain a repair of a later version.
		if _, isKnown := repair.Find(id); isKnown {
			return "To allow a prohibited repair again, enter for example: " + assistant.OrderToAllow(id)
		}
	}
	return "To prohibit a repair, enter for example: never touch the VPN"
}

// decideAboutRules changes the rules or asks the user first. An LLM can misunderstand a text. Therefore, its
// proposals to permit more require a confirmation. Permission for automatic repairs always requires one.
func (desk *repairDesk) decideAboutRules(input card.Input, answer card.Card, choice assistant.Choice) (card.Card, error) {
	label, _ := card.ButtonOf(choice.Repair)
	isOfUser := choice.Source == assistant.SourceWords
	switch {
	case choice.Action == assistant.ActionAlone:
		answer.Question = &card.Question{About: string(choice.Repair), Text: card.QuestionAboutAlone(choice.Repair)}
	case choice.Action == assistant.ActionContinue && !isOfUser:
		answer.Question = &card.Question{About: card.AboutContinue, Text: "Do you want to end the pause of the automatic repairs?"}
	case choice.Action == assistant.ActionOffer && !isOfUser:
		answer.Question = &card.Question{About: card.AboutOffer + string(choice.Repair), Text: "May Deriba offer this repair again: " + label + "?"}
	default:
		return desk.changeRules(input, answer, choice)
	}
	return answer, nil
}

func (desk *repairDesk) needsHelper(input card.Input, id repair.ID) bool {
	entry, _ := repair.Find(id)
	return entry.Needs > input.Permission
}

// changeRules stores the choice in the rules of the user.
func (desk *repairDesk) changeRules(input card.Input, answer card.Card, choice assistant.Choice) (card.Card, error) {
	until, err := choice.End()
	if choice.Action == assistant.ActionPause && err != nil {
		return card.Card{}, err
	}
	err = desk.rules.Update(desk.rulesPath, func(rules *repair.Rules) {
		switch choice.Action {
		case assistant.ActionPause:
			if present := time.Unix(rules.PausedUntilUnixSeconds, 0); choice.Source != assistant.SourceWords && present.After(until) {
				// An LLM can misunderstand a text. Therefore, it cannot shorten a pause.
				until = present
			}
			rules.PausedUntilUnixSeconds = until.Unix()
		case assistant.ActionContinue:
			rules.PausedUntilUnixSeconds = 0
		case assistant.ActionNever:
			rules.Forbid(choice.Repair)
		default:
			rules.Permit(choice.Repair)
		}
	})
	label, _ := card.ButtonOf(choice.Repair)
	switch choice.Action {
	case assistant.ActionPause:
		answer.Headline = card.SentenceOfPause(until, input.Now)
		answer.Tip = "To end the pause, enter: continue"
	case assistant.ActionContinue:
		answer.Headline = card.SentenceAfterPause(desk.rules, input.Now)
		if !desk.rules.IsPaused(input.Now) {
			answer.Headline += " " + strings.Join(card.SentencesOfRules(desk.rules, input.Now), " ")
		}
	case assistant.ActionNever:
		answer.Headline = "Deriba will not make this repair: " + label + "."
		answer.Tip = "To allow this repair again, enter: " + assistant.OrderToAllow(choice.Repair)
	default:
		answer.Headline = "Deriba will offer this repair again: " + label + "."
		if !desk.rules.Offers(choice.Repair) {
			answer.Headline = "Your company does not allow this repair: " + label + "."
		}
	}
	return answer, err
}

// undoFromBox undoes the latest repair if the user entered the command. If an LLM proposed it, the card
// contains a button instead, because an LLM can misunderstand a text.
func (desk *repairDesk) undoFromBox(ctx context.Context, input card.Input, answer card.Card, isOfUser bool) (card.Card, error) {
	record, isFound := repair.Undoable(input.Records)
	if !isFound {
		answer.Headline = "Deriba did not find a repair that it can undo."
		return answer, nil
	}
	if !isOfUser {
		answer.Undo = &card.Undo{Label: "Undo", RecordID: record.ID}
		return answer, nil
	}
	_, err := desk.crew.Undo(ctx, record.ID, func(repair.Record) {})
	// If the undo failed, a background process repeats it.
	err = errors.Join(err, desk.tendWithoutDaemon())
	if err != nil {
		return card.Card{}, err
	}
	input, err = desk.look(ctx)
	return desk.newCard(input), err
}

// reportFromBox adds the report for the internet provider about the last 7 days.
func (desk *repairDesk) reportFromBox(answer card.Card) card.Card {
	if desk.needsLicense() {
		return withoutLicense(answer, "The report for your internet provider")
	}
	var text, problem bytes.Buffer
	printer := *desk.invocation
	printer.stdout, printer.stderr = &text, &problem
	exitCode := runOutages(&printer, []string{"--report"})
	switch {
	case exitCode != exitSuccess:
		answer.Headline = "Deriba could not create the report for your internet provider."
		answer.Result = completeSentence(strings.TrimPrefix(strings.TrimSpace(problem.String()), "deriba: "))
		return answer
	case !strings.HasPrefix(text.String(), titleOfReport):
		answer.Headline = "Deriba cannot create a report about the last 7 days."
		answer.Result = strings.Join(strings.Fields(text.String()), " ")
		return answer
	}
	answer.Headline = "Deriba created the report about the last 7 days for your internet provider."
	answer.Copy = &card.Copy{Label: "Copy the report", Text: text.String()}
	return answer
}

// These limits keep the request short. An LLM can obtain more data with the tools.
const (
	daysOfCase            = 3
	mostProblemsOfCase    = 10
	mostRepairsOfCase     = 5
	secondsOfShortTrouble = 5
)

// requestOf describes the current situation for an LLM.
func (desk *repairDesk) requestOf(input card.Input, present card.Card, text string) assistant.Request {
	now := input.Now
	reachability, settings := input.Situation.Reachability, input.Situation.Settings
	_, canUndo := repair.Undoable(input.Records)
	names := &assistant.Names{}
	desk.hideNames(names, settings)
	// Without recorded problems, the request contains only the results of the current checks.
	problems, _ := desk.problemsSince(now.AddDate(0, 0, -daysOfCase), now)
	request := assistant.Request{Now: now, Names: names, Case: assistant.Case{
		Text: text, Now: assistant.LocalTime(now), Weekday: now.Local().Weekday().String(),
		Card: assistant.CardCase{Headline: present.Headline, Advice: present.Advice, Reasons: present.Why},
		Connection: assistant.ConnectionCase{
			IsWiFi: settings.IsWiFi(), VPNIsConnected: len(settings.ConnectedVPNs()) > 0,
			RouterAnswers: reachability.Router, InternetAnswers: reachability.Internet,
			InternetAnswersPastVPN: reachability.InternetPastVPN, NamesAreFound: reachability.Names, NeedsSignIn: reachability.NeedsSignIn,
		},
		Problems: problems,
		// For an LLM, an empty list is clearer than null.
		PossibleRepairs: []assistant.PossibleRepair{},
		Repairs:         []assistant.PastRepair{},
		CanUndo:         canUndo,
		Rules:           card.SentencesOfRules(desk.rules, now),
	}}
	if input.CanInstallHelper {
		input.Permission = repair.PermissionOfRoot
	}
	for _, candidate := range card.Candidates(input) {
		does, risk := card.ButtonOf(candidate.ID)
		request.Case.PossibleRepairs = append(request.Case.PossibleRepairs, assistant.PossibleRepair{Repair: candidate.ID, Does: does, Risk: risk})
	}
	for _, record := range input.Records[:min(len(input.Records), mostRepairsOfCase)] {
		request.Case.Repairs = append(request.Case.Repairs, assistant.PastRepair{
			At: assistant.LocalTime(time.Unix(record.StartedUnixSeconds, 0)), Text: watch.DescribeRepair(record),
		})
	}
	request.Tools = desk.toolsFor(now)
	return request
}

// hideNames registers the names that must not be sent to an LLM.
func (desk *repairDesk) hideNames(names *assistant.Names, settings system.Settings) {
	for _, vpn := range settings.VPNs {
		names.Hide("VPN", vpn.Name)
	}
	for _, proxy := range settings.Proxies {
		names.Hide("proxy", proxy.Host)
	}
	if computer, err := os.Hostname(); err == nil {
		names.Hide("computer", computer)
		names.Hide("computer", strings.TrimSuffix(computer, ".local"))
	}
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return
	}
	for _, target := range configuration.MeasuredTargets() {
		names.Hide("server", target.Host)
	}
}

func (desk *repairDesk) problemsSince(start time.Time, end time.Time) ([]assistant.Problem, error) {
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return nil, err
	}
	facts, err := readFacts(desk.invocation, configuration, timeWindow{start: start, end: end}, recorder.Unrecorded{})
	if err != nil {
		return nil, err
	}
	problems := []assistant.Problem{}
	for _, incident := range slices.Backward(analysis.Outages(facts).Incidents) {
		if len(problems) == mostProblemsOfCase {
			break
		}
		if incident.DurationSeconds < secondsOfShortTrouble {
			continue
		}
		problems = append(problems, assistant.Problem{
			From: localTime(incident.StartUnixSeconds, secondLayout), To: localTime(incident.EndUnixSeconds, secondLayout),
			Kind: string(incident.Kind), Summary: incident.Summary,
		})
	}
	return problems, nil
}
