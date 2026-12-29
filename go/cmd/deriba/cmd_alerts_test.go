package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestAlertsExplain(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	for _, test := range []struct {
		arguments []string
		want      string
	}{
		{[]string{">0%"},
			"Deriba compares this pattern with the packet loss, because it contains a percent sign.\n" +
				"The pattern matches if the packet loss is higher than 0% in the latest minute.\n"},
		{[]string{">100"},
			"Deriba compares this pattern with the median round-trip time, because it does not contain a percent sign.\n" +
				"The pattern matches if the median round-trip time is longer than 100 ms in the latest minute.\n"},
		{[]string{"--type", "rtt", ">100"},
			"The pattern matches if the median round-trip time is longer than 100 ms in the latest minute.\n"},
		{[]string{"someloss"},
			"someloss (loss): >0%,*2*,>0%\n" +
				"The pattern matches if the latest minutes are, in chronological order, a minute with a packet loss higher than 0%, " +
				"up to 2 minutes with any value and a minute with a packet loss higher than 0%.\n"},
	} {
		r := runCLI(t, home, append([]string{"alerts", "explain"}, test.arguments...)...)
		requireSuccess(t, r)
		if r.stdout != test.want {
			t.Errorf("deriba alerts explain %q:\n%s\nwant:\n%s", test.arguments, r.stdout, test.want)
		}
	}
}

// The help text of `deriba alerts` lists the conditions of a pattern.
func TestTheHelpOfAlertsListsValidConditions(t *testing.T) {
	_, list, _ := strings.Cut(alertsUsage, "separated by commas:\n")
	list, _, _ = strings.Cut(list, "\n\n")
	for line := range strings.Lines(list) {
		condition := strings.ReplaceAll(strings.Fields(line)[0], "N", "3")
		requireSuccess(t, runCLI(t, t.TempDir(), "alerts", "explain", condition+",==U"))
	}
}

func TestAlertsExplainWithAnUnknownName(t *testing.T) {
	home := t.TempDir()
	// The example is >100 for a round-trip time and >10% for a loss.
	const parserMessage = `the pattern element "packetlos" is not valid. Write a condition such as >10`
	r := runCLI(t, home, "alerts", "explain", "packetlos")
	requireContains(t, r.stderr, "configuration file ", " does not exist", parserMessage)
	writeConfig(t, home, "*** Targets ***\nprobe = ICPM\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "alerts", "explain", "packetlos")
	requireContains(t, r.stderr, `unknown probe "ICPM"`, parserMessage)
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r = runCLI(t, home, "alerts", "explain", "packetlos")
	requireContains(t, r.stderr, `deriba: "packetlos" is neither the name of an alert in the configuration file nor a valid pattern: `+parserMessage)
	// The Mac app shows this message beside its field for a pattern.
	r = runCLI(t, home, "alerts", "explain", "--json", "--type", "loss", "--", "packetlos")
	if !strings.HasPrefix(r.stderr, "deriba: "+parserMessage+"%, ") {
		t.Errorf("unexpected message: %s", r.stderr)
	}
}

func TestAlertsTest(t *testing.T) {
	for history, want := range map[string]string{
		"5, 120": "The alert would be active, because the pattern matches these values.",
		"120,U":  "The alert would not be active, because the pattern does not match these values.",
	} {
		r := runCLI(t, t.TempDir(), "alerts", "test", "--type", "rtt", "--pattern", "<10,>100", "--history", history)
		requireSuccess(t, r)
		requireContains(t, r.stdout, "the latest minute", "Values of the previous minutes, oldest first: "+history+"\n"+want)
	}
}

func TestAlertsList(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLI(t, home, "alerts", "list")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"someloss (loss): >0%,*2*,>0%\n  The pattern matches if the latest minutes are, in chronological order, a minute with a packet loss higher than 0%",
		"recipients: notification\n",
		"notifications: every minute while the pattern matches (without edgetrigger)\n",
		"targets: Internet.Cloudflare\n")

	// An alert without recipients is sent only to the recipients in the alertee settings of its targets.
	writeConfig(t, home, "*** Alerts ***\n+ quiet\ntype = loss\npattern = >0%\nedgetrigger = yes\n"+
		"*** Targets ***\n+ A\nhost = 192.0.2.1\nalerts = quiet\nalertee = notification\n")
	r = runCLI(t, home, "alerts", "list")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"recipients: only the recipients in the alertee settings of the targets\n",
		"notifications: when the pattern starts to match and when it stops matching (edgetrigger)\n")

	// No target uses the alert.
	writeConfig(t, home, "*** Alerts ***\n+ unused\ntype = loss\npattern = >0%\nto = notification\n*** Targets ***\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "alerts", "list")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "targets: none (add the alert to the setting \"alerts\" of a target or a group)\n")
}
