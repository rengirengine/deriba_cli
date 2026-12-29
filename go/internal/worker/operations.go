package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"time"

	"deriba/internal/alertpattern"
	"deriba/internal/config"
	"deriba/internal/jsonvalue"
	"deriba/internal/monitor"
	"deriba/internal/pinglog"
)

// operation is an operation of the protocol. Requests refer to it by name.
type operation struct {
	name string
	run  func(ctx context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError)
}

// allOperations returns the operations in the order in which the error message for an unknown operation lists
// them.
func allOperations() []operation {
	return []operation{
		{name: "worker.describe", run: describe},
		{name: "configuration.load", run: loadConfiguration},
		{name: "sampling.next", run: nextRecords},
		{name: "sampling.stop", run: stopSampling},
		{name: "alerts.evaluate", run: evaluateAlerts},
		{name: "problem.place", run: describePlace},
	}
}

func findOperation(name string) (operation, bool) {
	for _, candidate := range allOperations() {
		if candidate.name == name {
			return candidate, true
		}
	}
	return operation{}, false
}

func operationNames() []string {
	operations := allOperations()
	names := make([]string, 0, len(operations))
	for _, listed := range operations {
		names = append(names, listed.name)
	}
	return names
}

// describe returns the version and the platform of the worker. The daemon includes them in its daemon_started
// event.
func describe(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var noArguments struct{}
	failure := decodeArguments(rawArguments, &noArguments)
	if failure != nil {
		return nil, failure
	}
	description := WorkerDescription{
		WorkerVersion:   server.version,
		OperatingSystem: runtime.GOOS,
		Architecture:    runtime.GOARCH,
	}
	return description, nil
}

type loadConfigurationArguments struct {
	ConfigurationPath    string `json:"configuration_path"`
	DefaultDataDirectory string `json:"default_data_directory"`
	// Files contains the files of an earlier result of configuration.load, by path. If it is set, the worker
	// does not read the disk. The daemon can therefore restore its configuration in a new worker even if the
	// files were changed since then.
	Files map[string][]byte `json:"files,omitempty"`
}

// loadConfiguration loads and validates a configuration file and starts to measure its targets.
func loadConfiguration(ctx context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments loadConfigurationArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	if arguments.ConfigurationPath == "" {
		return nil, newOperationError(KindInvalidArguments, "configuration_path is required")
	}
	readFiles := map[string][]byte{}
	readFile := func(path string) ([]byte, error) {
		content, err := readConfigurationFile(path, arguments.Files)
		if err == nil {
			readFiles[path] = content
		}
		return content, err
	}
	options := config.LoadOptions{DefaultDataDirectory: arguments.DefaultDataDirectory, ReadFile: readFile}
	configuration, err := config.Load(arguments.ConfigurationPath, options)
	if err != nil {
		return nil, newOperationError(KindConfigurationInvalid, "%v", err)
	}
	failure = server.apply(ctx, configuration)
	if failure != nil {
		return nil, failure
	}
	return newLoadedConfiguration(arguments.ConfigurationPath, configuration, readFiles), nil
}

// readConfigurationFile reads a file from the disk if files is nil.
func readConfigurationFile(path string, files map[string][]byte) ([]byte, error) {
	if files == nil {
		return os.ReadFile(path)
	}
	content, exists := files[path]
	if !exists {
		return nil, fmt.Errorf("%s is not a file of the previous configuration: %w", path, fs.ErrNotExist)
	}
	return content, nil
}

// newLoadedConfiguration builds the result of configuration.load. files contains the contents of the
// configuration files by path.
func newLoadedConfiguration(configurationPath string, configuration *config.Configuration, files map[string][]byte) LoadedConfiguration {
	loaded := LoadedConfiguration{
		ConfigurationPath: configurationPath,
		Files:             files,
		Warnings:          []string{},
		Targets:           []LoadedTarget{},
		Alerts:            []LoadedAlert{},
		Mail: LoadedMailSettings{
			Sender:          configuration.Alerts.Sender,
			SendmailProgram: configuration.General.SendmailProgram,
		},
	}
	for _, warning := range configuration.Warnings {
		loaded.Warnings = append(loaded.Warnings, warning.String())
	}
	documents := monitor.NewPlan(configuration).Targets
	for index, target := range configuration.MeasuredTargets() {
		loaded.Targets = append(loaded.Targets, newLoadedTarget(target, documents[index]))
	}
	for _, alertName := range configuration.Alerts.Order {
		definition := configuration.Alerts.Definitions[alertName]
		loaded.Alerts = append(loaded.Alerts, newLoadedAlert(alertName, definition))
	}
	return loaded
}

