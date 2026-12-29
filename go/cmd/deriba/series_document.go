package main

import (
	"time"

	"deriba/internal/timeline"
)

// seriesDocument is the JSON document of `deriba export --format json`. It contains the rows of a target or
// of a hop over a window. Its fields are declared in the alphabetical order of their JSON names.
type seriesDocument struct {
	EndUnixSeconds int64 `json:"end_unix_seconds"`
	// HopAddresses and HopNumber describe the hop of `deriba export --hop`. HopAddresses contains the addresses
	// from which the hop responded at the end of the window. For the target itself, the list is empty and
	// HopNumber is nil.
	HopAddresses []string `json:"hop_addresses"`
	HopNumber    *int     `json:"hop_number"`
	Host         string   `json:"host"`
	// Marks contains the events of the window from the event log of the daemon, such as the periods in which the
	// computer was asleep.
	Marks []timeline.Mark `json:"marks"`
	// MeasuredSinceUnixSeconds is the start of the measurement if the target was first measured in the window,
	// or if its host, probe or settings changed in the window. Otherwise, it is nil.
	MeasuredSinceUnixSeconds *int64        `json:"measured_since_unix_seconds"`
	ResolutionSeconds        int64         `json:"resolution_seconds"`
	Rows                     []rowDocument `json:"rows"`
	StartUnixSeconds         int64         `json:"start_unix_seconds"`
	TargetIdentifier         string        `json:"target_identifier"`
}

func newSeriesDocument(measured measuredSeries) seriesDocument {
	document := seriesDocument{
		EndUnixSeconds:           measured.endedAt().Unix(),
		HopAddresses:             measured.hopAddresses,
		Host:                     measured.target.Host,
		Marks:                    emptyWhenNil(measured.marks),
		MeasuredSinceUnixSeconds: measured.part.dataStart(measured.series.DataStartedAt),
		ResolutionSeconds:        int64(measured.series.RowLength / time.Second),
		StartUnixSeconds:         measured.startedAt().Unix(),
		TargetIdentifier:         measured.target.Identifier,
	}
	if measured.hopNumber > 0 {
		document.HopNumber = &measured.hopNumber
	}
	for _, row := range measured.series.Rows {
		document.Rows = append(document.Rows, newRowDocument(row, measured.series.RowLength))
	}
	return document
}
