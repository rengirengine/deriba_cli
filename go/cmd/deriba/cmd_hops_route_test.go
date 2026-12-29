package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"deriba/internal/pinglog"
)

// route returns a route with these hops. If destinationHopNumber is 0, the hop number of the target is
// unknown.
func route(destinationHopNumber int, hopAddresses ...[]string) pinglog.Route {
	route := pinglog.Route{Hops: []pinglog.RouteHop{}}
	if destinationHopNumber > 0 {
		route.DestinationHopNumber = &destinationHopNumber
	}
	for index, addresses := range hopAddresses {
		route.Hops = append(route.Hops, pinglog.RouteHop{HopNumber: index + 1, Addresses: addresses})
	}
	return route
}

func routeRecord(unixSeconds float64, route pinglog.Route) *pinglog.RouteRecord {
	return &pinglog.RouteRecord{UnixSeconds: unixSeconds, Route: route}
}

func windowBetween(startUnixSeconds int64, endUnixSeconds int64) timeWindow {
	return timeWindow{start: time.Unix(startUnixSeconds, 0), end: time.Unix(endUnixSeconds, 0)}
}

func TestRouteDifferences(t *testing.T) {
	silent := []string{}
	cases := []struct {
		name             string
		before           pinglog.Route
		after            pinglog.Route
		wantKind         routeEntryKind
		wantDescriptions []string
	}{
		{
			name:             "a hop answers from other addresses",
			before:           route(3, []string{"a"}, []string{"b"}),
			after:            route(3, []string{"a"}, []string{"c", "d"}),
			wantKind:         routeEntryRouteChanged,
			wantDescriptions: []string{"the router at hop 2 changed from b to c and d"},
		},
		{
			name:             "a hop answers from a further address",
			before:           route(3, []string{"a"}, []string{"b"}),
			after:            route(3, []string{"a"}, []string{"b", "c"}),
			wantKind:         routeEntryAddressesAdded,
			wantDescriptions: []string{"the router at hop 2 also responds from c"},
		},
		{
			name:             "a silent hop answers for the first time",
			before:           route(3, []string{"a"}, silent),
			after:            route(3, []string{"a"}, []string{"b"}),
			wantKind:         routeEntryAddressesAdded,
			wantDescriptions: []string{"the router at hop 2 responded for the first time, from b"},
		},
		{
			name:             "the target answers for the first time",
			before:           route(0, []string{"a"}, []string{"b"}),
			after:            route(3, []string{"a"}, []string{"b"}),
			wantKind:         routeEntryAddressesAdded,
			wantDescriptions: []string{"the target responded for the first time, at hop 3"},
		},
		{
			name:             "the route to a target that has never answered grows",
			before:           route(0, []string{"a"}),
			after:            route(0, []string{"a"}, silent, []string{"c"}),
			wantKind:         routeEntryAddressesAdded,
			wantDescriptions: []string{"the router at the new hop 2 has not responded yet", "the router at the new hop 3 has the address c"},
		},
		{
			name:             "the route becomes longer",
			before:           route(2, []string{"a"}),
			after:            route(3, []string{"a"}, []string{"b"}),
			wantKind:         routeEntryRouteChanged,
			wantDescriptions: []string{"the hop number of the target changed from 2 to 3", "the router at the new hop 2 has the address b"},
		},
		{
			name:     "the route becomes shorter",
			before:   route(4, []string{"a"}, []string{"b"}, silent),
			after:    route(2, []string{"a"}),
			wantKind: routeEntryRouteChanged,
			wantDescriptions: []string{"the hop number of the target changed from 4 to 2", "the router at hop 2 (b) is no longer on the route",
				"the router at hop 3 (an unknown address) is no longer on the route"},
		},
		{
			name:             "the route has more silent routers",
			before:           route(3, []string{"a"}, silent),
			after:            route(5, []string{"a"}, silent, silent, silent),
			wantKind:         routeEntryLengthChanged,
			wantDescriptions: []string{"the hop number of the target changed from 3 to 5, although the responding routers remained the same"},
		},
		{
			name:             "the route has fewer silent routers",
			before:           route(4, []string{"a"}, []string{"b"}, silent),
			after:            route(3, []string{"a"}, []string{"b"}),
			wantKind:         routeEntryLengthChanged,
			wantDescriptions: []string{"the hop number of the target changed from 4 to 3, although the responding routers remained the same"},
		},
		{
			name:     "the route has more silent routers, and one router answers for the first time",
			before:   route(3, []string{"a"}, silent),
			after:    route(4, []string{"a"}, []string{"b"}, silent),
			wantKind: routeEntryAddressesAdded,
			wantDescriptions: []string{"the hop number of the target changed from 3 to 4, although the responding routers remained the same",
				"the router at hop 2 responded for the first time, from b"},
		},
		{
			name:     "the route has more silent routers behind another router",
			before:   route(2, []string{"a"}),
			after:    route(3, []string{"b"}, silent),
			wantKind: routeEntryRouteChanged,
			wantDescriptions: []string{"the hop number of the target changed from 2 to 3", "the router at hop 1 changed from a to b",
				"the router at the new hop 2 has not responded yet"},
		},
		{
			name:             "the hop number of the target becomes unknown",
			before:           route(2, []string{"a"}),
			after:            route(0, []string{"a"}),
			wantKind:         routeEntryRouteChanged,
			wantDescriptions: []string{"the hop number of the target is no longer known"},
		},
		{
			name:             "the addresses of a hop have another order",
			before:           route(2, []string{"a", "b"}),
			after:            route(2, []string{"b", "a"}),
			wantKind:         routeEntryAddressesAdded,
			wantDescriptions: []string{},
		},
	}
	for _, testCase := range cases {
		differences := routeDifferences(testCase.before, testCase.after)
		kind := kindOfRouteDifferences(differences)
		descriptions := describeRouteDifferences(differences)
		if kind != testCase.wantKind || !reflect.DeepEqual(descriptions, testCase.wantDescriptions) {
			t.Errorf("%s: got %s %q, want %s %q", testCase.name, kind, descriptions, testCase.wantKind, testCase.wantDescriptions)
		}
	}
}

