package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"deriba/internal/link"
)

func TestStatusShowsTargetsAlertsAndSleep(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "status")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "\nResults of the minute that ended at "+localClock(1700000160)+":\n")
	requireContains(t, wordsOf(r.stdout),
		"The recorder (deribad 0.9.0, process 4242) has been running since", "/home/me/.config/deriba/config",
		"after 1 h 12 min of sleep",
		"The computer is connected to the router over Wi-Fi (en0) with a strong signal (-52 dBm). "+
			"On average, it received 1.25 Mbit/s and sent 310 kbit/s in the latest minute.")
	requireRow(t, r.stdout, "Internet.Cloudflare", "TCPPing", "10 s", "-", "12.3", "0.800", "5.0", "packetloss since "+localClock(1700000090))
	requireRow(t, r.stdout, "Internet.Fresh", "ICMP", "1 s", "5 s", "-", "-", "-", "-")
	if strings.Contains(r.stdout, "The recorder still uses version") {
		t.Fatalf("the worker of the recorder has the version of this Deriba, but the status reports another one:\n%s", r.stdout)
	}

	r = d.run(t, "status", "--json")
	requireSuccess(t, r)
	var document map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &document); err != nil || document["daemon_process_id"] != float64(4242) {
		t.Fatalf("status --json must pass the recorder's document through: %v\n%s", err, r.stdout)
	}
}

func TestStatusSaysThatTheIntervalsAreLongerOnBattery(t *testing.T) {
	previousReadComputer := readComputer
	t.Cleanup(func() { readComputer = previousReadComputer })
	onBattery, pluggedIn := true, false
	for _, testCase := range []struct {
		isSavingEnergy *bool
		wantSentence   bool
	}{{&onBattery, true}, {&pluggedIn, false}, {nil, false}} {
		readComputer = func(context.Context, string, string) (link.Reading, error) {
			return link.Reading{IsSavingEnergy: testCase.isSavingEnergy}, nil
		}
		result := startFakeDaemon(t).run(t, "status")
		requireSuccess(t, result)
		if strings.Contains(wordsOf(result.stdout), "at intervals that are five times as long as in the table") != testCase.wantSentence {
			t.Fatalf("the sentence about the intervals must appear only on battery:\n%s", result.stdout)
		}
	}
}

func TestStatusSaysWhyTheDaemonDoesNotMeasure(t *testing.T) {
	problem := "the process that sends the pings ended unexpectedly with the exit status 137 (the recorder log may contain its output)"
	sentence := "The recorder is not measuring at the moment, because " + problem + ". The recorder will try to resume the measurements within one minute."
	daemon := startFakeDaemonAnswering(t, strings.Replace(fakeStatus, `"worker_problem": null`, fmt.Sprintf(`"worker_problem": %q`, problem), 1))
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "\nThe recorder is not measuring at the moment, ", "Results of the minute that ended at ")
	requireContains(t, wordsOf(result.stdout), sentence)
	hasSentence := func(item doctorItem) bool { return item.status == doctorProblem && item.text == sentence }
	if !slices.ContainsFunc(checkDaemonRunning(daemon.socket, "config"), hasSentence) {
		t.Fatal("the doctor does not report that the recorder does not measure")
	}

	daemon = startFakeDaemon(t)
	result = daemon.run(t, "status")
	requireSuccess(t, result)
	if strings.Contains(result.stdout, "is not measuring") || slices.ContainsFunc(checkDaemonRunning(daemon.socket, "config"), hasSentence) {
		t.Fatalf("a recorder that measures has no such sentence:\n%s", result.stdout)
	}
}

func TestStatusShowsTheWayToTheInternet(t *testing.T) {
	network := `"network": {"description": "IPv4 through en0 with the gateway 192.168.1.1", "since_unix_seconds": 1700000090}`
	daemon := startFakeDaemonAnswering(t, strings.Replace(fakeStatus, `"network": null`, network, 1))
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	want := "Since " + localClock(1700000090) + ", the computer has been connected to the internet over IPv4 through en0 with the gateway 192.168.1.1."
	if !strings.Contains(wordsOf(result.stdout), want) {
		t.Fatalf("the status does not contain %q:\n%s", want, result.stdout)
	}
	// This is the description of a computer without a network.
	network = `"network": {"description": "without a route to the internet", "since_unix_seconds": 1700000090}`
	daemon = startFakeDaemonAnswering(t, strings.Replace(fakeStatus, `"network": null`, network, 1))
	result = daemon.run(t, "status")
	requireSuccess(t, result)
	want = "Since " + localClock(1700000090) + ", the computer has not been connected to the internet.\n"
	if !strings.Contains(result.stdout, want) {
		t.Fatalf("the status does not contain %q:\n%s", want, result.stdout)
	}
	// A daemon that has just started has not determined the route yet.
	result = startFakeDaemonAnswering(t, fakeStatusWithANeverMeasuredTarget).run(t, "status")
	requireSuccess(t, result)
	if strings.Contains(result.stdout, "connected to the internet") {
		t.Fatalf("a recorder that has just started reports a way to the internet:\n%s", result.stdout)
	}
}

