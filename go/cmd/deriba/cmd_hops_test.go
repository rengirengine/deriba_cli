package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/probe"
)

func decodeHops(t *testing.T, r cliResult) hopsDocument {
	t.Helper()
	requireSuccess(t, r)
	var document hopsDocument
	decodeDocument(t, r, &document)
	return document
}

func TestHopsNamesTheOwnersOfTheRouters(t *testing.T) {
	names := map[string]string{
		"198.51.100.1": "198.51.100.1.static.example.com.tr.",
		"203.0.113.1":  "ae1.core.example.com.tr.",
		"203.0.113.9":  "edge.example.net.",
	}
	earlierLookup := lookupRouterName
	t.Cleanup(func() { lookupRouterName = earlierLookup })
	lookupRouterName = func(ctx context.Context, address string) ([]string, error) {
		if name, isKnown := names[address]; isKnown {
			return []string{name}, nil
		}
		return earlierLookup(ctx, address)
	}
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 10, 50)
	home := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(3)},
		testRouter{address: "203.0.113.1", ping: answersAfter(4)},
		testRouter{address: "203.0.113.9", ping: answersAfter(5)},
	).install(t)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), " The domains in the DNS names of the routers, example.com.tr (hops 2 and 3) and example.net (hop 4), "+
		"usually identify the companies that operate them. ")
	document := decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	if first := document.Hops[0]; first.Domain != nil || first.Names == nil || len(first.Names) > 0 {
		t.Errorf("the router without a name has the names %#v and the domain %v", first.Names, first.Domain)
	}
	if second := document.Hops[1]; second.Domain == nil || *second.Domain != "example.com.tr" ||
		!slices.Equal(second.Names, []string{"198.51.100.1.static.example.com.tr"}) {
		t.Errorf("the second router has the names %q and the domain %v", second.Names, second.Domain)
	}
}

