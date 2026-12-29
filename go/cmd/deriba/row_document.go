package main

import (
	"time"

	"deriba/internal/history"
	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// rowDocument is a row of a chart in the JSON output of `deriba export` and `deriba live`.
type rowDocument struct {
	EndUnixSeconds float64 `json:"end_unix_seconds"`
	EndTimeISO8601 string  `json:"end_time_iso8601"`
	Address        *string `json:"address"` // nil if the address is unknown
	record.StatisticsDocument
	DistributionMilliseconds []float64 `json:"distribution_milliseconds"`
}

func newRowDocument(row history.Row, rowLength time.Duration) rowDocument {
	endedAt := row.StartedAt.Add(rowLength)
	document := rowDocument{
		EndUnixSeconds:           pinglog.UnixSeconds(endedAt),
		EndTimeISO8601:           endedAt.Local().Format(time.RFC3339),
		StatisticsDocument:       row.Document(),
		DistributionMilliseconds: row.DistributionDocument(),
	}
	if row.Address != "" {
		document.Address = &row.Address
	}
	return document
}
