package main

// This file prints the report of `deriba outages --report` for the internet provider. The report must not
// require knowledge of Deriba.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/probe"
	"deriba/internal/textfmt"
)

const titleOfReport = "Report on outages and packet loss of an internet connection"

// printProviderReport prints a report that the user can send to the internet provider. It contains the
// periods with a problem between the router and the internet. The report must describe only one network,
// because another network can have another provider. The argument wasElsewhere is true if the computer was
// also connected to other networks.
func printProviderReport(
	invocation *invocation, ways measurementWays, window timeWindow, document analysis.OutagesDocument, wasElsewhere bool,
) {
	var incidents []analysis.OutageIncidentDocument
	for _, incident := range document.Incidents {
		if incident.Location == diagnosis.LocationProvider {
			incidents = append(incidents, incident)
		}
	}
	otherPeriods := len(document.Incidents) - len(incidents)
	if len(document.Incidents) == 0 && printMissingMeasurements(invocation, window, document) {
		if wasElsewhere {
			printWrapped(invocation, otherNetworksNote)
		}
		return
	}
	if len(incidents) == 0 {
		printMissingReport(invocation, window, document, otherPeriods, wasElsewhere)
		return
	}
	downSeconds := 0.0
	for _, incident := range incidents {
		downSeconds += incident.DownSeconds
	}
	timeLayout := reportTimeLayout(window)
	fmt.Fprintln(invocation.stdout, titleOfReport)
	fmt.Fprintln(invocation.stdout)
	printWrapped(invocation, describeReportWindow(window, timeLayout))
	summary := fmt.Sprintf("Summary: The program Deriba measured this connection from a computer in the local network for %s of the time window. "+
		"It detected %s between the router of this network and the internet.",
		textfmt.Duration(int64(document.MeasuredSeconds)), describeIncidentCounts(incidents))
	if downSeconds > 0 {
		summary += fmt.Sprintf(" The connection was interrupted for %s in total.", exactDuration(downSeconds))
	}
	printWrapped(invocation, summary)
	if wasElsewhere {
		printWrapped(invocation, otherNetworksNote)
	}
	fmt.Fprintln(invocation.stdout, "\nOutages and periods of packet loss:")
	for index, incident := range incidents {
		number := fmt.Sprintf("%d. ", index+1)
		printIndented(invocation, "  "+number, describeProviderIncident(incident, timeLayout))
		if incident.Kind == outage.Outage && incident.DownSeconds < incident.DurationSeconds {
			for _, part := range incident.Outages {
				fmt.Fprintf(invocation.stdout, "%s- %s\n", strings.Repeat(" ", len(number)+2), describeReportPeriod(part, timeLayout))
			}
		}
	}
	fmt.Fprintln(invocation.stdout, "\nMethod:")
	for _, paragraph := range describeMethod(ways, window, document, otherPeriods) {
		printIndented(invocation, "  ", paragraph)
	}
}

const otherNetworksNote = "During the time window, the computer was also connected to other networks. The report describes only the network " +
	"to which the computer was connected at the end of the time window."

// printMissingReport explains why the report is empty.
func printMissingReport(invocation *invocation, window timeWindow, document analysis.OutagesDocument, otherPeriods int, wasElsewhere bool) {
	printWrapped(invocation, describeWindow(window)+": Deriba did not create a report, "+
		"because it did not locate any problems in the network of your internet provider.")
	if otherPeriods > 0 {
		printWrapped(invocation, fmt.Sprintf("Run `deriba outages` to see %s in which the problem occurred in another part of the connection or could not be located.",
			textfmt.Count(otherPeriods, "period")))
	}
	if wasElsewhere {
		printWrapped(invocation, otherNetworksNote)
	}
	if len(targetsOfLayer(document.Targets, diagnosis.LayerRouter)) == 0 {
		printWrapped(invocation, "To distinguish the problems in your local network from those of your internet provider, Deriba requires measurements of your router. "+
			"Add a target with host = _gateway, which stands for your router.")
	}
}

// printIndented prints a paragraph after a prefix and aligns the other lines with the first one.
func printIndented(invocation *invocation, prefix string, paragraph string) {
	for _, line := range textfmt.Wrap(paragraph, 100-len(prefix)) {
		fmt.Fprintln(invocation.stdout, prefix+line)
		prefix = strings.Repeat(" ", len(prefix))
	}
}

