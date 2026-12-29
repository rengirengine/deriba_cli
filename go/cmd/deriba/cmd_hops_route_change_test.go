package main

import (
	"strings"
	"testing"
	"time"

	"deriba/internal/pinglog"
)

// officeNetwork returns a network whose routers differ from those of homeWiFi.
func officeNetwork() pinglog.NetworkDocument {
	document := homeWiFi()
	document.GatewayAddresses = []string{"10.0.0.1"}
	document.Description = "IPv4 through en0 with the gateway 10.0.0.1"
	return document
}

// requireRouteSince checks the start of the results in the document. want is zero if the route did not change
// within the window.
func requireRouteSince(t *testing.T, document hopsDocument, want time.Time) {
	t.Helper()
	got := time.Time{}
	if document.RouteSinceUnixSeconds != nil {
		got = time.Unix(*document.RouteSinceUnixSeconds, 0)
	}
	if !got.Equal(want) {
		t.Errorf("the numbers count from %v on, want %v", got, want)
	}
}

// The laptop moves from an office, where the second router loses half of the pings, to a home network without
// packet loss.
func TestHopsCountsFromTheLatestChangeOfTheRoute(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	office := computerWithRoute(noon, answersAfter(40).losingIn(hour, 2),
		testRouter{address: "10.0.0.1", ping: answersAfter(5)},
		testRouter{address: "10.0.0.2", ping: answersAfter(20).losingIn(hour, 2)},
	)
	home := office.install(t)
	atHome := computerWithRoute(noon.Add(time.Hour), answersAfter(14), testRouter{address: "192.168.1.1", ping: answersAfter(2)})
	atHome.record(t, dataDirectoryIn(home))
	date := noon.Format(time.DateOnly)

	r := runInWindow(t, home, minutesAfter(noon, 0, 120), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "192.168.1.1", "708", "0.0", "2.00", "0.000", "2.00", "2.00", "59 minutes")
	requireRow(t, r.stdout, "2", "192.0.2.1 (target)", "708", "0.0", "14.0", "0.000", "14.0", "14.0", "59 minutes")
	requireContains(t, withoutLineBreaks(r.stdout),
		"The route changed at "+date+" 13:01. The results begin with this change, because other routers forwarded your packets before. "+
			"Use `--until "+date+"T13:01` to see the earlier measurements.",
		"The route to the target changed once in this time window.")
	document := decodeHops(t, runInWindow(t, home, minutesAfter(noon, 0, 120), "hops", "Cloudflare", "--json"))
	requireRouteSince(t, document, atHome.start.Add(time.Minute))
	if document.LossStartsAtHopNumber != nil {
		t.Errorf("the loss starts at the hop %d, but the present route has no loss", *document.LossStartsAtHopNumber)
	}

	// With the suggested --until option, the window contains only the route of the office.
	document = decodeHops(t, runInWindow(t, home, minutesAfter(noon, 0, 61), "hops", "Cloudflare", "--json"))
	requireRouteSince(t, document, time.Time{})
	if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 2 || document.Hops[1].Lost != 359 {
		t.Errorf("got %+v, want the loss of the second router of the office", document)
	}

	r = runInWindow(t, home, minutesAfter(noon, 61, 120), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "192.168.1.1", "708", "0.0", "2.00", "0.000", "2.00", "2.00", "59 minutes")
	if strings.Contains(withoutLineBreaks(r.stdout), "The results begin with") {
		t.Errorf("the whole window has the present route:\n%s", r.stdout)
	}
}

// Two networks can have identical router addresses. The change of the network must still limit the results.
func TestHopsCountsFromTheChangeOfTheNetwork(t *testing.T) {
	noon := noonOfYesterday(t)
	changedAt := noon.Add(20*time.Minute + 30*time.Second)
	computer := computerWithRoute(noon, answersAfter(14).slowerIn(minutesAfter(noon, 0, 20.5), 50),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)})
	computer.networks = []testNetwork{
		{since: noon, document: officeNetwork()},
		{since: changedAt, document: homeWiFi()},
		{since: noon.Add(40 * time.Minute), document: noNetwork()},
		{since: noon.Add(41 * time.Minute), document: homeWiFi()},
	}
	home := computer.install(t)
	window := minutesAfter(noon, 0, 60)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	date := noon.Format(time.DateOnly)
	requireContains(t, withoutLineBreaks(r.stdout), "The computer connected to another network at "+date+" 12:20. "+
		"The results begin with this change, because other routers forwarded your packets before. "+
		"Use `--until "+date+"T12:20` to see the earlier measurements.")
	document := decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	requireRouteSince(t, document, changedAt)
	if *document.Target.SlowestMilliseconds != 14 || document.Target.Sent != 39*12 || document.Hops[0].Sent != 39*12 {
		t.Errorf("got %+v, want the 39 minutes after the change", document.Target)
	}
}

