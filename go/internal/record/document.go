package record

import (
	"deriba/internal/jsonvalue"
	"deriba/internal/sampler"
)

// StatisticsDocument is the JSON form of Statistics (see wiki/json.md, "The statistics of pings"). Unknown
// numbers are nil. Documents for charts also contain the distribution.
type StatisticsDocument struct {
	Sent                int             `json:"sent"`
	Lost                int             `json:"lost"`
	NotSent             int             `json:"not_sent"`
	MeasuredSeconds     float64         `json:"measured_seconds"`
	LossPercent         *float64        `json:"loss_percent"`
	Reason              *sampler.Reason `json:"reason"`
	MedianMilliseconds  *float64        `json:"median_milliseconds"`
	JitterMilliseconds  *float64        `json:"jitter_milliseconds"`
	FastestMilliseconds *float64        `json:"fastest_milliseconds"`
	SlowestMilliseconds *float64        `json:"slowest_milliseconds"`
}

// Document returns the JSON form without the distribution.
func (statistics Statistics) Document() StatisticsDocument {
	document := StatisticsDocument{
		Sent:                statistics.Sent,
		Lost:                statistics.Lost,
		NotSent:             statistics.NotSent,
		MeasuredSeconds:     jsonvalue.Rounded(statistics.MeasuredSeconds),
		LossPercent:         jsonvalue.RoundedOrNull(statistics.LossPercent),
		MedianMilliseconds:  jsonvalue.RoundedOrNull(statistics.MedianMilliseconds),
		JitterMilliseconds:  jsonvalue.RoundedOrNull(statistics.JitterMilliseconds),
		FastestMilliseconds: jsonvalue.RoundedOrNull(statistics.FastestMilliseconds),
		SlowestMilliseconds: jsonvalue.RoundedOrNull(statistics.SlowestMilliseconds),
	}
	if statistics.Reason != "" {
		document.Reason = &statistics.Reason
	}
	return document
}

// DistributionDocument returns the JSON form of the distribution. The list is empty instead of nil if no ping
// was answered.
func (statistics Statistics) DistributionDocument() []float64 {
	document := []float64{}
	for _, value := range statistics.DistributionMilliseconds {
		document = append(document, jsonvalue.Rounded(value))
	}
	return document
}
