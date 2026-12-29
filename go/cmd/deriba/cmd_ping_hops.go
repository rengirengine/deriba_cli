package main

import (
	"fmt"
	"slices"

	"deriba/internal/probe"
	"deriba/internal/record"
	"deriba/internal/textfmt"
)

const routerLossNote = "Many routers do not reply to all pings, although they forward your packets. " +
	"Lost pings at a router indicate a problem only if the routers behind it or the host also lose pings."

// pingHopResult contains the measurements of one hop for the route table of `deriba ping` and its --json
// output. Addresses is empty if the hop did not respond.
type pingHopResult struct {
	HopNumber int      `json:"hop_number"`
	Addresses []string `json:"addresses"`
	pingStatistics
}

// newPingHopResults summarizes the pings to each router on the route. Its slices are empty instead of nil, so
// that their JSON values are [].
func newPingHopResults(routers []probe.RouterMeasurement) []pingHopResult {
	results := []pingHopResult{}
	for _, router := range routers {
		results = append(results, pingHopResult{
			HopNumber:      router.HopNumber,
			Addresses:      emptyWhenNil(record.AnsweringAddresses(router.Pings)),
			pingStatistics: newPingStatistics(router.Pings),
		})
	}
	return results
}

// printPingRoutes prints one table per measured host with one row per hop. A hop that responded from several
// addresses has an additional row for each further address.
func printPingRoutes(invocation *invocation, results []pingResult) {
	columns := slices.Concat(hopAddressColumns, pingStatisticsColumns)
	for _, result := range results {
		if !result.IsRouteMeasured {
			// The host could not be measured. Its problem is printed below the
			// table of the hosts.
			continue
		}
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, describePingRoute(result))
		if len(result.Hops) == 0 {
			continue
		}
		var rows [][]string
		for _, hop := range result.Hops {
			rows = append(rows, hopRows(hop.HopNumber, hop.Addresses, pingStatisticsCells(hop.pingStatistics))...)
		}
		textfmt.Table(invocation.stdout, columns, rows)
	}
	if slices.ContainsFunc(results, func(result pingResult) bool { return len(result.Hops) > 0 }) {
		fmt.Fprintln(invocation.stdout)
		printWrapped(invocation, routerLossNote)
	}
}

func describePingRoute(result pingResult) string {
	hopNumberIsKnown := result.DestinationHopNumber != nil
	switch {
	case hopNumberIsKnown && *result.DestinationHopNumber == 1:
		return fmt.Sprintf("Route to %s: your packets reach the host without passing through a router.", result.Host)
	case hopNumberIsKnown:
		return fmt.Sprintf("Route to %s, which is at hop %d:", result.Host, *result.DestinationHopNumber)
	case len(result.Hops) > 0:
		return fmt.Sprintf("Route to %s up to the last router that responded, because the hop number of the host is unknown:", result.Host)
	}
	return fmt.Sprintf("Route to %s: Deriba could not determine the route, because the routers along the path did not respond.", result.Host)
}