func TestRouteAt(t *testing.T) {
	routes := []*pinglog.RouteRecord{
		routeRecord(1000, route(0, []string{"a"})),
		routeRecord(2000, route(3, []string{"a"}, []string{"b"})),
	}
	cases := []struct {
		unixSeconds  int64
		wantHopCount int
		wantIsKnown  bool
	}{
		// A route applies from its time onward, so a window that ends at this time does not contain it.
		{unixSeconds: 1000, wantHopCount: 0, wantIsKnown: false},
		{unixSeconds: 1001, wantHopCount: 1, wantIsKnown: true},
		{unixSeconds: 2000, wantHopCount: 1, wantIsKnown: true},
		{unixSeconds: 5000, wantHopCount: 2, wantIsKnown: true},
	}
	for _, testCase := range cases {
		got, isKnown := routeAt(routes, time.Unix(testCase.unixSeconds, 0))
		if isKnown != testCase.wantIsKnown || len(got.Hops) != testCase.wantHopCount {
			t.Errorf("route at %d: got %+v, %v", testCase.unixSeconds, got, isKnown)
		}
	}
}

// The clock was fast when the first route was recorded, and it was set back before the second one.
func TestRouteAtAfterTheClockWasSetBack(t *testing.T) {
	routes := []*pinglog.RouteRecord{
		routeRecord(8000, route(2, []string{"a"})),
		routeRecord(1000, route(2, []string{"b"})),
	}
	got, isKnown := routeAt(routes, time.Unix(2000, 0))
	if !isKnown || !reflect.DeepEqual(got, routes[1].Route) {
		t.Errorf("got the route %+v, %v, want the second one", got, isKnown)
	}
}

