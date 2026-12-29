package config

import (
	"reflect"
	"testing"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
)

func TestPaceOfEachProbeTypeByDefault(t *testing.T) {
	cases := map[string]Pace{
		"ICMP":        {Interval: time.Second},
		"FPing6":      {Interval: time.Second},
		"Traceroute":  {Interval: time.Second, RouteInterval: 5 * time.Second},
		"Traceroute6": {Interval: time.Second, RouteInterval: 5 * time.Second},
		"DNS":         {Interval: 10 * time.Second},
		"TCPPing":     {Interval: 10 * time.Second},
		"Curl":        {Interval: time.Minute},
	}
	for probeName, want := range cases {
		configuration := parse(t, "*** Targets ***\n+ A\nprobe = "+probeName+"\nhost = 192.0.2.1\n")
		requirePace(t, target(t, configuration, "A"), want)
		requireWarnings(t, configuration)
	}
}

// requirePace ignores Pace.variables.
func requirePace(t *testing.T, target *TargetSection, want Pace) {
	t.Helper()
	got := target.Pace
	if got.Interval != want.Interval || got.RouteInterval != want.RouteInterval || got.isFixed != want.isFixed {
		t.Errorf("pace of %s: every %v, routers every %v, fixed %v. want %v, %v, %v", target.Identifier,
			got.Interval, got.RouteInterval, got.isFixed, want.Interval, want.RouteInterval, want.isFixed)
	}
}

// Target values override probe values, and subprobe values override those of the parent section.
func TestPaceOfATargetAndOfItsProbe(t *testing.T) {
	configuration := parse(t, `*** Probes ***
+ Traceroute
interval = 2
routeinterval = 7.5
++ Quick
++ Slow
interval = 20
pace = fixed
+ ICMP
interval = 3
*** Targets ***
+ Quick
probe = Quick
host = 192.0.2.1
+ Slow
probe = Slow
host = 192.0.2.2
+ Office
probe = Slow
interval = 4
pace = automatic
++ Printer
host = 192.0.2.3
++ Server
probe = ICMP
routeinterval = 60
host = 192.0.2.4
++ Router
interval = 60
routeinterval = 1
host = 192.0.2.5
+ Plain
host = 192.0.2.6
`)
	requirePace(t, target(t, configuration, "Quick"), Pace{Interval: 2 * time.Second, RouteInterval: 7500 * time.Millisecond})
	requirePace(t, target(t, configuration, "Slow"), Pace{Interval: 20 * time.Second, RouteInterval: 7500 * time.Millisecond, isFixed: true})
	requirePace(t, target(t, configuration, "Office.Printer"), Pace{Interval: 4 * time.Second, RouteInterval: 7500 * time.Millisecond})
	requirePace(t, target(t, configuration, "Office.Server"), Pace{Interval: 4 * time.Second})
	requirePace(t, target(t, configuration, "Office.Router"), Pace{Interval: time.Minute, RouteInterval: time.Second})
	requirePace(t, target(t, configuration, "Plain"), Pace{Interval: 3 * time.Second})
	requireWarnings(t, configuration,
		"test.conf:26: Deriba ignores routeinterval in this section, because ICMP probes do not measure the routers along the path to the target")
}

// The default routeinterval is never shorter than the interval of the target.
func TestRouteIntervalFollowsALongInterval(t *testing.T) {
	configuration := parse(t, "*** Targets ***\nprobe = Traceroute\ninterval = 12\n+ A\nhost = 192.0.2.1\n")
	requirePace(t, target(t, configuration, "A"), Pace{Interval: 12 * time.Second, RouteInterval: 12 * time.Second})
}

// Unknown names are errors in probe sections, but only warnings in target sections.
func TestMisspelledIntervalsGetASuggestion(t *testing.T) {
	err := parseError(t, "*** Probes ***\n+ DNS\nintervall = 5\n+ Traceroute\nroute_interval = 5\n*** Targets ***\n+ A\nhost = 192.0.2.1\n", LoadOptions{})
	want := "test.conf:3: DNS probes do not have the setting \"intervall\" (did you mean \"interval\"?). Run `deriba probes DNS` to list all settings\n" +
		"test.conf:5: Traceroute probes do not have the setting \"route_interval\" (did you mean \"routeinterval\"?). Run `deriba probes Traceroute` to list all settings"
	if err.Error() != want {
		t.Errorf("errors:\n%v\nwant:\n%s", err, want)
	}
	configuration := parse(t, "*** Targets ***\n+ A\ninterva = 5\nhost = 192.0.2.1\n")
	requirePace(t, target(t, configuration, "A"), Pace{Interval: time.Second})
	requireWarnings(t, configuration, `test.conf:3: unknown setting "interva" in the section Targets A (did you mean "interval"?). Deriba ignores this line`)
}

