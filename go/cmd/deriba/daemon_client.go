package main

// This file contains the client that sends HTTP requests to deribad over its Unix socket. The types contain
// the fields of the documents in wiki/api.md that deriba uses.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"deriba/internal/link"
	"deriba/internal/record"
)

type daemonClient struct {
	socketPath string
	httpClient *http.Client
}

// newDaemonClient returns a client whose requests time out after 10 seconds.
func newDaemonClient(socketPath string) *daemonClient {
	dialer := &net.Dialer{}
	transport := &http.Transport{
		// The host in the URL is ignored, because all requests use the Unix socket.
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	httpClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
	}
	return &daemonClient{
		socketPath: socketPath,
		httpClient: httpClient,
	}
}

// daemonRefusal is a response with an HTTP status of 300 or higher. The daemon did not perform the request.
type daemonRefusal struct {
	httpStatus   string // "422 Unprocessable Entity"
	errorMessage string // empty if the response does not contain a reason
}

func (refusal *daemonRefusal) Error() string {
	if refusal.errorMessage == "" {
		return "the recorder refused the request with the status " + refusal.httpStatus
	}
	return "the recorder refused the request with the status " + refusal.httpStatus + ": " + refusal.errorMessage
}

func (client *daemonClient) status() (daemonStatus, error) {
	var status daemonStatus
	err := client.request(http.MethodGet, "/v1/status", &status)
	return status, err
}

// statusDocument returns the entire response, including fields that daemonStatus does not declare. `deriba
// status --json` prints it.
func (client *daemonClient) statusDocument() (any, error) {
	var document any
	err := client.request(http.MethodGet, "/v1/status", &document)
	return document, err
}

func (client *daemonClient) withTimeout(timeout time.Duration) *daemonClient {
	httpClient := *client.httpClient
	httpClient.Timeout = timeout
	return &daemonClient{
		socketPath: client.socketPath,
		httpClient: &httpClient,
	}
}

// reloadTimeout is longer than the timeout of 60 seconds in the daemon, so that the daemon can respond with
// the reason for a failure.
const reloadTimeout = 70 * time.Second

func (client *daemonClient) reload() (reloadAnswer, error) {
	var answer reloadAnswer
	err := client.withTimeout(reloadTimeout).request(http.MethodPost, "/v1/reload", &answer)
	return answer, err
}

// reloadDocument returns the entire response for `deriba reload --json`.
func (client *daemonClient) reloadDocument() (any, error) {
	var document any
	err := client.withTimeout(reloadTimeout).request(http.MethodPost, "/v1/reload", &document)
	return document, err
}

// testAlertsTimeout allows for many recipients. The daemon waits up to 60 seconds for each delivery and runs
// at most 8 deliveries simultaneously.
const testAlertsTimeout = 10 * time.Minute

// sendTestAlerts sends a test message to the recipients of one alert, or of all alerts if alertName is empty.
func (client *daemonClient) sendTestAlerts(alertName string) (testAlertsAnswer, error) {
	var answer testAlertsAnswer
	request := testAlertsRequest{AlertName: alertName}
	err := client.withTimeout(testAlertsTimeout).requestWithBody(http.MethodPost, "/v1/alerts/test", request, &answer)
	return answer, err
}

func (client *daemonClient) stop() (stopAnswer, error) {
	var answer stopAnswer
	err := client.request(http.MethodPost, "/v1/stop", &answer)
	return answer, err
}

// request sends a request without a body and decodes the JSON response into answer. If the daemon refuses the
// request, the error is a *daemonRefusal.
func (client *daemonClient) request(method string, path string, answer any) error {
	return client.requestWithBody(method, path, nil, answer)
}

// notRunningError is the error of a request if no recorder accepts connections.
type notRunningError struct{ reason string }

func (err notRunningError) Error() string {
	return err.reason + ". Start the recorder with `deriba start`"
}

// requestWithBody encodes requestDocument as the JSON body of the request. If requestDocument is nil, the
// request has no body.
func (client *daemonClient) requestWithBody(method string, path string, requestDocument any, answer any) error {
	_, err := os.Stat(client.socketPath)
	if err != nil {
		return notRunningError{fmt.Sprintf("the recorder is not running (its socket %s does not exist)", client.socketPath)}
	}
	var requestBody io.Reader
	if requestDocument != nil {
		encodedBody, err := json.Marshal(requestDocument)
		if err != nil {
			return fmt.Errorf("Deriba cannot encode the request %s %s as JSON: %w", method, path, err)
		}
		requestBody = bytes.NewReader(encodedBody)
	}
	httpRequest, err := http.NewRequest(method, "http://deribad"+path, requestBody)
	if err != nil {
		return fmt.Errorf("Deriba cannot create the request %s %s: %w", method, path, err)
	}
	if requestDocument != nil {
		httpRequest.Header.Set("Content-Type", "application/json")
	}
	response, err := client.httpClient.Do(httpRequest)
	if errors.Is(err, syscall.ECONNREFUSED) {
		// The socket file remains if the daemon ends abnormally, for example after a power failure. The next daemon
		// removes the file when it starts.
		return notRunningError{fmt.Sprintf("the recorder ended unexpectedly, for example after a power failure (its socket %s still exists)", client.socketPath)}
	}
	if err != nil {
		return fmt.Errorf("Deriba could not reach the recorder through its socket %s: %w", client.socketPath, err)
	}
	defer response.Body.Close()
	return readAnswer(response, answer)
}

