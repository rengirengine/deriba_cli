package config

import (
	"reflect"
	"strings"
	"testing"
)

// The lines below an unknown section must not cause additional errors.
func TestUnknownSectionIsReportedOnce(t *testing.T) {
	err := parseError(t, "*** Tragets ***\nprobe = ICMP\n+ A\nhost = 192.0.2.1\n\"a row\" 3h\n*** Targets ***\n*** Targets ***\n+ B\nhost = 192.0.2.2\n", LoadOptions{})
	want := "test.conf:1: unknown section \"Tragets\" (did you mean \"Targets\"?). The available sections are General, Database, Presentation, Probes, Alerts, Slaves, Targets and InfluxDB\n" +
		"test.conf:7: the section Targets already exists at test.conf:6. Combine the two sections"
	if err.Error() != want {
		t.Fatalf("errors:\n%v\nwant:\n%s", err, want)
	}
}

// The suggestions omit FPing and FPing6, because these names exist only for compatibility with SmokePing.
func TestErrorsAboutUnknownProbesDoNotOfferFPing(t *testing.T) {
	err := parseError(t, "*** Probes ***\n+ Fping\n*** Targets ***\n+ A\nprobe = Fping6\nhost = 192.0.2.1\n", LoadOptions{})
	want := "test.conf:2: unknown probe type \"Fping\". The available types are Curl, DNS, ICMP, ICMPv6, TCPPing, Traceroute and Traceroute6\n" +
		"test.conf:5: unknown probe \"Fping6\". Run `deriba probes` to see the available probes"
	if err.Error() != want {
		t.Fatalf("errors:\n%v\nwant:\n%s", err, want)
	}
}

func TestHostWithASpaceIsReported(t *testing.T) {
	c := parse(t, "*** Targets ***\n"+
		"+ A\nhost = 192.0.2.1 # core router\n"+
		"+ B\nhost = two names\n"+
		"+ C\nhost = 192.0.2.3\n"+
		"+ M\nhost = /A /C\n")
	if host := target(t, c, "A").Host; host != "192.0.2.1" {
		t.Fatalf("host of A %q", host)
	}
	requireWarnings(t, c, `test.conf:5: Deriba cannot measure the target B, because its host "two names" contains a space`)
}

