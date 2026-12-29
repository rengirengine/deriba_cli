package worker

// This file contains the result types of the operations. The protocol does not have a version number, because
// `make install` installs the daemon and the worker together. If you change a type, change its decoder in
// csharp/src/Protocol/ in the same commit.

import (
	"encoding/json"

	"deriba/internal/pinglog"
)

type WorkerDescription struct {
	WorkerVersion   string `json:"worker_version"`
	OperatingSystem string `json:"operating_system"`
	Architecture    string `json:"architecture"`
}

// LoadedConfiguration is the result of configuration.load. The daemon uses it for the status and the alerts.
type LoadedConfiguration struct {
	ConfigurationPath string `json:"configuration_path"`
	// Files contains the configuration file and all included files by path, encoded in base64. The daemon can
	// pass them to a later configuration.load.
	Files    map[string][]byte  `json:"files"`
	Warnings []string           `json:"warnings"`
	Targets  []LoadedTarget     `json:"targets"`
	Alerts   []LoadedAlert      `json:"alerts"`
	Mail     LoadedMailSettings `json:"mail"`
}

type LoadedTarget struct {
	// TargetDocument corresponds to the target in the record `targets`. The daemon compares both, because a
	// record can belong to an earlier configuration.
	pinglog.TargetDocument
	ProbeName  string   `json:"probe_name"`
	AlertNames []string `json:"alert_names"`
	// AdditionalRecipients come from the alertee setting of the target. They receive the alerts of this target
	// in addition to the recipients of each alert.
	AdditionalRecipients []LoadedRecipient `json:"additional_recipients"`
}

// LoadedRecipient is a recipient of alerts. Programs are run with the arguments of SmokePing.
type LoadedRecipient struct {
	// RecipientKind is desktop_notification, email or program.
	RecipientKind string `json:"recipient_kind"`
	// EmailAddress is set only for email.
	EmailAddress string `json:"email_address"`
	// ProgramPath is set only for programs.
	ProgramPath string `json:"program_path"`
}

type LoadedAlert struct {
	AlertName          string `json:"alert_name"`
	AlertType          string `json:"alert_type"`
	Pattern            string `json:"pattern"`
	PatternExplanation string `json:"pattern_explanation"`
	// HistoryMinutesNeeded is the number of minutes that a match of the pattern can cover.
	HistoryMinutesNeeded int `json:"history_minutes_needed"`
	// RecipientList contains the recipients of the `to` setting of the alert.
	RecipientList []LoadedRecipient `json:"recipient_list"`
	EdgeTriggered bool              `json:"edge_triggered"`
	Comment       string            `json:"comment"`
}

// LoadedMailSettings contains the settings for alert emails. The daemon runs SendmailProgram and uses Sender
// in the From header.
type LoadedMailSettings struct {
	Sender          string `json:"sender"`
	SendmailProgram string `json:"sendmail_program"`
}

type NextRecords struct {
	// Records contains the lines of the ping log in chronological order (see wiki/json.md).
	Records []json.RawMessage `json:"records"`
	// RecordsAreMissing is true if the log no longer contains all records after the requested number.
	RecordsAreMissing bool `json:"records_are_missing"`
	// Problem is the reason why the worker currently cannot store its results, or null.
	Problem *string `json:"problem"`
}

type AlertEvaluations struct {
	Evaluations []AlertEvaluation `json:"evaluations"`
}

// AlertEvaluation is the result for one alert. PatternMatches is true if the pattern matches the minutes.
// PatternCouldMatchWithEarlierMinutes is also true if the pattern could match, depending on the values of
// unknown earlier minutes.
type AlertEvaluation struct {
	PatternMatches                      bool `json:"pattern_matches"`
	PatternCouldMatchWithEarlierMinutes bool `json:"pattern_could_match_with_earlier_minutes"`
}

type ProblemPlace struct {
	// Place is a sentence such as "The problem is in your Wi-Fi connection." It is null if the connection works,
	// was not measured or has a problem with an unknown location that a VPN does not explain.
	Place *string `json:"place"`
}
