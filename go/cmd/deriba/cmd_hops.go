package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"deriba/internal/config"
	"deriba/internal/history"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/record"
)

const hopsUsage = `usage: deriba hops TARGET [options]

If you want to find the router that slowed down your connection, use deriba hops
to compare the round-trip times to the routers before and during the slowdown.
Select the two periods with --since and --until. Deriba lists the IP addresses
of all responding routers along the path to the target, the round-trip times and
the packet loss, in the order in which the routers forward your packets. The
target is in the last row.

If the target loses pings, Deriba marks the first router with at least half of
the packet loss of the target. If the route changed during the time window,
Deriba uses only the measurements after the latest change, because other routers
forwarded your packets before it. The table is followed by the latest changes,
and the output of --json contains all of them.

The TARGET, a server in your configuration file such as Internet.Cloudflare,
must use a probe that also measures the routers, such as Traceroute. If the
time window began more than 30 days ago, Deriba can use only the statistics per
hour for this part, because it deletes the statistics per minute of the routers
after this time.

options:
  --last SPAN    length of the time window, such as 90m, 2d or 1w (default 24h)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --json         print the table and the changes to the route as JSON
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.

Run ` + "`deriba show TARGET --hop N`" + ` to draw a chart of the round-trip times to
the router at hop N.`

type hopsOptions struct {
	configurationPath string
	targetQuery       string
	window            timeWindow
	outputJSON        bool
}

// hopLine summarizes one hop over the time window.
type hopLine struct {
	HopNumber int `json:"hop_number"`
	// Addresses is empty and the file at DataFilePath does not exist if the hop has never responded.
	Addresses []string `json:"addresses"`
	// Names contains the DNS names of the addresses, and Domain is the domain of the first name. Many routers do
	// not have a name.
	Names        []string `json:"names"`
	Domain       *string  `json:"domain"`
	DataFilePath string   `json:"data_file_path"`
	record.StatisticsDocument
	// These values are the lowest ones of this hop, the later hops and the target. Routers can respond to pings
	// slowly or not at all while they forward other packets normally. Therefore, only values that continue to
	// the target describe the route. They are nil for a hop without measurements.
	ContinuingMedianMilliseconds *float64 `json:"continuing_median_milliseconds"`
	ContinuingLossPercent        *float64 `json:"continuing_loss_percent"`
	// Problem explains why the measurements could not be read. Otherwise, it is empty.
	Problem string `json:"problem"`
}

// problemOfSilentHop is the Problem of a hop without a history.
const problemOfSilentHop = "the router at this hop has never responded"

