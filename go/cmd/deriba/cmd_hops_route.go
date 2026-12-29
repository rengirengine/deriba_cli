package main

// This file contains the functions of `deriba hops` that read the routes to a target and describe their
// changes.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/textfmt"
)

// routeEntryKind describes how a route differs from the previous route.
type routeEntryKind string

const (
	routeEntryFirstRecord routeEntryKind = "first_record"
	// routeEntryRouteChanged is a route through other routers or with another number of hops.
	routeEntryRouteChanged routeEntryKind = "route_changed"
	// routeEntryAddressesAdded is the same route with additional addresses. A hop responded for the first time,
	// or it responded from an additional address because several routers share the traffic.
	routeEntryAddressesAdded routeEntryKind = "addresses_added"
	// routeEntryLengthChanged is a route through the same routers with a different number of routers that do not
	// respond. Deriba cannot determine whether such a route changed. With many VPNs, the number changes almost
	// every minute.
	routeEntryLengthChanged routeEntryKind = "length_changed"
)

// routeEntry is a route that was found in the time window of `deriba hops`, compared with the previous route.
type routeEntry struct {
	ObservedAtUnixSeconds int64          `json:"observed_at_unix_seconds"`
	Kind                  routeEntryKind `json:"kind"`
	// Descriptions contains one phrase for each difference, such as "the router at hop 4 changed from 192.0.2.1
	// to 192.0.2.9".
	Descriptions []string `json:"descriptions"`
	// DestinationHopNumber and Hops describe the new route.
	DestinationHopNumber *int               `json:"destination_hop_number"`
	Hops                 []pinglog.RouteHop `json:"hops"`
}

// readRoutes returns the routes to a target that were in effect after since (see pinglog.ReadRoutes). If
// there is no route, the error contains advice for the user.
func readRoutes(invocation *invocation, configuration *config.Configuration, target *config.TargetSection, since time.Time) ([]*pinglog.RouteRecord, error) {
	err := checkTargetIsMeasured(target)
	if err != nil {
		return nil, err
	}
	routes, err := pinglog.ReadRoutes(configuration.General.DataDirectory, target.Identifier, since)
	if err != nil {
		return nil, err
	}
	if len(routes) > 0 {
		return routes, nil
	}
	isMeasuringHops := target.Pace.RouteInterval > 0
	if !isMeasuringHops {
		return nil, fmt.Errorf("the probe %s of %s does not measure the routers along the path to the target. %s",
			target.ProbeName, target.Identifier, hopMeasuringAdvice(configuration, target))
	}
	return nil, fmt.Errorf("the routers along the path to %s have not been measured yet. %s",
		target.Identifier, measuringAdvice(invocation, []string{target.Identifier}))
}

// hopMeasuringAdvice recommends the probe type that measures routes with the IP version of the current probe.
// TCPPing, DNS and Curl support both IP versions, so the advice for them names both types.
func hopMeasuringAdvice(configuration *config.Configuration, target *config.TargetSection) string {
	description, _ := probe.DescribeType(configuration.Probes[target.ProbeName].Type)
	if description.IPVersion == 4 || description.IPVersion == 6 {
		typeName := hopProbeTypeName(description.IPVersion)
		return fmt.Sprintf("To measure the routers, set `probe = %s` in the section of this target (see `deriba probes %s`)", typeName, typeName)
	}
	return "To measure the routers, set `probe = Traceroute` for IPv4 or `probe = Traceroute6` for IPv6 in the section of this target " +
		"(see `deriba probes Traceroute`)"
}

func probeTypeMeasuresHops(typeName string) bool {
	description, err := probe.DescribeType(typeName)
	return err == nil && description.MeasuresHops
}

// routeAt returns the latest route that was found before moment. The second result is false if there is no
// such route. After the clock was set back, an earlier record can have a later time than the next one.
func routeAt(routes []*pinglog.RouteRecord, moment time.Time) (pinglog.Route, bool) {
	route := pinglog.Route{}
	isKnown := false
	for _, record := range routes {
		if !pinglog.TimeOfUnixSeconds(record.UnixSeconds).Before(moment) {
			continue
		}
		route = record.Route
		isKnown = true
	}
	return route, isKnown
}