func TestStatusShowsNeverMeasuredTargets(t *testing.T) {
	daemon := startFakeDaemonAnswering(t, fakeStatusWithANeverMeasuredTarget)
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "The recorder has not completed the results of the first minute yet.")
	requireRow(t, result.stdout, "Internet.Fresh", "ICMP", "1 s", "-", "-", "-", "-", "-")
	if strings.Contains(result.stdout, "last woke") {
		t.Fatalf("a computer that has not slept has no wake line:\n%s", result.stdout)
	}
}

// The advice for a target without measurements depends on the daemon. If the daemon is not running, the
// advice is to start it. If it is running, the advice is to wait for the first results.
func TestNeverMeasuredTargetAdviceDependsOnTheDaemon(t *testing.T) {
	daemon := startFakeDaemonAnswering(t, fakeStatusWithANeverMeasuredTarget)
	writeConfig(t, daemon.environment["HOME"], "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Fresh\nhost = 9.9.9.9\n++ Added\nhost = 8.8.8.8\n")

	result := daemon.run(t, "show", "Fresh")
	if result.exitCode != exitFailure {
		t.Fatalf("show of a target without data must fail: %+v", result)
	}
	requireContains(t, result.stderr, "Internet.Fresh has not been measured yet",
		"The recorder is already measuring this target and will provide the first results within three minutes")
	if strings.Contains(result.stderr, "deriba start") {
		t.Fatalf("while the recorder runs, the advice must not be to start it:\n%s", result.stderr)
	}

	result = daemon.run(t, "show", "Added")
	requireContains(t, result.stderr, "The recorder does not measure this target yet. Run `deriba reload` to load the changed configuration")

	result = daemon.run(t, "report")
	requireSuccess(t, result)
	// The report wraps its lines. Undo this for the comparison.
	unwrapped := strings.Join(strings.Fields(result.stdout), " ")
	requireContains(t, unwrapped, "Results for Internet.Fresh and Internet.Added are not available yet.",
		"The recorder is already measuring Internet.Fresh and will provide the first results within three minutes.",
		"The recorder does not measure Internet.Added yet. Run `deriba reload` to load the changed configuration.")

	stoppedHome := t.TempDir()
	writeConfig(t, stoppedHome, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Fresh\nhost = 9.9.9.9\n")
	result = runCLI(t, stoppedHome, "show", "Fresh")
	requireContains(t, result.stderr, "has not been measured yet", "Run `deriba start` to start the recorder, which measures your connection in the background")
}

func TestStatusShowsTheMetricsAddress(t *testing.T) {
	statusWithMetricsAddress := strings.Replace(fakeStatus, `"metrics_address": null`, `"metrics_address": "127.0.0.1:9375"`, 1)
	daemon := startFakeDaemonAnswering(t, statusWithMetricsAddress)
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	requireContains(t, wordsOf(result.stdout), "The recorder cannot serve GET /metrics for Prometheus on 127.0.0.1:9375 at the moment. "+
		"You can find the reason in the recorder log (see `deriba config paths`).")

	daemon.statusDocument = strings.Replace(statusWithMetricsAddress, `"is_serving_metrics": false`, `"is_serving_metrics": true`, 1)
	result = daemon.run(t, "status")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "\nThe recorder serves GET /metrics for Prometheus on 127.0.0.1:9375.\n")

	daemon = startFakeDaemon(t)
	result = daemon.run(t, "status")
	requireSuccess(t, result)
	if strings.Contains(result.stdout, "/metrics") {
		t.Fatalf("a recorder without a metrics address has no line about it:\n%s", result.stdout)
	}
}

// deriba status prints the errors of the targets, the start times of the active alerts, and a notice if the
// daemon has another version than deriba.
func TestStatusShowsProblemsAlertTimesAndAnOldDaemon(t *testing.T) {
	d := startFakeDaemonAnswering(t, fakeStatusWithProblems)
	r := d.run(t, "status")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout),
		"The recorder still uses version 0.1.0-old of Deriba, while this command belongs to version "+version)
	requireContains(t, r.stdout,
		"The recorder (deribad 0.9.0-dev, process 4242)",
		"packetloss since "+localClock(1700000170),
		"Problems that the recorder found in the latest minute:",
		"  Tcp.Closed: connection refused")

	writeConfig(t, d.environment["HOME"], fmt.Sprintf(exampleConfig, 9))
	r = d.run(t, "report")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"Problems that the recorder found in the latest minute:",
		"  Tcp.Closed: connection refused")
	r = d.run(t, "report", "--since", "2023-11-14", "--until", "2023-11-15")
	requireSuccess(t, r)
	if strings.Contains(r.stdout, "Problems") {
		t.Fatalf("a report of an old window shows the current problems:\n%s", r.stdout)
	}
}
