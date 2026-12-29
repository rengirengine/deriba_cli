package main

// This file prints the hops of a route as a table. The notes below the table explain where packet loss
// begins. `deriba ping` uses the same rows.

import (
	"fmt"
	"slices"
	"strconv"

	"deriba/internal/textfmt"
)

// hopAddressColumns are the first columns of all tables with hops.
var hopAddressColumns = []textfmt.Column{{Title: "hop", AlignRight: true}, {Title: "address"}}

// silentHopAddress is printed instead of an address if a hop did not respond to any ping.
const silentHopAddress = "(no response)"

// hopRows returns the row of a hop, which contains the hop number, the first address and the cells. Each
// further address from which the hop responded has its own row.
func hopRows(hopNumber int, addresses []string, cells []string) [][]string {
	if len(addresses) == 0 {
		addresses = []string{silentHopAddress}
	}
	rows := [][]string{append([]string{strconv.Itoa(hopNumber), addresses[0]}, cells...)}
	for _, furtherAddress := range addresses[1:] {
		rows = append(rows, []string{"", furtherAddress})
	}
	return rows
}

// hopsColumns are the columns of `deriba hops`. The last one contains lossStartMark in the row in which the
// packet loss begins.
var hopsColumns = slices.Concat(hopAddressColumns, statisticsColumns, []textfmt.Column{{Title: ""}})

const lossStartMark = "start of the packet loss"

// printHops prints a table with one row per hop and a last row for the target, followed by notes and the
// route changes.
func printHops(invocation *invocation, window timeWindow, document hopsDocument) {
	target := document.Target
	fmt.Fprintf(invocation.stdout, "Route to %s (%s)\n%s\n\n", target.TargetIdentifier, target.Host, describeWindow(window))
	var rows [][]string
	for _, hop := range document.Hops {
		var cells []string
		if hop.Problem == "" {
			cells = statisticsCells(hop.StatisticsDocument)
		}
		if document.lossStartsAt(hop) {
			cells = append(cells, lossStartMark)
		}
		rows = append(rows, hopRows(hop.HopNumber, hop.Addresses, cells)...)
	}
	rows = append(rows, targetHopRow(document))
	textfmt.Table(invocation.stdout, hopsColumns, rows)
	fmt.Fprintln(invocation.stdout)
	routeChangeNote := describeRouteChange(document.routeChange, target.part)
	printWrapped(invocation, routeChangeNote)
	printWrapped(invocation, describeLossStart(document))
	printWrapped(invocation, describeUnansweredHops(document))
	printWrapped(invocation, describeDomains(document))
	printWrapped(invocation, statisticsNote)
	if target.NotSent > 0 {
		printWrapped(invocation, unsentPingsNote)
	}
	if routeChangeNote == "" {
		printWrapped(invocation, describeNewTargets([]reportLine{target}))
	}
	printOtherMeasurements(invocation, []comparablePart{target.part})
	for _, line := range describeHopProblems(document.Hops) {
		fmt.Fprintf(invocation.stdout, "\n%s\n", line)
	}
	if target.Problem != "" {
		fmt.Fprintf(invocation.stdout, "\n%s: %s.\n", target.TargetIdentifier, target.Problem)
	}
	printRouteEntries(invocation, document.RouteEntries)
}

// describeHopProblems returns a line for each problem, as in "hops 1 and 2: this time window is too short."
// It omits the routers that have never responded, which are marked in the table.
func describeHopProblems(hops []hopLine) []string {
	var problems []string
	hopNumbers := map[string][]int{}
	for _, hop := range hops {
		if hop.Problem == "" || hop.Problem == problemOfSilentHop {
			continue
		}
		if len(hopNumbers[hop.Problem]) == 0 {
			problems = append(problems, hop.Problem)
		}
		hopNumbers[hop.Problem] = append(hopNumbers[hop.Problem], hop.HopNumber)
	}
	var lines []string
	for _, problem := range problems {
		lines = append(lines, describeHopNumbers(hopNumbers[problem])+": "+problem+".")
	}
	return lines
}

// targetHopRow returns the last row of the table, which contains the target. The hop number is "?" if it is
// unknown.
func targetHopRow(document hopsDocument) []string {
	hopNumber := "?"
	if document.DestinationHopNumber != nil {
		hopNumber = strconv.Itoa(*document.DestinationHopNumber)
	}
	row := append([]string{hopNumber, document.Target.Host + " (target)"}, statisticsCells(document.Target.StatisticsDocument)...)
	if document.lossStartsAtTarget() {
		row = append(row, lossStartMark)
	}
	return row
}