func TestDescribeHopNumbers(t *testing.T) {
	for want, numbers := range map[string][]int{
		"hop 2":                   {2},
		"hops 2 and 3":            {2, 3},
		"hops 3 to 6 and 8":       {3, 4, 5, 6, 8},
		"hops 1, 3 to 5, 7 and 8": {1, 3, 4, 5, 7, 8},
	} {
		if got := describeHopNumbers(numbers); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestHopsMarksTheRouterAtWhichALossBegins(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 10, 50)
	home := computerWithRoute(noon, answersAfter(14).losingIn(window, 10),
		// The loss of this router is too low to explain that of the target.
		testRouter{address: "192.168.1.1", ping: answersAfter(2).losingIn(window, 40)},
		// This router forwards packets faster than it responds to pings.
		testRouter{address: "198.51.100.1", ping: answersAfter(30).losingIn(window, 30)},
		testRouter{address: "203.0.113.1", ping: answersAfter(12).losingIn(window, 10)},
		testRouter{address: "203.0.113.9", ping: answersAfter(13).losingIn(window, 8)},
	).install(t)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	date := noon.Format(time.DateOnly)
	want := "Route to Internet.Cloudflare (192.0.2.1)\n" + date + " 12:10 to " + date + ` 12:50 UTC

hop  address             pings  loss %  median  jitter  fastest  slowest    measured
  1  192.168.1.1           480     2.5    2.00   0.000     2.00     2.00  40 minutes
  2  198.51.100.1          480     3.3    30.0   0.000     30.0     30.0  40 minutes
  3  203.0.113.1           480    10.0    12.0   0.000     12.0     12.0  40 minutes  start of the packet loss
  4  203.0.113.9           480    12.5    13.0   0.000     13.0     13.0  40 minutes
  5  192.0.2.1 (target)    480    10.0    14.0   0.000     14.0     14.0  40 minutes

The packet loss begins at the router at hop 3 or on the path to it, because this router is the first
with at least half of the packet loss of the target.
The round-trip times are in milliseconds, as is the jitter, the mean difference between two
consecutive round-trip times. The measured time excludes the periods in which the computer was
asleep or the recorder was not running.

The route to the target did not change in this time window.
`
	if r.stdout != want {
		t.Errorf("got\n%s\nwant\n%s", r.stdout, want)
	}

	r = runInWindow(t, home, window, "hops", "Cloudflare", "--json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba hops`", 0)
	document := decodeHops(t, r)
	if len(document.Hops) != 4 || document.DestinationHopNumber == nil || *document.DestinationHopNumber != 5 {
		t.Fatalf("got %d routers and the target at the hop %v, want 4 and 5", len(document.Hops), document.DestinationHopNumber)
	}
	if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 3 {
		t.Errorf("the loss starts at the hop %v, want 3", document.LossStartsAtHopNumber)
	}
	wantLoss := []float64{2.5, 3.333, 10, 10}
	wantMedian := []float64{2, 12, 12, 13}
	for index, hop := range document.Hops {
		if *hop.ContinuingLossPercent != wantLoss[index] || *hop.ContinuingMedianMilliseconds != wantMedian[index] {
			t.Errorf("hop %d: a loss of %v %% and a median of %v ms continue, want %v %% and %v ms",
				hop.HopNumber, *hop.ContinuingLossPercent, *hop.ContinuingMedianMilliseconds, wantLoss[index], wantMedian[index])
		}
	}
	firstPath := history.NewStore(dataDirectoryIn(home), nil).RouterPath("Internet.Cloudflare", 1)
	if first := document.Hops[0]; first.DataFilePath != firstPath || !slices.Equal(first.Addresses, []string{"192.168.1.1"}) || first.Sent != 480 {
		t.Errorf("got the first hop %+v", first)
	}
}

// Routers often limit the rate of their replies, and some of them never reply.
func TestHopsDoesNotBlameRoutersThatOnlyLoseTheirOwnPings(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	window := minutesAfter(noon, 10, 50)
	home := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8).losingIn(hour, 2)},
		testRouter{ping: answersAfter(12).silentIn(hour)},
	).install(t)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "2", "198.51.100.1", "480", "50.0", "8.00", "0.000", "8.00", "8.00", "40 minutes")
	requireRow(t, r.stdout, "3", "(no response)")
	requireContains(t, withoutLineBreaks(r.stdout), "The routers at hops 2 and 3 did not respond to all pings, although they forwarded your packets to the target. "+
		"Many routers limit the number of their replies, which does not affect your connection.")
	if strings.Contains(r.stdout, "loss begins") || strings.Contains(r.stdout, lossStartMark) {
		t.Errorf("the target did not lose pings:\n%s", r.stdout)
	}

	r = runInWindow(t, home, window, "hops", "Cloudflare", "--json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba hops`", 0)
	document := decodeHops(t, r)
	if document.LossStartsAtHopNumber != nil {
		t.Errorf("the loss starts at the hop %d, want null", *document.LossStartsAtHopNumber)
	}
	silentHop := document.Hops[2]
	if silentHop.Problem != "the router at this hop has never responded" || silentHop.Addresses == nil || len(silentHop.Addresses) > 0 || silentHop.LossPercent != nil {
		t.Errorf("got the silent hop %+v", silentHop)
	}
	if silentHop.ContinuingLossPercent != nil || silentHop.ContinuingMedianMilliseconds != nil {
		t.Errorf("got the continuing values of the silent hop %+v, want null without measurements", silentHop)
	}
}

func TestHopsNamesALossOfTheTargetAlone(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 10, 50)
	home := computerWithRoute(noon, answersAfter(14).silentIn(window),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
	).install(t)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "2", "192.0.2.1 (target)", "480", "100.0", "-", "-", "-", "-", "40 minutes", "start of the packet loss")
	requireContains(t, r.stdout, "\nThe packet loss begins at the target or between the last responding router and the target.\n")
	document := decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 2 {
		t.Errorf("the loss starts at the hop %v, want 2", document.LossStartsAtHopNumber)
	}
}