// routeEntriesInWindow returns an entry for each change of the route in the window. routes can begin with the
// route before the window, with which the first entry is compared.
func routeEntriesInWindow(routes []*pinglog.RouteRecord, window timeWindow) []routeEntry {
	// An empty slice instead of nil makes the JSON value [] instead of null.
	entries := []routeEntry{}
	for index, record := range routes {
		observedAt := pinglog.TimeOfUnixSeconds(record.UnixSeconds)
		if observedAt.Before(window.start) || !observedAt.Before(window.end) {
			continue
		}
		entry := routeEntry{
			ObservedAtUnixSeconds: observedAt.Unix(),
			Kind:                  routeEntryFirstRecord,
			Descriptions:          []string{"the recorder determined the route for the first time"},
			DestinationHopNumber:  record.DestinationHopNumber,
			Hops:                  emptyWhenNil(record.Hops),
		}
		// After the clock was set back, the record before this one can have a later time.
		before, isKnown := routeAt(routes[:index], observedAt.Add(time.Nanosecond))
		if isKnown {
			differences := routeDifferences(before, record.Route)
			if len(differences) == 0 {
				continue
			}
			entry.Kind = kindOfRouteDifferences(differences)
			entry.Descriptions = describeRouteDifferences(differences)
		}
		entries = append(entries, entry)
	}
	return entries
}

type routeDifference struct {
	description string
	// changesRoute is true if the route leads through other routers or has another number of hops. It is false
	// if only new addresses appeared at the same hops.
	changesRoute bool
	// changesLength is true if only the number of routers that do not respond changed.
	changesLength bool
}

func kindOfRouteDifferences(differences []routeDifference) routeEntryKind {
	kind := routeEntryAddressesAdded
	for _, difference := range differences {
		if difference.changesRoute {
			return routeEntryRouteChanged
		}
		if difference.changesLength && len(differences) == 1 {
			kind = routeEntryLengthChanged
		}
	}
	return kind
}

func describeRouteDifferences(differences []routeDifference) []string {
	descriptions := []string{}
	for _, difference := range differences {
		descriptions = append(descriptions, difference.description)
	}
	return descriptions
}

// routeDifferences returns the differences between two consecutive routes. The difference of the target comes
// first, followed by the hops in ascending order.
func routeDifferences(before pinglog.Route, after pinglog.Route) []routeDifference {
	var differences []routeDifference
	targetDifference, targetDiffers := destinationDifference(before.DestinationHopNumber, after.DestinationHopNumber)
	if differsInSilentHops(before, after) {
		commonHopCount := min(len(before.Hops), len(after.Hops))
		before.Hops, after.Hops = before.Hops[:commonHopCount], after.Hops[:commonHopCount]
		targetDifference = routeDifference{
			description:   targetDifference.description + ", although the responding routers remained the same",
			changesLength: true,
		}
	}
	if targetDiffers {
		differences = append(differences, targetDifference)
	}
	// If the target had never responded, the previous route ended at the last hop that had responded. Additional
	// hops are then new information about the same route. If the end was known, additional hops mean a longer
	// route.
	routeEndWasKnown := before.DestinationHopNumber != nil
	for hopNumber := 1; hopNumber <= max(len(before.Hops), len(after.Hops)); hopNumber++ {
		var difference routeDifference
		differs := true
		switch {
		case hopNumber > len(before.Hops):
			difference = addedHopDifference(after.Hops[hopNumber-1], routeEndWasKnown)
		case hopNumber > len(after.Hops):
			description := fmt.Sprintf("the router at hop %d (%s) is no longer on the route", hopNumber, describeHopAddresses(before.Hops[hopNumber-1].Addresses))
			difference = routeDifference{description: description, changesRoute: true}
		default:
			difference, differs = hopAddressDifference(hopNumber, before.Hops[hopNumber-1].Addresses, after.Hops[hopNumber-1].Addresses)
		}
		if differs {
			differences = append(differences, difference)
		}
	}
	return differences
}

// differsInSilentHops returns true if the target moved to another hop, all routers with a known address are
// still at the same hops, and the additional hops have never responded.
func differsInSilentHops(before pinglog.Route, after pinglog.Route) bool {
	if before.DestinationHopNumber == nil || after.DestinationHopNumber == nil || *before.DestinationHopNumber == *after.DestinationHopNumber {
		return false
	}
	shorter, longer := before.Hops, after.Hops
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	for index := range shorter {
		difference, _ := hopAddressDifference(index+1, before.Hops[index].Addresses, after.Hops[index].Addresses)
		if difference.changesRoute {
			return false
		}
	}
	return !slices.ContainsFunc(longer[len(shorter):], func(hop pinglog.RouteHop) bool {
		return len(hop.Addresses) > 0
	})
}