// The clock was fast when the route changed. After the correction, the recorder recorded the same route again.
func TestRouteEntriesAfterTheClockWasSetBack(t *testing.T) {
	routes := []*pinglog.RouteRecord{
		routeRecord(1000, route(2, []string{"a"})),
		routeRecord(8000, route(2, []string{"b"})),
		routeRecord(2000, route(2, []string{"b"})),
		routeRecord(2500, route(2, []string{"b"})),
	}
	entries := routeEntriesInWindow(routes, windowBetween(1500, 5000))
	if len(entries) != 1 || entries[0].ObservedAtUnixSeconds != 2000 || entries[0].Descriptions[0] != "the router at hop 1 changed from a to b" {
		t.Errorf("got the entries %+v, want the change at 2000", entries)
	}
}

func TestRouteEntriesInWindow(t *testing.T) {
	routes := []*pinglog.RouteRecord{
		routeRecord(1000, route(0, []string{"a"})),
		routeRecord(2000, route(3, []string{"a"}, []string{"b"})),
		routeRecord(3000, route(3, []string{"a"}, []string{"c"})),
	}
	entries := routeEntriesInWindow(routes, windowBetween(500, 5000))
	var got []string
	for _, entry := range entries {
		got = append(got, string(entry.Kind)+": "+strings.Join(entry.Descriptions, ", "))
	}
	want := []string{
		"first_record: the recorder determined the route for the first time",
		"addresses_added: the target responded for the first time, at hop 3, the router at the new hop 2 has the address b",
		"route_changed: the router at hop 2 changed from b to c",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got the entries %q, want %q", got, want)
	}

	// The first entry is compared with the route before the window. A window includes its start and excludes its
	// end.
	entries = routeEntriesInWindow(routes, windowBetween(2000, 3000))
	if len(entries) != 1 || entries[0].ObservedAtUnixSeconds != 2000 || entries[0].Kind != routeEntryAddressesAdded {
		t.Errorf("got the entries %+v, want the one of 2000", entries)
	}
	entries = routeEntriesInWindow(routes, windowBetween(3500, 4000))
	if entries == nil || len(entries) > 0 {
		t.Errorf("got the entries %#v, want an empty list", entries)
	}
}

func TestSilentRoutersAreNotARouteChange(t *testing.T) {
	silent := []string{}
	routes := []*pinglog.RouteRecord{
		routeRecord(1000, route(2, []string{"a"})),
		routeRecord(2000, route(4, []string{"a"}, silent, silent)),
		routeRecord(3000, route(3, []string{"a"}, silent)),
	}
	entries := routeEntriesInWindow(routes, windowBetween(1500, 5000))
	var output strings.Builder
	printRouteEntries(&invocation{stdout: &output}, entries)
	want := "\nThe route to the target did not change in this time window.\n" +
		"The number of routers that did not respond varied. Deriba does not count this variation as a change\n" +
		"to the route, because it cannot compare routers with an unknown IP address.\n"
	if output.String() != want {
		t.Errorf("printed %q, want %q", output.String(), want)
	}
	// A route change would limit the statistics of the table to the time after the change.
	window := windowBetween(1500, 5000)
	if change := latestRouteChange(routes, nil, comparablePart{selected: window, window: window}); change != nil {
		t.Errorf("got the change %+v, want none", change)
	}
	if len(entries) != 2 || entries[0].Kind != routeEntryLengthChanged || len(entries[0].Hops) != 3 {
		t.Errorf("got the entries %+v, want two with another length and with all hops", entries)
	}
}

func TestPrintedRouteEntriesAreLimited(t *testing.T) {
	var routes []*pinglog.RouteRecord
	for index := range 30 {
		address := []string{"a", "b"}[index%2]
		routes = append(routes, routeRecord(float64(1000+index), route(2, []string{address})))
	}
	var output strings.Builder
	printRouteEntries(&invocation{stdout: &output}, routeEntriesInWindow(routes, windowBetween(0, 5000)))
	requireContains(t, output.String(), "\nThe route to the target changed 29 times in this time window.\n",
		"History of the route (the latest 20 of 30 entries, --json prints all of them):\n")
	if strings.Count(output.String(), "hop 1 changed from") != 20 || strings.Contains(output.String(), "for the first time") {
		t.Errorf("printed entries:\n%s", output.String())
	}
}
