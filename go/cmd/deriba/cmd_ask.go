package main

import (
	"fmt"
	"strings"

	"deriba/internal/card"
)

const askUsage = `usage: deriba ask TEXT [--json]

Ask Deriba in your own words why your connection was slow, or whether a website
is available.
  deriba ask "Why was my connection interrupted at 3?"
  deriba ask "Is GitHub down?"

Claude or ChatGPT answers these questions if you or your company has connected
one of them (see ` + "`deriba help llm`" + `). Otherwise, Deriba uses the language model
of Apple Intelligence, which requires macOS 26 or later and must be turned on in
System Settings. This model cannot check whether a website is available.

You can also change the behavior of Deriba with instructions, which do not
require a language model.
  undo                    undo the latest repair
  pause until Monday      do not make automatic repairs until Monday, 08:00
  continue                end the pause of the automatic repairs
  never touch the VPN     never disconnect the VPN (enter wifi, dns, proxy or
                          ipv6 instead of VPN to prohibit other repairs)
  allow the VPN again     permit Deriba to offer this repair again
  what did I allow?       list the rules for repairs
  report                  create a report for your internet provider

Claude and ChatGPT can recommend one of the repairs of Deriba, but they cannot
run commands on your computer. Deriba asks for your permission before it makes
the recommended repair.

options:
  --json  print the answer as JSON`

func runAsk(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("ask")
	outputJSON := flagSet.Bool("json", false, "")
	// The App Store app sets this option without a purchase. The usage omits it, because it only locks functions.
	isUnlicensed := flagSet.Bool("unlicensed", false, "")
	words, problem := parseFlags(flagSet, arguments)
	text := strings.TrimSpace(strings.Join(words, " "))
	if problem == nil && text == "" {
		problem = newUsageProblem("ask requires a question or an instruction as TEXT, such as \"Why was my connection interrupted at 3?\"")
	}
	if problem != nil {
		return printUsageProblem(invocation, askUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	desk, err := openDeskOfUser(ctx, invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	desk.isUnlicensed = *isUnlicensed
	present, err := desk.respond(ctx, text)
	if err != nil {
		return printFailure(invocation, "%s", describeRepairError(err))
	}
	switch {
	case *outputJSON:
		return printJSON(invocation, present)
	case isInteractive(invocation) && (present.Action != nil || present.Question != nil):
		return desk.talk(ctx, present)
	}
	printAnswer(invocation, present)
	return exitSuccess
}

// printAnswer prints only the parts of the card that answer the question of the user.
func printAnswer(invocation *invocation, present card.Card) {
	command := ""
	if present.Action != nil {
		command = "deriba fix " + string(present.Action.Repair)
	}
	printTopForShell(invocation, present, command)
	if present.Question != nil {
		command := sudoForRules(invocation) + "deriba answer " + present.Question.About
		fmt.Fprintf(invocation.stdout, "%s Run `%s yes` to agree or `%s no` to refuse.\n", present.Question.Text, command, command)
	}
}
