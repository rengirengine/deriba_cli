package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// SmokePing's example configuration contains a multihost member of a slave (~boomer).
func TestSlaveMembersAndInfluxDBAreIgnoredWithAWarning(t *testing.T) {
	c := parse(t, "*** InfluxDB ***\n"+
		"host = localhost\n"+
		"port = 8086\n"+
		"database = smokeping\n"+
		"*** Targets ***\n"+
		"+ Test\n"+
		"++ James\n"+
		"host = 192.0.2.1\n"+
		"++ MultiHost\n"+
		"host = /Test/James /Test/James~boomer\n")
	if got := target(t, c, "Test.MultiHost").multihostMembers; !slices.Equal(got, []string{"Test.James"}) {
		t.Fatalf("multihost members %q, want Test.James", got)
	}
	requireWarnings(t, c,
		"test.conf:1: Deriba cannot send the measurements to InfluxDB and ignores the section InfluxDB",
		`test.conf:10: Deriba ignores the multihost member "/Test/James~boomer", because it refers to measurements of another computer`)
}

// Files for SmokePing or for earlier versions of Deriba can contain these settings.
func TestForksAndMinimumIntervalsAreIgnoredWithAWarning(t *testing.T) {
	text := "*** Probes ***\n"
	settingNames := map[string]string{}
	for _, typeName := range []string{"FPing", "FPing6", "ICMP", "ICMPv6", "Traceroute", "Traceroute6"} {
		settingNames[typeName] = "mininterval"
	}
	for _, typeName := range []string{"TCPPing", "DNS", "Curl"} {
		settingNames[typeName] = "forks"
	}
	for typeName, settingName := range settingNames {
		text += "+ " + typeName + "\n" + settingName + " = 5\n"
	}
	c := parse(t, text+"*** Targets ***\n+ A\nprobe = ICMP\nhost = 192.0.2.1\n")
	if len(c.Warnings) != len(settingNames) {
		t.Fatalf("%d warnings for %d settings: %v", len(c.Warnings), len(settingNames), c.Warnings)
	}
	for typeName, settingName := range settingNames {
		if _, isSet := c.Probes[typeName].Settings[settingName]; isSet {
			t.Errorf("probe %s has the setting %s", typeName, settingName)
		}
	}
	for _, warning := range warningTexts(c) {
		if !strings.Contains(warning, ": Deriba ignores \"") || !strings.Contains(warning, "\", because the probes ") {
			t.Errorf("warning %q", warning)
		}
	}
}

// SmokePing requires binary for the probes that run external programs. Deriba must accept it, so that both
// programs can use the same file.
func TestBinaryOfProbesWithoutProgramsIsIgnoredWithAWarning(t *testing.T) {
	c := parse(t, "*** Probes ***\n"+
		"+ DNS\n"+
		"binary = /usr/bin/dig\n"+
		"lookup = example.org\n"+
		"+ TCPPing\n"+
		"binary = /usr/bin/tcpping\n"+
		"tcptraceroute = /usr/bin/tcptraceroute\n"+
		"port = 443\n"+
		"++ TCPPingAlternative\n"+
		"binary = /usr/local/bin/tcpping\n"+
		"+ Curl\n"+
		"binary = /usr/bin/curl\n"+
		"+ FPing\n"+
		"binary = /usr/bin/fping\n"+
		"*** Targets ***\n"+
		"+ A\nprobe = DNS\nhost = 192.0.2.1\n"+
		"+ B\nprobe = TCPPingAlternative\nhost = 192.0.2.1\n"+
		"+ C\nprobe = Curl\nhost = 192.0.2.1\n"+
		"+ D\nprobe = FPing\nhost = 192.0.2.1\n")
	requireWarnings(t, c,
		`test.conf:3: Deriba ignores "binary", because the DNS probe sends the queries without the program dig`,
		`test.conf:6: Deriba ignores "binary", because the TCPPing probe opens the connections without the program tcpping`,
		`test.conf:7: Deriba ignores "tcptraceroute", because the TCPPing probe opens the connections without the program tcptraceroute`,
		`test.conf:10: Deriba ignores "binary", because the TCPPing probe opens the connections without the program tcpping`,
		`test.conf:12: Deriba ignores "binary", because the Curl probe loads the page without the program curl`,
		`test.conf:14: Deriba ignores "binary", because the FPing and FPing6 probes send the echo requests without the program fping`)
	for _, probeName := range []string{"DNS", "TCPPingAlternative", "Curl", "FPing"} {
		_, isSet := c.Probes[probeName].Settings["binary"]
		if isSet {
			t.Errorf("probe %s has the setting binary", probeName)
		}
	}
	if got := c.Probes["TCPPingAlternative"].Settings["port"].Value; got != "443" {
		t.Errorf("subprobe port %q, want the inherited 443", got)
	}

	// Deriba cannot ignore these arguments, because they would change the measurement.
	err := parseError(t, "*** Probes ***\n+ Curl\nextraargs = --insecure\n*** Targets ***\n+ C\nprobe = Curl\nhost = 192.0.2.1\n", LoadOptions{})
	if !strings.Contains(err.Error(), `test.conf:3: Curl probes do not have the setting "extraargs"`) {
		t.Fatalf("error for extraargs: %v", err)
	}
}

