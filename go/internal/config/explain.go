package config

// This file formats the text output of `deriba config explain`.

import (
	"fmt"
	"strings"

	"deriba/internal/textfmt"
)

// Widths in characters. Rows consist of a two-space indent, the key, the value and the origin of the value.
// explanationLineColumns limits the lines that explain alerts.
const (
	explanationKeyColumns   = 16 // wide enough for the longest setting name, follow_redirects
	explanationValueColumns = 28
	explanationLineColumns  = 78
)

type explanationWriter struct {
	text strings.Builder
}

// Explain returns the text of `deriba config explain` for a target.
func (configuration *Configuration) Explain(target *TargetSection) string {
	explanation := configuration.Explanation(target)
	writer := &explanationWriter{}
	writer.writef("Target %s  (%v)\n", explanation.TargetIdentifier, explanation.Position)
	for _, setting := range explanation.Settings {
		writer.writeRow(setting.Name, setting.Value, setting.Origin.textWithPosition)
	}
	if !explanation.IsMeasured {
		writer.writeGroup(explanation.MemberTargetIdentifiers)
		return writer.text.String()
	}
	writer.writeProbe(explanation.Probe)
	writer.writeStorage(explanation.Storage)
	writer.writeAlerts(explanation.Alerts)
	return writer.text.String()
}

func (writer *explanationWriter) writef(format string, arguments ...any) {
	fmt.Fprintf(&writer.text, format, arguments...)
}

func (writer *explanationWriter) writeRow(key string, value string, origin string) {
	if value == "" {
		value = "(none)"
	}
	row := fmt.Sprintf("  %-*s %-*s %s", explanationKeyColumns, key, explanationValueColumns, value, origin)
	writer.text.WriteString(strings.TrimRight(row, " ") + "\n")
}

// writeGroup states why a target is not measured. Multihost targets have members, other groups do not.
func (writer *explanationWriter) writeGroup(memberTargetIdentifiers []string) {
	if len(memberTargetIdentifiers) > 0 {
		writer.writef("\nThis multihost section refers to the targets %s.\n"+
			"Deriba measures these targets in their own sections.\n", strings.Join(memberTargetIdentifiers, ", "))
		return
	}
	writer.writef("\nDeriba does not measure this section, because it does not contain the setting host.\n" +
		"The subsections inherit settings such as probe, interval and alerts.\n")
}

func (writer *explanationWriter) writeProbe(explainedProbe *ExplainedProbe) {
	definition := "without a section in *** Probes ***"
	if explainedProbe.Position != nil {
		definition = "defined at " + explainedProbe.Position.String()
	}
	writer.writef("\nProbe %s (type %s, %s)\n", explainedProbe.ProbeName, explainedProbe.ProbeType, definition)
	for _, setting := range explainedProbe.Settings {
		origin := setting.Origin.textWithPosition
		if setting.Origin.Kind == OriginKindTarget {
			origin += " (see above)"
		}
		writer.writeRow(setting.Name, textfmt.ValueWithUnit(setting.Value, setting.Unit), origin)
	}
}

func (writer *explanationWriter) writeStorage(storage *ExplainedStorage) {
	writer.writef("\nStorage\n")
	writer.writeRow("data file", storage.DataFilePath, "")
	if storage.HopDirectory != nil {
		writer.writeRow("router directory", *storage.HopDirectory, "")
		writer.writeParagraph("The recorder stores the statistics of all responding routers in this directory. " +
			"It deletes the statistics per minute after 30 days and the statistics per hour after 5 years.")
	}
	for _, keptData := range storage.KeptData {
		writer.writeRow("stored data", keptData.Description, "")
	}
}

func (writer *explanationWriter) writeAlerts(alerts []ExplainedAlert) {
	if len(alerts) == 0 {
		return
	}
	writer.writef("\nAlerts\n")
	for _, alert := range alerts {
		writer.writef("  %-*s %s\n", explanationKeyColumns, alert.AlertName, alert.Pattern)
		writer.writeParagraph(alert.PatternExplanation)
	}
}

// writeParagraph writes wrapped text, indented to the column of the values.
func (writer *explanationWriter) writeParagraph(text string) {
	indent := strings.Repeat(" ", 2+explanationKeyColumns+1)
	for _, line := range textfmt.Wrap(text, explanationLineColumns-len(indent)) {
		writer.writef("%s%s\n", indent, line)
	}
}