// The router at hop 2 responds in the office but never at home, where the router at hop 3 loses pings.
func TestARouterWithoutAnAnswerDoesNotTakeTheLoss(t *testing.T) {
	noon := noonOfYesterday(t)
	all := minutesAfter(noon, 0, 120)
	atHome := computerWithRoute(noon.Add(time.Hour), answersAfter(14).losingIn(all, 10),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{ping: answersAfter(8).silentIn(all)},
		testRouter{address: "203.0.113.1", ping: answersAfter(9).losingIn(all, 10)},
	)
	office := computerWithRoute(noon, answersAfter(40),
		testRouter{address: "10.0.0.1", ping: answersAfter(5)},
		testRouter{address: "10.0.0.2", ping: answersAfter(20)},
	)
	office.networks = []testNetwork{{since: noon, document: officeNetwork()}}
	afterTheOffice := office.install(t)
	atHome.record(t, dataDirectoryIn(afterTheOffice))
	for name, home := range map[string]string{"a router that answered in the office": afterTheOffice, "a router that never answered": atHome.install(t)} {
		r := runInWindow(t, home, minutesAfter(noon, 60, 120), "hops", "Cloudflare")
		requireSuccess(t, r)
		requireContains(t, r.stdout, "The packet loss begins at the router at hop 3 or on the path to it, ")
		document := decodeHops(t, runInWindow(t, home, minutesAfter(noon, 60, 120), "hops", "Cloudflare", "--json"))
		if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 3 {
			t.Errorf("%s: the loss starts at the hop %v, want 3", name, document.LossStartsAtHopNumber)
		}
	}
}

// An outage of the whole route begins at the first router that does not respond.
func TestHopsNamesTheFirstOfSeveralSilentRouters(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 10, 50)
	home := computerWithRoute(noon, answersAfter(14).silentIn(window),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8).silentIn(window)},
		testRouter{address: "203.0.113.1", ping: answersAfter(9).silentIn(window)},
	).install(t)
	document := decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	if document.LossStartsAtHopNumber == nil || *document.LossStartsAtHopNumber != 2 {
		t.Errorf("the loss starts at the hop %v, want 2", document.LossStartsAtHopNumber)
	}
}

func TestHopsListsTheChangesOfTheRoute(t *testing.T) {
	noon := noonOfYesterday(t)
	first := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	)
	home := first.install(t)
	second := computerWithRoute(first.end, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.9", ping: answersAfter(9)},
		testRouter{address: "203.0.113.1", ping: answersAfter(12)},
	)
	second.record(t, dataDirectoryIn(home))

	// The table contains the route at the end of the window, and its statistics begin at the change of the
	// route.
	r := runInWindow(t, home, minutesAfter(noon, 0, 120), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "2", "198.51.100.9", "708", "0.0", "9.00", "0.000", "9.00", "9.00", "59 minutes")
	requireRow(t, r.stdout, "4", "192.0.2.1 (target)", "708", "0.0", "14.0", "0.000", "14.0", "14.0", "59 minutes")
	date := noon.Format(time.DateOnly)
	requireContains(t, r.stdout, `
The route to the target changed once in this time window.
History of the route:
  `+date+` 12:00:00  the recorder determined the route for the first time
  `+date+` 13:01:00  the hop number of the target changed from 3 to 4
                       the router at hop 2 changed from 198.51.100.1 to 198.51.100.9
                       the router at the new hop 3 has the address 203.0.113.1
`)

	r = runInWindow(t, home, minutesAfter(noon, 0, 120), "hops", "Cloudflare", "--json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba hops`", 0)
	entries := decodeHops(t, r).RouteEntries
	if len(entries) != 2 || entries[0].Kind != "first_record" || entries[1].Kind != "route_changed" {
		t.Fatalf("got the entries %+v, want the first route and its change", entries)
	}
	change := entries[1]
	if change.ObservedAtUnixSeconds != second.start.Add(time.Minute).Unix() || *change.DestinationHopNumber != 4 || len(change.Hops) != 3 {
		t.Errorf("got the change %+v, want the second route", change)
	}

	// This window ends before the change of the route.
	r = runInWindow(t, home, minutesAfter(noon, 10, 60), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "2", "198.51.100.1", "600", "0.0", "8.00", "0.000", "8.00", "8.00", "50 minutes")
	requireRow(t, r.stdout, "3", "192.0.2.1 (target)", "600", "0.0", "14.0", "0.000", "14.0", "14.0", "50 minutes")
	requireContains(t, r.stdout, "\nThe route to the target did not change in this time window.\n")
	if strings.Contains(r.stdout, "History of the route") {
		t.Errorf("the window does not contain a change:\n%s", r.stdout)
	}
}