// destinationDifference describes a change of the hop number of the target. A number is nil if it is unknown.
// The second result is false if the numbers are equal.
func destinationDifference(before *int, after *int) (routeDifference, bool) {
	switch {
	case before == nil && after == nil:
		return routeDifference{}, false
	case before == nil:
		description := fmt.Sprintf("the target responded for the first time, at hop %d", *after)
		return routeDifference{description: description}, true
	case after == nil:
		return routeDifference{description: "the hop number of the target is no longer known", changesRoute: true}, true
	case *before == *after:
		return routeDifference{}, false
	}
	description := fmt.Sprintf("the hop number of the target changed from %d to %d", *before, *after)
	return routeDifference{description: description, changesRoute: true}, true
}

// addedHopDifference describes a hop that the previous route did not contain. routeEndWasKnown is true if the
// previous route contained the hop number of the target.
func addedHopDifference(hop pinglog.RouteHop, routeEndWasKnown bool) routeDifference {
	if len(hop.Addresses) == 0 {
		description := fmt.Sprintf("the router at the new hop %d has not responded yet", hop.HopNumber)
		return routeDifference{description: description, changesRoute: routeEndWasKnown}
	}
	description := fmt.Sprintf("the router at the new hop %d has the address %s", hop.HopNumber, describeHopAddresses(hop.Addresses))
	return routeDifference{description: description, changesRoute: routeEndWasKnown}
}

// hopAddressDifference describes a change of the addresses of a hop that both routes contain. The second
// result is false if the addresses are equal.
func hopAddressDifference(hopNumber int, before []string, after []string) (routeDifference, bool) {
	var addedAddresses []string
	for _, address := range after {
		if !slices.Contains(before, address) {
			addedAddresses = append(addedAddresses, address)
		}
	}
	keepsAllAddresses := true
	for _, address := range before {
		if !slices.Contains(after, address) {
			keepsAllAddresses = false
		}
	}
	switch {
	case keepsAllAddresses && len(addedAddresses) == 0:
		// The order of the addresses is not significant.
		return routeDifference{}, false
	case len(before) == 0:
		description := fmt.Sprintf("the router at hop %d responded for the first time, from %s", hopNumber, describeHopAddresses(after))
		return routeDifference{description: description}, true
	case keepsAllAddresses:
		description := fmt.Sprintf("the router at hop %d also responds from %s", hopNumber, describeHopAddresses(addedAddresses))
		return routeDifference{description: description}, true
	}
	description := fmt.Sprintf("the router at hop %d changed from %s to %s", hopNumber, describeHopAddresses(before), describeHopAddresses(after))
	return routeDifference{description: description, changesRoute: true}, true
}

// describeHopAddresses joins the addresses of a hop, for example "192.0.2.1 and 192.0.2.2".
func describeHopAddresses(addresses []string) string {
	if len(addresses) == 0 {
		return "an unknown address"
	}
	return textfmt.JoinWithConjunction(addresses, "and")
}

// maximumPrintedRouteEntries limits the output of `deriba hops`. The JSON document contains all entries.
const maximumPrintedRouteEntries = 20

// printRouteEntries prints the number of route changes in the window and the latest entries. It omits entries
// in which only the number of routers that do not respond changed.
func printRouteEntries(invocation *invocation, allEntries []routeEntry) {
	changeCount := 0
	entries := []routeEntry{}
	for _, entry := range allEntries {
		if entry.Kind == routeEntryRouteChanged {
			changeCount++
		}
		if entry.Kind != routeEntryLengthChanged {
			entries = append(entries, entry)
		}
	}
	if changeCount == 0 {
		fmt.Fprintln(invocation.stdout, "\nThe route to the target did not change in this time window.")
	} else {
		fmt.Fprintf(invocation.stdout, "\nThe route to the target changed %s in this time window.\n", textfmt.Times(changeCount))
	}
	if len(entries) < len(allEntries) {
		printWrapped(invocation, "The number of routers that did not respond varied. "+
			"Deriba does not count this variation as a change to the route, because it cannot compare routers with an unknown IP address.")
	}
	if len(entries) == 0 {
		return
	}
	printedEntries := entries[max(len(entries)-maximumPrintedRouteEntries, 0):]
	if len(printedEntries) < len(entries) {
		fmt.Fprintf(invocation.stdout, "History of the route (the latest %d of %d entries, --json prints all of them):\n", len(printedEntries), len(entries))
	} else {
		fmt.Fprintln(invocation.stdout, "History of the route:")
	}
	for _, entry := range printedEntries {
		observedAt := localDateAndTime(entry.ObservedAtUnixSeconds)
		for index, description := range entry.Descriptions {
			if index > 0 {
				observedAt = strings.Repeat(" ", len(observedAt))
			}
			fmt.Fprintf(invocation.stdout, "  %s  %s\n", observedAt, description)
		}
	}
}
