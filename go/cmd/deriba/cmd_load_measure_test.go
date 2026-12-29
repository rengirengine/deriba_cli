package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/linkload"
)

// replaceNetworkQuality makes `deriba load --measure` use this output instead of running the load test.
func replaceNetworkQuality(t *testing.T, output string, err error) {
	t.Helper()
	previous := runNetworkQuality
	runNetworkQuality = func(context.Context) ([]byte, error) { return []byte(output), err }
	t.Cleanup(func() { runNetworkQuality = previous })
}

const fakeNetworkQualityOutput = `{
  "base_rtt" : 21.5,
  "dl_flows" : 12,
  "dl_throughput" : 93500000,
  "end_date" : "12/20/26, 2:03:31 PM",
  "interface_name" : "en0",
  "os_version" : "Version 27.0",
  "responsiveness" : 432,
  "start_date" : "12/20/26, 2:03:10 PM",
  "ul_flows" : 12,
  "ul_throughput" : 12300000
}`

func TestLoadMeasureReportsAndRecordsTheTest(t *testing.T) {
	replaceNetworkQuality(t, fakeNetworkQualityOutput, nil)
	d := startFakeDaemon(t)
	r := d.run(t, "load", "--measure")
	requireSuccess(t, r)
	words := withoutLineBreaks(r.stdout)
	requireContains(t, words,
		"Deriba is testing the connection at full speed for about 20 seconds.",
		"Test results for the connection through en0:",
		"download speed 93.5 Mbit/s", "upload speed 12.3 Mbit/s", "round-trip time without load 21.5 ms",
		"round-trip time under load 138.9 ms (432 round trips per minute)",
		"The round-trip time increased from 21.5 ms to 138.9 ms under load, which is 6.5 times as long.",
		"Deriba marks the time of the test in the charts.")
	bodies := d.recordedEventBodies()
	if len(bodies) != 1 {
		t.Fatalf("request bodies = %q", bodies)
	}
	var request recordEventRequest
	if err := json.Unmarshal([]byte(bodies[0]), &request); err != nil {
		t.Fatal(err)
	}
	startedAtUnixSeconds, hasStart := request.Details["started_at_unix_seconds"].(float64)
	if request.EventKind != "load_test" || request.Description != "Deriba tested the connection under load and measured a download speed of 93.5 Mbit/s, an upload speed of 12.3 Mbit/s and a round-trip time of 138.9 ms." ||
		!hasStart || math.Abs(startedAtUnixSeconds-float64(time.Now().Unix())) > 60 || request.Details["interface_name"] != "en0" ||
		request.Details["responsiveness_round_trips_per_minute"] != float64(432) || request.Details["received_bits_per_second"] != float64(93_500_000) {
		t.Fatalf("request = %+v", request)
	}

	r = d.run(t, "load", "--measure", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "The load test", 0)
	var document loadMeasurementDocument
	decodeDocument(t, r, &document)
	if !document.Recorded || document.RecordProblem != "" || jsonvalue.ZeroWhenNull(document.InterfaceName) != "en0" || *document.BaseRoundTripTimeMilliseconds != 21.5 ||
		document.Effect != linkload.EffectSlower ||
		math.Abs(*document.LoadedRoundTripTimeMilliseconds-138.889) > 0.001 || *document.SentBitsPerSecond != 12_300_000 ||
		len(document.Findings) != 1 || document.EndedAtUnixSeconds < document.StartedAtUnixSeconds {
		t.Fatalf("document = %+v", document)
	}
}

func TestLoadMeasureWithoutADaemonStillReportsTheTest(t *testing.T) {
	replaceNetworkQuality(t, `{"base_rtt": 20, "responsiveness": 1500, "dl_throughput": 5e8, "ul_throughput": 5e8}`, nil)
	r := runCLIWithShortState(t, t.TempDir(), "load", "--measure")
	requireSuccess(t, r)
	words := withoutLineBreaks(r.stdout)
	requireContains(t, words, "Test results for the connection:", "download speed 500 Mbit/s",
		"The load did not slow down the connection noticeably. The round-trip time was 40.0 ms under load and 20.0 ms without load.",
		"Deriba cannot mark the time of the test in the charts, because the recorder did not store this event: the recorder is not running (its socket ")
}

func TestLoadMeasureReportsATestThatTheDaemonCannotWrite(t *testing.T) {
	replaceNetworkQuality(t, fakeNetworkQualityOutput, nil)
	d := startFakeDaemon(t)
	d.cannotWriteEvents = true
	problem := "the recorder could not write to its event log. You can find the reason in the recorder log (see `deriba config paths`)"
	r := d.run(t, "load", "--measure")
	requireSuccess(t, r)
	words := withoutLineBreaks(r.stdout)
	requireContains(t, words, "Deriba cannot mark the time of the test in the charts, because the recorder did not store this event: "+problem+".")

	r = d.run(t, "load", "--measure", "--json")
	requireSuccess(t, r)
	var document loadMeasurementDocument
	decodeDocument(t, r, &document)
	if document.Recorded || document.RecordProblem != problem {
		t.Fatalf("document = %+v", document)
	}
}

