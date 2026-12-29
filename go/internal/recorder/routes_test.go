package recorder

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

// minuteWithRoute returns a minute in which each router of a target responded to twelve pings. The addresses
// of a hop are separated by commas, and "-" denotes a router that did not respond.
func minuteWithRoute(number int, destinationHopNumber int, hops ...string) record.Minute {
	target := record.TargetMinute{
		TargetIdentifier:     "Office",
		RouterCount:          len(hops),
		DestinationHopNumber: destinationHopNumber,
	}
	for index, hop := range hops {
		router := record.RouterMinute{HopNumber: index + 1}
		router.Sent = 12
		router.Lost = 12
		if hop != "-" {
			router.Addresses = strings.Split(hop, ",")
			router.Lost = 0
		}
		target.Routers = append(target.Routers, router)
	}
	return record.Minute{StartedAt: atSecond(60 * number), Targets: []record.TargetMinute{target}}
}

// describeRoute formats a route like the arguments of minuteWithRoute.
func describeRoute(route pinglog.Route) string {
	end := "?"
	if route.DestinationHopNumber != nil {
		end = fmt.Sprint(*route.DestinationHopNumber)
	}
	var hops []string
	for index, hop := range route.Hops {
		if hop.HopNumber != index+1 {
			return fmt.Sprintf("the hop %d at the index %d", hop.HopNumber, index)
		}
		if len(hop.Addresses) == 0 {
			hops = append(hops, "-")
		} else {
			hops = append(hops, strings.Join(hop.Addresses, ","))
		}
	}
	return strings.Join(append(hops, end), " ")
}

func TestTheRouteAfterEachMinute(t *testing.T) {
	steps := []struct {
		what   string
		minute record.Minute
		// want is empty if the route does not change.
		want string
	}{
		{"the route is not known yet", minuteWithRoute(0, 0), ""},
		{"the first route", minuteWithRoute(1, 4, "a", "-", "c"), "a - c 4"},
		{"the same route", minuteWithRoute(2, 4, "a", "-", "c"), ""},
		{"a silent router", minuteWithRoute(3, 4, "a", "-", "-"), ""},
		{"a router that answers for the first time", minuteWithRoute(4, 4, "a", "b", "c"), "a b c 4"},
		{"a second router", minuteWithRoute(5, 4, "a", "b2,b", "c"), ""},
		{"routers that share the traffic", minuteWithRoute(6, 4, "a", "b2,b", "c"), "a b,b2 c 4"},
		{"one of these routers", minuteWithRoute(7, 4, "a", "b2", "c"), ""},
		{"another router", minuteWithRoute(8, 4, "a", "x,y", "c"), "a x,y c 4"},
		{"an outage", minuteWithRoute(9, 0, "a", "-"), ""},
		{"a sweep that ended after the minute", minuteWithRoute(10, 4, "a"), ""},
		{"a longer route", minuteWithRoute(11, 5, "a", "x", "c", "d"), "a x,y c d 5"},
		{"a shorter route", minuteWithRoute(12, 2, "a"), "a 2"},
		{"the target is the router", minuteWithRoute(13, 1), "1"},
	}
	var routes routes
	for _, step := range steps {
		changes := routes.addMinute(step.minute)
		got := ""
		if len(changes) > 0 {
			got = describeRoute(changes[0].Route)
		}
		if got != step.want {
			t.Errorf("%s: got the route %q, want %q", step.what, got, step.want)
		}
	}
}

func TestTheRouteToATargetThatNeverAnswers(t *testing.T) {
	var routes routes
	for _, step := range []struct {
		minute record.Minute
		want   string
	}{
		{minuteWithRoute(0, 0, "a", "b"), "a b ?"},
		{minuteWithRoute(1, 0, "a", "b", "c"), "a b c ?"},
		{minuteWithRoute(2, 0, "a", "x"), "a x ?"},
	} {
		changes := routes.addMinute(step.minute)
		if len(changes) != 1 || describeRoute(changes[0].Route) != step.want {
			t.Errorf("minute %v: got %+v, want the route %q", step.minute.StartedAt, changes, step.want)
		}
	}
}

