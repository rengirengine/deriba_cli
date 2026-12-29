package config

import (
	"os"
	"testing"
	"time"
)

// oldFiles is a configuration with all of SmokePing's settings for ping times and archives.
var oldFiles = map[string]string{
	"/etc/smokeping/config": `*** General ***
owner = Peter Random
offset = random

*** Database ***
step = 300
pings = 20
AVERAGE 0.5 1 1008
AVERAGE 0.5 12 4320
MIN 0.5 12 4320

@include probes
@include targets
`,
	"/etc/smokeping/probes": `*** Probes ***
+ FPing
offset = 50%
hostinterval = 1.5
++ FPingNormal
++ FPingLarge
packetsize = 1000
pings = 5
hostinterval = 3
+ DNS
step = 60
offset = 10%
+ TCPPing
step = 900
pings = 5
`,
	"/etc/smokeping/targets": `*** Targets ***
probe = FPingNormal
+ Site
++ Server
host = 192.0.2.1
++ ServerLarge
probe = FPingLarge
host = 192.0.2.1
++ Resolver
probe = DNS
pings = 10
hostinterval = 2
host = 192.0.2.53
++ Shop
probe = TCPPing
pings = 3
host = 192.0.2.2
++ Router
interval = 2
host = 192.0.2.3
`,
}

func TestFileForSmokePingWithAllSettingsOfItsSchedule(t *testing.T) {
	options := LoadOptions{
		ReadFile: func(path string) ([]byte, error) {
			content, exists := oldFiles[path]
			if !exists {
				return nil, os.ErrNotExist
			}
			return []byte(content), nil
		},
		DefaultDataDirectory: "/default/data",
	}
	configuration, err := Load("/etc/smokeping/config", options)
	if err != nil {
		t.Fatal(err)
	}
	for identifier, wantInterval := range map[string]time.Duration{
		"Site.Server":      15 * time.Second,
		"Site.ServerLarge": time.Minute,
		"Site.Resolver":    3 * time.Second,
		"Site.Shop":        time.Minute,
		"Site.Router":      2 * time.Second,
	} {
		requirePace(t, target(t, configuration, identifier), Pace{Interval: wantInterval})
	}
	requireWarnings(t, configuration,
		`/etc/smokeping/config:3: the recorder pings all targets continuously and ignores "offset". You can delete this setting`,
		`/etc/smokeping/config:8: Deriba ignores the archives in *** Database ***, because it always keeps the statistics per minute `+
			`for 90 days and the statistics per hour for 5 years. You can delete these lines`,
		`/etc/smokeping/probes:4: Deriba ignores "hostinterval". Write interval instead, which is the time between two pings to the same target`,
		`/etc/smokeping/targets:11: Deriba ignores "pings" in the sections of targets. Write interval instead`,
		`/etc/smokeping/config:6: Deriba pings without pauses and converts step and pings to interval = 3 for DNS, interval = 15 `+
			`for FPingNormal and interval = 60 (the longest permitted interval) for FPingLarge and TCPPing. `+
			`Write interval in the probe section or in *** Targets *** instead of step and pings`)
}

