package main

// This file contains the options --last, --since and --until of the commands that read measurements.

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/textfmt"
)

type timeWindow struct {
	start time.Time
	end   time.Time
	// isLastSpan is true if neither --since nor --until was specified. The window is then the span of --last
	// until now.
	isLastSpan bool
}

// describeWindow returns the start and the end of a window in local time, such as "2024-12-04 18:00 to
// 2024-12-05 18:00 UTC". If isLastSpan is true, the result is "Last 24 hours (2024-12-04 18:00 to 2024-12-05
// 18:00 UTC)".
func describeWindow(window timeWindow) string {
	const layout = "2006-01-02 15:04"
	span := textfmt.TimeSpan(window.start.Local(), layout, window.end.Local(), layout)
	if window.isLastSpan {
		return "Last " + textfmt.Duration(window.end.Unix()-window.start.Unix()) + " (" + span + ")"
	}
	return span
}

type timeWindowFlags struct {
	lastSpan *string
	since    *string
	until    *string
}

func addTimeWindowFlags(flagSet *flag.FlagSet, defaultLastSpan string) timeWindowFlags {
	return timeWindowFlags{
		lastSpan: flagSet.String("last", defaultLastSpan, ""),
		since:    flagSet.String("since", "", ""),
		until:    flagSet.String("until", "", ""),
	}
}

// resolve returns the window that the options select. It ends at --until or now, and it starts at --since or
// at the end minus --last.
//
// The end is never later than now. Otherwise, the future part of the window would look like a period without
// measurements.
func (flags timeWindowFlags) resolve(now time.Time) (timeWindow, error) {
	end := now
	if *flags.until != "" {
		until, err := parseMoment(*flags.until, now)
		if err != nil {
			return timeWindow{}, err
		}
		end = until
	}
	start, err := flags.resolveStart(end, now)
	if err != nil {
		return timeWindow{}, err
	}
	if !start.Before(end) && *flags.since != "" && isClockTime(*flags.until) {
		// parseMoment interprets a time of day as the latest such time that is not after now. At noon, `--since
		// 08:00 --until 18:00` would thus end at 18:00 of the previous day. Therefore, the end is moved to the
		// first 18:00 after the start.
		end = end.AddDate(0, 0, 1)
	}
	if !start.Before(end) {
		return timeWindow{}, fmt.Errorf("the start of the time window (%s) must be before its end (%s). Change --since or --until",
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	if !start.Before(now) {
		return timeWindow{}, fmt.Errorf("the start of the time window (%s) must be in the past. Select an earlier time with --since or --until",
			start.Format(time.RFC3339))
	}
	if end.After(now) {
		end = now
	}
	window := timeWindow{
		start:      start,
		end:        end,
		isLastSpan: *flags.since == "" && *flags.until == "",
	}
	return window, nil
}

func isClockTime(text string) bool {
	_, isClock := parseClockTime(text, time.Time{})
	return isClock
}

func (flags timeWindowFlags) resolveStart(end time.Time, now time.Time) (time.Time, error) {
	if *flags.since != "" {
		return parseMoment(*flags.since, now)
	}
	lastSpanSeconds, err := config.ParseTimeSpan(*flags.lastSpan)
	if err != nil {
		return time.Time{}, err
	}
	return end.Add(-time.Duration(lastSpanSeconds) * time.Second), nil
}

// momentLayouts contains the time formats that --since and --until accept, in addition to the words and spans
// of parseMoment. Times without a time zone are local times.
var momentLayouts = []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02"}

var clockLayouts = []string{"15:04", "15:04:05"}

// momentFormats describes the formats of --since and --until in error messages.
const momentFormats = `now, today, yesterday, a time such as 14:00, a date such as 2024-12-05, ` +
	`a date with a time such as "2024-12-05 14:00", a time span before now such as 2d or "2d ago", RFC 3339 or Unix seconds`

// parseMoment reads the time given to --since or --until. Besides the
// formats of momentLayouts, it accepts:
//
//   - now, and today or yesterday for the start of these days;
//   - a time of day such as 14:00, which is the latest such time that is
//     not after now;
//   - a time span with a unit, such as 2d or "2d ago", which is that long
//     before now;
//   - Unix seconds.
func parseMoment(text string, now time.Time) (time.Time, error) {
	localNow := now.In(time.Local)
	startOfToday := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local)
	switch text {
	case "now":
		return now, nil
	case "today":
		return startOfToday, nil
	case "yesterday":
		return startOfToday.AddDate(0, 0, -1), nil
	}
	if unixSeconds, err := strconv.ParseInt(text, 10, 64); err == nil {
		return time.Unix(unixSeconds, 0), nil
	}
	if moment, isClockTime := parseClockTime(text, startOfToday); isClockTime {
		if moment.After(now) {
			moment = moment.AddDate(0, 0, -1)
		}
		return moment, nil
	}
	if spanSeconds, isSpan := parseSpanBeforeNow(text); isSpan {
		return now.Add(-time.Duration(spanSeconds) * time.Second), nil
	}
	for _, layout := range momentLayouts {
		if moment, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return moment, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a valid time. Use %s", text, momentFormats)
}

// parseClockTime parses a time of day such as 14:00 and returns that time on the day that starts at
// startOfDay. The second result is false if the text is not a time of day.
func parseClockTime(text string, startOfDay time.Time) (time.Time, bool) {
	for _, layout := range clockLayouts {
		clock, err := time.Parse(layout, text)
		if err == nil {
			moment := time.Date(startOfDay.Year(), startOfDay.Month(), startOfDay.Day(),
				clock.Hour(), clock.Minute(), clock.Second(), 0, time.Local)
			return moment, true
		}
	}
	return time.Time{}, false
}

// parseSpanBeforeNow parses a time span with a unit, such as 2d or "2d ago", and returns its seconds. The
// second result is false if the text is not such a span. Numbers without a unit are rejected, because they
// are Unix seconds.
func parseSpanBeforeNow(text string) (int64, bool) {
	span := strings.TrimSuffix(text, " ago")
	if span == "" || span[len(span)-1] >= '0' && span[len(span)-1] <= '9' {
		return 0, false
	}
	spanSeconds, err := config.ParseTimeSpan(span)
	if err != nil {
		return 0, false
	}
	return spanSeconds, true
}
