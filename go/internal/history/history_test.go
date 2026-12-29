package history

import (
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

const quad9 = "Internet.Quad9"

// start is midnight, so that hours and days begin at multiples of their length.
var start = time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC).Truncate(hoursPerDay * hourLength)

func minutes(count int) time.Duration {
	return time.Duration(count) * minuteLength
}

// Special round-trip times that represent lost pings and pings that were not sent.
const (
	lost    = -1
	notSent = -2
)

// statisticsOf returns the statistics that package record calculates for a minute with these round-trip
// times. The pings are evenly distributed over the minute.
func statisticsOf(t *testing.T, roundTripTimesMilliseconds ...float64) record.Statistics {
	t.Helper()
	var pings []sampler.Ping
	for index, milliseconds := range roundTripTimesMilliseconds {
		ping := sampler.Ping{
			TargetIdentifier: quad9,
			SentAt:           start.Add(time.Duration(index) * minuteLength / time.Duration(len(roundTripTimesMilliseconds))),
			Interval:         minuteLength / time.Duration(len(roundTripTimesMilliseconds)),
			Outcome:          sampler.OutcomeAnswered,
			RoundTripTime:    time.Duration(math.Round(milliseconds * float64(time.Millisecond))),
			Address:          "9.9.9.9",
		}
		switch milliseconds {
		case lost:
			ping.Outcome = sampler.OutcomeLost
			ping.Reason = sampler.ReasonNoAnswer
		case notSent:
			ping.Outcome = sampler.OutcomeNotSent
			ping.Reason = sampler.ReasonNoRoute
		}
		pings = append(pings, ping)
	}
	return statisticsOfPings(t, pings)
}

// statisticsOfPings returns the statistics that package record calculates for the minute that begins at
// start.
func statisticsOfPings(t *testing.T, pings []sampler.Ping) record.Statistics {
	t.Helper()
	var builder record.Builder
	// Package record ignores lost pings before the first response, so add an answered ping in the previous
	// minute.
	builder.Start([]string{quad9}, start.Add(-minuteLength))
	builder.Add(sampler.Ping{
		TargetIdentifier: quad9,
		SentAt:           start.Add(-minuteLength),
		Interval:         minuteLength,
		Outcome:          sampler.OutcomeAnswered,
	})
	for _, ping := range pings {
		builder.Add(ping)
	}
	builder.Advance(start.Add(minutes(3)))
	for _, taken := range builder.Take() {
		finished, isMinute := taken.(record.Minute)
		if isMinute && finished.StartedAt.Equal(start) {
			return finished.Targets[0].Statistics
		}
	}
	t.Fatal("package record did not finish the minute")
	return record.Statistics{}
}

func minuteOfTarget(startedAt time.Time, identifier string, statistics record.Statistics) record.Minute {
	target := record.TargetMinute{TargetIdentifier: identifier, Address: "9.9.9.9", Statistics: statistics}
	return record.Minute{StartedAt: startedAt, Targets: []record.TargetMinute{target}}
}

func minuteOfRouter(startedAt time.Time, hopNumber int, addresses []string, statistics record.Statistics) record.Minute {
	router := record.RouterMinute{HopNumber: hopNumber, Addresses: addresses, Statistics: statistics}
	target := record.TargetMinute{TargetIdentifier: quad9, Routers: []record.RouterMinute{router}}
	return record.Minute{StartedAt: startedAt, Targets: []record.TargetMinute{target}}
}

func write(t *testing.T, store *Store, minute record.Minute) {
	t.Helper()
	err := store.WriteMinutes(minute)
	if err != nil {
		t.Fatal(err)
	}
}

// writeAnswers writes the results of quad9 for one minute.
func writeAnswers(t *testing.T, store *Store, startedAt time.Time, roundTripTimesMilliseconds ...float64) {
	t.Helper()
	write(t, store, minuteOfTarget(startedAt, quad9, statisticsOf(t, roundTripTimesMilliseconds...)))
}

func finishHours(t *testing.T, store *Store, until time.Time) {
	t.Helper()
	err := store.FinishHours(until)
	if err != nil {
		t.Fatal(err)
	}
}

// createWithRings creates a file with small rings, so that rows are overwritten early.
func createWithRings(t *testing.T, file file, minuteRows int64, hourRows int64) {
	t.Helper()
	file.header.MinuteRows = minuteRows
	file.header.HourRows = hourRows
	err := file.create(start, safefile.Skip)
	if err != nil {
		t.Fatal(err)
	}
}

// read returns the rows of quad9 as if it were called two minutes after endedAt. Missing minutes are then
// final and appear as gaps.
func read(t *testing.T, store *Store, startedAt time.Time, endedAt time.Time, rowLength time.Duration) Series {
	t.Helper()
	window := Window{StartedAt: startedAt, EndedAt: endedAt, RowLength: rowLength}
	series, err := store.ReadTarget(quad9, window, endedAt.Add(minutes(2)))
	if err != nil {
		t.Fatal(err)
	}
	return series
}

// medians returns -1 for gaps.
func medians(rows []Row) []float64 {
	var medians []float64
	for _, row := range rows {
		if math.IsNaN(row.MedianMilliseconds) {
			medians = append(medians, -1)
		} else {
			medians = append(medians, row.MedianMilliseconds)
		}
	}
	return medians
}

// text formats rows for comparisons, because NaN is not equal to itself.
func text(rows ...any) string {
	return fmt.Sprintf("%+v", rows)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func wifiSample() link.Sample {
	return link.Sample{
		InterfaceName: "en0",
		Throughput:    link.Throughput{ReceivedBitsPerSecond: 1200, SentBitsPerSecond: 300.5},
		WiFi:          &link.WiFi{SignalDBm: -51, NoiseDBm: -92, TransmitRateMegabitsPerSecond: 866.7},
	}
}