// The minutes of routers are stored for 30 days and their hours for five years.
func TestHopsSummarizesHoursWhenTheMinutesAreNotKeptAnymore(t *testing.T) {
	longAgo := noonOfYesterday(t).AddDate(0, 0, -40)
	home := computerWithRoute(longAgo, answersAfter(14), testRouter{address: "192.168.1.1", ping: answersAfter(2)}).install(t)
	r := runInWindow(t, home, minutesAfter(longAgo, -60, 120), "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "192.168.1.1", "720", "0.0", "2.00", "0.000", "2.00", "2.00", "1 hour")
	requireRow(t, r.stdout, "2", "192.0.2.1 (target)", "720", "0.0", "14.0", "0.000", "14.0", "14.0", "1 hour")
	requireContains(t, withoutLineBreaks(r.stdout),
		"The recorder began to measure Internet.Cloudflare at "+longAgo.Format("2006-01-02 15:04")+", after the start of this time window.")
}

func TestHopsNamesAFileThatCannotBeRead(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 0, 60)
	home := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	).install(t)
	damagedPath := history.NewStore(dataDirectoryIn(home), nil).RouterPath("Internet.Cloudflare", 1)
	damageHistory(t, damagedPath)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "192.168.1.1")
	problem := "Deriba cannot use the file " + damagedPath + " with stored measurements, because its header cannot be read: EOF. " +
		"Deriba has not changed the file. If you move the file to another folder, the recorder creates a new one"
	requireContains(t, r.stdout, "\nhop 1: "+problem+".\n")
	document := decodeHops(t, runInWindow(t, home, window, "hops", "Cloudflare", "--json"))
	if document.Hops[0].Problem != problem || document.Hops[1].Problem != "" {
		t.Errorf("got the problems %q and %q, want that of the first hop", document.Hops[0].Problem, document.Hops[1].Problem)
	}
}

func TestHopsExplainsTargetsWithoutARoute(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	computer := computerWithRoute(noon, answersAfter(14), testRouter{address: "192.168.1.1", ping: answersAfter(2)})
	home := computer.install(t)
	writeConfig(t, home, computer.configuration()+`
++ New
host = 192.0.2.3
probe = Traceroute

++ Four
host = 192.0.2.4

++ Six
host = 2001:db8::1
probe = ICMPv6

++ Port
host = example.com
probe = TCPPing
`)
	withoutHops := " does not measure the routers along the path to the target. "
	cases := []struct {
		target string
		window testPeriod
		want   string
	}{
		{
			target: "Internet",
			window: hour,
			want:   "Internet is a group of targets and does not have measurements of its own. Select a target in this group instead",
		},
		{
			target: "New",
			window: hour,
			want: "the routers along the path to Internet.New have not been measured yet. " +
				"Run `deriba start` to start the recorder, which measures your connection in the background",
		},
		{
			target: "Four",
			window: hour,
			want: "the probe ICMP of Internet.Four" + withoutHops +
				"To measure the routers, set `probe = Traceroute` in the section of this target (see `deriba probes Traceroute`)",
		},
		{
			// Traceroute cannot measure IPv6 addresses.
			target: "Six",
			window: hour,
			want: "the probe ICMPv6 of Internet.Six" + withoutHops +
				"To measure the routers, set `probe = Traceroute6` in the section of this target (see `deriba probes Traceroute6`)",
		},
		{
			target: "Port",
			window: hour,
			want: "the probe TCPPing of Internet.Port" + withoutHops +
				"To measure the routers, set `probe = Traceroute` for IPv4 or `probe = Traceroute6` for IPv6 in the section of this target " +
				"(see `deriba probes Traceroute`)",
		},
		{
			target: "Cloudflare",
			window: minutesAfter(noon, -60, 0),
			want: "the recorder determined the route to Internet.Cloudflare for the first time at " + noon.Format(time.DateTime) +
				", after the end of this time window. Select a later time window",
		},
	}
	for _, testCase := range cases {
		r := runInWindow(t, home, testCase.window, "hops", testCase.target)
		if r.exitCode != exitFailure || r.stdout != "" || r.stderr != "deriba: "+testCase.want+"\n" {
			t.Errorf("%s: got the exit status %d and %q%q, want the error %q", testCase.target, r.exitCode, r.stdout, r.stderr, testCase.want)
		}
	}

	r := runCLI(t, home, "hops")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "hops requires the name of exactly one target") || !strings.Contains(r.stderr, "Internet.Cloudflare") {
		t.Errorf("hops without a target must name the targets: %+v", r)
	}
}

