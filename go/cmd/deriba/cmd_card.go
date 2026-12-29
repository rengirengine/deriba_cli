package main

// This file contains `deriba` without a command. It prints the card, which shows the most important problem,
// the repair with its risk and at most one question.

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/card"
	"deriba/internal/diagnosis"
	"deriba/internal/pinglog"
	"deriba/internal/recorder"
	"deriba/internal/repair"
)

const cardUsage = `usage: deriba [--json]

Check your internet connection. If Deriba finds a problem that it can repair, it
describes the risk of the repair and asks for your permission. Enter y to start
the repair, n to refuse it, or "why" to read the reasons for the result.

You can also describe a problem in your own words, or enter an instruction such
as "pause until Monday" (see ` + "`deriba help ask`" + `).

If the input or the output is not a terminal, Deriba prints the command for the
repair instead of a question. The exit status is 1 if the connection has a
problem. With --json, the exit status is 0, and the field is_broken contains the
result.

options:
  --json  print the result as JSON`

func runCard(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, cardUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	desk, err := openDeskOfUser(ctx, invocation)
	if err != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: %v\n", err)
	}
	input, err := desk.look(ctx)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	present := desk.newCard(input)
	if *outputJSON {
		return printJSON(invocation, present)
	}
	if !isInteractive(invocation) {
		printCard(invocation, present)
		return exitCodeOf(present)
	}
	return desk.talk(ctx, present)
}

// timeOfLeftToDo is how long the card shows an instruction to restore a setting manually. This time is longer
// than for other results, because the setting is still changed.
const timeOfLeftToDo = time.Hour

// newCard returns the card for the input. If a website does not respond, it adds the start of the problem. If
// the latest repair could not restore a setting, it adds the instruction for the user.
func (desk *repairDesk) newCard(input card.Input) card.Card {
	if input.Diagnosis != nil && input.Diagnosis.Cause == diagnosis.CauseTarget {
		input.SilentSince = desk.startOfSilence(card.FailingTargets(input.Diagnosis.Targets))
	}
	present := card.New(input)
	if present.Result == "" && len(input.Records) > 0 && input.Now.Unix()-input.Records[0].EndedUnixSeconds < int64(timeOfLeftToDo.Seconds()) {
		present.Result = input.Records[0].LeftToDo()
	}
	return present
}

// startOfSilence returns the time since which none of the targets in the state down has responded. The result
// is zero if this time is unknown.
func (desk *repairDesk) startOfSilence(targets []analysis.DiagnoseTargetDocument) time.Time {
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return time.Time{}
	}
	directory := configuration.General.DataDirectory
	unrecorded, unrecordedErr := recorder.ReadUnrecorded(directory)
	history, err := pinglog.ReadSilences(directory, time.Now())
	if unrecordedErr != nil || err != nil {
		return time.Time{}
	}
	history.Add(unrecorded.Records...)
	starts := map[string]float64{}
	for _, silence := range history.Silences {
		if silence.EndedUnixSeconds == nil {
			starts[silence.TargetIdentifier] = silence.StartedUnixSeconds
		}
	}
	latest := 0.0
	for _, target := range targets {
		if target.State != diagnosis.StateDown {
			continue
		}
		start, isKnown := starts[target.TargetIdentifier]
		if !isKnown {
			return time.Time{}
		}
		latest = max(latest, start)
	}
	if latest == 0 {
		return time.Time{}
	}
	return time.Unix(int64(latest), 0)
}

func exitCodeOf(present card.Card) int {
	if present.IsBroken {
		return exitFailure
	}
	return exitSuccess
}

// isInteractive returns true if the user can read a question and answer it. It is a variable so that tests
// can replace it.
var isInteractive = func(invocation *invocation) bool {
	return isWindow(invocation.stdin) && isWindow(invocation.stdout)
}

// isWindow returns true for a terminal. Unlike isTerminal, it returns false for /dev/null.
func isWindow(stream any) bool {
	file, isFile := stream.(*os.File)
	if !isFile {
		return false
	}
	_, err := readWindowSize(file)
	return err == nil
}

