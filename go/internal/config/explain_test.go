package config

import (
	"regexp"
	"strings"
	"testing"
)

func requireExplained(t *testing.T, configuration *Configuration, identifier string, wants ...string) string {
	t.Helper()
	text := configuration.Explain(target(t, configuration, identifier))
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("explanation lacks %q:\n%s", want, text)
		}
	}
	return text
}

func TestExplainShowsEveryValueAndItsOrigin(t *testing.T) {
	requireExplained(t, parse(t, explanationConfig), "Web.A",
		"Target Web.A  (test.conf:19)\n",
		"  host             a.example                    set in the target section (test.conf:20)\n",
		"  title            A                            default: the name of the section\n",
		"  alerts           bigloss                      inherited from the section Web (test.conf:17)\n",
		"  pace             fixed                        set in the target section (test.conf:21)\n",
		"\nProbe TCPPing (type TCPPing, defined at test.conf:2)\n"+
			"  interval         20 seconds                   set in the probe section (test.conf:3)\n"+
			"  pace             fixed                        set for the target (see above)\n",
		"  port             8080                         set for the target (see above)\n",
		"  timeout          2 seconds                    set in the probe section (test.conf:4)\n",
		"\nStorage\n"+
			"  data file        /default/data/history/targets/Web.A.history\n"+
			"  stored data      individual pings for 7 days\n"+
			"  stored data      statistics per minute for 90 days\n"+
			"  stored data      statistics per hour for 5 years\n",
		"\nAlerts\n  bigloss          >50%\n")
}

func TestExplainNamesTheHopDirectoryOfProbesThatMeasureHops(t *testing.T) {
	configuration := parse(t, explanationConfig)
	requireExplained(t, configuration, "Path",
		"Probe Traceroute (type Traceroute, without a section in *** Probes ***)\n",
		"  interval         1 second                     default: the usual interval of Traceroute probes\n"+
			"  routeinterval    5 seconds                    default: many routers respond only to a limited number of pings per second\n"+
			"  pace             automatic                    default: an interval of 5 seconds on battery power and in Low Power Mode\n",
		"  maxhops          30 ",
		"\n  data file        /default/data/history/targets/Path.history\n"+
			"  router directory /default/data/history/routers/Path\n"+
			"                   The recorder stores the statistics of all responding\n"+
			"                   routers in this directory. It deletes the statistics per\n"+
			"                   minute after 30 days and the statistics per hour after 5\n"+
			"                   years.\n"+
			"  stored data      individual pings for 7 days\n")
	text := configuration.Explain(target(t, configuration, "Web.A"))
	for _, unwanted := range []string{"router directory", "routeinterval"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the explanation of a TCPPing target contains %q:\n%s", unwanted, text)
		}
	}
}

func TestExplainSpeaksInUnitsAndPlainWords(t *testing.T) {
	configuration := parse(t, `*** Alerts ***
to = notification
+ latency
type = rtt
pattern = <100,<100,>100,>100

*** Targets ***
probe = ICMP
alerts = latency
+ Home
host = 192.0.2.1
`)
	text := requireExplained(t, configuration, "Home",
		"inherited from the section *** Targets *** (test.conf:8)", // the section as written in the file, not "(root)"
		"1.5 seconds", // ICMP timeout, with its unit
		"56 bytes",    // packetsize
		"(none)")      // sourceaddress is empty by default
	// The explanation of the alert follows on separate lines below the pattern.
	if !regexp.MustCompile(`\n  latency +<100,<100,>100,>100\n {19}The pattern matches if the latest minutes are,`).MatchString(text) {
		t.Errorf("alert layout")
	}
	// The longest setting name must not shift the value column.
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && len(line) > 19 && line[18] != ' ' {
			t.Errorf("misaligned row %q", line)
		}
	}
	if strings.Contains(text, "(root)") || strings.Contains(text, " \n") {
		t.Errorf("explanation has jargon or trailing spaces")
	}
	if t.Failed() {
		t.Logf("explanation:\n%s", text)
	}
}