func TestErrorsPointAtTheLineAndSuggestFixes(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"variable outside a section", "pings = 20\n", "test.conf:1: the setting \"pings\" is above the first section"},
		{"unknown section", "*** Tragets ***\n", `test.conf:1: unknown section "Tragets" (did you mean "Targets"?)`},
		{"nesting jump", "*** Targets ***\n+ A\n+++ B\n", "test.conf:3: the section \"+++ B\" skips a level. Begin the line with ++"},
		{"dot in a name", "*** Targets ***\n+ Data.Center\n", `test.conf:2: the section name "Data.Center" is not valid. Use only letters, digits, hyphens and underscores`},
		{"duplicate sibling", "*** Targets ***\n+ A\nhost = 192.0.2.1\n+ A\n", `test.conf:4: the section "A" already exists at test.conf:2`},
		{"unknown probe", "*** Targets ***\nprobe = IMCP\n+ A\nhost = x\n", `test.conf:2: unknown probe "IMCP" (did you mean "ICMP"?)`},
		{"unknown alert", "*** Targets ***\n+ A\nhost = x\nalerts = bigloss\n", `test.conf:4: the alert "bigloss" is not defined in *** Alerts ***`},
		{"bad step", "*** Database ***\nstep = five\n*** Targets ***\n", `test.conf:2: step = "five" is not valid. Write a whole number of seconds`},
		{"unknown probe type", "*** Probes ***\n+ Nope\n*** Targets ***\n", `test.conf:2: unknown probe type "Nope"`},
		{"probe setting", "*** Probes ***\n+ ICMP\ntiemout = 3\n*** Targets ***\n", "test.conf:3: ICMP probes do not have the setting \"tiemout\" (did you mean \"timeout\"?). Run `deriba probes ICMP` to list all settings"},
		{"target setting", "*** Targets ***\nprobe = TCPPing\n+ A\nhost = x\nport = http\n", `test.conf:5: port = "http" is not valid. Write a whole number from 1 to 65535`},
		{"multihost", "*** Targets ***\n+ M\nhost = /No/Such\n", `test.conf:3: the multihost member "/No/Such" is not the path of a measured target`},
		{"multihost member before", "*** Targets ***\n+ A\nhost = 192.0.2.1\n+ M2\nhost = /A\n+ M1\nhost = /M2\n", `test.conf:7: the multihost member "/M2" is not the path of a measured target`},
		{"multihost member after", "*** Targets ***\n+ A\nhost = 192.0.2.1\n+ M1\nhost = /M2\n+ M2\nhost = /A\n", `test.conf:5: the multihost member "/M2" is not the path of a measured target`},
		{"table in General", "*** General ***\nthis is not a variable\n", `test.conf:2: the line "this is not a variable" in the section General is neither a setting`},
		{"unterminated quote", "*** Presentation ***\n+ detail\n\"Last 3 Hours 3h\n", "test.conf:3: the closing quotation mark (\") is missing in the line"},
		{"continuation at end", "*** Targets ***\nremark = text \\", "test.conf:2: the file ends with a backslash (\\)"},
		{"pattern", "*** Alerts ***\nto = a@b\nfrom = c@d\n+ x\ntype = loss\npattern = >0%,banana\n*** Targets ***\n", `test.conf:6: the pattern element "banana" is not valid`},
		{"alert type", "*** Alerts ***\nto = a@b\nfrom = c@d\n+ x\ntype = jitter\npattern = >1\n*** Targets ***\n", `test.conf:5: the alert type "jitter" is not valid. Write loss or rtt`},
		{"edgetrigger of all alerts", "*** Alerts ***\nedgetrigger = ye\n*** Targets ***\n", `test.conf:2: edgetrigger = "ye" is not valid. Write yes or no`},
		{"edgetrigger of an alert", "*** Alerts ***\n+ x\ntype = loss\npattern = >1%\nedgetrigger = enabled\n*** Targets ***\n", `test.conf:5: edgetrigger = "enabled" is not valid. Write yes or no`},
		{"subsection in General", "*** General ***\n+ foo\n", "test.conf:2: the section General cannot have subsections"},
		{"relative datadir", "*** General ***\ndatadir = data\n*** Targets ***\n", `test.conf:2: datadir = "data" is not valid, because the recorder and the Deriba commands run in different directories`},
		{"datadir in the home directory", "*** General ***\ndatadir = ~/data\n*** Targets ***\n", `test.conf:2: datadir = "~/data" is not valid, because Deriba does not replace ~ with the path of your home folder`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := parseError(t, c.source, LoadOptions{})
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error:\n%v\nwant it to contain:\n%s", err, c.want)
			}
		})
	}
}

func TestAllErrorsAreReportedAtOnce(t *testing.T) {
	err := parseError(t, "*** Database ***\nstep = x\npings = y\n*** Targets ***\nprobe = Nope\n", LoadOptions{})
	for _, want := range []string{"test.conf:2:", "test.conf:3:", "test.conf:5:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %s in\n%v", want, err)
		}
	}
}

