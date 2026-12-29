package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"deriba/internal/icmp"
	"deriba/internal/probe"
)

// newRoutedMeasurement returns the measurement of one host behind three hops. The second hop does not
// respond, and the third one responds from two addresses. The other host does not have an address.
func newRoutedMeasurement(t *testing.T) probe.Measurement {
	t.Helper()
	unknown := pingsTo(t, "", "not_sent not_sent not_sent")
	for index := range unknown {
		unknown[index].Message = "cannot resolve host"
	}
	return probe.Measurement{Targets: []probe.TargetMeasurement{
		{
			Pings:                pingsTo(t, "192.0.2.9", "30 31 lost"),
			IsRouteMeasured:      true,
			DestinationHopNumber: 4,
			Routers: []probe.RouterMeasurement{
				{HopNumber: 1, Pings: pingsTo(t, "10.0.0.1", "2 3 4")},
				{HopNumber: 2, Pings: pingsTo(t, "", "lost lost lost")},
				{HopNumber: 3, Pings: append(pingsTo(t, "10.0.3.1", "20 lost"), pingsTo(t, "10.0.3.2", "22")...)},
			},
		},
		{Pings: unknown},
	}}
}

var routedHosts = []string{"far.example", "unknown.example"}

func TestPingRoutesAreTablesWithOneRowPerHop(t *testing.T) {
	results := newPingResults(routedHosts, newRoutedMeasurement(t))
	var output bytes.Buffer
	printPingResults(&invocation{stdout: &output}, []string{"a note"}, results)
	printPingRoutes(&invocation{stdout: &output}, results)
	want := `(a note)

host             address    lost  fastest  median  average  slowest  jitter  round-trip times in order (- if lost)
far.example      192.0.2.9   1/3     30.0    31.0     30.5     31.0    1.00  30.0 31.0 -
unknown.example  -           3/3        -       -        -        -       -  - - -

Problems:
  unknown.example: cannot resolve host

Route to far.example, which is at hop 4:
hop  address        lost  fastest  median  average  slowest  jitter  round-trip times in order (- if lost)
  1  10.0.0.1        0/3     2.00    3.00     3.00     4.00    1.00  2.00 3.00 4.00
  2  (no response)   3/3        -       -        -        -       -  - - -
  3  10.0.3.1        1/3     20.0    22.0     21.0     22.0    2.00  20.0 - 22.0
     10.0.3.2

Many routers do not reply to all pings, although they forward your packets. Lost pings at a router
indicate a problem only if the routers behind it or the host also lose pings.
`
	if output.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", output.String(), want)
	}
}

func TestPingRouteDescriptions(t *testing.T) {
	one := 1
	seven := 7
	hop := pingHopResult{HopNumber: 1}
	for want, result := range map[string]pingResult{
		"Route to h: your packets reach the host without passing through a router.":                             {Host: "h", DestinationHopNumber: &one},
		"Route to h, which is at hop 7:":                                                                        {Host: "h", DestinationHopNumber: &seven, Hops: []pingHopResult{hop}},
		"Route to h up to the last router that responded, because the hop number of the host is unknown:":       {Host: "h", Hops: []pingHopResult{hop}},
		"Route to h: Deriba could not determine the route, because the routers along the path did not respond.": {Host: "h"},
	} {
		if got := describePingRoute(result); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPingJSONContainsTheHops(t *testing.T) {
	document := pingDocument{
		Notes:     []string{},
		ProbeType: "Traceroute",
		Targets:   newPingResults(routedHosts, newRoutedMeasurement(t)),
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	requireDocumentedForm(t, string(encoded), "json.md", "`deriba ping`", 0)
	hops := document.Targets[0].Hops
	if hops[1].Lost != 3 || hops[1].MedianMilliseconds != nil || hops[1].RoundTripTimesMilliseconds[0] != nil {
		t.Errorf("got the silent hop %+v, want 3 lost pings", hops[1])
	}
	if !slices.Equal(hops[2].Addresses, []string{"10.0.3.1", "10.0.3.2"}) || hops[2].Lost != 1 || *hops[2].MedianMilliseconds != 22 {
		t.Errorf("got the hop %+v, want 1 lost ping and two addresses", hops[2])
	}
	// The keys exist with empty values for a hop that did not respond and for a host that was not measured.
	requireContains(t, string(encoded), `"route_measured":true,"destination_hop_number":4`, `"hop_number":2,"addresses":[]`,
		`"route_measured":false,"destination_hop_number":null,"hops":[]`)
}

// skipWithoutRouterReplies skips a test if this process may not open a socket for the replies of routers.
func skipWithoutRouterReplies(t *testing.T) {
	t.Helper()
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: 4, NeedsRouterReplies: true})
	if err != nil {
		t.Skipf("no ICMP socket that receives the replies of routers on this machine: %v", err)
	}
	socket.Close()
}

func TestPingWithTracerouteOnLoopback(t *testing.T) {
	skipWithoutRouterReplies(t)
	r := runCLI(t, t.TempDir(), "ping", "--probe", "traceroute", "--count", "2", "--interval", "0.05", "--timeout", "0.5", "127.0.0.1")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba is measuring 1 host with the probe Traceroute, sending 2 pings per host at intervals of 0.05 s.",
		"0/2", "Route to 127.0.0.1: your packets reach the host without passing through a router.")
	if strings.Contains(r.stdout, "hop  address") || strings.Contains(r.stdout, "Many routers") {
		t.Fatalf("the output describes routers, but the route has none:\n%s", r.stdout)
	}
	// The other probe types do not print routes.
	port := localTCPListener(t)
	r = runCLI(t, t.TempDir(), "ping", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port), "--count", "1", "127.0.0.1")
	requireSuccess(t, r)
	if strings.Contains(r.stdout, "Route to") || strings.Contains(r.stdout, "Many routers") {
		t.Fatalf("TCPPing printed a route:\n%s", r.stdout)
	}
}