// Providers often replace a router in the middle of a minute. Initially, routers that share the traffic look
// the same. The statistics of the new router start at the time of the record. This time must not be the
// minute of the change.
func TestTheMinuteFromWhichANewRouterCounts(t *testing.T) {
	for _, c := range []struct {
		what string
		// answers is the number of responses of the hop in each minute.
		answers int
		// addresses contains the addresses of the hop in each minute.
		addresses []string
		want      []string
	}{
		{"a change between two minutes", 12, []string{"a", "x", "x"}, []string{"a from 0", "x from 2"}},
		{"a change within a minute", 12, []string{"a", "a,x", "x", "x"}, []string{"a from 0", "x from 2"}},
		{"a change after an outage", 12, []string{"a", "-", "-", "x"}, []string{"a from 0", "x from 4"}},
		{"a few pings on battery", 2, []string{"a", "a,x", "x", "x", "-", "x", "x", "x"}, []string{"a from 0", "x from 2"}},
		{"a router that returns", 12, []string{"a", "x", "a"}, []string{"a from 0", "x from 2", "a from 3"}},
		{"routers that share the traffic", 12, []string{"a", "a,x", "x,a", "x"}, []string{"a from 0", "a,x from 2"}},
		{"routers that share a few pings", 1, []string{"a", "x", "x", "a", "x", "x"}, []string{"a from 0", "a,x from 3"}},
		{"three routers that share the traffic", 2, []string{"a", "x", "y", "x,a"}, []string{"a from 0", "a,x,y from 3"}},
		{"a new router that does not stay", 2, []string{"a", "x", "a", "a"}, []string{"a from 0", "a,x from 2"}},
	} {
		var routes routes
		var got []string
		for number, addresses := range c.addresses {
			minute := minuteWithRoute(number, 2, addresses)
			minute.Targets[0].Routers[0].Sent = c.answers
			for _, change := range routes.addMinute(minute) {
				startedAt := pinglog.TimeOfUnixSeconds(change.UnixSeconds).Sub(atSecond(0)) / time.Minute
				got = append(got, fmt.Sprintf("%s from %d", strings.Join(change.Hops[0].Addresses, ","), startedAt))
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got the routes %q, want %q", c.what, got, c.want)
		}
	}
}

// The first minute of a longer or shorter route also contains pings to the routers of the previous route.
func TestTheMinuteFromWhichAnotherLengthCounts(t *testing.T) {
	for _, minutes := range [][]record.Minute{
		{minuteWithRoute(0, 3, "a", "b"), minuteWithRoute(1, 4, "a", "b", "c")},
		{minuteWithRoute(0, 3, "a", "b"), minuteWithRoute(1, 2, "a")},
		{minuteWithRoute(0, 0, "a", "b"), minuteWithRoute(1, 0, "a")},
		{minuteWithRoute(0, 3, "a", "b"), minuteWithRoute(1, 4, "a", "b,x", "c")},
	} {
		var routes routes
		routes.addMinute(minutes[0])
		changes := routes.addMinute(minutes[1])
		if len(changes) != 1 || changes[0].UnixSeconds != pinglog.UnixSeconds(atSecond(120)) {
			t.Errorf("got the changes %+v, want one at the end of the second minute", changes)
		}
		next := minutes[1]
		next.StartedAt = atSecond(120)
		if changes = routes.addMinute(next); len(changes) > 0 {
			t.Errorf("got the changes %+v in the next minute, want none", changes)
		}
	}
}

func TestAHopKeepsAFewAddresses(t *testing.T) {
	var addresses []string
	for index := range 20 {
		addresses = joinAddresses(addresses, []string{"a", fmt.Sprint(index)})
	}
	if len(addresses) != maximumHopAddresses || addresses[0] != "a" {
		t.Errorf("the hop has the addresses %v, want %d with the first one", addresses, maximumHopAddresses)
	}
}

func TestTheRoutesOfAnotherNetwork(t *testing.T) {
	var routes routes
	change := func(second int, network sampler.Network) {
		routes.changeNetwork(record.NetworkChange{At: atSecond(second), Network: network})
	}
	requireChanges := func(minute record.Minute, want int) {
		t.Helper()
		if got := len(routes.addMinute(minute)); got != want {
			t.Errorf("the minute %v has %d other routes, want %d", minute.StartedAt, got, want)
		}
	}
	change(10, homeNetwork)
	requireChanges(minuteWithRoute(0, 3, "home", "a"), 1)
	change(70, sampler.Network{})
	change(80, homeNetwork)
	requireChanges(minuteWithRoute(1, 3, "home", "a"), 0)
	change(130, officeNetwork)
	// This minute contains the routers of both networks.
	requireChanges(minuteWithRoute(2, 3, "home,office", "a,b"), 0)
	requireChanges(minuteWithRoute(3, 3, "office", "-"), 1)
	if got := describeRoute(routes.ByTarget["Office"].Route); got != "office - 3" {
		t.Errorf("the route in the other network is %q", got)
	}
}

// The clock was two hours fast. After its correction, the route of another network must be recorded
// immediately, and no route may get a time in the future.
func TestTheRoutesAfterTheClockWasSetBack(t *testing.T) {
	const ahead = 2 * 60 * 60
	for _, c := range []struct {
		what string
		// networkChangesAt and routerChangesAt are the seconds after which the new router responds.
		networkChangesAt int
		routerChangesAt  int
		want             []string
	}{
		{"the network changes before the correction", ahead + 150, ahead + 150, []string{"a 2 from 7200", "b 2 from 180"}},
		{"the network changes minutes before the correction", ahead + 60, ahead + 60, []string{"a 2 from 7200", "b 2 from 7260", "b 2 from 180"}},
		{"the router changes after the correction", 0, 180, []string{"a 2 from 7200", "a 2 from 180", "b 2 from 240"}},
		{"the router changes before the correction", 0, ahead + 150, []string{"a 2 from 7200", "a 2 from 180", "b 2 from 180"}},
	} {
		calculation := newCalculation(time.Time{})
		calculation.start(pinglog.NewTargetsRecord(storyTargets(), atSecond(ahead)))
		var got []string
		process := func(completeUntil int, observations ...sampler.Observation) {
			details := pinglog.NetworkDocument{}
			line := pinglog.Line{Observations: observations, Network: &details, CompleteUntil: atSecond(completeUntil)}
			for _, result := range calculation.process(line) {
				if route, isRoute := result.document.(*pinglog.RouteRecord); isRoute {
					startedAt := pinglog.TimeOfUnixSeconds(route.UnixSeconds).Sub(atSecond(0)) / time.Second
					got = append(got, fmt.Sprintf("%s from %d", describeRoute(route.Route), startedAt))
				}
			}
		}
		router := "a"
		measure := func(from int, until int) {
			for second := from; second < until; second += 5 {
				if second == c.networkChangesAt {
					process(second, sampler.NetworkChange{At: atSecond(second), Network: officeNetwork},
						sampler.RouteLength{TargetIdentifier: "Office", At: atSecond(second), RouterCount: 1, DestinationHopNumber: 2})
				}
				if second == c.routerChangesAt {
					router = "b"
				}
				ping := storyPing("Office", second)
				ping.HopNumber = 1
				ping.Address = router
				process(second+1, ping)
			}
		}
		process(ahead, sampler.NetworkChange{At: atSecond(ahead), Network: homeNetwork},
			sampler.RouteLength{TargetIdentifier: "Office", At: atSecond(ahead), RouterCount: 1, DestinationHopNumber: 2})
		measure(ahead, ahead+180)
		process(180, sampler.ClockSetBack{From: atSecond(ahead + 180), To: atSecond(180)})
		measure(180, 500)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got the routes %q, want %q", c.what, got, c.want)
		}
	}
}

