package main

import (
	"testing"
	"time"
)

// `deriba ping` measures with ipversion = auto if the probe type has this setting, unless --set contains an
// IP version or a source address.
func TestPingFollowsTheNetworkToIPv6(t *testing.T) {
	for _, testCase := range []struct {
		probeTypeName string
		assignments   []string
		want          string
	}{
		{"ICMP", nil, "auto"},
		{"Traceroute", nil, "auto"},
		{"ICMP", []string{"ipversion=4"}, "4"},
		{"ICMP", []string{"sourceaddress=127.0.0.1"}, ""},
		{"ICMPv6", nil, ""},
		{"TCPPing", nil, ""},
	} {
		request, problem := newPingRequest(pingOptions{
			hosts:              []string{"example.org"},
			pingCount:          1,
			interval:           time.Second,
			probeTypeName:      testCase.probeTypeName,
			settingAssignments: testCase.assignments,
		})
		if problem != nil {
			t.Fatalf("%s %v: %v", testCase.probeTypeName, testCase.assignments, problem)
		}
		if got := request.ProbeSettings["ipversion"]; got != testCase.want {
			t.Fatalf("%s %v: ipversion %q, want %q", testCase.probeTypeName, testCase.assignments, got, testCase.want)
		}
	}
}