// lossStartsAt returns true if the packet loss begins at this router.
func (document hopsDocument) lossStartsAt(hop hopLine) bool {
	return document.LossStartsAtHopNumber != nil && *document.LossStartsAtHopNumber == hop.HopNumber
}

// lossStartsAtTarget returns true if the target loses pings and the packet loss does not begin at a router.
func (document hopsDocument) lossStartsAtTarget() bool {
	return isLoss(document.Target.LossPercent) && !document.hasUnknownLossStart() &&
		!slices.ContainsFunc(document.Hops, document.lossStartsAt)
}

// describeLossStart describes the location at which the packet loss begins. The routers before this location
// may not respond. Therefore, the loss can also begin on the way to it. The result is empty if the target
// does not lose pings.
func describeLossStart(document hopsDocument) string {
	switch {
	case document.hasUnknownLossStart():
		return "Deriba could not determine where the packet loss of the target begins, because the results of at least one of the routers are missing for this time window."
	case document.lossStartsAtTarget():
		return "The packet loss begins at the target or between the last responding router and the target."
	case document.LossStartsAtHopNumber != nil:
		return fmt.Sprintf("The packet loss begins at the router at hop %d or on the path to it, because this router is the first with at least half of the packet loss of the target.",
			*document.LossStartsAtHopNumber)
	}
	return ""
}

// describeDomains names the domains of the routers. It returns an empty string if no router has a name. The
// full names are only in the JSON document, because they are too long for the table.
func describeDomains(document hopsDocument) string {
	var domains []string
	hopNumbers := map[string][]int{}
	for _, hop := range document.Hops {
		if hop.Domain == nil {
			continue
		}
		if len(hopNumbers[*hop.Domain]) == 0 {
			domains = append(domains, *hop.Domain)
		}
		hopNumbers[*hop.Domain] = append(hopNumbers[*hop.Domain], hop.HopNumber)
	}
	switch len(domains) {
	case 0:
		return ""
	case 1:
		numbers := hopNumbers[domains[0]]
		if len(numbers) == 1 {
			return fmt.Sprintf("The domain in the DNS name of the router at %s, %s, usually identifies the company that operates it.",
				describeHopNumbers(numbers), domains[0])
		}
		return fmt.Sprintf("The domain in the DNS names of the routers at %s, %s, usually identifies the company that operates them.",
			describeHopNumbers(numbers), domains[0])
	}
	var parts []string
	for _, domain := range domains {
		parts = append(parts, fmt.Sprintf("%s (%s)", domain, describeHopNumbers(hopNumbers[domain])))
	}
	return "The domains in the DNS names of the routers, " + textfmt.JoinWithConjunction(parts, "and") +
		", usually identify the companies that operate them."
}

// describeHopNumbers formats sorted hop numbers, as in "hop 2" or "hops 3 to 6 and 8".
func describeHopNumbers(numbers []int) string {
	if len(numbers) == 1 {
		return fmt.Sprintf("hop %d", numbers[0])
	}
	var parts []string
	for start := 0; start < len(numbers); {
		end := start
		for end+1 < len(numbers) && numbers[end+1] == numbers[end]+1 {
			end++
		}
		if end-start >= 2 {
			parts = append(parts, fmt.Sprintf("%d to %d", numbers[start], numbers[end]))
		} else {
			for _, number := range numbers[start : end+1] {
				parts = append(parts, strconv.Itoa(number))
			}
		}
		start = end + 1
	}
	return "hops " + textfmt.JoinWithConjunction(parts, "and")
}

// describeUnansweredHops explains the packet loss of routers that does not continue to the target. It returns
// an empty string if there are no such routers.
func describeUnansweredHops(document hopsDocument) string {
	var hopNumbers []string
	continuingLossPercent := document.Target.LossPercent
	for _, hop := range slices.Backward(document.Hops) {
		continuingLossPercent = lowerValue(hop.LossPercent, continuingLossPercent)
		isUnanswered := hop.Problem == problemOfSilentHop || isLoss(hop.LossPercent)
		isForwarding := continuingLossPercent != nil && !isLoss(continuingLossPercent)
		if isUnanswered && isForwarding {
			hopNumbers = append(hopNumbers, strconv.Itoa(hop.HopNumber))
		}
	}
	slices.Reverse(hopNumbers)
	const explanation = "Many routers limit the number of their replies, which does not affect your connection."
	switch len(hopNumbers) {
	case 0:
		return ""
	case 1:
		return "The router at hop " + hopNumbers[0] + " did not respond to all pings, although it forwarded your packets to the target. " + explanation
	}
	return "The routers at hops " + textfmt.JoinWithConjunction(hopNumbers, "and") +
		" did not respond to all pings, although they forwarded your packets to the target. " + explanation
}