// The laptop moves within a minute, so the new routers appear only after the change of the network. Both must
// count as one change.
func TestTheRouteOfAnotherNetworkIsPartOfItsChange(t *testing.T) {
	noon := noonOfYesterday(t)
	movedAt := noon.Add(20*time.Minute + 20*time.Second)
	office := computerWithRoute(noon, answersAfter(40), testRouter{address: "10.0.0.1", ping: answersAfter(5)})
	office.end = movedAt
	office.networks = []testNetwork{{since: noon, document: officeNetwork()}}
	home := office.install(t)
	atHome := computerWithRoute(movedAt, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	)
	atHome.record(t, dataDirectoryIn(home))
	window := minutesAfter(noon, 0, 60)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	date := noon.Format(time.DateOnly)
	requireContains(t, withoutLineBreaks(r.stdout), "The computer connected to another network at "+date+" 12:20. "+
		"The results begin with this change, because other routers forwarded your packets before. "+
		"Use `--until "+date+"T12:20` to see the earlier measurements.")
	if strings.Contains(withoutLineBreaks(r.stdout), "The recorder began to measure") {
		t.Errorf("the output names two starts of the numbers:\n%s", r.stdout)
	}
	r = runInWindow(t, home, minutesAfter(noon, 0, 20), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "10.0.0.1", "240", "0.0", "5.00", "0.000", "5.00", "5.00", "20 minutes")
	if strings.Contains(withoutLineBreaks(r.stdout), "to see the earlier measurements") {
		t.Errorf("the window of the advice contains another change:\n%s", r.stdout)
	}
}

// The first router remains the same, the second one changes, and the third one is new.
func TestTheChartOfAHopNamesTheChangeOfItsRouter(t *testing.T) {
	noon := noonOfYesterday(t)
	first := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	)
	home := first.install(t)
	computerWithRoute(first.end, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.9", ping: answersAfter(9)},
		testRouter{address: "203.0.113.1", ping: answersAfter(12)},
	).record(t, dataDirectoryIn(home))
	note := "The router at hop 2 changed at " + first.end.Add(time.Minute).Format("2006-01-02 15:04") +
		". The measurements before this change include those of another router."
	cases := []struct {
		name      string
		hopNumber string
		window    testPeriod
		want      string
	}{
		{"the same router", "1", minutesAfter(noon, 0, 120), ""},
		{"another router", "2", minutesAfter(noon, 0, 120), note},
		{"another router before the window", "2", minutesAfter(noon, 61, 120), ""},
		{"another router after the window", "2", minutesAfter(noon, 0, 60), ""},
		{"a new router", "3", minutesAfter(noon, 0, 120), ""},
	}
	for _, testCase := range cases {
		r := runInWindow(t, home, testCase.window, "export", "Cloudflare", "--hop", testCase.hopNumber, "--format", "csv")
		want := testCase.want
		if want != "" {
			want = "deriba: note: " + want + "\n"
		}
		if r.exitCode != exitSuccess || r.stderr != want {
			t.Errorf("%s: got the exit status %d and %q, want %q", testCase.name, r.exitCode, r.stderr, want)
		}
		r = runInWindow(t, home, testCase.window, "show", "Cloudflare", "--hop", testCase.hopNumber)
		requireSuccess(t, r)
		requireContains(t, withoutLineBreaks(r.stdout), testCase.want)
		if testCase.want == "" && strings.Contains(r.stdout, "changed at") {
			t.Errorf("%s: the chart names a change:\n%s", testCase.name, r.stdout)
		}
	}
}

// The first router has the same address in both networks.
func TestTheChartOfAHopNamesTheChangeOfTheNetwork(t *testing.T) {
	noon := noonOfYesterday(t)
	visit := minutesAfter(noon, 20, 40)
	computer := computerWithRoute(noon, answersAfter(14), testRouter{address: "192.168.1.1", ping: answersAfter(2).slowerIn(visit, 90)})
	computer.networks = []testNetwork{
		{since: noon, document: homeWiFi()},
		{since: visit.start, document: officeNetwork()},
		{since: visit.end, document: homeWiFi()},
	}
	r := runInWindow(t, computer.install(t), minutesAfter(noon, 0, 60), "show", "Cloudflare", "--hop", "1")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "The computer connected to another network at "+visit.end.Format("2006-01-02 15:04")+
		". The measurements before this change include those of another router.")
}

