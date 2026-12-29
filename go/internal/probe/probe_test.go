package probe

import (
	"context"
	"strings"
	"testing"
	"time"

	"deriba/internal/sampler"
)

// run measures the request. The default interval between pings is 20 ms.
func run(t *testing.T, request MeasurementRequest) Measurement {
	t.Helper()
	if request.Interval == 0 {
		request.Interval = 20 * time.Millisecond
	}
	measurement, err := Measure(context.Background(), request)
	if err != nil {
		t.Fatalf("Measure: %v", err)
	}
	requireConsistentMeasurement(t, request, measurement)
	for index, target := range measurement.Targets {
		if len(target.Pings) != request.PingCount {
			t.Fatalf("%s has %d pings, want %d", request.Targets[index].Identifier, len(target.Pings), request.PingCount)
		}
	}
	return measurement
}

func answeredPings(target TargetMeasurement) []sampler.Ping {
	var answered []sampler.Ping
	for _, ping := range target.Pings {
		if ping.Outcome == sampler.OutcomeAnswered {
			answered = append(answered, ping)
		}
	}
	return answered
}

func requireAllAnswered(t *testing.T, target TargetMeasurement, maximumTime time.Duration) {
	t.Helper()
	for index, ping := range target.Pings {
		if ping.Outcome != sampler.OutcomeAnswered || ping.RoundTripTime <= 0 || ping.RoundTripTime > maximumTime {
			t.Fatalf("ping %d is not answered within %v: %+v", index+1, maximumTime, ping)
		}
	}
}

func requireNoneAnswered(t *testing.T, target TargetMeasurement) {
	t.Helper()
	answered := answeredPings(target)
	if len(answered) > 0 {
		t.Fatalf("%d pings were answered, want none: %+v", len(answered), answered)
	}
}

// requireAddress checks that all pings were sent to the address want.
func requireAddress(t *testing.T, target TargetMeasurement, want string) {
	t.Helper()
	for _, ping := range target.Pings {
		if ping.Address != want {
			t.Fatalf("a ping to %s went to the address %q, want %q", ping.TargetIdentifier, ping.Address, want)
		}
	}
}

func requireMessage(t *testing.T, target TargetMeasurement, want string) {
	t.Helper()
	for _, ping := range target.Pings {
		if !strings.Contains(ping.Message, want) {
			t.Fatalf("a ping to %s has the message %q, want one that contains %q", ping.TargetIdentifier, ping.Message, want)
		}
	}
}