func TestLoadMeasureFailures(t *testing.T) {
	home := t.TempDir()
	cases := []struct {
		name   string
		output string
		err    error
		want   string
	}{
		{"a system without the program", "", os.ErrNotExist, "deriba: load --measure requires the program /usr/bin/networkQuality, which is part of macOS 12 and later."},
		{"a failing program", "", errors.New("/usr/bin/networkQuality failed: exit status 1"), "deriba: cannot test the connection: /usr/bin/networkQuality failed: exit status 1"},
		{"an output that is not JSON", "Downlink capacity: 93 Mbps", nil, "deriba: cannot test the connection: networkQuality printed a result that is not a JSON object: Downlink capacity"},
		{"an error of the test", `{"error_code": -1009, "error_domain": "NSURLErrorDomain", "error_description": "The Internet connection appears to be offline."}`, nil,
			"deriba: cannot test the connection: networkQuality reported an error: The Internet connection appears to be offline."},
		{"an output without a result", `{"interface_name": "en0"}`, nil, "the result of networkQuality contains neither the responsiveness nor the speed of the connection"},
	}
	for _, testCase := range cases {
		replaceNetworkQuality(t, testCase.output, testCase.err)
		r := runCLIWithShortState(t, home, "load", "--measure", "--json")
		if r.exitCode != exitFailure || !strings.Contains(r.stderr, testCase.want) || r.stdout != "" {
			t.Errorf("%s: exit code %d, stdout %q, stderr:\n%s", testCase.name, r.exitCode, r.stdout, r.stderr)
		}
	}
}

// networkQualityOutputOfMacOS27 is an output of networkQuality -c on macOS 27.0.1 with changed numbers and
// shortened lists. The load test measured both directions at the same time.
const networkQualityOutputOfMacOS27 = `{
  "base_rtt" : 64.5,
  "cli_options" : ["-c"],
  "dl_bytes_transferred" : 67000000,
  "dl_flows" : 10,
  "dl_phase_duration" : 23.42079198360443,
  "dl_phase_end" : "2026-12-20 19:01:32.074",
  "dl_phase_start" : "2026-12-20 19:01:08.653",
  "dl_throughput" : 25000000,
  "draft_version" : 8,
  "end_date" : "2026-12-20 19:01:32.083",
  "il_h2_req_resp" : [60.57202911376953, 58.68589782714844],
  "il_tcp_handshake_443" : [61, 59],
  "il_tls_handshake" : [70, 66],
  "interface_name" : "en0",
  "lud_foreign_h2_req_resp" : [410, 388],
  "lud_foreign_tcp_handshake_443" : [120, 95],
  "lud_foreign_tls_handshake" : [130, 101],
  "lud_self_h2_req_resp" : [195, 227],
  "os_version" : "Version 27.0.1 (Build 26A434)",
  "other" : {"ecn_values" : {}, "interface-type" : "wifi", "l4s_enablement" : {}, "protocols_seen" : {}, "proxy_state" : {}, "rat" : null},
  "responsiveness" : 120.0,
  "start_date" : "2026-12-20 19:01:07.904",
  "test_endpoint" : "test.example",
  "ul_bytes_transferred" : 44000000,
  "ul_flows" : 16,
  "ul_phase_duration" : 23.42079198360443,
  "ul_phase_end" : "2026-12-20 19:01:32.074",
  "ul_phase_start" : "2026-12-20 19:01:08.653",
  "ul_throughput" : 31000000
}`

func TestParseNetworkQualityReadsTheOutputOfMacOS27(t *testing.T) {
	measurement, err := parseNetworkQuality([]byte(networkQualityOutputOfMacOS27))
	if err != nil {
		t.Fatal(err)
	}
	if measurement.interfaceName != "en0" || measurement.baseRoundTripTimeMilliseconds != 64.5 ||
		measurement.responsivenessRoundTripsPerMinute != 120 || measurement.loadedRoundTripTimeMilliseconds() != 500 ||
		measurement.receivedBitsPerSecond != 25_000_000 || measurement.sentBitsPerSecond != 31_000_000 {
		t.Errorf("measurement = %+v", measurement)
	}
	findings := loadMeasurementFindings(measurement)
	if len(findings) != 1 || !strings.Contains(findings[0], "increased from 64.5 ms to 500.0 ms under load, which is 7.8 times as long.") {
		t.Errorf("findings = %q", findings)
	}
}

func TestParseNetworkQualityToleratesMissingNumbers(t *testing.T) {
	measurement, err := parseNetworkQuality([]byte(`{"dl_throughput": 1000000, "responsiveness": "high", "base_rtt": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if measurement.receivedBitsPerSecond != 1_000_000 || !math.IsNaN(measurement.sentBitsPerSecond) || !math.IsNaN(measurement.baseRoundTripTimeMilliseconds) ||
		!math.IsNaN(measurement.loadedRoundTripTimeMilliseconds()) || measurement.interfaceName != "" {
		t.Errorf("measurement = %+v", measurement)
	}
	if findings := loadMeasurementFindings(measurement); len(findings) != 0 {
		t.Errorf("findings without a responsiveness = %q", findings)
	}
	measurement.responsivenessRoundTripsPerMinute = 600
	if findings := loadMeasurementFindings(measurement); len(findings) != 1 || findings[0] != "The round-trip time was 100.0 ms under load." {
		t.Errorf("findings without an idle round trip = %q", findings)
	}
	if description := describeLoadTest(loadMeasurement{receivedBitsPerSecond: 1e6, sentBitsPerSecond: math.NaN(), responsivenessRoundTripsPerMinute: math.NaN()}); description != "Deriba tested the connection under load and measured a download speed of 1.00 Mbit/s." {
		t.Errorf("description = %q", description)
	}
}