func TestTheLatestRouteChange(t *testing.T) {
	network := func(unixSeconds int64, document pinglog.NetworkDocument) *pinglog.NetworkRecord {
		return pinglog.NewNetworkRecord(time.Unix(unixSeconds, 0), document)
	}
	// addresses are those of the second hop. The first hop is always the same router.
	route := func(unixSeconds int64, addresses ...string) *pinglog.RouteRecord {
		hops := []pinglog.RouteHop{{HopNumber: 1, Addresses: []string{"home"}}, {HopNumber: 2, Addresses: addresses}}
		return pinglog.NewRouteRecord(time.Unix(unixSeconds, 0), "Office.VPN", pinglog.Route{Hops: hops})
	}
	withoutSecondHop := func(unixSeconds int64) *pinglog.RouteRecord {
		record := route(unixSeconds)
		record.Hops = record.Hops[:1]
		return record
	}
	home := network(500, homeWiFi())
	bothVersions := homeWiFi()
	bothVersions.Description += "; IPv6 through en0"
	onlyIPv6 := homeWiFi()
	onlyIPv6.Description = "IPv6 through en0"
	cases := []struct {
		name     string
		networks []*pinglog.NetworkRecord
		routes   []*pinglog.RouteRecord
		// hostSince is the time at which the target got another host, or 0.
		hostSince int64
		// want is the time of the latest change, or 0 if there is none.
		want int64
	}{
		{name: "nothing changed", networks: []*pinglog.NetworkRecord{home}, routes: []*pinglog.RouteRecord{route(600, "a")}},
		{name: "the first route", routes: []*pinglog.RouteRecord{route(1500, "a")}},
		{name: "routers that share the traffic", routes: []*pinglog.RouteRecord{route(600, "a"), route(1500, "a", "b")}},
		{name: "another route", routes: []*pinglog.RouteRecord{route(600, "a"), route(1200, "b"), route(1500, "b", "c")}, want: 1200},
		{name: "a change at the start", routes: []*pinglog.RouteRecord{route(600, "a"), route(1000, "b")}},
		{name: "a change at the end", routes: []*pinglog.RouteRecord{route(600, "a"), route(2000, "b")}},
		{
			name:   "a silent router after a shorter route",
			routes: []*pinglog.RouteRecord{route(600, "a"), withoutSecondHop(700), route(800), route(1500)},
		},
		{name: "another network", networks: []*pinglog.NetworkRecord{home, network(1500, officeNetwork())}, want: 1500},
		{name: "another network before the window", networks: []*pinglog.NetworkRecord{home, network(900, officeNetwork())}},
		{name: "another network after the window", networks: []*pinglog.NetworkRecord{home, network(2000, officeNetwork())}},
		{
			name:     "a network that loses one version of IP",
			networks: []*pinglog.NetworkRecord{home, network(1500, bothVersions), network(1600, onlyIPv6)},
		},
		{
			name:     "the first route in another network",
			networks: []*pinglog.NetworkRecord{home, network(1510, officeNetwork())},
			routes:   []*pinglog.RouteRecord{route(600, "a"), route(1560, "b")},
			want:     1510,
		},
		{
			name:     "a later route in another network",
			networks: []*pinglog.NetworkRecord{home, network(1510, officeNetwork())},
			routes:   []*pinglog.RouteRecord{route(600, "a"), route(1560, "b"), route(1680, "c")},
			want:     1680,
		},
		{
			name:     "the first route after another network before the window",
			networks: []*pinglog.NetworkRecord{home, network(990, officeNetwork())},
			routes:   []*pinglog.RouteRecord{route(600, "a"), route(1020, "b")},
		},
		{
			name:      "the first route to another host",
			routes:    []*pinglog.RouteRecord{route(600, "a"), route(1560, "b")},
			hostSince: 1510,
		},
	}
	for _, testCase := range cases {
		part := comparablePart{selected: windowBetween(1000, 2000), window: windowBetween(1000, 2000)}
		if testCase.hostSince > 0 {
			part.changedAt = time.Unix(testCase.hostSince, 0)
			part.window.start = part.changedAt
		}
		for name, change := range map[string]*routeChange{
			"the route":  latestRouteChange(testCase.routes, testCase.networks, part),
			"the router": latestRouterChange(testCase.routes, testCase.networks, part, 2),
		} {
			got := int64(0)
			if change != nil {
				got = change.at.Unix()
			}
			if got != testCase.want {
				t.Errorf("%s: the latest change of %s is at %d, want %d", testCase.name, name, got, testCase.want)
			}
		}
	}
}