func TestInvalidPacesAreErrors(t *testing.T) {
	const expected = " is not valid. Write a number of seconds from 1 to 60"
	cases := map[string]string{
		"interval = 0.9":        `interval = "0.9"` + expected,
		"interval = 61":         `interval = "61"` + expected,
		"interval = NaN":        `interval = "NaN"` + expected,
		"interval = 5s":         `interval = "5s"` + expected,
		"routeinterval = -5":    `routeinterval = "-5"` + expected,
		"pace = slow":           `pace = "slow" is not valid. Write automatic or fixed`,
		"pace = Fixed":          `pace = "Fixed" is not valid. Write automatic or fixed`,
		"routeinterval = 1e300": `routeinterval = "1e300"` + expected,
	}
	for line, want := range cases {
		inProbe := parseError(t, "*** Probes ***\n+ Traceroute\n"+line+"\n*** Targets ***\nprobe = Traceroute\n+ A\nhost = 192.0.2.1\n", LoadOptions{})
		if inProbe.Error() != "test.conf:3: "+want {
			t.Errorf("%s in a probe section: %v\nwant test.conf:3: %s", line, inProbe, want)
		}
		inTargets := parseError(t, "*** Targets ***\nprobe = Traceroute\n"+line+"\n+ A\nhost = 192.0.2.1\n", LoadOptions{})
		if inTargets.Error() != "test.conf:3: "+want {
			t.Errorf("%s in a target section: %v\nwant test.conf:3: %s", line, inTargets, want)
		}
	}
}

func TestRouteIntervalOfAProbeWithoutRoutesIsIgnored(t *testing.T) {
	configuration := parse(t, "*** Probes ***\n+ FPing\nrouteinterval = 10\n*** Targets ***\nrouteinterval = 10\nprobe = FPing\n+ A\nhost = 192.0.2.1\n")
	requirePace(t, target(t, configuration, "A"), Pace{Interval: time.Second})
	requireWarnings(t, configuration,
		"test.conf:3: Deriba ignores routeinterval in this section, because ICMP probes do not measure the routers along the path to the target")
}

// The results of a minute are available only after its last ping has ended, so long timeouts are limited.
func TestLongTimeoutsAreShortened(t *testing.T) {
	configuration := parse(t, `*** Probes ***
+ TCPPing
timeout = 60
+ DNS
timeout = 10
*** Targets ***
+ A
probe = TCPPing
host = 192.0.2.1
+ B
probe = DNS
timeout = 10.5
host = 192.0.2.2
`)
	requireWarnings(t, configuration,
		"test.conf:3: Deriba reduces the timeout from 60 to 10 seconds, because the results of a minute are complete only after its last ping has ended",
		"test.conf:12: Deriba reduces the timeout from 10.5 to 10 seconds, because the results of a minute are complete only after its last ping has ended")
	if got := configuration.Probes["TCPPing"].Settings["timeout"].Value; got != "10" {
		t.Errorf("timeout of the probe: %s", got)
	}
	if got := target(t, configuration, "B").effective["timeout"].Value; got != "10" {
		t.Errorf("timeout of the target: %s", got)
	}
}

func TestSamplingPlanContainsThePaceAndTheSettingsOfEachTarget(t *testing.T) {
	configuration := parse(t, `*** Probes ***
+ ICMP
packetsize = 100
+ Traceroute
+ Curl
*** Targets ***
+ Router
host = _gateway
pace = fixed
+ Far
probe = Traceroute
host = 192.0.2.1
interval = 2.5
+ Page
probe = Curl
host = 192.0.2.2
expect = hello
+ Both
host = /Router /Far
`)
	plan := configuration.SamplingPlan()
	want := []probe.SampledProbe{
		{
			ProbeType:     "Curl",
			ProbeSettings: probe.Settings{},
			Targets: []probe.SampledTarget{{
				Target: probe.Target{Identifier: "Page", Host: "192.0.2.2", Settings: probe.Settings{"expect": "hello"}},
				Pace:   sampler.FixedPace(time.Minute),
			}},
		},
		{
			ProbeType:     "ICMP",
			ProbeSettings: probe.Settings{"packetsize": "100"},
			Targets: []probe.SampledTarget{{
				Target: probe.Target{Identifier: "Router", Host: "_gateway", Settings: probe.Settings{}},
				Pace:   sampler.FixedPace(time.Second),
			}},
		},
		{
			ProbeType:     "Traceroute",
			ProbeSettings: probe.Settings{},
			Targets: []probe.SampledTarget{{
				Target:    probe.Target{Identifier: "Far", Host: "192.0.2.1", Settings: probe.Settings{}},
				Pace:      sampler.Pace{Normal: 2500 * time.Millisecond, Saving: 12500 * time.Millisecond},
				RoutePace: sampler.Pace{Normal: 5 * time.Second, Saving: 25 * time.Second},
			}},
		},
	}
	if !reflect.DeepEqual(plan.Probes, want) {
		t.Errorf("plan:\n%+v\nwant:\n%+v", plan.Probes, want)
	}
	if plan.RouteTurn != sampler.FixedPace(time.Second) {
		t.Errorf("turn of the routes: %v", plan.RouteTurn)
	}
	_, err := probe.NewSampling(plan)
	if err != nil {
		t.Errorf("NewSampling: %v", err)
	}
}
