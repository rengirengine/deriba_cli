package probe

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deriba/internal/sampler"
)

// changedPlan returns a plan with one valid target after applying change.
func changedPlan(probeType string, change func(plan *SamplingPlan, target *SampledTarget)) SamplingPlan {
	plan := planOf(probeType, pingedHost("a", "127.0.0.1"))
	change(&plan, &plan.Probes[0].Targets[0])
	return plan
}

func TestNewSamplingChecksThePlan(t *testing.T) {
	withoutSaving := sampler.Pace{Normal: time.Second}
	cases := map[string]struct {
		plan SamplingPlan
		want string
	}{
		"an unknown probe type": {planOf("Ping", pingedHost("a", "127.0.0.1")), "Ping"},
		"an empty identifier":   {planOf("ICMP", pingedHost("", "127.0.0.1")), "probe ICMP has a target with an empty identifier"},
		"an identifier in two probes": {
			SamplingPlan{Probes: []SampledProbe{
				{ProbeType: "ICMP", Targets: []SampledTarget{pingedHost("a", "127.0.0.1")}},
				{ProbeType: "TCPPing", Targets: []SampledTarget{pingedHost("a", "127.0.0.1")}},
			}},
			`target identifier "a" appears twice in the plan`,
		},
		"an empty host": {planOf("ICMP", pingedHost("a", " ")), `target "a" does not have a host`},
		"a missing pace": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) { target.Pace = sampler.Pace{} }),
			`the Pace of target "a" must be above zero`,
		},
		"half a pace": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) { target.Pace = withoutSaving }),
			`the Pace of target "a" must be above zero`,
		},
		"half a pace of the route": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) { target.RoutePace = withoutSaving }),
			`the RoutePace of target "a" must be above zero`,
		},
		"the route of a check": {
			changedPlan("DNS", func(plan *SamplingPlan, target *SampledTarget) { target.RoutePace = everySecond }),
			`target "a" must not have a RoutePace, because the probe type DNS does not send echo requests`,
		},
		"a negative count": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) { target.PingCount = -1 }),
			`the PingCount of target "a" must not be negative (it is -1)`,
		},
		"routes without turns": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) {
				target.RoutePace = everySecond
				plan.RouteTurn = sampler.Pace{}
			}),
			"the RouteTurn of the plan must be above zero",
		},
		"half a turn without routes": {
			changedPlan("ICMP", func(plan *SamplingPlan, target *SampledTarget) { plan.RouteTurn = withoutSaving }),
			"the RouteTurn of the plan must be above zero",
		},
	}
	for name, testCase := range cases {
		_, err := NewSampling(testCase.plan)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%s: got the error %v, want %q", name, err, testCase.want)
		}
	}
}

// The configuration loader needs the type *SettingError to report the line of the setting.
func TestNewSamplingReportsTheWrongSetting(t *testing.T) {
	target := pingedHost("a", "127.0.0.1")
	target.Settings = Settings{"port": "none"}
	_, err := NewSampling(planOf("TCPPing", target))
	var settingError *SettingError
	if !errors.As(err, &settingError) || settingError.TargetIdentifier != "a" || settingError.SettingName != "port" {
		t.Errorf("got the error %#v, want a *SettingError about the port of target a", err)
	}
	plan := planOf("Traceroute", pingedHost("a", "127.0.0.1"))
	plan.Probes[0].ProbeSettings = Settings{"maxhops": "100"}
	_, err = NewSampling(plan)
	if !errors.As(err, &settingError) || settingError.TargetIdentifier != "" || settingError.SettingName != "maxhops" {
		t.Errorf("got the error %#v, want a *SettingError about the maxhops of the probe", err)
	}
}

func TestTheTargetsOfTheCore(t *testing.T) {
	routed := pingedHost("routed", "127.0.0.1")
	routed.RoutePace = sampler.Pace{Normal: 5 * time.Second, Saving: 25 * time.Second}
	slowPage := pingedHost("page", "127.0.0.1")
	slowPage.Settings = Settings{"timeout": "20"}
	slowPage.PingCount = 7
	sampling, err := NewSampling(SamplingPlan{
		Probes: []SampledProbe{
			{ProbeType: "Traceroute", ProbeSettings: Settings{"maxhops": "12", "timeout": "2"}, Targets: []SampledTarget{routed}},
			{ProbeType: "ICMPv6", Targets: []SampledTarget{pingedHost("plain", "::1")}},
			{ProbeType: "Curl", ProbeSettings: Settings{"timeout": "15"}, Targets: []SampledTarget{slowPage}},
		},
		RouteTurn: everySecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []sampler.Target{
		{Identifier: "routed", Pace: everySecond, Timeout: 2 * time.Second, RoutePace: routed.RoutePace, MaximumHops: 12},
		{Identifier: "plain", Pace: everySecond, Timeout: 1500 * time.Millisecond, MaximumHops: 30},
		{Identifier: "page", IsCheck: true, Pace: everySecond, Timeout: 20 * time.Second, PingCount: 7},
	}
	for index, target := range sampling.corePlan.Targets {
		if target != want[index] {
			t.Errorf("got the target %+v, want %+v", target, want[index])
		}
	}
	if len(sampling.corePlan.Targets) != len(want) || sampling.isLimited {
		t.Errorf("got %d targets, limited %v, want %d without a limit", len(sampling.corePlan.Targets), sampling.isLimited, len(want))
	}
}
