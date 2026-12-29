package main

import (
	"errors"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/suggest"
)

const fixUsage = `usage: deriba fix [REPAIR] [--json]

Let Deriba repair the internet connection without asking you first. Deriba
selects the repair that matches the current problem, and restores the previous
settings if the repair does not solve the problem within 60 seconds. With
` + "`deriba undo`" + `, you can restore these settings even after a successful repair.

To select the repair yourself, enter one of these names as REPAIR. Deriba
refuses repairs that do not match the current problem.
  open_sign_in_page   open the sign-in page of a public network
  turn_on_wifi        turn on Wi-Fi
  turn_off_proxy      turn off the proxy until it responds again
  renew_address       request a new IP address (requires the helper)
  restart_wifi        turn Wi-Fi off and on again
  disconnect_vpn      disconnect the VPN that blocks the internet connection
  clear_name_cache    clear the DNS cache of macOS (requires the helper)
  change_name_server  use the DNS servers of Cloudflare and Quad9 until your
                      own server responds again
  turn_off_ipv6       turn off IPv6 until it is working again

Install the helper, a small background program with administrator rights, with
` + "`sudo deriba helper install`" + `. Without --json, the exit status is 1 if the
connection still has a problem after the repair.

options:
  --json  print each step as one line of JSON`

func runFix(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("fix")
	outputJSON := flagSet.Bool("json", false, "")
	names, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(names) > 1 {
		problem = newUsageProblem("fix accepts only one REPAIR")
	}
	if problem == nil && len(names) == 1 {
		problem = checkRepairName(names[0])
	}
	if problem != nil {
		return printUsageProblem(invocation, fixUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	desk, err := openDeskOfUser(ctx, invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	var chosen repair.ID
	if len(names) == 1 {
		chosen = repair.ID(names[0])
	} else {
		input, err := desk.look(ctx)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		present := desk.newCard(input)
		if present.Action == nil {
			return printNothingToRepair(invocation, present, *outputJSON)
		}
		if present.Action.NeedsHelper {
			return printFailure(invocation, "%s", describeRepairError(repair.ErrPermission))
		}
		chosen = present.Action.Repair
	}
	if *outputJSON {
		err = desk.perform(ctx, chosen, desk.printStep)
	} else {
		err = desk.performAndPrint(ctx, chosen)
	}
	if err != nil {
		return printFailure(invocation, "%s", describeRepairError(err))
	}
	present, err := desk.printResult(ctx, *outputJSON)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if *outputJSON {
		return exitSuccess
	}
	return exitCodeOf(present)
}

func checkRepairName(name string) *usageProblem {
	_, isKnown := repair.Find(repair.ID(name))
	if isKnown {
		return nil
	}
	var names []string
	for _, entry := range repair.Table {
		names = append(names, string(entry.ID))
	}
	return newUsageProblem("unknown repair %q%s", name, suggest.DidYouMean(name, names))
}

func printNothingToRepair(invocation *invocation, present card.Card, outputJSON bool) int {
	if outputJSON {
		printJSONLine(invocation, present)
		return exitSuccess
	}
	printCard(invocation, present)
	return exitCodeOf(present)
}

// printStep prints the card of a repair that is still running. printResult prints the final card.
func (desk *repairDesk) printStep(record repair.Record) {
	if record.State == repair.StateWorking {
		printJSONLine(desk.invocation, card.OfRecord(record, desk.rules, time.Now()))
	}
}

const undoUsage = `usage: deriba undo [RECORD] [--json]

Restore the settings that Deriba changed during the latest repair. If this
repair cannot be undone, Deriba instead undoes an earlier temporary repair that
is still in effect, such as the change of the DNS server. To undo an older
repair, enter its ID, which ` + "`deriba log`" + ` prints in the column "record".

Deriba cannot undo a restart of Wi-Fi, a request for a new IP address or the
deletion of the DNS cache, because these repairs do not change any settings.

options:
  --json  print each step as one line of JSON`

func runUndo(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("undo")
	outputJSON := flagSet.Bool("json", false, "")
	names, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(names) > 1 {
		problem = newUsageProblem("undo accepts only one RECORD")
	}
	if problem != nil {
		return printUsageProblem(invocation, undoUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	desk, err := openDeskOfUser(ctx, invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	report := func(repair.Record) {}
	if *outputJSON {
		report = desk.printStep
	}
	_, err = desk.crew.Undo(ctx, strings.Join(names, ""), report)
	// If the undo failed, the recorder tries it again. If no recorder is running, a background process does
	// this.
	err = errors.Join(err, desk.tendWithoutDaemon())
	if err != nil {
		return printFailure(invocation, "%s", describeRepairError(err))
	}
	// The original problem may occur again after the undo. This does not change the exit code.
	_, err = desk.printResult(ctx, *outputJSON)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return exitSuccess
}