// readAnswer decodes the JSON body of a response into answer. If the daemon was started before an update of
// Deriba, it may not support the endpoint. The error then advises the user to restart it.
func readAnswer(response *http.Response, answer any) error {
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("Deriba received only a part of the response of the recorder (%s): %w", response.Status, err)
	}
	if !json.Valid(body) {
		return fmt.Errorf("the recorder responded with %s, but the response is not a JSON document: %.200s", response.Status, body)
	}
	if response.StatusCode >= 300 {
		refusal := newDaemonRefusal(response.Status, body)
		if strings.HasPrefix(refusal.errorMessage, "unknown endpoint") {
			return fmt.Errorf("the running recorder is older than this version of Deriba and does not support the request %s %s. "+
				"Restart the recorder with `deriba stop` and `deriba start`", response.Request.Method, response.Request.URL.Path)
		}
		return refusal
	}
	err = json.Unmarshal(body, answer)
	if err != nil {
		return fmt.Errorf("the recorder responded with %s, but Deriba cannot read the JSON document (%w): %.200s", response.Status, err, body)
	}
	return nil
}

func newDaemonRefusal(httpStatus string, body []byte) *daemonRefusal {
	var answer errorAnswer
	// If the response does not contain a readable reason, errorMessage remains empty.
	_ = json.Unmarshal(body, &answer)
	return &daemonRefusal{
		httpStatus:   httpStatus,
		errorMessage: answer.ErrorMessage,
	}
}

// daemonStatus is the response to GET /v1/status.
type daemonStatus struct {
	DaemonVersion string `json:"daemon_version"`
	// WorkerVersion is the version of the Deriba program that the daemon runs as its worker, which is the
	// program that started the daemon.
	WorkerVersion string `json:"worker_version"`
	// WorkerProblem is the reason why the daemon is not measuring, or nil.
	WorkerProblem        *string `json:"worker_problem"`
	DaemonProcessID      int     `json:"daemon_process_id"`
	StartedAtUnixSeconds int64   `json:"started_at_unix_seconds"`
	ConfigurationPath    string  `json:"configuration_path"`
	MetricsAddress       *string `json:"metrics_address"` // nil unless deriba start received --metrics-address
	// IsServingMetrics is false if the computer does not have the metrics address or if another program uses the
	// port.
	IsServingMetrics    bool `json:"is_serving_metrics"`
	MeasuredTargetCount int  `json:"measured_target_count"`
	// MeasuredUntilUnixSeconds is the end of the latest minute. It is nil until the daemon has completed its
	// first minute. The same applies to Network and Link.
	MeasuredUntilUnixSeconds *int64               `json:"measured_until_unix_seconds"`
	Targets                  []daemonTargetStatus `json:"targets"`
	LastWake                 *daemonWake          `json:"last_wake"` // nil if the computer has not slept while the daemon was running
	Network                  *daemonNetwork       `json:"network"`
	Link                     *daemonLink          `json:"link"`
}

// daemonLink describes the connection between the computer and its router during the latest minute.
type daemonLink link.SampleDocument

// daemonNetwork describes the route of the computer to the internet.
type daemonNetwork struct {
	// Description is, for example, "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1".
	Description string `json:"description"`
	// SinceUnixSeconds is the time of the latest change of the route.
	SinceUnixSeconds int64 `json:"since_unix_seconds"`
}

type daemonTargetStatus struct {
	TargetIdentifier string  `json:"target_identifier"`
	ProbeType        string  `json:"probe_type"`
	IntervalSeconds  float64 `json:"interval_seconds"`
	// RouteIntervalSeconds is nil if the route to the target is not measured.
	RouteIntervalSeconds *float64            `json:"route_interval_seconds"`
	LastMinute           *daemonMinute       `json:"last_minute"` // nil until the first minute of the target is complete
	ActiveAlerts         []daemonActiveAlert `json:"active_alerts"`
}

type daemonMinute struct {
	record.StatisticsDocument
	Message *string `json:"message"`
}

type daemonActiveAlert struct {
	AlertName           string `json:"alert_name"`
	RaisedAtUnixSeconds int64  `json:"raised_at_unix_seconds"`
}

// daemonWake describes the latest sleep of the computer while the daemon was running.
type daemonWake struct {
	WokeAtUnixSeconds int64 `json:"woke_at_unix_seconds"`
	SleptSeconds      int64 `json:"slept_seconds"`
}

// reloadAnswer is the response to POST /v1/reload.
type reloadAnswer struct {
	ConfigurationPath   string   `json:"configuration_path"`
	MeasuredTargetCount int      `json:"measured_target_count"`
	ProbeCount          int      `json:"probe_count"`
	Warnings            []string `json:"warnings"`
	// The reload added and removed these targets.
	AddedTargetIdentifiers   []string `json:"added_target_identifiers"`
	RemovedTargetIdentifiers []string `json:"removed_target_identifiers"`
}

type stopAnswer struct {
	DaemonProcessID int `json:"daemon_process_id"`
}

// errorAnswer is the body of a refusal.
type errorAnswer struct {
	ErrorMessage string `json:"error_message"`
}

// testAlertsRequest is the body of POST /v1/alerts/test. If AlertName is empty, the daemon sends test
// messages for all alerts.
type testAlertsRequest struct {
	AlertName string `json:"alert_name,omitempty"`
}

type testAlertsAnswer struct {
	Deliveries []testDelivery `json:"deliveries"`
}

// testDelivery is the result of a test message to one recipient.
type testDelivery struct {
	AlertName            string  `json:"alert_name"`
	TargetIdentifier     string  `json:"target_identifier"`
	Recipient            string  `json:"recipient"`
	RecipientKind        string  `json:"recipient_kind"`
	Succeeded            bool    `json:"succeeded"`
	ErrorMessage         *string `json:"error_message"` // nil if the delivery succeeded
	DurationMilliseconds int64   `json:"duration_milliseconds"`
}