// Follow-up errors would suggest corrections for lines that are correct.
func TestOneMistakeCausesOneError(t *testing.T) {
	const invalidName = `the section name "My Home" is not valid. Use only letters, digits, hyphens and underscores`
	cases := []struct {
		name, source string
		want         []string
	}{
		{"invalid section name", "*** Targets ***\n+ My Home\n++ Router\n", []string{"test.conf:2: " + invalidName}},
		{"equal names below an invalid section name", "*** Targets ***\n+ A\n++ Router\n+ My Home\n++ Router\n", []string{"test.conf:4: " + invalidName}},
		{"section without a name", "*** Targets ***\n+\n++ Router\n", []string{"test.conf:2: the subsection does not have a name. Write the name after the plus sign, as in `+ Home`"}},
		{"duplicate section", "*** Targets ***\n+ A\n+ B\n++ X\n+ A\n++ X\n", []string{`test.conf:5: the section "A" already exists at test.conf:2. Choose a different name`}},
		{"sections with a missing parent", "*** Targets ***\n+ A\n+++ B\n++++ C\n+++ D\n++ E\n+++ F\n", []string{
			`test.conf:3: the section "+++ B" skips a level. Begin the line with ++`,
			`test.conf:5: the section "+++ D" skips a level. Begin the line with ++`,
		}},
		{"settings that subprobes inherit", "*** Probes ***\n+ FPing\nstep = five\ntimeout = five\n++ FPingA\n++ FPingB\n*** Targets ***\n", []string{
			`test.conf:3: step = "five" is not valid. Write a whole number of seconds from 1 to 1073741824`,
			`test.conf:4: timeout = "five" is not valid. Write a number of seconds from 0.001 to 60`,
		}},
		// The default program for e-mails does not exist on all systems, and its absence would cause a warning.
		{"alert with an invalid pattern", "*** General ***\nsendmail = /bin/sh\n*** Alerts ***\nto = a@b\n+ x\ntype = loss\npattern = banana\n*** Targets ***\nalerts = x, y\n", []string{
			`test.conf:7: the pattern element "banana" is not valid. Write a condition such as >10%, a wildcard such as *12* for ` +
				`up to 12 minutes with any value, or ==S for the beginning of the measurements`,
			`test.conf:9: the alert "y" is not defined in *** Alerts ***`,
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := parseError(t, c.source, LoadOptions{})
			if want := strings.Join(c.want, "\n"); err.Error() != want {
				t.Fatalf("errors:\n%v\nwant:\n%s", err, want)
			}
		})
	}
}

func TestTableLinesInTargetSubsectionsAreErrors(t *testing.T) {
	err := parseError(t, "*** Targets ***\n+ A\nhost = 192.0.2.1\n++ B\nhost = 192.0.2.2\nstray line\n", LoadOptions{})
	want := `test.conf:6: the line "stray line" in the section Targets A.B is neither a setting`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("missing %q in:\n%v", want, err)
	}
}

func TestHostInTheRootOfTargetsIsReported(t *testing.T) {
	c := parse(t, "*** Targets ***\nhost = 192.0.2.1\n+ A\nhost = 192.0.2.2\n")
	if len(c.Warnings) != 1 || !strings.HasPrefix(c.Warnings[0].String(), "test.conf:2: Deriba ignores the host directly below *** Targets ***") {
		t.Fatalf("warnings: %v", c.Warnings)
	}
	if measured := c.MeasuredTargets(); len(measured) != 1 || measured[0].Identifier != "A" {
		t.Fatalf("only A is measured: %v", measured)
	}
}

func TestRecipientsAreCheckedWhenTheConfigurationLoads(t *testing.T) {
	c := parse(t, `*** Alerts ***
to = notification, ops@example.org, |/usr/local/bin/page-me
+ down
type = loss
pattern = >99%

*** Targets ***
probe = ICMP
alerts = down
+ A
host = a.example
alertee = |/usr/local/bin/extra, oncall@example.org
`)
	want := []Recipient{
		{Kind: RecipientDesktopNotification},
		{Kind: RecipientEmail, EmailAddress: "ops@example.org"},
		{Kind: RecipientProgram, ProgramPath: "/usr/local/bin/page-me"},
	}
	if got := c.Alerts.Definitions["down"].RecipientList; !reflect.DeepEqual(got, want) {
		t.Errorf("alert recipients %+v", got)
	}
	wantExtra := []Recipient{{Kind: RecipientProgram, ProgramPath: "/usr/local/bin/extra"}, {Kind: RecipientEmail, EmailAddress: "oncall@example.org"}}
	if got := target(t, c, "A").AdditionalRecipients; !reflect.DeepEqual(got, wantExtra) {
		t.Errorf("alertee %+v", got)
	}

	for _, c := range []struct{ to, wants string }{
		{"notifcation", `did you mean "notification"`},
		{"|page-me", "full path of the program"},
		{"ops@", "not a recipient"},
		{"notification,,ops@example.org", "one of the recipients is empty"},
	} {
		source := "*** Alerts ***\nto = " + c.to + "\n+ down\ntype = loss\npattern = >99%\n*** Targets ***\nprobe = ICMP\n+ A\nhost = a\n"
		_, err := Parse("test.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/d"})
		if err == nil || !strings.Contains(err.Error(), "test.conf:2") || !strings.Contains(err.Error(), c.wants) {
			t.Errorf("to = %s: %v", c.to, err)
		}
	}
}
