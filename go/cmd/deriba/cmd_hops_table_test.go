package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDescribeUnansweredHops(t *testing.T) {
	cases := []struct {
		name     string
		document string
		want     string
	}{
		{
			name:     "all routers answer",
			document: `{"hops": [{"hop_number": 1, "loss_percent": 0}], "target": {"loss_percent": 0}}`,
			want:     "",
		},
		{
			name:     "the loss of a router continues to the target",
			document: `{"hops": [{"hop_number": 1, "loss_percent": 50}], "target": {"loss_percent": 10}}`,
			want:     "",
		},
		{
			name:     "one router limits its replies",
			document: `{"hops": [{"hop_number": 1, "loss_percent": 50}, {"hop_number": 2, "loss_percent": 0}], "target": {"loss_percent": 10}}`,
			want: "The router at hop 1 did not respond to all pings, although it forwarded your packets to the target. " +
				"Many routers limit the number of their replies, which does not affect your connection.",
		},
		{
			name: "one router limits its replies and one never answers",
			document: `{"hops": [{"hop_number": 1, "loss_percent": 50}, {"hop_number": 2, "problem": "the router at this hop has never responded"}],
				"target": {"loss_percent": 0}}`,
			want: "The routers at hops 1 and 2 did not respond to all pings, although they forwarded your packets to the target. " +
				"Many routers limit the number of their replies, which does not affect your connection.",
		},
		{
			name:     "the target does not have measurements",
			document: `{"hops": [{"hop_number": 1, "problem": "the router at this hop has never responded"}], "target": {}}`,
			want:     "",
		},
	}
	for _, testCase := range cases {
		var document hopsDocument
		err := json.Unmarshal([]byte(testCase.document), &document)
		if err != nil {
			t.Fatal(err)
		}
		if got := describeUnansweredHops(document); got != testCase.want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

func TestDescribeDomains(t *testing.T) {
	cases := []struct {
		name     string
		document string
		want     string
	}{
		{
			name:     "no router has a name",
			document: `{"hops": [{"hop_number": 1}]}`,
			want:     "",
		},
		{
			name:     "one router has a name",
			document: `{"hops": [{"hop_number": 1}, {"hop_number": 2, "domain": "example.net"}]}`,
			want:     "The domain in the DNS name of the router at hop 2, example.net, usually identifies the company that operates it.",
		},
		{
			name:     "the names of two routers have the same domain",
			document: `{"hops": [{"hop_number": 1, "domain": "example.net"}, {"hop_number": 2, "domain": "example.net"}]}`,
			want:     "The domain in the DNS names of the routers at hops 1 and 2, example.net, usually identifies the company that operates them.",
		},
		{
			name:     "two domains",
			document: `{"hops": [{"hop_number": 1, "domain": "example.com"}, {"hop_number": 2, "domain": "example.net"}]}`,
			want:     "The domains in the DNS names of the routers, example.com (hop 1) and example.net (hop 2), usually identify the companies that operate them.",
		},
	}
	for _, testCase := range cases {
		var document hopsDocument
		err := json.Unmarshal([]byte(testCase.document), &document)
		if err != nil {
			t.Fatal(err)
		}
		if got := describeDomains(document); got != testCase.want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

// If routers share the traffic, the table contains each address of a hop. The hop number of a target that has
// never responded is unknown.
func TestPrintedHopsWithSeveralAddressesAndAnUnknownTarget(t *testing.T) {
	var document hopsDocument
	err := json.Unmarshal([]byte(`{
		"hops": [
			{"hop_number": 1, "addresses": ["198.51.100.1", "198.51.100.2"], "sent": 60, "measured_seconds": 300,
			 "loss_percent": 0, "median_milliseconds": 8, "jitter_milliseconds": 1, "fastest_milliseconds": 7, "slowest_milliseconds": 9}
		],
		"target": {"target_identifier": "Internet.Cloudflare", "host": "192.0.2.1", "sent": 60, "measured_seconds": 300, "loss_percent": 100}
	}`), &document)
	if err != nil {
		t.Fatal(err)
	}
	document.addContinuingValues()
	if document.LossStartsAtHopNumber != nil {
		t.Errorf("the loss starts at the hop %d, want an unknown number", *document.LossStartsAtHopNumber)
	}
	var output strings.Builder
	printHops(&invocation{stdout: &output}, windowBetween(0, 300), document)
	requireRow(t, output.String(), "1", "198.51.100.1", "60", "0.0", "8.00", "1.00", "7.00", "9.00", "5 minutes")
	requireRow(t, output.String(), "198.51.100.2")
	requireRow(t, output.String(), "?", "192.0.2.1 (target)", "60", "100.0", "-", "-", "-", "-", "5 minutes", "start of the packet loss")
	requireContains(t, output.String(), "\nThe packet loss begins at the target or between the last responding router and the target.\n")
}
