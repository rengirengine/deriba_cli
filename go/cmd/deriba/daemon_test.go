package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReloadReportsTheDaemonsAnswer(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "reload")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, `unknown probe "Nope"`) || !strings.Contains(r.stderr, "previous configuration") {
		t.Fatalf("a refused reload is a failure with the recorder's reason: %+v", r)
	}
	if d.requests[len(d.requests)-1] != "POST /v1/reload" {
		t.Fatalf("requests %v", d.requests)
	}
	requireNoDocument(t, d.run(t, "reload", "--json"), exitFailure, `unknown probe "Nope"`)
}

// `deriba reload --json` must print the complete response, including fields that this version does not know.
func TestReloadPrintsTheAnswerAsJSON(t *testing.T) {
	d := startFakeDaemon(t)
	d.reloadDocument = `{"reloaded": true, "configuration_path": "/home/me/config", "measured_target_count": 2, "probe_count": 1,
  "warnings": ["/home/me/config:3: unknown setting \"stepp\""], "added_target_identifiers": ["Internet.Quad9"],
  "removed_target_identifiers": [], "a_later_field": 1}`
	r := d.run(t, "reload")
	requireSuccess(t, r)
	want := "The recorder loaded the configuration file /home/me/config and now measures 2 targets with 1 probe.\n" +
		"Added targets: Internet.Quad9.\nwarning: /home/me/config:3: unknown setting \"stepp\"\n"
	if r.stdout != want {
		t.Errorf("text:\n%s\nwant:\n%s", r.stdout, want)
	}
	r = d.run(t, "reload", "--json")
	requireSuccess(t, r)
	want = `{
  "a_later_field": 1,
  "added_target_identifiers": [
    "Internet.Quad9"
  ],
  "configuration_path": "/home/me/config",
  "measured_target_count": 2,
  "probe_count": 1,
  "reloaded": true,
  "removed_target_identifiers": [],
  "warnings": [
    "/home/me/config:3: unknown setting \"stepp\""
  ]
}
`
	if r.stdout != want {
		t.Errorf("document:\n%s\nwant:\n%s", r.stdout, want)
	}
}

// The daemon removes its socket before it has saved its last minute. In this test, the next daemon creates
// the same socket in the meantime. The existence of the socket therefore does not show whether the first
// daemon has ended.
func TestStopWaitsForTheProcessToEnd(t *testing.T) {
	daemonProcess := exec.Command("/bin/sleep", "1")
	err := daemonProcess.Start()
	if err != nil {
		t.Fatal(err)
	}
	// Without Wait, the ended process would remain as a zombie, and kill(2) would still find it.
	go daemonProcess.Wait()
	d := startFakeDaemon(t)
	d.stopDocument = fmt.Sprintf(`{"stopping": true, "daemon_process_id": %d}`, daemonProcess.Process.Pid)
	nextDaemonListens := make(chan error, 1)
	go func() {
		for {
			_, err := os.Stat(d.socket)
			if err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		nextDaemonListens <- os.WriteFile(d.socket, nil, 0o600)
	}()
	r := d.run(t, "stop")
	err = <-nextDaemonListens
	if err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba stopped the recorder.")
	err = syscall.Kill(daemonProcess.Process.Pid, 0)
	if !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("deriba stop returned before the process of the recorder had ended (%v)", err)
	}
}

// `deriba start` passes an absolute path to the daemon. A relative path to the same file must not be reported
// as a different configuration.
func TestDoctorRecognizesTheConfigurationOfTheDaemon(t *testing.T) {
	directory := t.TempDir()
	os.WriteFile(filepath.Join(directory, "config"), []byte("*** Targets ***\n"), 0o644)
	d := startFakeDaemonAnswering(t, strings.Replace(fakeStatus, `"/home/me/.config/deriba/config"`,
		fmt.Sprintf("%q", filepath.Join(directory, "config")), 1))
	t.Chdir(directory)

	for _, item := range checkDaemonRunning(d.socket, "config") {
		if strings.Contains(item.text, "The recorder uses the configuration file") {
			t.Fatalf("the same file is reported as another configuration: %s", item.text)
		}
	}
	items := checkDaemonRunning(d.socket, "other")
	if !slices.ContainsFunc(items, func(item doctorItem) bool {
		return strings.Contains(item.text, "The recorder uses the configuration file")
	}) {
		t.Fatalf("another file is not reported: %+v", items)
	}
}