// The history contains the minutes of routers for 30 days and those of targets for 90 days. It contains the
// hours of both for five years.
func TestHopsNamesNoPlaceWithoutMeasurementsOfTheRouters(t *testing.T) {
	start := noonOfYesterday(t).AddDate(0, 0, -40)
	computer := func(start time.Time) testComputer {
		hour := testPeriod{start: start, end: start.Add(time.Hour)}
		return computerWithRoute(start, answersAfter(14).losingIn(hour, 10),
			testRouter{address: "192.168.1.1", ping: answersAfter(2)},
			testRouter{address: "198.51.100.1", ping: answersAfter(8).losingIn(hour, 10)},
		)
	}
	home := computer(start).install(t)
	// These minutes overwrite the first ones in the ring buffers of the routers.
	computer(start.AddDate(0, 0, 30)).record(t, dataDirectoryIn(home))

	document := decodeHops(t, runInWindow(t, home, minutesAfter(start, 0, 60), "hops", "Cloudflare", "--json"))
	if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 2 {
		t.Errorf("the loss of the whole hour starts at the hop %v, want 2", document.LossStartsAtHopNumber)
	}
	window := minutesAfter(start, 5, 55)
	document = decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	if document.Target.Sent != 600 || document.Target.Lost != 60 || document.LossStartsAtHopNumber != nil {
		t.Errorf("got %+v and a loss from the hop %v on, want a loss at an unknown place", document.Target, document.LossStartsAtHopNumber)
	}
	for _, hop := range document.Hops {
		if hop.Sent != 0 || hop.ContinuingLossPercent != nil || hop.ContinuingMedianMilliseconds != nil {
			t.Errorf("got %+v, want a hop without measurements", hop)
		}
	}
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "Deriba could not determine where the packet loss of the target begins, "+
		"because the results of at least one of the routers are missing for this time window.")
	requireContains(t, r.stdout, "\nhops 1 and 2: this time window is too short, because only the statistics per hour are still stored for this period. "+
		"Select a time window of at least 2 hours.\n")
	if strings.Contains(r.stdout, "The packet loss begins") || strings.Contains(r.stdout, lossStartMark) {
		t.Errorf("the output names a place of the loss:\n%s", r.stdout)
	}
}

// Forty days ago, the second router changed in the middle of an hour. The new router lost half of the pings
// until shortly before the end of this hour. The history still contains the minutes of this hour for the
// target, but not for the routers.
func TestHopsComparesTheSameHoursOfTheTargetAndTheRouters(t *testing.T) {
	start := noonOfYesterday(t).AddDate(0, 0, -40)
	home := t.TempDir()
	install := func(start time.Time, minutes float64, router string, losses testPeriod) {
		computer := computerWithRoute(start, answersAfter(14).losingIn(losses, 2),
			testRouter{address: "192.168.1.1", ping: answersAfter(2)},
			testRouter{address: router, ping: answersAfter(8).losingIn(losses, 2)},
		)
		computer.end = minutesAfter(start, 0, minutes).end
		computer.record(t, dataDirectoryIn(home))
		writeConfig(t, home, computer.configuration())
	}
	bad := minutesAfter(start, 20, 50)
	install(start, 20, "198.51.100.9", bad)
	install(bad.start, 160, "198.51.100.1", bad)
	// These minutes overwrite the old ones in the ring buffers of the routers.
	install(start.AddDate(0, 0, 30), 180, "198.51.100.1", bad)

	r := runInWindow(t, home, minutesAfter(start, 0, 170), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "2", "198.51.100.1", "720", "0.0", "8.00", "0.000", "8.00", "8.00", "1 hour")
	requireRow(t, r.stdout, "3", "192.0.2.1 (target)", "720", "0.0", "14.0", "0.000", "14.0", "14.0", "1 hour")
	requireContains(t, withoutLineBreaks(r.stdout), "The results begin with the next full hour, because other routers forwarded your packets before.")

	r = runInWindow(t, home, minutesAfter(start, 0, 60), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "Deriba could not determine where the packet loss of the target begins, ",
		"hops 1 and 2: this time window is too short, because only the statistics per hour are still stored for this period. "+
			"Select a time window of at least 2 hours.")
}
