package history

// This file contains the values of the rows that describe a target or a router.

import (
	"math"
	"net/netip"
	"slices"
	"time"

	"deriba/internal/record"
	"deriba/internal/sampler"
)

// statisticsRowBytes includes the start time and the checksum.
const statisticsRowBytes = 148

// Row contains the results of a target or a router. For a gap, the number of pings is 0, and the packet loss
// and the round-trip times are NaN.
type Row struct {
	StartedAt time.Time
	// Address is the last address that was pinged, or empty if it is unknown.
	Address string
	// Statistics.Message is always empty, because the file does not contain it.
	record.Statistics
}

func (row Row) hasPings() bool {
	return row.Sent+row.NotSent > 0
}

func (row Row) answers() int {
	return row.Sent - row.Lost
}

// storedReasons defines the number of each reason in the file. Its order must not change. Unknown reasons are
// stored as ReasonFailed.
var storedReasons = []sampler.Reason{
	"",
	sampler.ReasonNoAnswer,
	sampler.ReasonRefused,
	sampler.ReasonWrongAnswer,
	sampler.ReasonNoAddress,
	sampler.ReasonNoRoute,
	sampler.ReasonSendFailed,
	sampler.ReasonFailed,
	sampler.ReasonBlocked,
}

func encodeReason(reason sampler.Reason) byte {
	index := slices.Index(storedReasons, reason)
	if index < 0 {
		index = slices.Index(storedReasons, sampler.ReasonFailed)
	}
	return byte(index)
}

func decodeReason(index byte) sampler.Reason {
	if int(index) >= len(storedReasons) {
		return sampler.ReasonFailed
	}
	return storedReasons[index]
}

// encodeAddress returns zeros for an unknown address.
func encodeAddress(address string) []byte {
	// ParseAddr returns the zero value for an invalid address.
	parsed, _ := netip.ParseAddr(address)
	encoded := parsed.As16()
	return encoded[:]
}

func decodeAddress(encoded []byte) string {
	address := netip.AddrFrom16([16]byte(encoded)).Unmap()
	if address.IsUnspecified() {
		return ""
	}
	return address.String()
}

func encodeStatistics(row Row) []byte {
	values := encodeAddress(row.Address)
	values = appendCount(values, row.Sent)
	values = appendCount(values, row.Lost)
	values = appendCount(values, row.NotSent)
	values = appendNumber(values, row.MeasuredSeconds)
	values = appendNumber(values, row.LossPercent)
	values = appendNumber(values, row.MedianMilliseconds)
	values = appendNumber(values, row.JitterMilliseconds)
	values = appendNumber(values, row.FastestMilliseconds)
	values = appendNumber(values, row.SlowestMilliseconds)
	for index := range record.DistributionLength {
		value := math.NaN()
		if index < len(row.DistributionMilliseconds) {
			value = row.DistributionMilliseconds[index]
		}
		values = appendNumber(values, value)
	}
	return append(values, encodeReason(row.Reason), 0, 0, 0)
}

func decodeStatistics(stored storedRow) Row {
	row := Row{StartedAt: stored.startedAt}
	if stored.values == nil {
		row.Statistics = record.NewStatistics(nil)
		return row
	}
	reader := valueReader{remaining: stored.values}
	row.Address = decodeAddress(reader.bytes(16))
	row.Sent = reader.count()
	row.Lost = reader.count()
	row.NotSent = reader.count()
	row.MeasuredSeconds = reader.number()
	row.LossPercent = reader.number()
	row.MedianMilliseconds = reader.number()
	row.JitterMilliseconds = reader.number()
	row.FastestMilliseconds = reader.number()
	row.SlowestMilliseconds = reader.number()
	distribution := make([]float64, record.DistributionLength)
	for index := range distribution {
		distribution[index] = reader.number()
	}
	if row.answers() > 0 {
		row.DistributionMilliseconds = distribution
	}
	row.Reason = decodeReason(reader.bytes(1)[0])
	return row
}

func combineStatistics(stored []storedRow) []byte {
	rows := make([]Row, 0, len(stored))
	for _, storedRow := range stored {
		rows = append(rows, decodeStatistics(storedRow))
	}
	return encodeStatistics(Combine(rows...))
}

// Combine merges rows into one longer row. It requires at least one row.
func Combine(all ...Row) Row {
	rows := make([]Row, 0, len(all))
	for _, row := range all {
		if row.hasPings() {
			rows = append(rows, row)
		}
	}
	var combined Row
	switch len(rows) {
	case 0:
		// Keep the reason if the computer blocked the pings.
		blocked := slices.IndexFunc(all, func(row Row) bool { return row.Reason != "" })
		combined = all[max(blocked, 0)]
	case 1:
		// The stored median is more precise than one that is calculated from the distribution.
		combined = rows[0]
	default:
		combined = combinePings(rows)
	}
	combined.StartedAt = all[0].StartedAt
	return combined
}

