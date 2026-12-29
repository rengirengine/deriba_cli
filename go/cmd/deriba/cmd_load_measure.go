package main

// This file implements `deriba load --measure`, which tests the connection with the networkQuality program of
// macOS and reports the round-trip time under load.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/linkload"
	"deriba/internal/textfmt"
)

// networkQualityPath is available in macOS 12 and later.
const networkQualityPath = "/usr/bin/networkQuality"

// networkQualityTimeout is the time limit of the load test, which usually ends after about 20 seconds.
const networkQualityTimeout = 2 * time.Minute

// runNetworkQuality runs the load test and returns its JSON output. It returns os.ErrNotExist if the program
// is missing. The tests replace it.
var runNetworkQuality = func(ctx context.Context) ([]byte, error) {
	_, err := os.Stat(networkQualityPath)
	if err != nil {
		return nil, os.ErrNotExist
	}
	// -c prints the result as JSON.
	command := exec.CommandContext(ctx, networkQualityPath, "-c")
	var standardError bytes.Buffer
	command.Stderr = &standardError
	output, err := command.Output()
	if err != nil {
		reason := strings.TrimSpace(standardError.String())
		if reason == "" {
			reason = err.Error()
		}
		return output, fmt.Errorf("%s failed: %s", networkQualityPath, reason)
	}
	return output, nil
}

// loadMeasurement is the result of a load test. Unknown numbers are NaN.
type loadMeasurement struct {
	startedAtUnixSeconds int64
	endedAtUnixSeconds   int64
	interfaceName        string
	// baseRoundTripTimeMilliseconds is the round-trip time of the idle connection.
	baseRoundTripTimeMilliseconds float64
	// responsivenessRoundTripsPerMinute is the number of round trips per minute under load.
	responsivenessRoundTripsPerMinute float64
	receivedBitsPerSecond             float64
	sentBitsPerSecond                 float64
}

// loadedRoundTripTimeMilliseconds returns the duration of one round trip under load, or NaN if the
// responsiveness is unknown.
func (measurement loadMeasurement) loadedRoundTripTimeMilliseconds() float64 {
	if math.IsNaN(measurement.responsivenessRoundTripsPerMinute) || measurement.responsivenessRoundTripsPerMinute <= 0 {
		return math.NaN()
	}
	return 60_000 / measurement.responsivenessRoundTripsPerMinute
}

// parseNetworkQuality reads the JSON output of networkQuality -c. The fields differ between the versions of
// macOS, so missing numbers are unknown. It returns an error only if the output does not contain a result.
func parseNetworkQuality(output []byte) (loadMeasurement, error) {
	var document map[string]any
	err := json.Unmarshal(output, &document)
	if err != nil {
		return loadMeasurement{}, fmt.Errorf("networkQuality printed a result that is not a JSON object: %.200s", bytes.TrimSpace(output))
	}
	errorDescription, _ := document["error_description"].(string)
	if errorDescription != "" {
		return loadMeasurement{}, fmt.Errorf("networkQuality reported an error: %s", errorDescription)
	}
	interfaceName, _ := document["interface_name"].(string)
	measurement := loadMeasurement{
		interfaceName:                     interfaceName,
		baseRoundTripTimeMilliseconds:     numberOfField(document, "base_rtt"),
		responsivenessRoundTripsPerMinute: numberOfField(document, "responsiveness"),
		receivedBitsPerSecond:             numberOfField(document, "dl_throughput"),
		sentBitsPerSecond:                 numberOfField(document, "ul_throughput"),
	}
	if math.IsNaN(measurement.responsivenessRoundTripsPerMinute) && math.IsNaN(measurement.receivedBitsPerSecond) && math.IsNaN(measurement.sentBitsPerSecond) {
		return loadMeasurement{}, errors.New("the result of networkQuality contains neither the responsiveness nor the speed of the connection")
	}
	return measurement, nil
}

// numberOfField returns NaN if the field does not contain a number.
func numberOfField(document map[string]any, fieldName string) float64 {
	number, isNumber := document[fieldName].(float64)
	if !isNumber {
		return math.NaN()
	}
	return number
}

