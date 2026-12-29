package config

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, source string) *Configuration {
	t.Helper()
	c, err := Parse("test.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/default/data"})
	if err != nil {
		t.Fatalf("Parse:\n%v", err)
	}
	return c
}

func parseError(t *testing.T, source string, options LoadOptions) error {
	t.Helper()
	if options.DefaultDataDirectory == "" {
		options.DefaultDataDirectory = "/default/data"
	}
	_, err := Parse("test.conf", []byte(source), options)
	if err == nil {
		t.Fatalf("expected an error for:\n%s", source)
	}
	return err
}

func target(t *testing.T, c *Configuration, identifier string) *TargetSection {
	t.Helper()
	ts, err := c.FindTarget(identifier)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func warningTexts(configuration *Configuration) []string {
	var texts []string
	for _, warning := range configuration.Warnings {
		texts = append(texts, warning.String())
	}
	return texts
}

// requireWarnings compares the complete list of warnings, including the order.
func requireWarnings(t *testing.T, configuration *Configuration, want ...string) {
	t.Helper()
	got := warningTexts(configuration)
	if !slices.Equal(got, want) {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func requireWarningsContain(t *testing.T, configuration *Configuration, want ...string) {
	t.Helper()
	warnings := strings.Join(warningTexts(configuration), "\n")
	for _, text := range want {
		if !strings.Contains(warnings, text) {
			t.Errorf("%q is missing in the warnings:\n%s", text, warnings)
		}
	}
}

func TestSmokePingDistributionConfigLoadsUnchanged(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "..", "tests", "fixtures", "smokeping-config.dist"), LoadOptions{DefaultDataDirectory: "/unused"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.General.DataDirectory != "/var/lib/smokeping" || c.General.SendmailProgram != "/usr/sbin/sendmail" {
		t.Fatalf("General: %+v", c.General)
	}
	fping := c.Probes["FPing"]
	if fping == nil || fping.name != "FPing" || fping.Type != "ICMP" {
		t.Fatalf("FPing probe: %+v", fping)
	}
	someloss := c.Alerts.Definitions["someloss"]
	if someloss == nil || someloss.Type != "loss" || someloss.Pattern.Source != ">0%,*12*,>0%,*12*,>0%" || someloss.Comment != "loss 3 times  in a row" {
		t.Fatalf("alert: %+v", someloss)
	}
	local := target(t, c, "Local.LocalMachine")
	if local.Host != "localhost" || local.ProbeName != "FPing" || local.Title != "This host" {
		t.Fatalf("Local.LocalMachine: %+v", local)
	}
	if probe := local.effective["probe"]; probe.origin != OriginKindInherited || probe.inheritedFrom != "*** Targets ***" || probe.position.Line != 124 {
		t.Fatalf("probe provenance %+v", probe)
	}
	if measured := c.MeasuredTargets(); len(measured) != 1 || measured[0] != local {
		t.Fatalf("measured targets %v", measured)
	}
	requirePace(t, local, Pace{Interval: 15 * time.Second})
	requireWarningsContain(t, c,
		`smokeping-config.dist:5: Deriba ignores "mailhost"`,
		`smokeping-config.dist:35: Deriba pings without pauses and converts step and pings to interval = 15 for FPing.`,
		`smokeping-config.dist:40: Deriba ignores the archives in *** Database ***`,
		`smokeping-config.dist:48: Deriba ignores the section Presentation with the settings for the web pages of SmokePing`,
		`smokeping-config.dist:110: Deriba ignores "binary"`,
		`smokeping-config.dist:128: Deriba ignores "remark"`)
	warnings := strings.Join(warningTexts(c), "\n")
	if strings.Contains(warnings, "unknown") {
		t.Errorf("SmokePing's own example must not produce unknown-variable warnings:\n%s", warnings)
	}
	// The file sets menu in three sections, but Deriba warns once per variable.
	if count := strings.Count(warnings, `Deriba ignores "menu"`); count != 1 {
		t.Errorf("menu is reported %d times, want once:\n%s", count, warnings)
	}
}

func TestMinimalConfigIsJustTargets(t *testing.T) {
	c := parse(t, `
*** Targets ***
+ Internet
++ Cloudflare
host = 1.1.1.1
`)
	cf := target(t, c, "Internet.Cloudflare")
	if cf.ProbeName != "ICMP" || cf.effective["probe"].origin != OriginKindDefault {
		t.Fatalf("default probe: %q %+v", cf.ProbeName, cf.effective["probe"])
	}
	if cf.Title != "Cloudflare" {
		t.Fatalf("the title defaults to the section name: %q", cf.Title)
	}
	icmp := c.Probes["ICMP"]
	if icmp == nil || !icmp.isImplicit {
		t.Fatalf("implicit ICMP probe: %+v", icmp)
	}
	if c.General.DataDirectory != "/default/data" {
		t.Fatalf("data directory %q", c.General.DataDirectory)
	}
}

// FPing and FPing6 are SmokePing's names for the ICMP and ICMPv6 probes. The probe keeps the name from the
// file, because targets refer to it. fping measures IPv4 and IPv6 hosts, so FPing uses ipversion = auto
// unless the settings determine the IP version.
func TestFPingStandsForTheICMPProbes(t *testing.T) {
	c := parse(t, "*** Probes ***\n"+
		"+ FPing\n"+
		"blazemode = true\n"+
		"usestdout = true\n"+
		"packetsize = 1000\n"+
		"++ FPingLarge\n"+
		"++ FPingFromAnIPv6Address\n"+
		"sourceaddress = ::1\n"+
		"++ FPingFromAnAddress\n"+
		"sourceaddress = 192.0.2.10\n"+
		"++ FPingOverIPv4\n"+
		"ipversion = 4\n"+
		"*** Targets ***\n"+
		"+ A\nprobe = FPingLarge\nhost = 192.0.2.1\n"+
		"+ B\nprobe = FPing6\nhost = 2001:db8::1\n")
	for _, want := range []struct {
		name       string
		typeName   string
		ipVersion  string
		packetSize string
	}{
		{"FPingLarge", "ICMP", "auto", "1000"},
		{"FPingFromAnIPv6Address", "ICMPv6", "", "1000"},
		{"FPingFromAnAddress", "ICMP", "", "1000"},
		{"FPingOverIPv4", "ICMP", "4", "1000"},
		{"FPing6", "ICMPv6", "", ""},
	} {
		instance := c.Probes[want.name]
		if instance == nil {
			t.Fatalf("probe %s does not exist", want.name)
		}
		if instance.name != want.name || instance.Type != want.typeName ||
			instance.Settings["ipversion"].Value != want.ipVersion || instance.Settings["packetsize"].Value != want.packetSize {
			t.Errorf("probe %+v, want %+v", instance, want)
		}
	}
	requireWarnings(t, c,
		`test.conf:3: Deriba ignores "blazemode", because the FPing and FPing6 probes do not send an additional first ping whose result they discard`,
		`test.conf:4: Deriba ignores "usestdout", because the FPing and FPing6 probes send the echo requests without the program fping`)
}

func TestFPingWithoutAProbeSection(t *testing.T) {
	c := parse(t, "*** Targets ***\nprobe = FPing\n+ A\nhost = 192.0.2.1\n")
	instance := c.Probes["FPing"]
	if instance == nil || !instance.isImplicit || instance.Type != "ICMP" || instance.Settings["ipversion"].Value != "auto" {
		t.Fatalf("FPing probe: %+v", instance)
	}
}

// A setting of the target can name another server than the host.
func TestTheIPVersionBelongsToTheMeasuredServer(t *testing.T) {
	c := parse(t, `*** Probes ***
+ DNS
server = 192.0.2.53
*** Targets ***
probe = DNS
+ Probe
host = 2001:db8::1
+ Target
host = 192.0.2.1
server = 2001:db8::53
`)
	for identifier, want := range map[string]int{"Probe": 4, "Target": 6} {
		if got := c.FixedIPVersion(target(t, c, identifier)); got != want {
			t.Errorf("%s: IP version %d, want %d", identifier, got, want)
		}
	}
}

// The daemon checks each entry of AlertNames once per minute, so a duplicate would cause a second
// notification.
func TestAnAlertListedTwiceIsUsedOnce(t *testing.T) {
	c := parse(t, `*** Alerts ***
to = |/bin/sh
+ bigloss
type = loss
pattern = >50%
+ slow
type = rtt
pattern = >100
*** Targets ***
+ Group
alerts = bigloss, slow bigloss
++ A
host = 192.0.2.1
++ B
host = 192.0.2.2
`)
	for _, identifier := range []string{"Group.A", "Group.B"} {
		if got := target(t, c, identifier).AlertNames; !reflect.DeepEqual(got, []string{"bigloss", "slow"}) {
			t.Errorf("%s alerts %v, want [bigloss slow]", identifier, got)
		}
	}
	requireWarnings(t, c, `test.conf:11: the alert "bigloss" appears more than once in alerts. Deriba evaluates it only once per minute`)
}

func TestMeasuredTargetsCannotShareACaseInsensitiveDataFile(t *testing.T) {
	for _, source := range []string{
		"*** Targets ***\n+ Office\nhost = a\n+ office\nhost = b\n",
		"*** Targets ***\n+ West\n++ Office\nhost = a\n+ west\n++ office\nhost = b\nprobe = TCPPing\n",
	} {
		for _, strict := range []bool{false, true} {
			err := parseError(t, source, LoadOptions{Strict: strict})
			for _, want := range []string{"Office", "office", "differ only in capitalization", "test.conf:"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("missing %q in %v", want, err)
				}
			}
		}
	}

	// Identifiers are compared as a whole, so equal section names below different parents are allowed.
	configuration := parse(t, "*** Targets ***\n+ West\n++ Office\nhost = a\n+ East\n++ office\nhost = b\n+ west\n++ Other\nhost = c\n")
	if len(configuration.MeasuredTargets()) != 3 {
		t.Fatal("distinct data files should be allowed")
	}
}

func TestFindTargetAcceptsFriendlySpellings(t *testing.T) {
	c := parse(t, inheritanceConfig)
	for _, query := range []string{"Web.B.B1", "/Web/B/B1", "Web/B/B1", "B1", "b1", "web.b.b1"} {
		if got, err := c.FindTarget(query); err != nil || got.Identifier != "Web.B.B1" {
			t.Fatalf("FindTarget(%q) = %v, %v", query, got, err)
		}
	}
	if _, err := c.FindTarget("B11"); err == nil || !strings.Contains(err.Error(), `(did you mean "B1"?)`) {
		t.Fatalf("a typo in the name of a target must be corrected: %v", err)
	}
	if _, err := c.FindTarget("Web.B.B11"); err == nil || !strings.Contains(err.Error(), `(did you mean "Web.B.B1"?)`) {
		t.Fatalf("a typo in the identifier of a target must be corrected: %v", err)
	}
	if _, err := c.FindTarget("Nope"); err == nil || !strings.Contains(err.Error(), "unknown target") {
		t.Fatalf("missing target: %v", err)
	}
	// "B" is also a prefix of the target name B1.
	if got, err := c.FindTarget("B"); err != nil || got.Identifier != "Web.B" {
		t.Fatalf("FindTarget(B) = %v, %v", got, err)
	}
}
