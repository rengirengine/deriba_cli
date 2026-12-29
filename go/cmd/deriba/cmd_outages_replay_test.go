package main

// This file simulates the network of a laptop and compares the output of `deriba outages` with the simulated
// outages.

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/recorder"
	"deriba/internal/replay"
	"deriba/internal/safefile"
)

func TestOutagesFindsTheOutagesOfAWeek(t *testing.T) {
	periods := replay.Week()
	if testing.Short() {
		// Day 3 contains the most sleep periods.
		periods = replay.Day(3)
	}
	// Start at a full minute, so that every run of the test simulates the same measurements.
	start := time.Now().Truncate(time.Minute)
	for _, period := range periods {
		start = start.Add(-period.Duration)
	}
	directory := t.TempDir()
	options := recorder.Options{DataDirectory: directory, RetroVersion: version, Sync: safefile.Skip}
	outages, err := replay.Record(options, periods, start, 1)
	if err != nil {
		t.Fatal(err)
	}
	configurationPath := filepath.Join(directory, "deriba.conf")
	err = os.WriteFile(configurationPath, []byte(replay.Configuration(directory)), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	times := awakeTimes(periods, start)
	noticeable := noticeableOutages(outages, times)
	t.Logf("%d of %d outages or parts of them are noticeable", len(noticeable), len(outages))
	if len(noticeable) < len(outages)/2 {
		t.Error("the test compares too few outages")
	}
	document := readOutages(t, t.TempDir(), start, time.Now(), "--config", configurationPath)
	listed := listedOutages(t, document)
	unplacedCount := 0
	for _, happened := range noticeable {
		index := slices.IndexFunc(listed, happened.isListedAs)
		if index < 0 {
			if happened.isCertain {
				t.Errorf("the outage %s is missing", happened.describe())
			}
			continue
		}
		if listed[index].location == diagnosis.LocationUnknown {
			unplacedCount++
		}
		listed = slices.Delete(listed, index, index+1)
	}
	for _, other := range listed {
		t.Errorf("the outage %s did not happen", other.describe())
	}
	if unplacedCount > len(noticeable)/100 {
		t.Errorf("%d outages do not have a place", unplacedCount)
	}
}

// listedOutages returns the parts of all outages in the document.
func listedOutages(t *testing.T, document analysis.OutagesDocument) []placedOutage {
	t.Helper()
	var listed []placedOutage
	for _, incident := range document.Incidents {
		if incident.Kind != outage.Outage {
			t.Errorf("the period of the kind %s from %s did not happen", incident.Kind, localTime(incident.StartUnixSeconds, time.StampMilli))
		}
		for _, part := range incident.Outages {
			period := outage.Period{StartUnixSeconds: part.StartUnixSeconds, EndUnixSeconds: part.EndUnixSeconds}
			listed = append(listed, placedOutage{Period: period, location: incident.Location})
		}
	}
	return listed
}

// placedOutage is an outage with the location of the problem.
type placedOutage struct {
	outage.Period
	location diagnosis.Location
}

func (placed placedOutage) describe() string {
	return localTime(placed.StartUnixSeconds, time.StampMilli) + " to " + localTime(placed.EndUnixSeconds, time.StampMilli) +
		" with the location " + string(placed.location)
}

// sleepToleranceSeconds is the longest interval between two pings plus one second. The recorder determines
// the time of a sleep with this precision, because the power source can change during the sleep.
const sleepToleranceSeconds = 6

// noticeableOutage is an outage that is long enough for `deriba outages` to detect. The start and the end
// that it lists can differ by these tolerances.
type noticeableOutage struct {
	placedOutage
	startToleranceSeconds float64
	endToleranceSeconds   float64
	// isCertain is false for a short outage shortly before a sleep. The Wi-Fi connection may have ended before
	// another ping succeeded, and the recorder does not count the pings that were lost immediately before a
	// sleep.
	isCertain bool
}

// isListedAs returns true if the listed outage matches this one. The location of a short outage can be
// unknown, because the router also loses single pings at random.
func (happened noticeableOutage) isListedAs(listed placedOutage) bool {
	isUnplaced := listed.location == diagnosis.LocationUnknown && happened.Seconds() < 60
	return (listed.location == happened.location || isUnplaced) &&
		math.Abs(listed.StartUnixSeconds-happened.StartUnixSeconds) <= happened.startToleranceSeconds &&
		math.Abs(listed.EndUnixSeconds-happened.EndUnixSeconds) <= happened.endToleranceSeconds
}

// awakeTime is a period in which the laptop was awake.
type awakeTime struct {
	outage.Period
	// intervalSeconds is the time between two pings.
	intervalSeconds float64
}

func awakeTimes(periods []replay.Period, start time.Time) []awakeTime {
	var times []awakeTime
	wasAwake := false
	for _, period := range periods {
		end := start.Add(period.Duration)
		switch {
		case period.IsAwake && wasAwake:
			times[len(times)-1].EndUnixSeconds = pinglog.UnixSeconds(end)
		case period.IsAwake:
			awake := awakeTime{
				Period:          outage.Period{StartUnixSeconds: pinglog.UnixSeconds(start), EndUnixSeconds: pinglog.UnixSeconds(end)},
				intervalSeconds: 1,
			}
			if period.IsOnBattery {
				awake.intervalSeconds = 5
			}
			times = append(times, awake)
		}
		wasAwake = period.IsAwake
		start = end
	}
	return times
}

// noticeableOutages returns the outages, or their parts, in which each target lost at least three consecutive
// pings. The recorder ignores the pings that were lost in the first minute after a sleep, because the network
// needs some time to reconnect. It counts the pings that were lost immediately before a sleep only if the
// target had not responded for a minute.
//
// The start and the end of an outage are detected up to one ping interval late. At the time of a sleep,
// sleepToleranceSeconds applies instead. The recorder can also notice up to five seconds late that the Wi-Fi
// connection ended before the sleep.
func noticeableOutages(outages []replay.Outage, times []awakeTime) []noticeableOutage {
	var noticeable []noticeableOutage
	for _, invented := range outages {
		happened := placedOutage{
			Period: outage.Period{
				StartUnixSeconds: pinglog.UnixSeconds(invented.StartedAt),
				EndUnixSeconds:   pinglog.UnixSeconds(invented.EndedAt),
			},
			location: diagnosis.LocationProvider,
		}
		if invented.BrokenHop == 1 {
			// The router of the laptop does not respond either.
			happened.location = diagnosis.LocationWiFi
		}
		for index, awake := range times {
			counted := awake.Period
			if index > 0 {
				counted.StartUnixSeconds += 60
			}
			answerSeconds := awake.intervalSeconds + 1
			part := noticeableOutage{placedOutage: happened, startToleranceSeconds: answerSeconds, endToleranceSeconds: answerSeconds}
			part.Period = happened.Within(counted)
			if part.Period != happened.Period {
				part.startToleranceSeconds = sleepToleranceSeconds
				part.endToleranceSeconds = sleepToleranceSeconds
			}
			secondsBeforeSleep := awake.EndUnixSeconds - part.EndUnixSeconds
			isBeforeSleep := secondsBeforeSleep <= replay.LongestLeadOfTheWiFi.Seconds()+answerSeconds
			part.isCertain = part.Seconds() >= 60 || !isBeforeSleep
			if isBeforeSleep {
				part.endToleranceSeconds = sleepToleranceSeconds
			}
			shortestSeconds := 3 * awake.intervalSeconds
			if secondsBeforeSleep == 0 {
				shortestSeconds = 60
			}
			if part.Seconds() >= shortestSeconds {
				noticeable = append(noticeable, part)
			}
		}
	}
	return noticeable
}