// hopsDocument is the JSON document of `deriba hops --json`. Its fields are declared in the alphabetical
// order of their JSON names.
type hopsDocument struct {
	// DestinationHopNumber is the hop number of the target at the end of the window. It is nil if the target has
	// never responded.
	DestinationHopNumber *int      `json:"destination_hop_number"`
	Hops                 []hopLine `json:"hops"`
	// LossStartsAtHopNumber is the hop number of the first router with at least half of the packet loss of the
	// target. Without such a router, it is the hop number of the target. It is nil if the target does not lose
	// pings or if the start of the loss is unknown (see hasUnknownLossStart).
	LossStartsAtHopNumber *int         `json:"loss_starts_at_hop_number"`
	RouteEntries          []routeEntry `json:"route_entries"`
	// RouteSinceUnixSeconds is the time of the latest change of the route, or nil if the route did not change in
	// the window. The statistics begin at this time, or at the next full hour if the minutes of the routers are
	// no longer stored.
	RouteSinceUnixSeconds  *int64     `json:"route_since_unix_seconds"`
	Target                 reportLine `json:"target"`
	WindowEndUnixSeconds   int64      `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds int64      `json:"window_start_unix_seconds"`
	routeChange            *routeChange
}

func runHops(invocation *invocation, arguments []string) int {
	options, problem := parseHopsOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, hopsUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	routes, err := readRoutes(invocation, configuration, target, options.window.start)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	route, isKnown := routeAt(routes, options.window.end)
	if !isKnown {
		return printFailure(invocation, "the recorder determined the route to %s for the first time at %s, after the end of this time window. Select a later time window",
			target.Identifier, localDateAndTime(int64(routes[0].UnixSeconds)))
	}
	ways, err := readMeasurementWays(configuration, options.window.start)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	entries := routeEntriesInWindow(routes, options.window)
	part := ways.comparablePart(target.Identifier, options.window)
	change := latestRouteChange(routes, ways.recorded.Networks, part)
	part = part.since(change).inKeptRows(time.Now())
	document := newHopsDocument(configuration, target, route, part)
	document.RouteEntries = entries
	document.addNames(probe.RouterNames{
		Path:   filepath.Join(configuration.General.DataDirectory, "names", "routers.json"),
		Lookup: lookupRouterName,
	})
	if change != nil {
		document.routeChange = change
		routeSince := change.at.Unix()
		document.RouteSinceUnixSeconds = &routeSince
	}
	if options.outputJSON {
		return printJSON(invocation, document)
	}
	printHops(invocation, options.window, document)
	return exitSuccess
}

func parseHopsOptions(invocation *invocation, arguments []string) (hopsOptions, *usageProblem) {
	flagSet := newFlagSet("hops")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "24h")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return hopsOptions{}, problem
	}
	if len(positionals) != 1 {
		return hopsOptions{}, targetCountProblem(invocation, "hops", *configurationPath)
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return hopsOptions{}, newUsageProblem("%v", err)
	}
	options := hopsOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		window:            window,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

// newHopsDocument summarizes the target and each hop of the route over a part of the window. It does not set
// the fields about the changes of the route.
func newHopsDocument(configuration *config.Configuration, target *config.TargetSection, route pinglog.Route, part comparablePart) hopsDocument {
	// The error is irrelevant, because the line contains the problem if the measurements of the target cannot be
	// read.
	targetLine, _ := newReportLine(configuration, target, part)
	document := hopsDocument{
		DestinationHopNumber:   route.DestinationHopNumber,
		Hops:                   []hopLine{},
		Target:                 targetLine,
		WindowEndUnixSeconds:   part.selected.end.Unix(),
		WindowStartUnixSeconds: part.selected.start.Unix(),
	}
	store := openHistory(configuration)
	for _, hop := range route.Hops {
		document.Hops = append(document.Hops, newHopLine(store, target.Identifier, hop, part.window))
	}
	document.addContinuingValues()
	return document
}

// lookupRouterName finds the DNS name of an address. If it is nil, the resolver of the system is used. Tests
// replace it.
var lookupRouterName probe.NameLookup

func (document *hopsDocument) addNames(names probe.RouterNames) {
	var addresses []string
	for _, hop := range document.Hops {
		addresses = append(addresses, hop.Addresses...)
	}
	found := names.Find(context.Background(), addresses, time.Now())
	for index := range document.Hops {
		hop := &document.Hops[index]
		for _, address := range hop.Addresses {
			name, hasName := found[address]
			if !hasName {
				continue
			}
			if len(hop.Names) == 0 {
				domain := probe.DomainOfName(name)
				hop.Domain = &domain
			}
			hop.Names = append(hop.Names, name)
		}
	}
}

// newHopLine summarizes one hop over the window. The first response of a hop creates its history. Therefore,
// the line of a hop that has never responded does not contain statistics.
func newHopLine(store *history.Store, targetIdentifier string, hop pinglog.RouteHop, window timeWindow) hopLine {
	line := hopLine{
		HopNumber:    hop.HopNumber,
		Addresses:    emptyWhenNil(hop.Addresses),
		Names:        []string{},
		DataFilePath: store.RouterPath(targetIdentifier, hop.HopNumber),
	}
	summary, err := store.SummarizeRouter(targetIdentifier, hop.HopNumber, window.start, window.end, time.Now())
	switch {
	case errors.Is(err, os.ErrNotExist):
		line.Problem = problemOfSilentHop
	case errors.Is(err, history.ErrOnlyHoursKept):
		line.Problem = errOnlyHoursKept.Error()
	case err != nil:
		line.Problem = err.Error()
	default:
		line.StatisticsDocument = summary.Document()
	}
	return line
}

// addContinuingValues sets the values of each hop that continue to the target and the hop number at which the
// loss begins. Almost every router at home loses a few pings per day, especially over Wi-Fi. Therefore, the
// loss begins at the first hop with a large part of it. A router without any response does not show whether
// packets were lost there, unless the later hops did not respond either.
func (document *hopsDocument) addContinuingValues() {
	medianMilliseconds := document.Target.MedianMilliseconds
	lossPercent := document.Target.LossPercent
	hasKnownLossStart := isLoss(lossPercent) && !document.hasUnknownLossStart()
	if hasKnownLossStart {
		document.LossStartsAtHopNumber = document.DestinationHopNumber
	}
	for index := range slices.Backward(document.Hops) {
		hop := &document.Hops[index]
		if hop.LossPercent == nil {
			continue
		}
		isSilentAlone := hop.MedianMilliseconds == nil && medianMilliseconds != nil
		medianMilliseconds = lowerValue(hop.MedianMilliseconds, medianMilliseconds)
		lossPercent = lowerValue(hop.LossPercent, lossPercent)
		hop.ContinuingMedianMilliseconds = medianMilliseconds
		hop.ContinuingLossPercent = lossPercent
		if hasKnownLossStart && !isSilentAlone && *lossPercent >= *document.Target.LossPercent/2 {
			document.LossStartsAtHopNumber = &hop.HopNumber
		}
	}
}

// hasUnknownLossStart returns true if the target loses pings and a router that responded before does not have
// measurements in this window. The loss can begin at this router. Routers that have never responded do not
// count, because the notes state that the loss begins at a hop or on the way to it.
func (document hopsDocument) hasUnknownLossStart() bool {
	return isLoss(document.Target.LossPercent) && slices.ContainsFunc(document.Hops, func(hop hopLine) bool {
		return hop.LossPercent == nil && hop.Problem != problemOfSilentHop
	})
}

// lowerValue returns the lower of two values. If one of them is unknown (nil), it returns the other one.
func lowerValue(first *float64, second *float64) *float64 {
	if first == nil || (second != nil && *second < *first) {
		return second
	}
	return first
}

// isLoss returns true for a packet loss that the tables do not round to 0.0.
func isLoss(lossPercent *float64) bool {
	return lossPercent != nil && *lossPercent >= 0.05
}