// printCard prints the card without asking a question, for example if the output is a file.
func printCard(invocation *invocation, present card.Card) {
	printTopForShell(invocation, present, "deriba fix")
	if present.IsBroken || present.State == card.StateOpen {
		printReasons(invocation, present)
	}
	printRepairedToday(invocation, present)
}

// printTopForShell prints the top of the card for a command that ends without asking for input. The argument
// command makes the offered repair.
func printTopForShell(invocation *invocation, present card.Card, command string) {
	tip := tipForShell(invocation, present.Tip)
	present.Tip = ""
	printTopOfCard(invocation, present)
	switch {
	case present.Action == nil:
	case present.Action.NeedsHelper:
		fmt.Fprintf(invocation.stdout, "Install the helper with `sudo deriba helper install`, then run `%s`.\n", command)
	default:
		fmt.Fprintf(invocation.stdout, "Run `%s` to make this repair.\n", command)
	}
	printWrapped(invocation, tip)
}

// orderInTip matches the order that a tip recommends, such as "enter: continue".
var orderInTip = regexp.MustCompile(`enter( for example)?: (.+)$`)

// tipForShell returns the tip for the output of a command that ends without asking for input. The user must
// then pass the order to `deriba ask`.
func tipForShell(invocation *invocation, tip string) string {
	return orderInTip.ReplaceAllString(tip, `run$1: `+sudoForRules(invocation)+`deriba ask "$2"`)
}

// sudoForRules returns the beginning of a command that changes the rules. Only root can change rules that
// apply to all users.
func sudoForRules(invocation *invocation) string {
	if rulesApplyToAllUsers(invocation) {
		return "sudo "
	}
	return ""
}

func printTopOfCard(invocation *invocation, present card.Card) {
	for _, text := range []string{present.Headline, present.Result, present.Advice, offerOf(present)} {
		for line := range strings.Lines(text) {
			printWrapped(invocation, strings.TrimSpace(line))
		}
	}
	if present.Copy != nil {
		fmt.Fprintf(invocation.stdout, "\n%s\n", strings.TrimSpace(present.Copy.Text))
	}
	if present.Undo != nil {
		fmt.Fprintln(invocation.stdout, "Run `deriba undo` to undo the repair.")
	}
	if present.Tip != "" {
		printWrapped(invocation, present.Tip)
	}
}

// offerOf names the offered repair before its risk. Otherwise, the user could relate the risk to the problem.
// The result is empty if Deriba does not offer a repair.
func offerOf(present card.Card) string {
	if present.Action == nil {
		return ""
	}
	label, condition := present.Action.Label, ""
	if present.Action.NeedsHelper {
		condition = " if you install the helper, a small background program with administrator rights"
	}
	return "Deriba can " + strings.ToLower(label[:1]) + label[1:] + condition + ". " + present.Risk
}

func printReasons(invocation *invocation, present card.Card) {
	if len(present.Why) == 0 {
		return
	}
	fmt.Fprintln(invocation.stdout, "\nReasons:")
	for _, reason := range present.Why {
		printWrapped(invocation, "- "+reason)
	}
}

func printRepairedToday(invocation *invocation, present card.Card) {
	if len(present.RepairedToday) == 0 {
		return
	}
	fmt.Fprintln(invocation.stdout, "\nRepairs since midnight:")
	for _, line := range present.RepairedToday {
		printWrapped(invocation, localClock(line.UnixSeconds)+"  "+line.Text)
	}
}

