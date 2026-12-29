package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deriba/internal/alertpattern"
	"deriba/internal/config"
)

func TestConfigCheck(t *testing.T) {
	home := t.TempDir()
	path := writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLI(t, home, "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "The configuration file "+path+" does not contain errors. With this file, the recorder would measure 2 targets with 1 probe, "+
		"evaluate 1 alert and store the measurements in "+filepath.Join(home, ".local", "share", "deriba")+".\n")

	// Warnings must have the same format for valid and invalid configurations.
	warning := "warning: " + path + `:2: Deriba ignores "menu" in all sections`
	writeConfig(t, home, "*** Targets ***\nmenu = Top\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, warning)
	writeConfig(t, home, "*** Targets ***\nmenu = Top\nprobe = IMCP\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "config", "check")
	if r.exitCode != exitFailure || r.stdout != "" {
		t.Fatalf("a configuration with an error: %+v", r)
	}
	requireContains(t, r.stderr, path+`:3: unknown probe "IMCP" (did you mean "ICMP"?)`, warning)
}

func TestConfigExplain(t *testing.T) {
	home := t.TempDir()
	path := writeConfig(t, home, `*** Targets ***
interval = 2
+ Internet
++ Cloudflare
host = 192.0.2.1
++ Quad9
host = 192.0.2.2
`)
	r := runCLI(t, home, "config", "explain", "cloudflare")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Target Internet.Cloudflare  ("+path+":4)\n",
		"  interval         2                            inherited from the section *** Targets *** ("+path+":2)\n",
		"  interval         2 seconds                    set for the target (see above)\n",
		"  data file        "+filepath.Join(home, ".local", "share", "deriba", "history", "targets", "Internet.Cloudflare.history")+"\n")
	if strings.Contains(r.stdout, "Quad9") {
		t.Errorf("the explanation of one target contains another one:\n%s", r.stdout)
	}

	r = runCLI(t, home, "config", "explain")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Target Internet.Cloudflare ", "\n"+strings.Repeat("─", 72)+"\nTarget Internet.Quad9 ")
}

func TestConfigPaths(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "config", "paths")
	requireSuccess(t, r)
	requireContains(t, r.stdout, filepath.Join(home, ".config", "deriba", "config"), "the XDG default", "deribad.sock")
}

func TestConfigInitWritesTheStarterFileOnce(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "config", "init")
	requireSuccess(t, r)
	path := filepath.Join(home, ".config", "deriba", "config")
	requireContains(t, r.stdout, path)
	content, err := os.ReadFile(path)
	if err != nil || string(content) != starterConfiguration {
		t.Fatalf("%s does not contain the starter configuration: %v", path, err)
	}
	r = runCLI(t, home, "config", "init")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "already exists, and Deriba does not replace it. Run `deriba config check` to check this file for errors") {
		t.Fatalf("second init: %+v", r)
	}
	customPath := filepath.Join(home, "alternate config")
	r = runCLI(t, home, "config", "init", "--config", customPath)
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba created the configuration file "+customPath+".",
		fmt.Sprintf("`deriba config check --config %q`", customPath), fmt.Sprintf("`deriba start --config %q`", customPath))
}

// parseStarter loads a text that is based on the starter file. Warnings are failures, because the starter
// file is the first configuration that users see.
func parseStarter(t *testing.T, text string) *config.Configuration {
	t.Helper()
	configuration, err := config.Parse("starter", []byte(text), config.LoadOptions{DefaultDataDirectory: "/d", Strict: true})
	if err != nil {
		t.Fatalf("the starter file is not valid: %v", err)
	}
	if len(configuration.Warnings) > 0 {
		t.Fatalf("the starter file has warnings: %v", configuration.Warnings)
	}
	return configuration
}

func TestStarterFileWithTheTracerouteProbe(t *testing.T) {
	// The starter file contains the Traceroute probe in a comment. It must remain valid if the user removes the
	// comment sign.
	const comment = "\n#probe = Traceroute\n"
	if strings.Count(starterConfiguration, comment) != 1 {
		t.Fatalf("the starter file lacks the comment %q", comment)
	}
	configuration := parseStarter(t, strings.Replace(starterConfiguration, comment, "\nprobe = Traceroute\n", 1))
	cloudflare, err := configuration.FindTarget("Internet.Cloudflare")
	if err != nil || cloudflare.ProbeName != "Traceroute" {
		t.Fatalf("target %+v, error %v", cloudflare, err)
	}
	// ICMP and Traceroute must not be restricted to IPv4 in the starter file. Otherwise, they could not measure
	// on networks that support only IPv6 (see probe/network.go).
	for _, probeName := range []string{"ICMP", "Traceroute"} {
		instance := configuration.Probes[probeName]
		if instance == nil || instance.Settings["ipversion"].Value != "auto" {
			t.Errorf("probe %s of the starter file: %+v, want ipversion = auto", probeName, instance)
		}
	}
}

func TestAlertsOfTheStarterFile(t *testing.T) {
	alerts := parseStarter(t, starterConfiguration).Alerts
	for _, alertName := range []string{"packetloss", "latency"} {
		if !alerts.Definitions[alertName].EdgeTrigger {
			t.Errorf("the alert %s does not have edgetrigger = yes", alertName)
		}
	}
	repeat := func(value float64, count int) []float64 {
		return slices.Repeat([]float64{value}, count)
	}
	cases := []struct {
		name      string
		alertName string
		values    []float64
		isRaised  bool
	}{
		{"two lost minutes", "packetloss", []float64{0, 0, 100, 100}, false},
		{"an outage that begins within a minute", "packetloss", []float64{0, 30, 100, 100}, true},
		{"loss in each second minute", "packetloss", []float64{20, 0, 20, 0, 20}, true},
		{"two minutes without loss in between", "packetloss", []float64{100, 0, 0, 100, 100}, false},
		{"a steady loss of 3 percent", "packetloss", repeat(3, 60), false},
		{"15 minutes after an outage", "packetloss", append(repeat(100, 3), repeat(0, 15)...), true},
		{"16 minutes after an outage", "packetloss", append(repeat(100, 3), repeat(0, 16)...), false},
		{"four slow minutes", "latency", append(repeat(20, 5), repeat(120, 4)...), false},
		{"five slow minutes", "latency", append(repeat(20, 5), repeat(120, 5)...), true},
		{"an unknown minute among slow ones", "latency", []float64{120, 120, 120, math.NaN(), 120, 120}, false},
		{"10 minutes after five slow ones", "latency", append(repeat(120, 5), repeat(20, 10)...), true},
		{"11 minutes after five slow ones", "latency", append(repeat(120, 5), repeat(20, 11)...), false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pattern := alerts.Definitions[testCase.alertName].Pattern
			isRaised := pattern.Matches(alertpattern.History{Values: testCase.values})
			if isRaised != testCase.isRaised {
				t.Errorf("the alert %s is raised: %v, want %v", testCase.alertName, isRaised, testCase.isRaised)
			}
		})
	}
}
