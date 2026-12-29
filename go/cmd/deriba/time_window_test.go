package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// today returns the given hour of December 5, 2024.
func today(hour int) time.Time {
	return time.Date(2024, 12, 5, hour, 0, 0, 0, time.Local)
}

func yesterday(hour int) time.Time {
	return time.Date(2024, 12, 4, hour, 0, 0, 0, time.Local)
}

// Windows must not end after now, because the future part would look like a period without measurements. If
// --until is a time of day, the window ends at the first such time after its start.
func TestWindowEndsAtNowAtTheLatest(t *testing.T) {
	now := today(12)
	tests := []struct {
		last, since, until string
		wantStart, wantEnd time.Time
		wantError          string
	}{
		{last: "3h", wantStart: today(9), wantEnd: now},
		{last: "3h", until: "2024-12-05 13:00", wantStart: today(10), wantEnd: now},
		{since: "2024-12-05 08:00", until: "2024-12-06", wantStart: today(8), wantEnd: now},
		// 18:00 is later than now. Without --since, it refers to the previous day. After a start on the current
		// day, it refers to the current day.
		{last: "3h", until: "18:00", wantStart: yesterday(15), wantEnd: yesterday(18)},
		{since: "08:00", until: "18:00", wantStart: today(8), wantEnd: now},
		{since: "08:00", until: "10:00", wantStart: today(8), wantEnd: today(10)},
		{since: "22:00", until: "23:00", wantStart: yesterday(22), wantEnd: yesterday(23)},
		{since: "23:00", until: "01:00", wantStart: yesterday(23), wantEnd: today(1)},
		{since: "2024-12-05 10:00", until: "2024-12-05 09:00", wantError: "must be before its end"},
		{since: "2024-12-06", until: "2024-12-07", wantError: "the start of the time window (2024-12-06T00:00:00"},
	}
	for _, test := range tests {
		flags := timeWindowFlags{lastSpan: &test.last, since: &test.since, until: &test.until}
		window, err := flags.resolve(now)
		description := fmt.Sprintf("--last %q --since %q --until %q", test.last, test.since, test.until)
		if test.wantError != "" {
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("%s: error %v, want one that contains %q", description, err, test.wantError)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", description, err)
			continue
		}
		if !window.start.Equal(test.wantStart) || !window.end.Equal(test.wantEnd) {
			t.Errorf("%s: window %v to %v, want %v to %v", description, window.start, window.end, test.wantStart, test.wantEnd)
		}
		if window.isLastSpan != (test.since == "" && test.until == "") {
			t.Errorf("%s: isLastSpan = %v", description, window.isLastSpan)
		}
	}
}

func TestMomentsMayBeRelativeToNow(t *testing.T) {
	now := time.Date(2024, 12, 5, 9, 30, 0, 0, time.Local)
	startOfToday := time.Date(2024, 12, 5, 0, 0, 0, 0, time.Local)
	tests := []struct {
		text string
		want time.Time
	}{
		{"now", now},
		{"today", startOfToday},
		{"yesterday", startOfToday.AddDate(0, 0, -1)},
		// Times of day refer to the latest such time that is not after now.
		{"08:00", time.Date(2024, 12, 5, 8, 0, 0, 0, time.Local)},
		{"14:00", time.Date(2024, 12, 4, 14, 0, 0, 0, time.Local)},
		{"09:30:00", now},
		{"2d", now.Add(-48 * time.Hour)},
		{"90m ago", now.Add(-90 * time.Minute)},
		// Numbers without a unit are Unix seconds, not spans.
		{"1733390000", time.Unix(1733390000, 0)},
		{"2024-12-01", time.Date(2024, 12, 1, 0, 0, 0, 0, time.Local)},
		{"2024-12-01 14:05", time.Date(2024, 12, 1, 14, 5, 0, 0, time.Local)},
	}
	for _, test := range tests {
		got, err := parseMoment(test.text, now)
		if err != nil {
			t.Errorf("parseMoment(%q): %v", test.text, err)
			continue
		}
		if !got.Equal(test.want) {
			t.Errorf("parseMoment(%q) = %v, want %v", test.text, got, test.want)
		}
	}
	_, err := parseMoment("last tuesday", now)
	if err == nil || !strings.Contains(err.Error(), `"last tuesday" is not a valid time. Use now, today, yesterday, a time such as 14:00`) {
		t.Errorf("parseMoment of an unknown format: %v", err)
	}
}

// Both ends of the window are displayed in local time, even if --since is given in RFC 3339 with another
// offset.
func TestWindowsAreDescribedInLocalTime(t *testing.T) {
	replaceLocalTimeZone(t, time.FixedZone("CET", 3600))
	start := time.Date(2024, 12, 5, 14, 0, 0, 0, time.UTC)
	end := time.Date(2024, 12, 5, 19, 0, 0, 0, time.Local)

	if got, want := describeWindow(timeWindow{start: start, end: end}), "2024-12-05 15:00 to 2024-12-05 19:00 CET"; got != want {
		t.Errorf("window %q, want %q", got, want)
	}
	if got, want := describeWindow(timeWindow{start: start, end: end.In(time.UTC), isLastSpan: true}), "Last 4 hours (2024-12-05 15:00 to 2024-12-05 19:00 CET)"; got != want {
		t.Errorf("window %q, want %q", got, want)
	}
}

// In Berlin, clocks went back from 03:00 to 02:00 on October 25, 2026. Therefore, a window of one hour and a
// window of two hours start at the same local time.
func TestWindowsWithAChangeOfTheClockNameBothTimeZones(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	replaceLocalTimeZone(t, berlin)
	end := time.Date(2026, time.October, 25, 2, 30, 0, 0, time.UTC)
	for length, want := range map[time.Duration]string{
		time.Hour:     "2026-10-25 02:30 to 2026-10-25 03:30 CET",
		2 * time.Hour: "2026-10-25 02:30 CEST to 2026-10-25 03:30 CET",
	} {
		if got := describeWindow(timeWindow{start: end.Add(-length), end: end}); got != want {
			t.Errorf("window of %s %q, want %q", length, got, want)
		}
	}
}
