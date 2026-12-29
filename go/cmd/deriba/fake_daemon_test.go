package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeStatus is the status of a daemon that serves GET /metrics only on its socket. The current network is
// unknown.
var fakeStatus = `{
  "daemon_process_id": 4242,
  "daemon_version": "0.9.0",
  "worker_version": "` + version + `",
  "worker_problem": null,
  "started_at_unix_seconds": 1700000000,
  "configuration_path": "/home/me/.config/deriba/config",
  "metrics_address": null,
  "is_serving_metrics": false,
  "measured_target_count": 2,
  "measured_until_unix_seconds": 1700000160,
  "targets": [
    {"target_identifier": "Internet.Cloudflare", "host": "1.1.1.1", "probe_name": "TCPPing",
     "probe_type": "TCPPing", "interval_seconds": 10, "route_interval_seconds": null,
     "last_minute": {"address": "1.1.1.1", "sent": 60, "lost": 3, "not_sent": 0, "measured_seconds": 60,
       "loss_percent": 5, "reason": "no_answer", "median_milliseconds": 12.34, "jitter_milliseconds": 0.8,
       "fastest_milliseconds": 11.9, "slowest_milliseconds": 31.2, "message": null},
     "active_alerts": [{"alert_name": "packetloss", "raised_at_unix_seconds": 1700000090}]},
    {"target_identifier": "Internet.Fresh", "host": "9.9.9.9", "probe_name": "ICMP",
     "probe_type": "ICMP", "interval_seconds": 1, "route_interval_seconds": 5,
     "last_minute": null, "active_alerts": []}
  ],
  "last_wake": {"woke_at_unix_seconds": 1700000100, "slept_seconds": 4320},
  "network": null,
  "link": {"interface_name": "en0", "tunnel_interface_names": [], "received_bits_per_second": 1250000,
    "sent_bits_per_second": 310000, "observed_at_unix_seconds": 1700000160,
    "wifi": {"network_name": null, "access_point": null, "channel": 36, "band_gigahertz": 5,
      "channel_width_megahertz": 80, "signal_dbm": -52, "noise_dbm": -94,
      "transmit_rate_megabits_per_second": 866, "phy_mode": "802.11ac"}}
}`

// fakeStatusWithANeverMeasuredTarget is the status of a daemon that has not measured its only target yet. The
// computer has not slept since the start.
var fakeStatusWithANeverMeasuredTarget = `{
  "daemon_process_id": 4242,
  "daemon_version": "0.9.0",
  "worker_version": "` + version + `",
  "started_at_unix_seconds": 1700000000,
  "configuration_path": "/home/me/.config/deriba/config",
  "metrics_address": null,
  "is_serving_metrics": false,
  "measured_target_count": 1,
  "measured_until_unix_seconds": null,
  "targets": [
    {"target_identifier": "Internet.Fresh", "host": "9.9.9.9", "probe_name": "ICMP",
     "probe_type": "ICMP", "interval_seconds": 1, "route_interval_seconds": null,
     "last_minute": null, "active_alerts": []}
  ],
  "last_wake": null,
  "network": null,
  "link": null
}`

// fakeDaemon responds on the daemon socket like deribad (see wiki/api.md) and records the requests.
type fakeDaemon struct {
	environment    map[string]string
	socket         string
	statusDocument string // the response to GET /v1/status
	reloadDocument string // the response to POST /v1/reload, or "" to reject the request
	stopDocument   string // the response to POST /v1/stop
	// missingEndpoints contains the endpoints that the daemon does not have, such as "POST /v1/events". After an
	// update of Deriba, an older daemon that is still running lacks the new endpoints.
	missingEndpoints []string
	// cannotWriteEvents simulates a daemon that cannot write its event log, for example because the disk is
	// full.
	cannotWriteEvents bool
	mutex             sync.Mutex
	requests          []string
	// eventBodies contains the bodies of the POST /v1/events requests.
	eventBodies []string
}

func startFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	return startFakeDaemonAnswering(t, fakeStatus)
}

// startFakeDaemonAnswering starts a fake daemon with this status.
func startFakeDaemonAnswering(t *testing.T, statusDocument string) *fakeDaemon {
	t.Helper()
	d := newFakeDaemon(t, statusDocument)
	d.listen(t)
	return d
}