func TestUnknownProbeTypeSuggestsTheIntendedOne(t *testing.T) {
	_, err := Measure(context.Background(), requestTo("ICPM", 1, "x"))
	if err == nil || !strings.Contains(err.Error(), `did you mean "ICMP"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestSettingErrorsNameTheSetting(t *testing.T) {
	targets := []Target{{Identifier: "a", Host: "127.0.0.1"}}
	for _, c := range []struct {
		probe    string
		settings Settings
		target   Settings
		want     string
	}{
		{"ICMP", Settings{"tiemout": "1"}, nil, `ICMP probes do not have the setting "tiemout" (did you mean "timeout"?)`},
		{"ICMP", Settings{"timeout": "soon"}, nil, `timeout = "soon" is not valid. Write a number of seconds`},
		{"ICMP", Settings{"packetsize": "70000"}, nil, `packetsize = "70000" is not valid. Write a whole number from 0 to 65507`},
		{"ICMP", nil, Settings{"port": "80"}, `ICMP probes do not have the setting "port"`},
		{"ICMP", Settings{"socket": "magic"}, nil, `socket = "magic" is not valid`},
		{"TCPPing", nil, Settings{"port": "http"}, `port = "http" is not valid. Write a whole number from 1 to 65535`},
		{"DNS", Settings{"protocol": "quic"}, nil, "protocol"},
		{"DNS", nil, Settings{"lookup": "bad..name"}, "lookup"},
		{"Curl", Settings{"urlformat": "ftp://%host%/"}, nil, "urlformat"},
		{"Curl", nil, Settings{"insecure_ssl": "maybe"}, "insecure_ssl"},
	} {
		tt := append([]Target(nil), targets...)
		tt[0].Settings = c.target
		err := ValidateSettings(c.probe, c.settings, tt)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v %v: err = %v, want it to contain %q", c.probe, c.settings, c.target, err, c.want)
		}
	}
}

func TestUnknownSettingsAreReportedInAlphabeticalOrder(t *testing.T) {
	for attempt := range 20 {
		err := ValidateSettings("ICMP", Settings{"zeta": "1", "alpha": "1"}, nil)
		if err == nil || !strings.Contains(err.Error(), `ICMP probes do not have the setting "alpha"`) {
			t.Fatalf("attempt %d: err = %v, want it to be about alpha", attempt, err)
		}
	}
}

func TestTheTargetsOfAMeasurementAreChecked(t *testing.T) {
	for _, testCase := range []struct {
		targets []Target
		want    string
	}{
		{[]Target{{Identifier: "a", Host: "x"}, {Identifier: "a", Host: "y"}}, "appears twice"},
		{[]Target{{Identifier: "a", Host: " "}}, "does not have a host"},
		{[]Target{{Identifier: "", Host: "x"}}, "empty identifier"},
	} {
		request := requestTo("TCPPing", 1)
		request.Targets = testCase.targets
		_, err := Measure(context.Background(), request)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("err = %v, want %q", err, testCase.want)
		}
	}
}

func TestEveryProbeTypeIsDocumented(t *testing.T) {
	for _, want := range []string{"Curl", "DNS", "ICMP", "ICMPv6", "TCPPing", "Traceroute", "Traceroute6"} {
		d, err := DescribeType(want)
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		if d.Summary == "" || len(d.Settings) == 0 {
			t.Fatalf("%s is undocumented: %+v", want, d)
		}
		for _, s := range d.Settings {
			if s.Name == "" || s.Meaning == "" {
				t.Fatalf("%s: undocumented setting %+v", want, s)
			}
		}
	}
}

func TestTheEndOfTheContextStopsAMeasurement(t *testing.T) {
	skipWithoutICMP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	request := requestTo("ICMP", 20, "127.0.0.1")
	request.Interval = 100 * time.Millisecond
	startedAt := time.Now()
	measurement, err := Measure(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if duration := time.Since(startedAt); duration > time.Second {
		t.Fatalf("the canceled measurement took %v", duration)
	}
	// Pings that were not sent are not in the result. The computer responds to the others immediately, except
	// possibly to the last one.
	target := measurement.Targets[0]
	answeredCount := len(answeredPings(target))
	if answeredCount == 0 || len(target.Pings) >= 20 || len(target.Pings) > answeredCount+1 {
		t.Fatalf("%d of %d pings were answered, want nearly all of fewer than 20", answeredCount, len(target.Pings))
	}
}

// If no host has an address, for example because the computer is offline, the measurement must end without
// waiting for the intervals between its pings.
func TestAMeasurementWithoutAddressesEndsAtOnce(t *testing.T) {
	startedAt := time.Now()
	measurement := run(t, MeasurementRequest{
		ProbeType: "ICMP",
		PingCount: 3,
		Interval:  5 * time.Second,
		// The lookup of an IPv6 address for an IPv4 probe fails without a query to the DNS server.
		Targets: []Target{{Identifier: "A", Host: "::1"}, {Identifier: "B", Host: "2001:db8::1"}},
	})
	if duration := time.Since(startedAt); duration > 2*time.Second {
		t.Fatalf("the measurement took %v, although it could not send any ping", duration)
	}
	for _, target := range measurement.Targets {
		requireNoneAnswered(t, target)
		requireMessage(t, target, "is not an IPv4 address")
	}
	if len(measurement.Notes) != 0 {
		t.Fatalf("notes %q", measurement.Notes)
	}
}

// A link-local IPv6 address such as fe80::1%en0 needs its zone, because the same address can exist on every
// interface.
func TestZonesOfIPv6AddressesAreKept(t *testing.T) {
	address, err := resolveHost(context.Background(), "fe80::1%en0", 6, lookupHostAddresses)
	if err != nil {
		t.Fatal(err)
	}
	if address.String() != "fe80::1%en0" {
		t.Fatalf("resolved fe80::1%%en0 to %q", address.String())
	}
	if _, err := resolveHost(context.Background(), "fe80::1%en0", 4, lookupHostAddresses); err == nil {
		t.Fatal("an IPv6 address was accepted for IPv4")
	}
	if got := expandURLFormat("http://%host%:8080/", "fe80::1%en0"); got != "http://[fe80::1%25en0]:8080/" {
		t.Fatalf("URL of fe80::1%%en0: %q", got)
	}
}