// talk prints the card and processes the input of the user until the user exits.
func (desk *repairDesk) talk(ctx context.Context, present card.Card) int {
	lines := bufio.NewScanner(desk.invocation.stdin)
	printTopOfCard(desk.invocation, present)
	printRepairedToday(desk.invocation, present)
	for {
		text, isOpen := desk.prompt(ctx, lines, present)
		if !isOpen {
			return exitCodeOf(present)
		}
		isAsked := present.Action != nil || present.Question != nil
		switch word := strings.ToLower(strings.Trim(text, " \t.!?")); {
		case word == "" && !isAsked:
			return exitCodeOf(present)
		case word == "":
			// Print the question again. Users press Enter to check whether the program is still running.
		case word == "why":
			printReasons(desk.invocation, present)
		case isAsked && (word == "y" || word == "yes"):
			if present.Action == nil {
				return desk.answer(present.Question.About, true)
			}
			next, exitCode := desk.agree(ctx, *present.Action)
			if next == nil {
				return exitCode
			}
			present = *next
		case isAsked && (word == "n" || word == "no"):
			if present.Action == nil {
				return desk.answer(present.Question.About, false)
			}
			if card.CanRepairAlone(desk.crew.Permission()) {
				fmt.Fprintln(desk.invocation.stdout, tipForShell(desk.invocation, card.TipAboutPause))
			}
			return exitCodeOf(present)
		default:
			// The error can be ignored. The card has already reported a damaged file, and perform reads the rules
			// again before a repair.
			_ = desk.readRulesAgain(ctx)
			next, err := desk.respond(ctx, text)
			if err != nil {
				return printFailure(desk.invocation, "%s", describeRepairError(err))
			}
			fmt.Fprintln(desk.invocation.stdout)
			printTopOfCard(desk.invocation, next)
			present = next
		}
	}
}

// prompt asks the question of the card, or for the description of a problem. The second result is false at
// the end of the input and after the user stopped the command.
func (desk *repairDesk) prompt(ctx context.Context, lines *bufio.Scanner, present card.Card) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	switch {
	case present.Action != nil:
		fmt.Fprintf(desk.invocation.stdout, "\n%s? Enter y or n: ", present.Action.Label)
	case present.Question != nil:
		fmt.Fprintf(desk.invocation.stdout, "\n%s Enter y or n: ", present.Question.Text)
	default:
		fmt.Fprint(desk.invocation.stdout, "\nDescribe a problem, enter an instruction, or press Enter to exit: ")
	}
	hasLine := make(chan bool, 1)
	go func() { hasLine <- lines.Scan() }()
	select {
	case isOpen := <-hasLine:
		if isOpen {
			return lines.Text(), true
		}
	case <-ctx.Done():
	}
	fmt.Fprintln(desk.invocation.stdout)
	return "", false
}

// agree performs the repair and returns the next card. If the repair fails or requires the helper, it returns
// nil and the exit status.
func (desk *repairDesk) agree(ctx context.Context, action card.Action) (*card.Card, int) {
	if action.NeedsHelper {
		fmt.Fprintln(desk.invocation.stdout)
		fmt.Fprintln(desk.invocation.stdout, "Install the helper with `sudo deriba helper install`, then run `deriba` again.")
		return nil, exitFailure
	}
	err := desk.performAndPrint(ctx, action.Repair)
	if err != nil {
		return nil, printFailure(desk.invocation, "%s", describeRepairError(err))
	}
	input, err := desk.look(context.WithoutCancel(ctx))
	if err != nil {
		return nil, printFailure(desk.invocation, "%v", err)
	}
	next := desk.newCard(input)
	printTopOfCard(desk.invocation, next)
	return &next, exitSuccess
}

// performAndPrint performs a repair and prints when it starts.
func (desk *repairDesk) performAndPrint(ctx context.Context, id repair.ID) error {
	return desk.perform(ctx, id, func(record repair.Record) {
		if record.State == repair.StateWorking {
			fmt.Fprintf(desk.invocation.stdout, "\n%s The repair can take up to a minute.\n\n", card.OfRecord(record, desk.rules, desk.crew.Own.Now()).Headline)
		}
	})
}

// printResult prints the card after a repair or an undo. It also does so after the user stopped the command,
// because the repair may have changed settings.
func (desk *repairDesk) printResult(ctx context.Context, outputJSON bool) (card.Card, error) {
	input, err := desk.look(context.WithoutCancel(ctx))
	if err != nil {
		return card.Card{}, err
	}
	present := desk.newCard(input)
	if outputJSON {
		printJSONLine(desk.invocation, present)
	} else {
		printCard(desk.invocation, present)
	}
	return present, nil
}
