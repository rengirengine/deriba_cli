package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestAlertsListDocument(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, `*** Alerts ***
to = notification, ops@example.org, |/bin/echo
from = deriba@example.org
+ bigloss
type = loss
pattern = >50%
edgetrigger = yes
comment = half of the pings are lost
+ unused
type = rtt
pattern = >100
to = notification
*** Targets ***
probe = ICMP
+ A
host = 192.0.2.1
alerts = bigloss
`)
	r := runCLI(t, home, "alerts", "list", "--json")
	requireSuccess(t, r)
	want := `{
  "alerts": [
    {
      "alert_name": "bigloss",
      "alert_type": "loss",
      "pattern": "\u003e50%",
      "pattern_explanation": "The pattern matches if the packet loss is higher than 50% in the latest minute.",
      "comment": "half of the pings are lost",
      "recipients": [
        {
          "recipient": "notification",
          "recipient_kind": "desktop_notification"
        },
        {
          "recipient": "ops@example.org",
          "recipient_kind": "email"
        },
        {
          "recipient": "|/bin/echo",
          "recipient_kind": "program"
        }
      ],
      "edge_triggered": true,
      "target_identifiers": [
        "A"
      ]
    },
    {
      "alert_name": "unused",
      "alert_type": "rtt",
      "pattern": "\u003e100",
      "pattern_explanation": "The pattern matches if the median round-trip time is longer than 100 ms in the latest minute.",
      "comment": "",
      "recipients": [
        {
          "recipient": "notification",
          "recipient_kind": "desktop_notification"
        }
      ],
      "edge_triggered": false,
      "target_identifiers": []
    }
  ]
}
`
	if r.stdout != want {
		t.Errorf("document:\n%s\nwant:\n%s", r.stdout, want)
	}
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba alerts`", 0)

	// Without alerts, the text output is a sentence and the JSON list is empty.
	writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "alerts", "list", "--json")
	requireSuccess(t, r)
	if r.stdout != "{\n  \"alerts\": []\n}\n" {
		t.Errorf("document without alerts:\n%s", r.stdout)
	}
	requireNoDocument(t, runCLI(t, t.TempDir(), "alerts", "list", "--json"), exitFailure, "does not exist")
}

func TestAlertsExplainDocument(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLI(t, home, "alerts", "explain", "--json", "someloss")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "A pattern", 0)
	var document alertsExplainDocument
	decodeDocument(t, r, &document)
	if document.AlertName == nil || *document.AlertName != "someloss" || document.AlertType != "loss" || document.Pattern != ">0%,*2*,>0%" ||
		!strings.Contains(document.PatternExplanation, "up to 2 minutes with any value") {
		t.Errorf("document of an alert:\n%s", r.stdout)
	}

	// The type of the alert is inferred from the pattern.
	for pattern, wantType := range map[string]string{">10%": "loss", ">10": "rtt"} {
		r = runCLI(t, home, "alerts", "explain", "--json", pattern)
		requireSuccess(t, r)
		decodeDocument(t, r, &document)
		requireContains(t, r.stdout, `"alert_name": null`)
		if string(document.AlertType) != wantType || document.Pattern != pattern {
			t.Errorf("document of the pattern %s:\n%s", pattern, r.stdout)
		}
	}
	requireNoDocument(t, runCLI(t, home, "alerts", "explain", "--json", "--type", "rtt", ">10%"), exitFailure, "in milliseconds")
}

func TestAlertsTestDocument(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "alerts", "test", "--json", "--pattern", ">10%", "--history", "0,5%,U,20")
	requireSuccess(t, r)
	want := `{
  "alert_type": "loss",
  "complete_since_start": false,
  "history": [
    0,
    5,
    null,
    20
  ],
  "pattern": "\u003e10%",
  "pattern_explanation": "The pattern matches if the packet loss is higher than 10% in the latest minute.",
  "pattern_matches": true
}
`
	if r.stdout != want {
		t.Errorf("document:\n%s\nwant:\n%s", r.stdout, want)
	}
	requireDocumentedForm(t, r.stdout, "json.md", "A pattern", 1)
	for wantMatches, arguments := range map[bool][]string{true: {"--complete-since-start"}, false: nil} {
		commandLine := append([]string{"alerts", "test", "--json", "--pattern", "==S,>10", "--history", "20"}, arguments...)
		r = runCLI(t, home, commandLine...)
		requireSuccess(t, r)
		var document alertsTestDocument
		decodeDocument(t, r, &document)
		if document.PatternMatches != wantMatches || document.CompleteSinceStart != wantMatches {
			t.Errorf("deriba %s:\n%s", strings.Join(commandLine, " "), r.stdout)
		}
	}
	requireNoDocument(t, runCLI(t, home, "alerts", "test", "--json", "--pattern", ">10%", "--history", "many"), exitUsage, `history value "many"`)
}

func TestAlertsSendTestDocument(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "alerts", "send-test", "--json")
	want := `{
  "deliveries": [
    {
      "alert_name": "down",
      "target_identifier": "Internet.Quad9",
      "recipient": "notification",
      "recipient_kind": "desktop_notification",
      "succeeded": true,
      "error_message": null,
      "duration_milliseconds": 120
    },
    {
      "alert_name": "down",
      "target_identifier": "Internet.Quad9",
      "recipient": "|/opt/page-me",
      "recipient_kind": "program",
      "succeeded": false,
      "error_message": "the program /opt/page-me ended with the exit status 2",
      "duration_milliseconds": 40
    }
  ]
}
`
	if r.exitCode != exitFailure || r.stderr != "" || r.stdout != want {
		t.Errorf("exit code %d, want %d for a failed delivery\nstderr: %s\ndocument:\n%s\nwant:\n%s", r.exitCode, exitFailure, r.stderr, r.stdout, want)
	}
	requireDocumentedForm(t, r.stdout, "json.md", "The test messages", 0)
	requireDocumentedForm(t, r.stdout, "api.md", "POST /v1/alerts/test", 1)
	requireNoDocument(t, d.run(t, "alerts", "send-test", "--json", "dwn"), exitFailure, `unknown alert "dwn"`)
	requireNoDocument(t, runCLI(t, t.TempDir(), "alerts", "send-test", "--json"), exitFailure, "deriba start")
}