// reportTimeLayout returns the format of the times in the report. If the clocks changed in the window, each
// time contains its offset from UTC, because a single offset would be wrong for some of the times.
func reportTimeLayout(window timeWindow) string {
	_, nextChange := window.start.Local().ZoneBounds()
	if nextChange.IsZero() || nextChange.After(window.end) {
		return secondLayout
	}
	return secondWithOffsetLayout
}

func describeReportWindow(window timeWindow, timeLayout string) string {
	description := fmt.Sprintf("Time window: %s to %s.", window.start.Local().Format(timeLayout), window.end.Local().Format(timeLayout))
	if timeLayout == secondWithOffsetLayout {
		return description + " All times are local times with their offsets from UTC, because this offset changed during the time window."
	}
	return description + fmt.Sprintf(" All times are local times (UTC%s).", window.end.Local().Format("-07:00"))
}

// describeReportPeriod returns the times and the duration of a period, such as "2026-12-20 14:03:12 to
// 2026-12-20 14:05:00 (1 min 48 s)".
func describeReportPeriod(period analysis.OutagePeriodDocument, timeLayout string) string {
	return fmt.Sprintf("%s to %s (%s)", localTime(period.StartUnixSeconds, timeLayout), localTime(period.EndUnixSeconds, timeLayout),
		exactDuration(period.DurationSeconds))
}

// describeProviderIncident returns the sentences about one period: its kind and its times, the packet loss or
// the silence of the internet targets, and the replies of the router at the same time. If the targets were
// silent only during parts of an outage, the last sentence introduces the list of these parts.
func describeProviderIncident(incident analysis.OutageIncidentDocument, timeLayout string) string {
	kind := "Packet loss"
	if incident.Kind == outage.Outage {
		kind = "Outage"
	}
	description := kind + " from " + describeReportPeriod(incident.OutagePeriodDocument, timeLayout) + "."
	if incident.IsOngoing {
		description += " The problem had not ended when the report was created."
	}
	// Only measured targets count. A short outage can lie between two pings of a target with a long interval.
	targetCount := len(lossPercentsOfLayer(incident.Targets, diagnosis.LayerInternet))
	silence := describeSilence(targetCount)
	if incident.Kind == outage.Outage && incident.DownSeconds >= incident.DurationSeconds {
		return description + " " + silence + describeNearReplies(incident) + "."
	}
	targets := "targets"
	if targetCount == 1 {
		targets = "target"
	}
	description += fmt.Sprintf(" During this period, %s of the pings to the %s on the internet were lost%s.",
		percentInWords(incident.LossPercent), targets, describeNearReplies(incident))
	if incident.Kind != outage.Outage {
		return description
	}
	return description + fmt.Sprintf(" %s during the following times (%s in total):", silence, exactDuration(incident.DownSeconds))
}

// describeSilence returns a clause about targets on the internet that did not respond.
func describeSilence(targetCount int) string {
	switch targetCount {
	case 1:
		return "The target on the internet did not respond"
	case 2:
		return "Neither of the 2 targets on the internet responded"
	}
	return fmt.Sprintf("None of the %d targets on the internet responded", targetCount)
}

// describeNearReplies returns the clause about the replies of the router during a period, with a leading
// comma. If the router was not measured, the clause describes the device with the lowest packet loss in the
// local network. It is empty if Deriba did not measure a device in the local network either.
func describeNearReplies(incident analysis.OutageIncidentDocument) string {
	device := "the router of the local network"
	lossPercents := lossPercentsOfLayer(incident.Targets, diagnosis.LayerRouter)
	if len(lossPercents) == 0 {
		device = "another device in the local network"
		lossPercents = lossPercentsOfLayer(incident.Targets, diagnosis.LayerLocalNetwork)
	}
	if len(lossPercents) == 0 {
		return ""
	}
	// The lowest loss also determines the location of the problem, because the other targets may ignore pings or
	// be switched off.
	lowestLossPercent := slices.Min(lossPercents)
	if lowestLossPercent == 0 {
		return ", while " + device + " responded to all pings"
	}
	return fmt.Sprintf(", while %s lost %s of the pings", device, textfmt.PercentInWords(lowestLossPercent))
}

