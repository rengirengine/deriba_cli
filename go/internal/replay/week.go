// Package replay simulates the measurements of a laptop within seconds. The sleep periods are those of a real
// laptop during one week, and the network with its outages is simulated. The tests of the recorder use this
// package, because tests on a real computer would take several nights.
package replay

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"
)

//go:embed week_of_sleeps.csv
var weekOfSleeps string

// Period is a time in which the computer was awake or asleep.
type Period struct {
	Day         int
	IsAwake     bool
	Duration    time.Duration
	IsOnBattery bool
}

func Week() []Period {
	var periods []Period
	for lineNumber, line := range strings.Split(strings.TrimSpace(weekOfSleeps), "\n") {
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "day,") {
			continue
		}
		period, err := parsePeriod(line)
		if err != nil {
			panic(fmt.Sprintf("replay: line %d of week_of_sleeps.csv is not a period: %v", lineNumber+1, err))
		}
		periods = append(periods, period)
	}
	return periods
}

// Day returns the periods of one day of the week. The first day is 1. Day 3 has the most sleeps.
func Day(day int) []Period {
	var periods []Period
	for _, period := range Week() {
		if period.Day == day {
			periods = append(periods, period)
		}
	}
	return periods
}

// parsePeriod parses a line such as "1,awake,2328,battery".
func parsePeriod(line string) (Period, error) {
	fields := strings.Split(line, ",")
	if len(fields) != 4 {
		return Period{}, fmt.Errorf("%q does not have four fields", line)
	}
	day, err := strconv.Atoi(fields[0])
	if err != nil {
		return Period{}, fmt.Errorf("reading the day: %w", err)
	}
	seconds, err := strconv.Atoi(fields[2])
	if err != nil {
		return Period{}, fmt.Errorf("reading the duration: %w", err)
	}
	period := Period{
		Day:         day,
		IsAwake:     fields[1] != "asleep",
		Duration:    time.Duration(seconds) * time.Second,
		IsOnBattery: fields[3] == "battery",
	}
	return period, nil
}
