package main

// This file compares the IPv4 targets of `deriba report` with the IPv6 targets, because a connection can fail
// for only one version.

import (
	"fmt"

	"deriba/internal/jsonvalue"
	"deriba/internal/nanstats"
	"deriba/internal/textfmt"
)

// ipVersionSummary summarizes the targets that are always measured over the same IP version. The averages
// include only targets with data and are nil if there are none.
type ipVersionSummary struct {
	IPVersion                 int      `json:"ip_version"`
	TargetCount               int      `json:"target_count"`
	TargetsWithData           int      `json:"targets_with_data"`
	MedianMillisecondsAverage *float64 `json:"median_milliseconds_average"`
	LossPercentAverage        *float64 `json:"loss_percent_average"`
}

// summarizeIPVersions omits versions without targets. If there are no such targets at all, it returns an
// empty list instead of nil.
func summarizeIPVersions(lines []reportLine) []ipVersionSummary {
	summaries := []ipVersionSummary{}
	for _, ipVersion := range []int{4, 6} {
		summary := ipVersionSummary{IPVersion: ipVersion}
		var mediansMilliseconds, lossPercents []float64
		for _, line := range lines {
			if line.IPVersion == nil || *line.IPVersion != ipVersion {
				continue
			}
			summary.TargetCount++
			if line.LossPercent == nil {
				continue
			}
			summary.TargetsWithData++
			lossPercents = append(lossPercents, *line.LossPercent)
			if line.MedianMilliseconds != nil {
				mediansMilliseconds = append(mediansMilliseconds, *line.MedianMilliseconds)
			}
		}
		if summary.TargetCount == 0 {
			continue
		}
		summary.MedianMillisecondsAverage = jsonvalue.RoundedOrNull(nanstats.Summarize(mediansMilliseconds).Mean())
		summary.LossPercentAverage = jsonvalue.RoundedOrNull(nanstats.Summarize(lossPercents).Mean())
		summaries = append(summaries, summary)
	}
	return summaries
}

// describeIPVersions returns the footnote with the comparison. It returns an empty string unless both
// versions have a target with data.
func describeIPVersions(lines []reportLine) string {
	summaries := summarizeIPVersions(lines)
	if len(summaries) != 2 || summaries[0].TargetsWithData == 0 || summaries[1].TargetsWithData == 0 {
		return ""
	}
	sentences := ""
	for _, summary := range summaries {
		if sentences != "" {
			sentences += " "
		}
		sentences += fmt.Sprintf("Over IPv%d, %s had an average packet loss of %s", summary.IPVersion,
			textfmt.Count(summary.TargetsWithData, "target"), percentInWords(summary.LossPercentAverage))
		if summary.MedianMillisecondsAverage != nil {
			sentences += fmt.Sprintf(" and an average median of %s ms", textfmt.Milliseconds(*summary.MedianMillisecondsAverage))
		}
		sentences += "."
	}
	return sentences
}