// lossPercentsOfLayer omits targets that were not measured during the period.
func lossPercentsOfLayer(targets []analysis.OutageIncidentTargetDocument, layer diagnosis.Layer) []float64 {
	var lossPercents []float64
	for _, target := range targets {
		if target.Layer == layer && target.LossPercent != nil {
			lossPercents = append(lossPercents, *target.LossPercent)
		}
	}
	return lossPercents
}

// describeMethod returns the paragraphs that explain how Deriba measured the connection and located the
// problems. The numbers are those of the packages outage and diagnosis.
func describeMethod(ways measurementWays, window timeWindow, document analysis.OutagesDocument, otherPeriods int) []string {
	paragraphs := []string{"Deriba sent requests (pings) to the following targets and recorded the number of lost pings per minute. " +
		"After three consecutive lost pings to a target, the program also recorded the exact times of the first lost ping and of the next reply."}
	var internetTargets, routers []string
	for _, target := range document.Targets {
		switch target.Layer {
		case diagnosis.LayerInternet:
			internetTargets = append(internetTargets, describeMeasuredHosts(ways, window, target)...)
		case diagnosis.LayerRouter:
			routers = append(routers, describeMeasuredHosts(ways, window, target)...)
		}
	}
	paragraphs = append(paragraphs, "Targets on the internet: "+textfmt.JoinWithConjunction(internetTargets, "and")+".")
	if len(routers) > 0 {
		paragraphs = append(paragraphs, "Router: "+textfmt.JoinWithConjunction(routers, "and")+".")
	}
	paragraphs = append(paragraphs, "Outages are periods of at least two ping intervals in which none of the targets on the internet responded. "+
		"They begin when the last of these targets stops responding and end with the first reply from one of them. "+
		"Periods of packet loss contain at least two minutes in which more than half of these targets lost at least two pings and at least 5% of their pings. "+
		"For the packet loss, Deriba considers only targets whose interval is at most five times as long as the shortest one. "+
		"Problems that were less than one minute apart, and minutes with packet loss that were up to five minutes apart, form one period."+
		describeMissingMinutes(document, reportTimeLayout(window)))
	nearDevice := "this router"
	if len(routers) == 0 {
		nearDevice = "at least one other device in the local network"
	}
	paragraphs = append(paragraphs, "The pings to the targets on the internet passed through the router of the local network. "+
		"During the listed periods, "+nearDevice+" responded normally or had less than half of the packet loss of the targets on the internet. "+
		"Therefore, the problem occurred between the router and the internet, either in a separate modem or in the network of the internet provider.")
	if otherPeriods > 0 {
		paragraphs = append(paragraphs, fmt.Sprintf("The report omits %s in which the problem occurred in another part of the connection or could not be located.",
			textfmt.Count(otherPeriods, "other period")))
	}
	return paragraphs
}

// describeMeasuredHosts returns the hosts of a target in the window and how Deriba measured each of them. A
// target has several hosts if the user changed it. The function describes _gateway and the types of the
// probes in words, because the reader does not know the configuration of Deriba.
func describeMeasuredHosts(ways measurementWays, window timeWindow, target analysis.OutageTargetDocument) []string {
	var hosts []string
	for _, way := range ways.during(target.TargetIdentifier, window) {
		host := way.Host
		if host == probe.GatewayHost {
			host = "the default gateway of the computer"
		}
		hosts = append(hosts, fmt.Sprintf("%s (%s at intervals of %s)", host, requestsOfProbe(way.ProbeType), intervalInWords(way.IntervalSeconds)))
	}
	return hosts
}

// requestsOfProbe names the requests that a type of probe sends to its targets.
func requestsOfProbe(probeType string) string {
	switch probeType {
	case "ICMP", "Traceroute":
		return "ICMP echo requests"
	case "ICMPv6", "Traceroute6":
		return "ICMPv6 echo requests"
	case "TCPPing":
		return "TCP connections"
	case "DNS":
		return "DNS queries"
	case "Curl":
		return "HTTP requests"
	}
	return "pings of the type " + probeType
}

// intervalInWords keeps the decimals of an interval under one minute, such as "1.5 seconds".
func intervalInWords(seconds float64) string {
	if seconds < 60 {
		return textfmt.ValueWithUnit(strconv.FormatFloat(seconds, 'f', -1, 64), "seconds")
	}
	return textfmt.Duration(int64(seconds))
}