// newFakeDaemon returns a fake daemon that does not listen on its socket before listen is called.
func newFakeDaemon(t *testing.T, statusDocument string) *fakeDaemon {
	t.Helper()
	state := shortStateDirectory(t)
	d := &fakeDaemon{
		environment:    map[string]string{"HOME": t.TempDir(), "NO_COLOR": "1", "XDG_STATE_HOME": state},
		socket:         filepath.Join(state, "deriba", "deribad.sock"),
		statusDocument: statusDocument,
		// The process of this daemon has already ended, because no process can have such a high ID.
		stopDocument: `{"stopping": true, "daemon_process_id": 999999999}`,
	}
	os.MkdirAll(filepath.Dir(d.socket), 0o700)
	return d
}

// listen serves the API until the test ends or a client stops the daemon.
func (d *fakeDaemon) listen(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	var openConnections sync.WaitGroup
	server := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			openConnections.Add(1)
		case http.StateClosed:
			openConnections.Done()
		}
	}}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mutex.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.mutex.Unlock()
		w.Header().Set("Content-Type", "application/json")
		endpoint := r.Method + " " + r.URL.Path
		if slices.Contains(d.missingEndpoints, endpoint) {
			writeMissingEndpoint(w, endpoint)
			return
		}
		switch endpoint {
		case "GET /v1/status":
			w.Write([]byte(d.statusDocument))
		case "POST /v1/reload":
			if d.reloadDocument != "" {
				w.Write([]byte(d.reloadDocument))
				return
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"error_message": "config:3: unknown probe \"Nope\". The recorder continues to use the previous configuration"}`))
		case "POST /v1/alerts/test":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"dwn"`) {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"error_message": "unknown alert \"dwn\". The only available alert is \"down\""}`))
				return
			}
			w.Write([]byte(fakeTestDeliveries))
		case "POST /v1/events":
			body, _ := io.ReadAll(r.Body)
			d.mutex.Lock()
			d.eventBodies = append(d.eventBodies, string(body))
			d.mutex.Unlock()
			w.Write(fakeRecordedEvent(body, d.cannotWriteEvents))
		case "POST /v1/stop":
			// deribad also removes its socket when it stops. The response follows, because the client continues after it
			// and must not reach this daemon again.
			listener.Close()
			w.WriteHeader(http.StatusAccepted)
			w.Write([]byte(d.stopDocument))
		default:
			writeMissingEndpoint(w, endpoint)
		}
	})
	go server.Serve(listener)
	t.Cleanup(func() {
		server.Close()
		// Closing a connection reads the local time zone, which the next test may replace.
		openConnections.Wait()
	})
}

func writeMissingEndpoint(w http.ResponseWriter, endpoint string) {
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprintf(w, `{"error_message": "unknown endpoint %s. The only available endpoint is GET /metrics"}`, endpoint)
}

// fakeRecordedEvent returns the response to POST /v1/events. Like deribad, it adds the time and stores the
// details as fields of the event. If the daemon cannot write the event, the event has no number.
func fakeRecordedEvent(requestBody []byte, cannotWriteEvents bool) []byte {
	var request recordEventRequest
	// Invalid JSON results in an event without a kind, which the tests would detect.
	_ = json.Unmarshal(requestBody, &request)
	event := map[string]any{
		"occurred_at_unix_seconds": 1700000200,
		"occurred_at_iso8601":      "2023-11-14T22:16:40Z",
		"event_kind":               request.EventKind,
		"description":              request.Description,
	}
	if !cannotWriteEvents {
		event["event_number"] = 1700000200123
	}
	maps.Copy(event, request.Details)
	answer, err := json.Marshal(map[string]any{"event": event})
	if err != nil {
		panic(err)
	}
	return answer
}

func (d *fakeDaemon) recordedEventBodies() []string {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return append([]string(nil), d.eventBodies...)
}

func (d *fakeDaemon) run(t *testing.T, arguments ...string) cliResult {
	t.Helper()
	return runWithEnvironment(d.environment, arguments...)
}

// writeFakeDaemonProgram writes a shell script that replaces deribad and returns its path.
func writeFakeDaemonProgram(t *testing.T, body string) string {
	t.Helper()
	return writeFakeProgram(t, "deribad", body)
}

// writeFakeProgram writes a shell script into a new directory and returns its path.
func writeFakeProgram(t *testing.T, name string, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func sendWhenFileExists(path string, stopSignals chan<- os.Signal, stopSignal os.Signal) {
	waitForFile(path)
	stopSignals <- stopSignal
}

// waitForFile waits until the file exists. It returns after 10 seconds, so that a test fails instead of
// blocking if its fake daemon did not start.
func waitForFile(path string) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, err := os.Stat(path)
		if err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