func TestDoctorChecksTheSocketOfTraceroute6(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, `*** Database ***
step = 300
pings = 5

*** Targets ***
probe = Traceroute6
+ Six
host = 2001:db8::1
`)
	r := runCLIWithShortState(t, home, "doctor")
	// The result depends on the permissions of the test computer, so the test accepts both results.
	if strings.Contains(r.stdout, "The probe Traceroute6 cannot receive the replies of routers") {
		requireContains(t, r.stdout, "[!!] The probe Traceroute6 cannot receive the replies of routers: ")
	} else {
		requireContains(t, r.stdout, "[ok] The probe Traceroute6 can receive the replies of routers through ")
	}
	if description, err := probe.DescribeType("Traceroute6"); err != nil || description.IPVersion != 6 || !description.MeasuresHops {
		t.Fatalf("Traceroute6 is described as %+v, %v", description, err)
	}
}

// With ipversion = auto, a Traceroute probe measures over IPv6 on networks that provide only IPv6. The doctor
// therefore opens the sockets of both IP versions.
func TestDoctorChecksBothSocketsOfTracerouteWithAutomaticIPVersion(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, `*** Database ***
step = 300
pings = 5

*** Probes ***
+ Traceroute
ipversion = auto

*** Targets ***
probe = Traceroute
+ Auto
host = 192.0.2.1
`)
	r := runCLIWithShortState(t, home, "doctor")
	// The result depends on the permissions of the test computer, so the test accepts both results.
	for _, routers := range []string{"IPv4 routers", "IPv6 routers"} {
		canReceive := "[ok] The probe Traceroute can receive the replies of " + routers + " through "
		cannotReceive := "[!!] The probe Traceroute cannot receive the replies of " + routers + ": "
		if !strings.Contains(r.stdout, canReceive) && !strings.Contains(r.stdout, cannotReceive) {
			t.Fatalf("doctor did not check the socket for the replies of %s:\n%s", routers, r.stdout)
		}
	}
}

func TestDoctorChecksTheSocketOfProbesThatMeasureHops(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, "*** Targets ***\nprobe = Traceroute\n+ Cloudflare\nhost = 192.0.2.1\n")
	r := runCLIWithShortState(t, home, "doctor")
	// The result depends on the permissions of the test computer, so the test accepts both results.
	requireContains(t, r.stdout, "ICMP sockets (for the probes ICMP, ICMPv6, Traceroute and Traceroute6)", "] The probe Traceroute can")
	if strings.Contains(r.stdout, "The probe Traceroute cannot receive the replies of routers") {
		requireContains(t, r.stdout, "[!!] The probe Traceroute cannot receive the replies of routers: ")
		if r.exitCode != exitFailure {
			t.Fatalf("exit code %d for a probe that cannot measure:\n%s", r.exitCode, r.stdout)
		}
	} else {
		requireContains(t, r.stdout, "[ok] The probe Traceroute can receive the replies of routers through ")
	}

	// Without such a probe, a socket that cannot be opened is not a problem.
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r = runCLIWithShortState(t, home, "doctor")
	requireContains(t, wordsOf(r.stdout), "] Traceroute probes can", "] Traceroute6 probes and Traceroute probes with ipversion = auto can")
	if strings.Contains(r.stdout, "[!!] Traceroute") || strings.Contains(r.stdout, "The probe Traceroute can") {
		t.Fatalf("doctor without a probe that measures hops:\n%s", r.stdout)
	}
}