func combinePings(rows []Row) Row {
	combined := Row{Statistics: combineAnswers(rows)}
	lostSeconds := 0.0
	failuresByReason := map[sampler.Reason]int{}
	for _, row := range rows {
		combined.Sent += row.Sent
		combined.Lost += row.Lost
		combined.NotSent += row.NotSent
		combined.MeasuredSeconds += row.MeasuredSeconds
		lostSeconds += row.MeasuredSeconds * row.LossPercent / 100
		if row.Address != "" {
			combined.Address = row.Address
		}
		failuresByReason[row.Reason] += row.Lost + row.NotSent
	}
	combined.LossPercent = 100 * lostSeconds / combined.MeasuredSeconds
	combined.Reason = record.MostFrequent(failuresByReason)
	return combined
}

// combineAnswers returns the round-trip times and the jitter of all rows. It does not set the other fields.
func combineAnswers(rows []Row) record.Statistics {
	combined := record.NewStatistics(nil)
	values := sortedValues(rows)
	if len(values) == 0 {
		return combined
	}
	combined.FastestMilliseconds = math.Inf(1)
	combined.SlowestMilliseconds = math.Inf(-1)
	sumOfDifferences := 0.0
	differences := 0
	for _, row := range rows {
		if row.answers() > 0 {
			combined.FastestMilliseconds = min(combined.FastestMilliseconds, row.FastestMilliseconds)
			combined.SlowestMilliseconds = max(combined.SlowestMilliseconds, row.SlowestMilliseconds)
		}
		// Weight the jitter with the approximate number of differences between consecutive round-trip times. The
		// exact number is unknown for hours, because the differences are calculated separately for each minute. An
		// hour with at most one response per minute does not have a jitter.
		if !math.IsNaN(row.JitterMilliseconds) {
			sumOfDifferences += row.JitterMilliseconds * float64(row.answers()-1)
			differences += row.answers() - 1
		}
	}
	// This is 0/0, and therefore NaN, if no row has a jitter.
	combined.JitterMilliseconds = sumOfDifferences / float64(differences)
	// Each value of the distribution is the center of one twentieth of the responses, which is an odd multiple
	// of a fortieth.
	fortieths := fortiethsOf(values)
	combined.MedianMilliseconds = fortieths[record.DistributionLength]
	combined.DistributionMilliseconds = make([]float64, record.DistributionLength)
	for index := range combined.DistributionMilliseconds {
		combined.DistributionMilliseconds[index] = fortieths[2*index+1]
	}
	return combined
}

// weightedValue is a value from the distribution of a row. It represents a twentieth of the responses of the
// row.
type weightedValue struct {
	milliseconds float64
	answers      int
}

// sortedValues returns the distribution values of all rows in ascending order. It uses a merge sort, because
// the values of each row are already sorted.
func sortedValues(rows []Row) []weightedValue {
	if len(rows) > 1 {
		middle := len(rows) / 2
		return mergeValues(sortedValues(rows[:middle]), sortedValues(rows[middle:]))
	}
	values := make([]weightedValue, 0, record.DistributionLength)
	for _, row := range rows {
		for _, milliseconds := range row.DistributionMilliseconds {
			values = append(values, weightedValue{milliseconds: milliseconds, answers: row.answers()})
		}
	}
	return values
}

func mergeValues(first []weightedValue, second []weightedValue) []weightedValue {
	merged := make([]weightedValue, 0, len(first)+len(second))
	for len(first) > 0 && len(second) > 0 {
		if first[0].milliseconds <= second[0].milliseconds {
			merged = append(merged, first[0])
			first = first[1:]
		} else {
			merged = append(merged, second[0])
			second = second[1:]
		}
	}
	merged = append(merged, first...)
	return append(merged, second...)
}

// fortiethsOf returns the 40 round-trip times at multiples of a fortieth of all responses, starting with the
// lowest one. values must be in ascending order.
func fortiethsOf(values []weightedValue) []float64 {
	allAnswers := 0
	for _, value := range values {
		allAnswers += value.answers
	}
	const count = 2 * record.DistributionLength
	fortieths := make([]float64, 0, count)
	answers := 0
	for _, value := range values {
		answers += value.answers
		for len(fortieths)*allAnswers < count*answers {
			fortieths = append(fortieths, value.milliseconds)
		}
	}
	return fortieths
}
