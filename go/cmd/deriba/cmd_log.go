package main

// This file contains `deriba log` and the hidden command `deriba answer`. The app uses `deriba answer` to
// save the answers to the questions of the card.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/textfmt"
	"deriba/internal/watch"
)

const logUsage = `usage: deriba log [--json]

List the repairs that Deriba made on this computer with their times and results,
starting with the latest repair. In the column "started by", you can see whether
you, your company or Deriba itself started the repairs. If you want to undo an
older repair, enter its ID from the column "record" after ` + "`deriba undo`" + `.

options:
  --json  print the repairs as JSON`

type logDocument struct {
	Repairs []loggedRepair `json:"repairs"`
}

type loggedRepair struct {
	CanBeUndone        bool          `json:"can_be_undone"`
	Origin             repair.Origin `json:"origin"`
	Reason             repair.Reason `json:"reason"`
	RecordID           string        `json:"record_id"`
	Repair             repair.ID     `json:"repair"`
	Seconds            int64         `json:"seconds"`
	StartedUnixSeconds int64         `json:"started_unix_seconds"`
	State              repair.State  `json:"state"`
	Text               string        `json:"text"`
}

func runLog(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("log")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, logUsage, problem)
	}
	desk, err := openDeskOfUser(context.Background(), invocation)
	if err != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: %v\n", err)
	}
	records, err := desk.crew.Records()
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	document := logDocument{Repairs: []loggedRepair{}}
	for _, record := range records {
		document.Repairs = append(document.Repairs, loggedRepair{
			CanBeUndone: record.CanBeUndone(), Origin: record.Origin, Reason: record.Reason, RecordID: record.ID,
			Repair: record.Repair, Seconds: record.Seconds(), StartedUnixSeconds: record.StartedUnixSeconds,
			State: record.State, Text: watch.DescribeRepair(record),
		})
	}
	if *outputJSON {
		return printJSON(invocation, document)
	}
	if len(document.Repairs) == 0 {
		fmt.Fprintln(invocation.stdout, "Deriba has not made any repairs on this computer.")
		return exitSuccess
	}
	rows := make([][]string, 0, len(document.Repairs))
	for _, logged := range document.Repairs {
		rows = append(rows, []string{localClock(logged.StartedUnixSeconds), originInWords(logged.Origin), logged.RecordID, logged.Text})
	}
	textfmt.Table(invocation.stdout, []textfmt.Column{{Title: "time"}, {Title: "started by"}, {Title: "record"}, {Title: "result"}}, rows)
	return exitSuccess
}

func originInWords(origin repair.Origin) string {
	switch origin {
	case repair.OriginAlone:
		return "Deriba"
	case repair.OriginCompany:
		return "your company"
	}
	return "you"
}

const answerUsage = `usage: deriba answer QUESTION yes|no

Answer the question that ` + "`deriba --json`" + ` prints in the field "question".
QUESTION is the value of its field "about", such as harmless or continue.`

func runAnswer(invocation *invocation, arguments []string) int {
	words, problem := parseFlags(newFlagSet("answer"), arguments)
	if problem == nil && (len(words) != 2 || !slices.Contains([]string{"yes", "no"}, words[1])) {
		problem = newUsageProblem("answer requires the QUESTION, followed by yes or no")
	}
	if problem == nil && !slices.Contains([]string{card.AboutHarmless, card.AboutRecorder, card.AboutContinue}, words[0]) {
		problem = checkRepairName(strings.TrimPrefix(words[0], card.AboutOffer))
	}
	if problem != nil {
		return printUsageProblem(invocation, answerUsage, problem)
	}
	desk, err := openRepairDesk(context.Background(), invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return desk.answer(words[0], words[1] == "yes")
}

// answer saves the answer to a question and prints its effect.
func (desk *repairDesk) answer(about string, isYes bool) int {
	if about == card.AboutRecorder {
		if !isYes {
			return exitSuccess
		}
		return runStart(desk.invocation, nil)
	}
	if !desk.mayChangeRules() {
		return printFailure(desk.invocation, "%s", onlyAdministrators)
	}
	offered, isAboutOffer := strings.CutPrefix(about, card.AboutOffer)
	isAboutAlone := about != card.AboutContinue && !isAboutOffer
	if isAboutAlone && isYes && desk.needsLicense() {
		return printFailure(desk.invocation, "automatic repairs require the full version of Deriba. %s", waysToLicense())
	}
	label, _ := card.ButtonOf(repair.ID(offered))
	resultOfYes := "Deriba will make this repair automatically in the future: " + label + ". Run `deriba log` to list all repairs."
	resultOfNo := "Deriba will ask for your permission before it makes this repair: " + label + "."
	change := func(rules *repair.Rules) { rules.DecideAlone(repair.ID(about), isYes) }
	switch {
	case about == card.AboutHarmless:
		resultOfYes = "Deriba will restart Wi-Fi, request a new IP address and clear the DNS cache automatically. Run `deriba log` to list all repairs."
		resultOfNo = "Deriba will ask for your permission before it restarts Wi-Fi, requests a new IP address or clears the DNS cache."
		change = func(rules *repair.Rules) { rules.HarmlessAlone = &isYes }
	case about == card.AboutContinue:
		change = func(rules *repair.Rules) {
			if isYes {
				rules.PausedUntilUnixSeconds = 0
			}
		}
	case isAboutOffer:
		resultOfYes, resultOfNo = "Deriba will offer this repair again: "+label+".", "Deriba will not offer this repair: "+label+"."
		change = func(rules *repair.Rules) {
			if isYes {
				rules.Permit(repair.ID(offered))
			}
		}
	}
	result := resultOfNo
	if isYes {
		result = resultOfYes
	}
	err := desk.rules.Update(desk.rulesPath, change)
	if err != nil {
		return printFailure(desk.invocation, "Deriba could not store your answer: %v", err)
	}
	now := time.Now()
	switch {
	case about != card.AboutContinue:
	case !isYes && desk.rules.IsPaused(now):
		result = card.SentenceOfPause(desk.rules.PauseEnd(), now)
	default:
		result = card.SentenceAfterPause(desk.rules, now)
	}
	fmt.Fprintln(desk.invocation.stdout, result)
	return exitSuccess
}
