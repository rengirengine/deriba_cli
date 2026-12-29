package main

import (
	"strings"
	"testing"
)

func TestProbesListsTheTypes(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "probes")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "\n  Curl        Measures", "\n  DNS         ", "\n  ICMP        ", "\n  ICMPv6      ", "\n  TCPPing     ",
		"\n  Traceroute  ", "\n  Traceroute6 ", "deriba probes TYPE")

	r = runCLI(t, home, "probes", "TCPPong")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "TCPPing"`) {
		t.Fatalf("unknown type: %+v", r)
	}
}

func TestNamesOfProbeTypesIgnoreLetterCase(t *testing.T) {
	typeName, problem := parseProbeTypeName("tcpping")
	if typeName != "TCPPing" || problem != nil {
		t.Errorf("tcpping is the type %q with the problem %v, want TCPPing", typeName, problem)
	}
}

func TestProbesPrintsTheSettingsOfAType(t *testing.T) {
	home := t.TempDir()
	const pace = `  pace             for the probe or a target, default automatic
                     With the value automatic, Deriba makes the intervals five
                     times as long, up to 60 seconds, while the computer runs
                     on battery power or in Low Power Mode. With the value
                     fixed, Deriba never changes the intervals.
`
	r := runCLI(t, home, "probes", "TCPPing")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "TCPPing: Measures the time to open a TCP connection to the target.",
		"\nSettings of the probe:\n  timeout          for the probe or a target, default 5 seconds\n",
		"\n  port             for the probe or a target, default 80\n                     TCP port to which the probe connects.\n",
		`
Settings for the time between the pings:
  interval         for the probe or a target, default 10 seconds
                     Number of seconds between two pings to the same target,
                     from 1 to 60.
`+pace)

	r = runCLI(t, home, "probes", "Traceroute")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "\n  maxhops          only for the probe, default 30\n",
		"\n  sourceaddress    only for the probe, without a default value\n",
		"\n  interval         for the probe or a target, default 1 second\n",
		`
  routeinterval    for the probe or a target, default 5 seconds
                     Number of seconds between two pings to the same router
                     along the path to the target, from 1 to 60. The default is
                     5, or the value of interval if that is longer.
`+pace)
}

// Deriba ignores these settings of SmokePing, so the command must not list them.
func TestProbesDoesNotNameIgnoredSettings(t *testing.T) {
	home := t.TempDir()
	for _, typeName := range []string{"ICMP", "Traceroute", "DNS", "TCPPing", "Curl"} {
		r := runCLI(t, home, "probes", typeName)
		requireSuccess(t, r)
		for _, setting := range []string{"hostinterval", "step", "pings", "offset", "forks", "binary"} {
			if strings.Contains(r.stdout, "\n  "+setting+" ") {
				t.Errorf("the settings of %s contain %s:\n%s", typeName, setting, r.stdout)
			}
		}
		hasRouteInterval := strings.Contains(r.stdout, "routeinterval")
		if hasRouteInterval != (typeName == "Traceroute") {
			t.Errorf("routeinterval among the settings of %s: %v", typeName, hasRouteInterval)
		}
	}
}