// loadMeasurementDocument is the JSON document of `deriba load --measure --json`. The fields are in the
// alphabetical order of their JSON names. Unknown numbers are null.
type loadMeasurementDocument struct {
	BaseRoundTripTimeMilliseconds *float64 `json:"base_round_trip_time_milliseconds"`
	// Effect is slower, none or unknown.
	Effect                          linkload.Effect `json:"effect"`
	EndedAtUnixSeconds              int64           `json:"ended_at_unix_seconds"`
	Findings                        []string        `json:"findings"`
	InterfaceName                   *string         `json:"interface_name"`
	LoadedRoundTripTimeMilliseconds *float64        `json:"loaded_round_trip_time_milliseconds"`
	ReceivedBitsPerSecond           *float64        `json:"received_bits_per_second"`
	// RecordProblem is the reason why the daemon did not record the test, or an empty string.
	RecordProblem                     string   `json:"record_problem"`
	Recorded                          bool     `json:"recorded"`
	ResponsivenessRoundTripsPerMinute *float64 `json:"responsiveness_round_trips_per_minute"`
	SentBitsPerSecond                 *float64 `json:"sent_bits_per_second"`
	StartedAtUnixSeconds              int64    `json:"started_at_unix_seconds"`
}

// measureLoad runs the load test, records it in the event log of the daemon and prints the result.
func measureLoad(invocation *invocation, options loadOptions) int {
	if !options.outputJSON {
		fmt.Fprintln(invocation.stdout, "Deriba is testing the connection at full speed for about 20 seconds.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkQualityTimeout)
	defer cancel()
	startedAt := time.Now()
	output, err := runNetworkQuality(ctx)
	if errors.Is(err, os.ErrNotExist) {
		return printFailure(invocation, "load --measure requires the program %s, which is part of macOS 12 and later. "+
			"Run `deriba load` without --measure to compare the results that the recorder has stored", networkQualityPath)
	}
	if err != nil {
		return printFailure(invocation, "cannot test the connection: %v", err)
	}
	measurement, err := parseNetworkQuality(output)
	if err != nil {
		return printFailure(invocation, "cannot test the connection: %v", err)
	}
	measurement.startedAtUnixSeconds = startedAt.Unix()
	measurement.endedAtUnixSeconds = time.Now().Unix()
	document := newLoadMeasurementDocument(measurement)
	_, err = newDaemonClient(invocation.paths.DaemonSocket.Path).recordEvent("load_test", describeLoadTest(measurement), loadTestDetails(measurement))
	document.Recorded = err == nil
	if err != nil {
		document.RecordProblem = describeRecordEventError(err)
	}
	if options.outputJSON {
		return printJSON(invocation, document)
	}
	printLoadMeasurement(invocation, document)
	return exitSuccess
}

func newLoadMeasurementDocument(measurement loadMeasurement) loadMeasurementDocument {
	return loadMeasurementDocument{
		BaseRoundTripTimeMilliseconds:     jsonvalue.RoundedOrNull(measurement.baseRoundTripTimeMilliseconds),
		Effect:                            measurement.effect(),
		EndedAtUnixSeconds:                measurement.endedAtUnixSeconds,
		Findings:                          loadMeasurementFindings(measurement),
		InterfaceName:                     jsonvalue.NullWhenZero(measurement.interfaceName),
		LoadedRoundTripTimeMilliseconds:   jsonvalue.RoundedOrNull(measurement.loadedRoundTripTimeMilliseconds()),
		ReceivedBitsPerSecond:             jsonvalue.RoundedOrNull(measurement.receivedBitsPerSecond),
		ResponsivenessRoundTripsPerMinute: jsonvalue.RoundedOrNull(measurement.responsivenessRoundTripsPerMinute),
		SentBitsPerSecond:                 jsonvalue.RoundedOrNull(measurement.sentBitsPerSecond),
		StartedAtUnixSeconds:              measurement.startedAtUnixSeconds,
	}
}

func (measurement loadMeasurement) effect() linkload.Effect {
	return linkload.EffectOfTest(measurement.baseRoundTripTimeMilliseconds, measurement.loadedRoundTripTimeMilliseconds())
}

// loadMeasurementFindings compares the loaded connection with the idle one. If the responsiveness is unknown,
// it returns an empty list instead of nil, so that the JSON value is [].
func loadMeasurementFindings(measurement loadMeasurement) []string {
	loaded := measurement.loadedRoundTripTimeMilliseconds()
	base := measurement.baseRoundTripTimeMilliseconds
	if math.IsNaN(loaded) {
		return []string{}
	}
	switch measurement.effect() {
	case linkload.EffectSlower:
		return []string{fmt.Sprintf("The round-trip time increased from %s ms to %s ms under load, which is %.1f times as long. "+
			"Therefore, other programs can respond slowly during large uploads and downloads.", textfmt.Milliseconds(base), textfmt.Milliseconds(loaded), loaded/base)}
	case linkload.EffectNone:
		return []string{fmt.Sprintf("The load did not slow down the connection noticeably. The round-trip time was %s ms under load and %s ms without load.",
			textfmt.Milliseconds(loaded), textfmt.Milliseconds(base))}
	}
	return []string{fmt.Sprintf("The round-trip time was %s ms under load.", textfmt.Milliseconds(loaded))}
}

// describeLoadTest returns the description of the load_test event. It omits unknown results.
func describeLoadTest(measurement loadMeasurement) string {
	var results []string
	if !math.IsNaN(measurement.receivedBitsPerSecond) {
		results = append(results, "a download speed of "+textfmt.BitRate(measurement.receivedBitsPerSecond))
	}
	if !math.IsNaN(measurement.sentBitsPerSecond) {
		results = append(results, "an upload speed of "+textfmt.BitRate(measurement.sentBitsPerSecond))
	}
	if loaded := measurement.loadedRoundTripTimeMilliseconds(); !math.IsNaN(loaded) {
		results = append(results, "a round-trip time of "+textfmt.Milliseconds(loaded)+" ms")
	}
	return "Deriba tested the connection under load and measured " + textfmt.JoinWithConjunction(results, "and") + "."
}

// loadTestDetails returns the details of the load_test event. The charts mark the period from
// started_at_unix_seconds to the time of the event.
func loadTestDetails(measurement loadMeasurement) map[string]any {
	return map[string]any{
		"started_at_unix_seconds":               measurement.startedAtUnixSeconds,
		"interface_name":                        jsonvalue.NullWhenZero(measurement.interfaceName),
		"received_bits_per_second":              jsonvalue.RoundedOrNull(measurement.receivedBitsPerSecond),
		"sent_bits_per_second":                  jsonvalue.RoundedOrNull(measurement.sentBitsPerSecond),
		"base_round_trip_time_milliseconds":     jsonvalue.RoundedOrNull(measurement.baseRoundTripTimeMilliseconds),
		"loaded_round_trip_time_milliseconds":   jsonvalue.RoundedOrNull(measurement.loadedRoundTripTimeMilliseconds()),
		"responsiveness_round_trips_per_minute": jsonvalue.RoundedOrNull(measurement.responsivenessRoundTripsPerMinute),
	}
}

func printLoadMeasurement(invocation *invocation, document loadMeasurementDocument) {
	connection := "the connection"
	if document.InterfaceName != nil {
		connection = "the connection through " + *document.InterfaceName
	}
	fmt.Fprintf(invocation.stdout, "\nTest results for %s:\n", connection)
	rows := [][2]string{
		{"download speed", textfmt.BitRate(jsonvalue.NaNWhenNull(document.ReceivedBitsPerSecond))},
		{"upload speed", textfmt.BitRate(jsonvalue.NaNWhenNull(document.SentBitsPerSecond))},
		{"round-trip time without load", millisecondsWithUnitOrDash(document.BaseRoundTripTimeMilliseconds)},
		{"round-trip time under load", millisecondsWithUnitOrDash(document.LoadedRoundTripTimeMilliseconds)},
	}
	if document.ResponsivenessRoundTripsPerMinute != nil {
		rows[3][1] += fmt.Sprintf(" (%.0f round trips per minute)", *document.ResponsivenessRoundTripsPerMinute)
	}
	for _, row := range rows {
		fmt.Fprintf(invocation.stdout, "  %-29s %s\n", row[0], row[1])
	}
	fmt.Fprintln(invocation.stdout)
	for _, finding := range document.Findings {
		printWrapped(invocation, finding)
	}
	if document.Recorded {
		printWrapped(invocation, "Deriba marks the time of the test in the charts.")
		return
	}
	printWrapped(invocation, "Deriba cannot mark the time of the test in the charts, because the recorder did not store this event: "+document.RecordProblem+".")
}

func millisecondsWithUnitOrDash(value *float64) string {
	if value == nil {
		return "-"
	}
	return textfmt.Milliseconds(*value) + " ms"
}
