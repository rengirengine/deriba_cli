package history

// This file contains the values of the rows that describe the link.

import (
	"encoding/binary"
	"math"
	"slices"
	"time"

	"deriba/internal/link"
)

// linkRowBytes includes the start time and the checksum.
const linkRowBytes = 42

// linkNumbers is the number of values in a LinkRow.
const linkNumbers = 6

// LinkRow describes the connection between the computer and the router. Unknown values are NaN. In gaps, all
// values are NaN.
type LinkRow struct {
	StartedAt                     time.Time
	ReceivedBitsPerSecond         float64
	SentBitsPerSecond             float64
	SignalDBm                     float64
	NoiseDBm                      float64
	TransmitRateMegabitsPerSecond float64
	// TunnelShare is the fraction of the time, from 0 to 1, in which a tunnel such as a VPN existed.
	TunnelShare float64
	// knownMinutes contains the number of minutes with a known value, in the order of numbers. The counts can
	// differ, because some drivers report the signal without the noise.
	knownMinutes [linkNumbers]int
}

// KnownMinutes returns the number of minutes in which the link was read successfully. Successful readings
// always include the tunnel share, so this is the highest count.
func (row *LinkRow) KnownMinutes() int {
	return slices.Max(row.knownMinutes[:])
}

// numbers returns pointers to the values in the order of the file. Changing the order changes the file
// format.
func (row *LinkRow) numbers() []*float64 {
	return []*float64{
		&row.ReceivedBitsPerSecond,
		&row.SentBitsPerSecond,
		&row.SignalDBm,
		&row.NoiseDBm,
		&row.TransmitRateMegabitsPerSecond,
		&row.TunnelShare,
	}
}

func newLinkRow(startedAt time.Time, sample link.Sample) LinkRow {
	row := LinkRow{
		StartedAt:                     startedAt,
		ReceivedBitsPerSecond:         sample.Throughput.ReceivedBitsPerSecond,
		SentBitsPerSecond:             sample.Throughput.SentBitsPerSecond,
		SignalDBm:                     math.NaN(),
		NoiseDBm:                      math.NaN(),
		TransmitRateMegabitsPerSecond: math.NaN(),
		TunnelShare:                   math.NaN(),
	}
	if sample.WiFi != nil {
		row.SignalDBm = sample.WiFi.SignalDBm
		row.NoiseDBm = sample.WiFi.NoiseDBm
		row.TransmitRateMegabitsPerSecond = sample.WiFi.TransmitRateMegabitsPerSecond
	}
	switch {
	case len(sample.TunnelInterfaceNames) > 0:
		row.TunnelShare = 1
	case sample.InterfaceName != "":
		row.TunnelShare = 0
	}
	for index, number := range row.numbers() {
		if !math.IsNaN(*number) {
			row.knownMinutes[index] = 1
		}
	}
	return row
}

// encodeLink returns the values and their counts of known minutes. Each count must fit into one byte, because
// linkRowBytes is fixed. Stored rows cover up to 60 minutes.
func encodeLink(row LinkRow) []byte {
	var values []byte
	for _, number := range row.numbers() {
		values = appendNumber(values, *number)
	}
	for _, minutes := range row.knownMinutes {
		values = binary.AppendUvarint(values, uint64(minutes))
	}
	return values
}

func decodeLink(stored storedRow) LinkRow {
	row := LinkRow{StartedAt: stored.startedAt}
	if stored.values == nil {
		for _, number := range row.numbers() {
			*number = math.NaN()
		}
		return row
	}
	reader := valueReader{remaining: stored.values}
	for _, number := range row.numbers() {
		*number = reader.number()
	}
	for index := range row.knownMinutes {
		row.knownMinutes[index] = reader.minutes()
	}
	return row
}

func combineLinks(stored []storedRow) []byte {
	var rows []LinkRow
	for _, storedRow := range stored {
		rows = append(rows, decodeLink(storedRow))
	}
	return encodeLink(CombineLinkRows(rows))
}

// CombineLinkRows returns the average of each value, weighted with its known minutes. StartedAt is not set.
func CombineLinkRows(rows []LinkRow) LinkRow {
	var combined LinkRow
	var sums [linkNumbers]float64
	for _, row := range rows {
		for index, number := range row.numbers() {
			if !math.IsNaN(*number) {
				sums[index] += *number * float64(row.knownMinutes[index])
				combined.knownMinutes[index] += row.knownMinutes[index]
			}
		}
	}
	for index, number := range combined.numbers() {
		// This is 0/0, and therefore NaN, if the value was never known.
		*number = sums[index] / float64(combined.knownMinutes[index])
	}
	return combined
}
