package main

// This file prints the table of `deriba outages`.

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

var outageColumns = []textfmt.Column{
	{Title: "start"},
	{Title: "end"},
	{Title: "duration"},
	{Title: "interrupted"},
	{Title: "kind"},
	{Title: "loss %", AlignRight: true},
	{Title: "location"},
}

// secondLayout is the format of a local time with its date. The table uses one format for all days, so that
// its columns align. secondWithOffsetLayout also contains the offset from UTC.
const (
	secondLayout           = "2006-01-02 15:04:05"
	secondWithOffsetLayout = "2006-01-02 15:04:05 -07:00"
)

func localTime(unixSeconds float64, layout string) string {
	return pinglog.TimeOfUnixSeconds(unixSeconds).Local().Format(layout)
}

// exactDuration formats a duration with a precision of one second.
func exactDuration(seconds float64) string {
	return textfmt.DurationInTwoUnits(int64(math.Round(seconds)))
}

func placeOfLocation(location diagnosis.Location) string {
	switch location {
	case diagnosis.LocationProvider:
		return "internet provider"
	case diagnosis.LocationVPNOrProvider:
		return "VPN or provider"
	case diagnosis.LocationWiFi:
		return "Wi-Fi"
	case diagnosis.LocationLocalNetwork:
		return "local network"
	case diagnosis.LocationNotConnected:
		return "this computer"
	case diagnosis.LocationIPv4:
		return "IPv4"
	case diagnosis.LocationIPv6:
		return "IPv6"
	case diagnosis.LocationNameResolution:
		return "DNS server"
	case diagnosis.LocationDestination:
		return "targets"
	case diagnosis.LocationLoad:
		return "traffic of this computer"
	}
	return "unknown"
}

func targetsOfLayer(targets []analysis.OutageTargetDocument, layer diagnosis.Layer) []string {
	var targetIdentifiers []string
	for _, target := range targets {
		if target.Layer == layer {
			targetIdentifiers = append(targetIdentifiers, target.TargetIdentifier)
		}
	}
	return targetIdentifiers
}

func countIncidents(incidents []analysis.OutageIncidentDocument, kind outage.Kind) int {
	count := 0
	for _, incident := range incidents {
		if incident.Kind == kind {
			count++
		}
	}
	return count
}

// describeIncidentCounts returns the number of periods of each kind, such as "2 outages and 1 period of
// packet loss".
func describeIncidentCounts(incidents []analysis.OutageIncidentDocument) string {
	var counts []string
	outages := countIncidents(incidents, outage.Outage)
	if outages > 0 {
		counts = append(counts, textfmt.Count(outages, "outage"))
	}
	lossPeriods := countIncidents(incidents, outage.PacketLoss)
	if lossPeriods > 0 {
		counts = append(counts, textfmt.Count(lossPeriods, "period")+" of packet loss")
	}
	disconnections := countIncidents(incidents, outage.NotConnected)
	if disconnections > 0 {
		counts = append(counts, textfmt.Count(disconnections, "period")+" without a network connection")
	}
	return textfmt.JoinWithConjunction(counts, "and")
}

// printMissingMeasurements explains why Deriba cannot determine whether there were outages in the time
// window. It returns false if the measurements are sufficient.
func printMissingMeasurements(invocation *invocation, window timeWindow, document analysis.OutagesDocument) bool {
	internetTargets := targetsOfLayer(document.Targets, diagnosis.LayerInternet)
	switch {
	case len(document.Targets) == 0:
		printWrapped(invocation, missingTargetsAdvice)
	case len(internetTargets) == 0:
		printWrapped(invocation, "Deriba can detect outages only if it measures a server on the internet. "+
			"Add a target with a public IP address or host name below *** Targets *** in the configuration file.")
	case document.MeasuredSeconds == 0:
		printWrapped(invocation, describeWindow(window)+": Deriba did not measure any target on the internet during this time window. "+
			measuringAdvice(invocation, internetTargets)+".")
	default:
		return false
	}
	return true
}

