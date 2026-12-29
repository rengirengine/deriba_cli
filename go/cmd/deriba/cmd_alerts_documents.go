package main

// This file contains the JSON documents of the subcommands of `deriba alerts`.

import (
	"slices"

	"deriba/internal/alertpattern"
	"deriba/internal/config"
	"deriba/internal/jsonvalue"
)

type alertsListDocument struct {
	Alerts []configuredAlert `json:"alerts"`
}

type configuredAlert struct {
	AlertName string `json:"alert_name"`
	// AlertType is loss or rtt.
	AlertType          alertpattern.Kind `json:"alert_type"`
	Pattern            string            `json:"pattern"`
	PatternExplanation string            `json:"pattern_explanation"`
	Comment            string            `json:"comment"`
	// Recipients excludes the recipients in the alertee setting of the targets.
	Recipients []alertRecipient `json:"recipients"`
	// EdgeTriggered is true if the alert notifies only when its pattern starts and stops matching. Other alerts
	// notify every minute while the pattern matches.
	EdgeTriggered bool `json:"edge_triggered"`
	// TargetIdentifiers contains the measured targets that use the alert.
	TargetIdentifiers []string `json:"target_identifiers"`
}

type alertRecipient struct {
	// Recipient is written as in the configuration.
	Recipient string `json:"recipient"`
	// RecipientKind is desktop_notification, email or program.
	RecipientKind config.RecipientKind `json:"recipient_kind"`
}

func newAlertsListDocument(configuration *config.Configuration) alertsListDocument {
	document := alertsListDocument{Alerts: []configuredAlert{}}
	for _, alertName := range configuration.Alerts.Order {
		definition := configuration.Alerts.Definitions[alertName]
		alert := configuredAlert{
			AlertName:          alertName,
			AlertType:          definition.Type,
			Pattern:            definition.Pattern.Source,
			PatternExplanation: definition.Pattern.Explain(),
			Comment:            definition.Comment,
			Recipients:         []alertRecipient{},
			EdgeTriggered:      definition.EdgeTrigger,
			TargetIdentifiers:  emptyWhenNil(targetsUsingAlert(configuration, alertName)),
		}
		for _, recipient := range definition.RecipientList {
			alert.Recipients = append(alert.Recipients, alertRecipient{Recipient: recipient.String(), RecipientKind: recipient.Kind})
		}
		document.Alerts = append(document.Alerts, alert)
	}
	return document
}

type alertsExplainDocument struct {
	// AlertName is null if the pattern was given on the command line.
	AlertName *string `json:"alert_name"`
	// AlertType is loss or rtt.
	AlertType          alertpattern.Kind `json:"alert_type"`
	Pattern            string            `json:"pattern"`
	PatternExplanation string            `json:"pattern_explanation"`
}

func newAlertsExplainDocument(alertName *string, pattern *alertpattern.Pattern) alertsExplainDocument {
	return alertsExplainDocument{
		AlertName:          alertName,
		AlertType:          pattern.Kind,
		Pattern:            pattern.Source,
		PatternExplanation: pattern.Explain(),
	}
}

type alertsTestDocument struct {
	// AlertType is loss or rtt.
	AlertType          alertpattern.Kind `json:"alert_type"`
	CompleteSinceStart bool              `json:"complete_since_start"`
	// History contains one value per minute, oldest first. The values are losses in percent or medians in
	// milliseconds, depending on AlertType. Unknown values are null.
	History            []*float64 `json:"history"`
	Pattern            string     `json:"pattern"`
	PatternExplanation string     `json:"pattern_explanation"`
	PatternMatches     bool       `json:"pattern_matches"`
}

func newAlertsTestDocument(pattern *alertpattern.Pattern, history alertpattern.History) alertsTestDocument {
	return alertsTestDocument{
		AlertType:          pattern.Kind,
		CompleteSinceStart: history.CompleteSinceStart,
		History:            jsonvalue.NullsWhenNotFinite(history.Values),
		Pattern:            pattern.Source,
		PatternExplanation: pattern.Explain(),
		PatternMatches:     pattern.Matches(history),
	}
}

// printTestDeliveriesDocument returns exitFailure if a delivery failed.
func printTestDeliveriesDocument(invocation *invocation, answer testAlertsAnswer) int {
	printStatus := printJSON(invocation, answer)
	if printStatus != exitSuccess {
		return printStatus
	}
	if slices.ContainsFunc(answer.Deliveries, func(delivery testDelivery) bool { return !delivery.Succeeded }) {
		return exitFailure
	}
	return exitSuccess
}