// A recorder that accepts the connection but does not work is a problem.
func TestDoctorDistinguishesAStoppedRecorderFromABrokenOne(t *testing.T) {
	d := newFakeDaemon(t, "busy")
	items := checkDaemonRunning(d.socket, "config")
	if len(items) != 1 || items[0].status != doctorAbsent || !strings.HasPrefix(items[0].text, "the recorder is not running (its socket ") {
		t.Errorf("without a socket: %+v", items)
	}
	listener, err := net.Listen("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	listener.Close()
	items = checkDaemonRunning(d.socket, "config")
	if len(items) != 1 || items[0].status != doctorAbsent || !strings.Contains(items[0].text, "the recorder ended unexpectedly, for example after a power failure") {
		t.Errorf("with the socket of a crashed recorder: %+v", items)
	}
	err = os.Remove(d.socket)
	if err != nil {
		t.Fatal(err)
	}
	d.listen(t)
	items = checkDaemonRunning(d.socket, "config")
	if len(items) != 1 || items[0].status != doctorProblem || !strings.HasPrefix(items[0].text, "the recorder responded with 200 OK") {
		t.Errorf("with a broken recorder: %+v", items)
	}
}

const fakeStatusWithProblems = `{
  "daemon_process_id": 4242,
  "daemon_version": "0.9.0-dev",
  "worker_version": "0.1.0-old",
  "started_at_unix_seconds": 1700000000,
  "configuration_path": "/home/me/.config/deriba/config",
  "metrics_address": null,
  "is_serving_metrics": false,
  "measured_target_count": 1,
  "measured_until_unix_seconds": 1700000170,
  "targets": [
    {"target_identifier": "Tcp.Closed", "host": "127.0.0.1", "probe_name": "TCPPing",
     "probe_type": "TCPPing", "interval_seconds": 10, "route_interval_seconds": null,
     "last_minute": {"address": "127.0.0.1", "sent": 6, "lost": 6, "not_sent": 0, "measured_seconds": 60,
       "loss_percent": 100, "reason": "refused", "median_milliseconds": null, "jitter_milliseconds": null,
       "fastest_milliseconds": null, "slowest_milliseconds": null, "message": "connection refused"},
     "active_alerts": [{"alert_name": "packetloss", "raised_at_unix_seconds": 1700000170}]}
  ],
  "last_wake": null,
  "network": null,
  "link": null
}`

// If the running daemon does not have an endpoint, all commands must advise a restart. The daemon also
// returns 404 for an unknown name in a request. This must not cause the same advice.
func TestCommandsAdviseARestartForAMissingEndpoint(t *testing.T) {
	d := startFakeDaemon(t)
	for endpoint, arguments := range map[string][]string{
		"GET /v1/status":       {"status"},
		"POST /v1/reload":      {"reload"},
		"POST /v1/alerts/test": {"alerts", "send-test"},
		"POST /v1/events":      {"note", "A note."},
	} {
		d.missingEndpoints = []string{endpoint}
		result := d.run(t, arguments...)
		want := "the running recorder is older than this version of Deriba and does not support the request " + endpoint +
			". Restart the recorder with `deriba stop` and `deriba start`\n"
		if result.exitCode != exitFailure || !strings.HasSuffix(result.stderr, want) {
			t.Errorf("deriba %s: exit code %d, stderr:\n%s\nwant the end:\n%s", arguments[0], result.exitCode, result.stderr, want)
		}
	}
	d.missingEndpoints = nil
	result := d.run(t, "alerts", "send-test", "dwn")
	if result.exitCode != exitFailure || strings.Contains(result.stderr, "older than this version of Deriba") {
		t.Errorf("an unknown alert: %+v", result)
	}
}

const fakeTestDeliveries = `{"deliveries": [
  {"alert_name": "down", "target_identifier": "Internet.Quad9", "recipient": "notification",
   "recipient_kind": "desktop_notification", "succeeded": true, "error_message": null, "duration_milliseconds": 120},
  {"alert_name": "down", "target_identifier": "Internet.Quad9", "recipient": "|/opt/page-me",
   "recipient_kind": "program", "succeeded": false, "error_message": "the program /opt/page-me ended with the exit status 2", "duration_milliseconds": 40}
]}`

func TestAlertsSendTestPrintsEachDelivery(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "alerts", "send-test")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d for a failed delivery:\n%s%s", r.exitCode, exitFailure, r.stdout, r.stderr)
	}
	requireContains(t, r.stdout,
		"The recorder delivered 1 of 2 test messages.",
		"notification", "delivered in 0.1 s",
		"failed deliveries:", "  |/opt/page-me: the program /opt/page-me ended with the exit status 2")
	if got := describeDeliveryChecks([]testDelivery{{RecipientKind: "desktop_notification"}, {RecipientKind: "program"}}); got != "the notifications appeared and the alert programs ran as expected" {
		t.Fatalf("describeDeliveryChecks = %q", got)
	}
	r = d.run(t, "alerts", "send-test", "dwn")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, `deriba: the recorder did not send the test messages: unknown alert "dwn". The only available alert is "down"`) {
		t.Fatalf("unknown alert: %+v", r)
	}
}