func newLoadedTarget(target *config.TargetSection, document pinglog.TargetDocument) LoadedTarget {
	return LoadedTarget{
		TargetDocument:       document,
		ProbeName:            target.ProbeName,
		AlertNames:           append([]string{}, target.AlertNames...),
		AdditionalRecipients: newLoadedRecipients(target.AdditionalRecipients),
	}
}

func newLoadedAlert(alertName string, definition *config.AlertDefinition) LoadedAlert {
	loaded := LoadedAlert{
		AlertName:            alertName,
		AlertType:            string(definition.Type),
		Pattern:              definition.Pattern.Source,
		PatternExplanation:   definition.Pattern.Explain(),
		HistoryMinutesNeeded: definition.Pattern.HistoryMinutesNeeded(),
		RecipientList:        newLoadedRecipients(definition.RecipientList),
		EdgeTriggered:        definition.EdgeTrigger,
		Comment:              definition.Comment,
	}
	return loaded
}

// newLoadedRecipients returns an empty slice instead of nil, because JSON encodes nil as null.
func newLoadedRecipients(recipients []config.Recipient) []LoadedRecipient {
	loaded := []LoadedRecipient{}
	for _, recipient := range recipients {
		loadedRecipient := LoadedRecipient{
			RecipientKind: string(recipient.Kind),
			EmailAddress:  recipient.EmailAddress,
			ProgramPath:   recipient.ProgramPath,
		}
		loaded = append(loaded, loadedRecipient)
	}
	return loaded
}

// recordPatience is the maximum time that sampling.next waits for a record. An empty response shows the
// daemon that the worker is still running.
const recordPatience = 30 * time.Second

type nextRecordsArguments struct {
	// After is the number of the latest record that the daemon has received. With null, the records start with
	// the current configuration.
	After *int64 `json:"after"`
	// SinceUnixSeconds replaces After if it is set. A new daemon uses it, because it does not have the number of a
	// record. The records then start with the hourly file that was the newest one at this time, or with the oldest
	// file.
	SinceUnixSeconds *int64 `json:"since_unix_seconds"`
}

// nextRecords returns the records after a number, or waits for the next record if there are none.
func nextRecords(ctx context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments nextRecordsArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	present, failure := server.presentMeasurement()
	if failure != nil {
		return nil, failure
	}
	after := arguments.After
	if arguments.SinceUnixSeconds != nil {
		since := time.Unix(*arguments.SinceUnixSeconds, 0)
		number, err := numberBeforeFile(present.configuration.General.DataDirectory, since)
		if err != nil {
			return nil, newOperationError(KindDataDirectoryFailed, "%v", err)
		}
		after = &number
	}
	patience, cancel := context.WithTimeout(ctx, recordPatience)
	defer cancel()
	answer, err := present.monitor.Next(patience, after)
	if err != nil {
		return nil, newOperationError(KindDataDirectoryFailed, "%v", err)
	}
	next := NextRecords{Records: []json.RawMessage{}, RecordsAreMissing: answer.RecordsAreMissing}
	for _, record := range answer.Records {
		next.Records = append(next.Records, record.Text)
	}
	problem := present.monitor.Problem()
	if problem != "" {
		next.Problem = &problem
	}
	return next, nil
}

// numberBeforeFile returns the number of the last record before the hourly file that was the newest one at the
// given time, or before the oldest file if the log begins later.
func numberBeforeFile(dataDirectory string, since time.Time) (int64, error) {
	reader, err := pinglog.NewObservationReader(dataDirectory, since)
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	lines, err := reader.Read()
	if err != nil {
		return 0, err
	}
	for _, line := range lines {
		if line.FileStart != nil {
			return line.FileStart.PreviousRecordNumber, nil
		}
	}
	return 0, nil
}

