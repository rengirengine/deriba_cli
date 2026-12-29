package main

// This file contains the JSON documents of `deriba config check`, `deriba config explain` and `deriba config
// paths`. Their top-level fields are declared in the alphabetical order of their JSON names.

import (
	"errors"

	"deriba/internal/config"
)

// configCheckDocument is the JSON document of `deriba config check --json`. The numbers and the data
// directory are null if the configuration contains errors.
type configCheckDocument struct {
	AlertCount          *int               `json:"alert_count"`
	ConfigurationPath   string             `json:"configuration_path"`
	DataDirectory       *string            `json:"data_directory"`
	Errors              []configDiagnostic `json:"errors"`
	IsValid             bool               `json:"is_valid"`
	MeasuredTargetCount *int               `json:"measured_target_count"`
	// ProbeCount is the number of probes that measure at least one target.
	ProbeCount *int               `json:"probe_count"`
	Warnings   []configDiagnostic `json:"warnings"`
}

type configDiagnostic struct {
	// Position is null if the problem does not belong to a line, for example an error of a probe without a
	// section.
	Position *config.Position `json:"position"`
	Message  string           `json:"message"`
}

// printConfigCheckDocument prints the document of a configuration or of its errors. If the file cannot be
// read, it prints only an error message.
func printConfigCheckDocument(invocation *invocation, configurationPath string, configuration *config.Configuration, loadError error) int {
	document := configCheckDocument{
		ConfigurationPath: configurationPath,
		Errors:            []configDiagnostic{},
		IsValid:           loadError == nil,
		Warnings:          []configDiagnostic{},
	}
	var configurationError *config.Error
	switch {
	case errors.As(loadError, &configurationError):
		document.Errors = configDiagnostics(configurationError.Errors)
		document.Warnings = configDiagnostics(configurationError.Warnings)
	case loadError != nil:
		return printConfigurationError(invocation, loadError)
	default:
		alertCount := len(configuration.Alerts.Definitions)
		measuredTargetCount := len(configuration.MeasuredTargets())
		probeCount := countProbesInUse(configuration)
		document.AlertCount = &alertCount
		document.DataDirectory = &configuration.General.DataDirectory
		document.MeasuredTargetCount = &measuredTargetCount
		document.ProbeCount = &probeCount
		document.Warnings = configDiagnostics(configuration.Warnings)
	}
	printStatus := printJSON(invocation, document)
	if printStatus == exitSuccess && !document.IsValid {
		return exitFailure
	}
	return printStatus
}

func configDiagnostics(diagnostics []config.Diagnostic) []configDiagnostic {
	documents := []configDiagnostic{}
	for _, diagnostic := range diagnostics {
		document := configDiagnostic{Message: diagnostic.Message}
		if diagnostic.Position.File != "" {
			document.Position = &diagnostic.Position
		}
		documents = append(documents, document)
	}
	return documents
}

// configExplainDocument is the JSON document of `deriba config explain --json`.
type configExplainDocument struct {
	Targets []config.Explanation `json:"targets"`
}

// printConfigExplainDocument prints the document of the targets that the queries name, or of all measured
// targets without a query. If a query does not match a target, it prints only an error message.
func printConfigExplainDocument(invocation *invocation, configuration *config.Configuration, targetQueries []string) int {
	targets := configuration.MeasuredTargets()
	if len(targetQueries) > 0 {
		targets = nil
	}
	for _, targetQuery := range targetQueries {
		target, err := configuration.FindTarget(targetQuery)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		targets = append(targets, target)
	}
	document := configExplainDocument{Targets: []config.Explanation{}}
	for _, target := range targets {
		document.Targets = append(document.Targets, configuration.Explanation(target))
	}
	return printJSON(invocation, document)
}

type pathKind string

const (
	pathConfigurationFile pathKind = "configuration_file"
	pathDataDirectory     pathKind = "data_directory"
	pathStateDirectory    pathKind = "state_directory"
	pathDaemonSocket      pathKind = "daemon_socket"
	pathDaemonLog         pathKind = "daemon_log"
	pathEventLog          pathKind = "event_log"
	pathDaemonProgram     pathKind = "daemon_program"
	pathNotifierApp       pathKind = "notifier_app"
	pathWiFiProgram       pathKind = "wifi_program"
)

// configPathsDocument is the JSON document of `deriba config paths --json`.
type configPathsDocument struct {
	Paths []configPath `json:"paths"`
	// Problem explains why the daemon cannot start with these paths. Otherwise, it is empty.
	Problem string `json:"problem"`
}

type configPath struct {
	Kind          pathKind `json:"kind"`
	Path          string   `json:"path"`
	Exists        bool     `json:"exists"`
	ChosenBecause string   `json:"chosen_because"`
}

func newConfigPathsDocument(pathsRows []configPathsRow, problem string) configPathsDocument {
	document := configPathsDocument{
		Paths:   []configPath{},
		Problem: problem,
	}
	for _, pathsRow := range pathsRows {
		path := configPath{
			Kind:          pathsRow.kind,
			Path:          pathsRow.location.Path,
			Exists:        pathExists(pathsRow.location.Path),
			ChosenBecause: pathsRow.chosenBecause(),
		}
		document.Paths = append(document.Paths, path)
	}
	return document
}