// printOutageLog prints the periods as a table, followed by their events and by notes about the measurements.
func printOutageLog(invocation *invocation, window timeWindow, document analysis.OutagesDocument) {
	if printMissingMeasurements(invocation, window, document) {
		return
	}
	description := describeWindow(window)
	if len(document.Incidents) == 0 {
		printWrapped(invocation, description+": Deriba did not detect any outages or periods of packet loss.")
		fmt.Fprintln(invocation.stdout)
		printOutageFootnotes(invocation, document)
		return
	}
	printWrapped(invocation, fmt.Sprintf("%s: %s.", description, describeIncidentCounts(document.Incidents)))
	fmt.Fprintln(invocation.stdout)
	rows := make([][]string, 0, len(document.Incidents))
	var marks []timeline.Mark
	for _, incident := range document.Incidents {
		rows = append(rows, outageCells(incident))
		for _, mark := range incident.Marks {
			// An event can overlap two periods.
			if !slices.Contains(marks, mark) {
				marks = append(marks, mark)
			}
		}
	}
	textfmt.Table(invocation.stdout, outageColumns, rows)
	printMarks(invocation, "Events during these periods:", marks)
	fmt.Fprintln(invocation.stdout)
	printOutageFootnotes(invocation, document)
}

func outageCells(incident analysis.OutageIncidentDocument) []string {
	end := localTime(incident.EndUnixSeconds, secondLayout)
	if incident.IsOngoing {
		end = "in progress"
	}
	down := "-"
	if incident.Kind == outage.Outage {
		down = exactDuration(incident.DownSeconds)
	}
	return []string{
		localTime(incident.StartUnixSeconds, secondLayout),
		end,
		exactDuration(incident.DurationSeconds),
		down,
		strings.ReplaceAll(string(incident.Kind), "_", " "),
		percentOrDash(incident.LossPercent),
		placeOfLocation(incident.Location),
	}
}

// printOutageFootnotes prints the measured time, the limits of the measurements and the next steps.
func printOutageFootnotes(invocation *invocation, document analysis.OutagesDocument) {
	measured := fmt.Sprintf("Deriba measured the targets on the internet for %s of the time window.", textfmt.Duration(int64(document.MeasuredSeconds)))
	if document.DownSeconds > 0 {
		measured += fmt.Sprintf(" None of these targets responded for %s of the measured time.", exactDuration(document.DownSeconds))
	}
	if countIncidents(document.Incidents, outage.PacketLoss) > 0 {
		measured += " The start and the end of packet loss are accurate to one minute."
	}
	printWrapped(invocation, measured+describeMissingMinutes(document, secondLayout))
	hasLocation := func(location diagnosis.Location) bool {
		return slices.ContainsFunc(document.Incidents, func(incident analysis.OutageIncidentDocument) bool { return incident.Location == location })
	}
	if hasLocation(diagnosis.LocationUnknown) && len(targetsOfLayer(document.Targets, diagnosis.LayerRouter)) == 0 {
		printWrapped(invocation, "Deriba could not determine whether a problem was in your local network or in the network of your internet provider, "+
			"because it did not measure your router. Add a target with host = _gateway, which stands for your router.")
	}
	if hasLocation(diagnosis.LocationProvider) {
		printWrapped(invocation, "Run `deriba outages --report` to create a report that you can send to your internet provider (ISP).")
	}
}

// describeMissingMinutes returns the sentence about the part of the window whose minutes are no longer
// stored, with a leading space. It returns an empty text if the minutes of the whole window are stored.
func describeMissingMinutes(document analysis.OutagesDocument, timeLayout string) string {
	if document.OnlyHoursUntilUnixSeconds == nil {
		return ""
	}
	return fmt.Sprintf(" Before %s, the times of packet loss are accurate to one hour, because only the statistics per hour are still stored for this period. "+
		"The times of the outages are exact.", localTime(float64(*document.OnlyHoursUntilUnixSeconds), timeLayout))
}