// stopSampling ends the measurement and writes all results to the disk. The daemon sends this request before
// it exits.
func stopSampling(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var noArguments struct{}
	failure := decodeArguments(rawArguments, &noArguments)
	if failure != nil {
		return nil, failure
	}
	err := server.stopMeasuring()
	if err != nil {
		return nil, newOperationError(KindDataDirectoryFailed, "%v", err)
	}
	return struct{}{}, nil
}

type evaluateAlertsArguments struct {
	Evaluations []alertEvaluationRequest `json:"evaluations"`
}

// alertEvaluationRequest contains the latest minutes of a target in chronological order.
type alertEvaluationRequest struct {
	AlertName string        `json:"alert_name"`
	Minutes   []alertMinute `json:"minutes"`
	// CompleteSinceStart is true if Minutes contains all minutes since the start of the measurement. The pattern
	// element ==S requires this.
	CompleteSinceStart bool `json:"complete_since_start"`
}

// alertMinute uses the names and units of the minute records in the ping log. The daemon sends only minutes
// of which at least half was measured, so the evaluation does not use MeasuredSeconds.
type alertMinute struct {
	StartUnixSeconds   int64    `json:"start_unix_seconds"`
	MeasuredSeconds    float64  `json:"measured_seconds"`
	Sent               int      `json:"sent"`
	Lost               int      `json:"lost"`
	NotSent            int      `json:"not_sent"`
	LossPercent        *float64 `json:"loss_percent"`
	MedianMilliseconds *float64 `json:"median_milliseconds"`
}

// evaluateAlerts checks which alert patterns match the minutes in the request.
func evaluateAlerts(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments evaluateAlertsArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	present, failure := server.presentMeasurement()
	if failure != nil {
		return nil, failure
	}
	alerts := present.configuration.Alerts
	evaluations := AlertEvaluations{Evaluations: []AlertEvaluation{}}
	for _, request := range arguments.Evaluations {
		definition, isConfigured := alerts.Definitions[request.AlertName]
		if !isConfigured {
			return nil, newOperationError(KindInvalidArguments, "the configuration does not define the alert %q. The available alerts are %s",
				request.AlertName, strings.Join(alerts.Order, ", "))
		}
		evaluations.Evaluations = append(evaluations.Evaluations, evaluateAlert(definition.Pattern, request))
	}
	return evaluations, nil
}

func evaluateAlert(pattern *alertpattern.Pattern, request alertEvaluationRequest) AlertEvaluation {
	var minutes []alertpattern.Minute
	for _, measured := range request.Minutes {
		minutes = append(minutes, alertpattern.Minute{
			StartedAt:          time.Unix(measured.StartUnixSeconds, 0),
			Sent:               measured.Sent,
			Lost:               measured.Lost,
			NotSent:            measured.NotSent,
			LossPercent:        jsonvalue.NaNWhenNull(measured.LossPercent),
			MedianMilliseconds: jsonvalue.NaNWhenNull(measured.MedianMilliseconds),
		})
	}
	history := alertpattern.HistoryOfMinutes(pattern.Kind, minutes, request.CompleteSinceStart)
	return AlertEvaluation{
		PatternMatches:                      pattern.Matches(history),
		PatternCouldMatchWithEarlierMinutes: pattern.CouldMatchWithEarlierMinutes(history),
	}
}

// describePlace returns the cause of the current problem for the text of a notification.
func describePlace(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var noArguments struct{}
	failure := decodeArguments(rawArguments, &noArguments)
	if failure != nil {
		return nil, failure
	}
	present, failure := server.presentMeasurement()
	if failure != nil {
		return nil, failure
	}
	if server.DescribePlace == nil {
		return ProblemPlace{}, nil
	}
	place, err := server.DescribePlace(present.configuration)
	if err != nil {
		return nil, newOperationError(KindDataDirectoryFailed, "%v", err)
	}
	return ProblemPlace{Place: jsonvalue.NullWhenZero(place)}, nil
}