func TestWarningsAccompanyErrors(t *testing.T) {
	err := parseError(t, "*** Targets ***\nprobe = IMCP\n+ Web\nhost = example.org\nprot = 80\n", LoadOptions{})
	for _, want := range []string{`test.conf:2: unknown probe "IMCP" (did you mean "ICMP"?)`, `warning: test.conf:5: unknown setting "prot" in the section Targets Web (did you mean "port"?)`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in:\n%v", want, err)
		}
	}
}

func TestSettingsThatHaveNoEffectAreReported(t *testing.T) {
	// Deriba does not use *** Presentation ***, so invalid rows there must not cause an error.
	c := parse(t, `*** General ***
mailuser = someone
mailpass = secret
*** Presentation ***
+ detail
"Broken row"
*** Alerts ***
to = ops@example.org
+ bigloss
type = loss
pattern = >50%
priority = 7
*** Targets ***
menu = Top
+ A
menu = A
hide = yes
host = 192.0.2.1
`)
	requireWarningsContain(t, c,
		`test.conf:2: Deriba ignores "mailuser"`,
		`test.conf:3: Deriba ignores "mailpass"`,
		`test.conf:4: Deriba ignores the section Presentation`,
		`test.conf:12: priority does not have an effect`,
		`test.conf:14: Deriba ignores "menu"`,
		`test.conf:17: Deriba ignores "hide"`)
	if warnings := strings.Join(warningTexts(c), "\n"); strings.Contains(warnings, "test.conf:16:") {
		t.Fatalf("the second menu must not be reported again:\n%s", warnings)
	}
	if _, isEffective := target(t, c, "A").effective["menu"]; isEffective {
		t.Fatal("an ignored variable must not appear among the effective values")
	}
}

func TestProbeSettingsThatATargetCannotSetAreReported(t *testing.T) {
	c := parse(t, `*** Targets ***
+ A
host = 192.0.2.1
timeout = 3
urlformat = https://%host%/
`)
	requireWarnings(t, c,
		`test.conf:4: Deriba ignores timeout in the section of the target A. Write this setting in *** Probes ***, below the probe ICMP`,
		`test.conf:5: Deriba ignores urlformat for the target A, because ICMP probes do not have this setting`)
}

func TestUnknownVariablesWarnOrFail(t *testing.T) {
	source := "*** General ***\nfrobnicate = 1\nsyslogfacility = local0\n*** Targets ***\n"
	c := parse(t, source)
	requireWarningsContain(t, c,
		`test.conf:2: unknown setting "frobnicate" in the section General`,
		`test.conf:3: Deriba ignores "syslogfacility"`)
	err := parseError(t, source, LoadOptions{Strict: true})
	if !strings.Contains(err.Error(), "frobnicate") {
		t.Fatalf("strict: %v", err)
	}
}

// These problems are not errors, because the programs may be installed later.
func TestProgramsThatCannotRunAreWarnings(t *testing.T) {
	directory := t.TempDir()
	missing := filepath.Join(directory, "missing")
	notExecutable := filepath.Join(directory, "not-executable")
	err := os.WriteFile(notExecutable, nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	alerts := "*** Alerts ***\nto = %s\n+ loss\ntype = loss\npattern = >0%%\n*** Targets ***\nalerts = loss\nalertee = %s\n+ A\nhost = 192.0.2.1\n"
	c := parse(t, fmt.Sprintf(alerts, "|"+missing+", |"+directory, "|"+notExecutable))
	requireWarnings(t, c,
		"test.conf:2: Deriba cannot start the program "+missing+" for alerts, because it does not exist",
		"test.conf:2: Deriba cannot start the program "+directory+" for alerts, because it is a directory",
		"test.conf:8: Deriba cannot start the program "+notExecutable+" for alerts, because it is not executable. Run `chmod +x "+notExecutable+"`")

	c = parse(t, "*** General ***\nsendmail = "+missing+"\n"+fmt.Sprintf(alerts, "ops@example.org", "|/bin/sh"))
	requireWarnings(t, c, "test.conf:4: Deriba cannot send alert e-mails with the program "+missing+", because it does not exist. "+
		"Set sendmail in *** General *** to the full path of a program that sends e-mails, such as msmtp")

	// The default program does not exist on all systems.
	c = parse(t, fmt.Sprintf(alerts, "ops@example.org", "|/bin/sh"))
	if hasWarning := len(c.Warnings) > 0; hasWarning != (CheckProgramCanRun(DefaultSendmailProgram) != nil) {
		t.Errorf("warnings about the default sendmail program: %v", warningTexts(c))
	}
}

func TestWarningsExplainWhyASettingIsIgnored(t *testing.T) {
	configuration := parse(t, "*** Probes ***\n+ DNS\nforks = 5\n+ ICMP\nmininterval = 5\n*** Targets ***\n+ A\nprobe = ICMP\nhost = 192.0.2.1\n")
	requireWarnings(t, configuration,
		`test.conf:3: Deriba ignores "forks", because the probes measure all targets at the same time in one process`,
		`test.conf:5: Deriba ignores "mininterval", because the probes choose the time between the pings to different targets themselves`)
}