func TestStepAndPingsGiveAnInterval(t *testing.T) {
	cases := []struct {
		name string
		// source is the first part of a file, to which the test adds two targets.
		source      string
		want        time.Duration
		wantReason  string
		wantWarning string
	}{
		{
			name:        "both in the database",
			source:      "*** Database ***\nstep = 300\npings = 20\n*** Targets ***\n",
			want:        15 * time.Second,
			wantReason:  "20 pings within 300 seconds, according to pings and step",
			wantWarning: "test.conf:2: Deriba pings without pauses and converts step and pings to interval = 15 for ICMP.",
		},
		{
			name:        "the step alone",
			source:      "*** Database ***\nstep = 60\n*** Targets ***\n",
			want:        3 * time.Second,
			wantReason:  "20 pings within 60 seconds, according to pings and step",
			wantWarning: "test.conf:2: Deriba pings without pauses and converts step and pings to interval = 3 for ICMP.",
		},
		{
			name:        "the pings alone, in the probe section",
			source:      "*** Probes ***\n+ ICMP\npings = 7\n*** Targets ***\n",
			want:        42857 * time.Millisecond,
			wantReason:  "7 pings within 300 seconds, according to pings and step",
			wantWarning: "test.conf:3: Deriba pings without pauses and converts step and pings to interval = 42.857 for ICMP.",
		},
		{
			name:        "the step of the database and the pings of the probe",
			source:      "*** Database ***\nstep = 60\npings = 20\n*** Probes ***\n+ ICMP\npings = 10\n*** Targets ***\n",
			want:        6 * time.Second,
			wantReason:  "10 pings within 60 seconds, according to pings and step",
			wantWarning: "test.conf:2: Deriba pings without pauses and converts step and pings to interval = 6 for ICMP.",
		},
		{
			name:        "too many pings",
			source:      "*** Database ***\nstep = 10\n*** Targets ***\n",
			want:        time.Second,
			wantReason:  "20 pings within 10 seconds, according to pings and step (the shortest permitted interval)",
			wantWarning: "test.conf:2: Deriba pings without pauses and converts step and pings to interval = 1 (the shortest permitted interval) for ICMP.",
		},
		{
			name:        "too few pings",
			source:      "*** Probes ***\n+ ICMP\npings = 1\nstep = 1073741824\n*** Targets ***\n",
			want:        time.Minute,
			wantReason:  "1 ping within 1073741824 seconds, according to pings and step (the longest permitted interval)",
			wantWarning: "test.conf:4: Deriba pings without pauses and converts step and pings to interval = 60 (the longest permitted interval) for ICMP.",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			configuration := parse(t, testCase.source+"+ A\nhost = 192.0.2.1\n+ B\nhost = 192.0.2.2\n")
			requirePace(t, target(t, configuration, "A"), Pace{Interval: testCase.want})
			reason := target(t, configuration, "A").Pace.variables["interval"].defaultReason
			if reason != testCase.wantReason {
				t.Errorf("reason %q, want %q", reason, testCase.wantReason)
			}
			requireWarnings(t, configuration, testCase.wantWarning+
				" Write interval in the probe section or in *** Targets *** instead of step and pings")
		})
	}
}

// step and pings have no effect if all targets have an interval or if there are no measured targets.
func TestStepAndPingsWithoutAnEffect(t *testing.T) {
	const want = "test.conf:2: Deriba uses interval as the time between two pings and ignores the settings step and pings. You can delete these two settings"
	for _, source := range []string{
		"*** Database ***\nstep = 300\n*** Probes ***\n+ ICMP\ninterval = 2\n*** Targets ***\n+ A\nhost = 192.0.2.1\n",
		"*** Database ***\nstep = 300\n*** Targets ***\ninterval = 2\n+ A\nhost = 192.0.2.1\n",
		"*** Database ***\npings = 5\n*** Targets ***\n+ A\n",
	} {
		configuration := parse(t, source)
		requireWarnings(t, configuration, want)
		for _, target := range configuration.MeasuredTargets() {
			requirePace(t, target, Pace{Interval: 2 * time.Second})
		}
	}
}

func TestStepAndPingsFollowOneRuleInDatabaseAndProbeSections(t *testing.T) {
	const wantStep = `step = "1073741825" is not valid. Write a whole number of seconds from 1 to 1073741824`
	const wantPings = `pings = "1001" is not valid. Write a whole number from 1 to 1000`
	for source, want := range map[string]string{
		"*** Database ***\nstep = 1073741825\n":       "test.conf:2: " + wantStep,
		"*** Probes ***\n+ ICMP\nstep = 1073741825\n": "test.conf:3: " + wantStep,
		"*** Database ***\npings = 1001\n":            "test.conf:2: " + wantPings,
		"*** Probes ***\n+ ICMP\npings = 1001\n":      "test.conf:3: " + wantPings,
	} {
		err := parseError(t, source+"*** Targets ***\n", LoadOptions{})
		if err.Error() != want {
			t.Errorf("error:\n%v\nwant:\n%s", err, want)
		}
	}
	// The maximum values are valid.
	parse(t, "*** Database ***\nstep = 1073741824\npings = 1000\n*** Probes ***\n+ ICMP\nstep = 1073741824\npings = 1000\n*** Targets ***\n")
}
