package main

import (
	"strings"
	"testing"
	"time"
)

func TestReportComparesIPv4WithIPv6(t *testing.T) {
	noon := noonOfYesterday(t)
	window := minutesAfter(noon, 20, 60)
	computer := testComputer{
		start: noon,
		end:   window.end,
		targets: []testTarget{
			{identifier: "Shop.V4", host: "192.0.2.1", probeType: "TCPPing", interval: 5 * time.Second, ping: answersAfter(10)},
			{identifier: "Shop.V6", host: "2001:db8::1", probeType: "TCPPing", interval: 5 * time.Second, ping: answersAfter(30).losingIn(window, 4)},
			// This host name can have addresses of both versions.
			{identifier: "Shop.Name", host: "example.com", address: "192.0.2.1", probeType: "TCPPing", interval: 5 * time.Second, ping: answersAfter(10)},
		},
	}
	home := computer.install(t)
	r := runInWindow(t, home, window, "report")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout),
		"Over IPv4, 1 target had an average packet loss of 0.0% and an average median of 10.0 ms. "+
			"Over IPv6, 1 target had an average packet loss of 25.0% and an average median of 30.0 ms.")

	r = runInWindow(t, home, window, "report", "--sort", "name", "--json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba report`", 0)
	document := decodeReport(t, r)
	if len(document.IPVersions) != 2 || len(document.Targets) != 3 {
		t.Fatalf("got %+v, want two versions and three targets", document)
	}
	ipv4, ipv6 := document.IPVersions[0], document.IPVersions[1]
	if ipv4.IPVersion != 4 || ipv4.TargetCount != 1 || ipv4.TargetsWithData != 1 || *ipv4.LossPercentAverage != 0 || *ipv4.MedianMillisecondsAverage != 10 {
		t.Errorf("got the summary of IPv4 %+v", ipv4)
	}
	if ipv6.IPVersion != 6 || ipv6.TargetCount != 1 || *ipv6.LossPercentAverage != 25 || *ipv6.MedianMillisecondsAverage != 30 {
		t.Errorf("got the summary of IPv6 %+v", ipv6)
	}
	name, v4, v6 := document.Targets[0], document.Targets[1], document.Targets[2]
	if name.TargetIdentifier != "Shop.Name" || name.IPVersion != nil || *v4.IPVersion != 4 || *v6.IPVersion != 6 {
		t.Errorf("got the versions %v, %v and %v of the targets", name.IPVersion, v4.IPVersion, v6.IPVersion)
	}
}

// A report with only one version must not contain a comparison.
func TestReportOfOneIPVersionDoesNotCompare(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 0, 60), "report")
	requireSuccess(t, r)
	if strings.Contains(r.stdout, "Over IPv4") || strings.Contains(r.stdout, "Over IPv6") {
		t.Errorf("the report compares the versions of IP:\n%s", r.stdout)
	}
	document := decodeReport(t, runInWindow(t, home, minutesAfter(noon, 0, 60), "report", "--json"))
	if len(document.IPVersions) != 1 || document.IPVersions[0].IPVersion != 4 || document.IPVersions[0].TargetCount != 2 {
		t.Errorf("got the versions %+v, want IPv4 with two targets", document.IPVersions)
	}
}