// The minute in which the host changes contains the routers on the way to both hosts.
func TestTheRouteToAnotherHostBeginsAfterTheMinuteOfTheChange(t *testing.T) {
	for _, c := range []struct {
		what string
		// removedAt is the second at which the target is removed, or 0.
		removedAt int
	}{
		{"the host changes", 0},
		{"the target is removed and added again with another host", 145},
	} {
		directory := t.TempDir()
		recorder := open(t, directory, storyStart)
		start(t, recorder, storyTargets(), storyStart)
		measure := func(from int, until int, router string) {
			receive(t, recorder, storyBatch{receivedAt: atSecond(from), Batch: pinglog.Batch{
				Observations: []sampler.Observation{
					sampler.RouteLength{TargetIdentifier: "Office", At: atSecond(from), RouterCount: 1, DestinationHopNumber: 2},
				},
				CompleteUntil: atSecond(from),
			}})
			for second := from; second < until; second += 5 {
				ping := storyPing("Office", second)
				ping.HopNumber = 1
				ping.Address = router
				receive(t, recorder, storyBatch{receivedAt: atSecond(second), Batch: pinglog.Batch{
					Observations:  []sampler.Observation{ping},
					CompleteUntil: atSecond(second + 1),
				}})
			}
		}
		measure(0, 145, "a")
		if c.removedAt > 0 {
			start(t, recorder, storyTargets()[1:], atSecond(c.removedAt))
		}
		targets := storyTargets()
		targets[0].Host = "other.example.com"
		start(t, recorder, targets, atSecond(150))
		measure(150, 160, "b")
		// The start time of the route must survive a restart.
		closeRecorder(t, recorder)
		recorder = open(t, directory, atSecond(161))
		start(t, recorder, targets, atSecond(161))
		measure(165, 600, "b")
		closeRecorder(t, recorder)
		routes, err := pinglog.ReadRoutes(directory, "Office", time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, route := range routes {
			startedAt := pinglog.TimeOfUnixSeconds(route.UnixSeconds).Sub(atSecond(0)) / time.Second
			got = append(got, fmt.Sprintf("%s from %d", describeRoute(route.Route), startedAt))
		}
		if want := []string{"a 2 from 0", "b 2 from 180"}; !slices.Equal(got, want) {
			t.Errorf("%s: got the routes %q, want %q", c.what, got, want)
		}
	}
}

// The recorder writes the routes and restores them after a restart.
func TestARecorderKeepsTheRoutes(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(250)...)
	closeRecorder(t, recorder)

	restartedAt := storyStart.Add(2 * time.Hour)
	recorder = open(t, directory, restartedAt)
	start(t, recorder, storyTargets(), restartedAt)
	closeRecorder(t, recorder)
	routes, err := pinglog.ReadRoutes(directory, "Office", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || describeRoute(routes[0].Route) != "192.168.1.1 2" || routes[0].UnixSeconds != pinglog.UnixSeconds(storyStart) {
		text, _ := json.Marshal(routes)
		t.Errorf("the routes are %s, want one from the first minute", text)
	}
	if _, isKnown := recorder.calculation.Routes.ByTarget["Office"]; !isKnown {
		t.Error("the recorder forgot the route")
	}
}

func TestTheRouteToAnotherHostBeginsAgain(t *testing.T) {
	calculation := newCalculation(time.Time{})
	targets := storyTargets()
	calculation.start(pinglog.NewTargetsRecord(targets, storyStart))
	calculation.Routes.addMinute(minuteWithRoute(0, 2, "a"))
	targets[0].IntervalSeconds = 1
	calculation.start(pinglog.NewTargetsRecord(targets, atSecond(1)))
	if _, isKnown := calculation.Routes.ByTarget["Office"]; !isKnown {
		t.Error("another interval ended the route")
	}
	targets[0].Host = "other.example.com"
	calculation.start(pinglog.NewTargetsRecord(targets, atSecond(2)))
	if _, isKnown := calculation.Routes.ByTarget["Office"]; isKnown {
		t.Error("the route to another host stayed")
	}
}
