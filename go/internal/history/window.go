package history

// This file contains the functions that summarize a time window, and the paths of the files.

import (
	"errors"
	"os"
	"slices"
	"time"
)

// Summary contains the combined results of a time window.
type Summary struct {
	// Row does not include minutes that lie only partly within the window.
	Row
	// DataStartedAt is the start of the first minute with a result (see Series).
	DataStartedAt time.Time
}

// ErrOnlyHoursKept is returned if the minutes of the window are no longer stored and the window does not
// contain a complete hour.
var ErrOnlyHoursKept = errors.New("Deriba keeps only the statistics per hour from this time, but the time window does not contain a complete hour")

// SummarizeTarget returns an error that matches os.ErrNotExist if the target does not have results yet. It
// can also return ErrOnlyHoursKept.
func (store *Store) SummarizeTarget(targetIdentifier string, startedAt time.Time, endedAt time.Time, now time.Time) (Summary, error) {
	return summarize(store.targetFile(targetIdentifier), startedAt, endedAt, now)
}

// SummarizeRouter returns an error that matches os.ErrNotExist if the router has never responded. It can also
// return ErrOnlyHoursKept.
func (store *Store) SummarizeRouter(targetIdentifier string, hopNumber int, startedAt time.Time, endedAt time.Time, now time.Time) (Summary, error) {
	return summarize(store.routerFile(targetIdentifier, hopNumber), startedAt, endedAt, now)
}

func summarize(file file, startedAt time.Time, endedAt time.Time, now time.Time) (Summary, error) {
	opened, err := file.open(os.O_RDONLY)
	if err != nil {
		return Summary{}, err
	}
	defer opened.Close()
	startedAt = roundUp(startedAt, minuteLength)
	parts, err := opened.longestParts(startedAt, endedAt.Truncate(minuteLength), now)
	if err != nil {
		return Summary{}, err
	}
	dataStartedAt, err := opened.dataStart(parts, now)
	if err != nil {
		return Summary{}, err
	}
	combined := storedRow{startedAt: startedAt, values: opened.header.Content.combine(parts)}
	return Summary{Row: decodeStatistics(combined), DataStartedAt: dataStartedAt}, nil
}

// longestParts returns the complete hours between two times, and the stored minutes before and after them.
func (file *openFile) longestParts(startedAt time.Time, endedAt time.Time, now time.Time) ([]storedRow, error) {
	firstHour := roundUp(startedAt, hourLength)
	lastHour := endedAt.Truncate(hourLength)
	firstKeptHour := file.firstKeptHour(now)
	if !firstHour.Before(lastHour) {
		if startedAt.Before(endedAt) && !endedAt.After(firstKeptHour) {
			return nil, ErrOnlyHoursKept
		}
		return file.minutes.read(later(startedAt, firstKeptHour), endedAt)
	}
	before, err := file.minutes.read(later(startedAt, firstKeptHour), firstHour)
	if err != nil {
		return nil, err
	}
	hours, err := file.readHours(firstHour, lastHour, now)
	if err != nil {
		return nil, err
	}
	after, err := file.minutes.read(later(lastHour, firstKeptHour), endedAt)
	return slices.Concat(before, hours, after), err
}

func later(first time.Time, second time.Time) time.Time {
	if first.After(second) {
		return first
	}
	return second
}

// ShortestRows contains the rows of a window in the highest available resolution.
type ShortestRows struct {
	// Hours covers the part of the window whose minutes are no longer stored. It is empty if all minutes are
	// available.
	Hours   []Row
	Minutes []Row
	// MinutesStartedAt is the start of the part that Minutes covers.
	MinutesStartedAt time.Time
}

// ReadShortestRows returns an error that matches os.ErrNotExist if the target does not have results yet.
func (store *Store) ReadShortestRows(targetIdentifier string, startedAt time.Time, endedAt time.Time, now time.Time) (ShortestRows, error) {
	file := store.targetFile(targetIdentifier)
	firstKeptHour, err := file.readFirstKeptHour(now)
	if err != nil {
		return ShortestRows{}, err
	}
	rows := ShortestRows{MinutesStartedAt: startedAt}
	if startedAt.Before(firstKeptHour) {
		rows.MinutesStartedAt = firstKeptHour
		window := Window{StartedAt: startedAt, EndedAt: firstKeptHour, RowLength: hourLength}
		if endedAt.Before(firstKeptHour) {
			window.EndedAt = endedAt
		}
		hours, err := readStatistics(file, window, now)
		if err != nil {
			return ShortestRows{}, err
		}
		rows.Hours = hours.Rows
	}
	window := Window{StartedAt: rows.MinutesStartedAt, EndedAt: endedAt, RowLength: minuteLength}
	minutes, err := readStatistics(file, window, now)
	if err != nil {
		return ShortestRows{}, err
	}
	rows.Minutes = minutes.Rows
	return rows, nil
}

// firstKeptHour returns the start of the first hour whose minutes are all still stored.
func (file *openFile) firstKeptHour(now time.Time) time.Time {
	return roundUp(file.minutes.oldestStart(now), hourLength)
}

func (file file) readFirstKeptHour(now time.Time) (time.Time, error) {
	opened, err := file.open(os.O_RDONLY)
	if err != nil {
		return time.Time{}, err
	}
	defer opened.Close()
	return opened.firstKeptHour(now), nil
}

func (store *Store) TargetPath(targetIdentifier string) string {
	return store.targetFile(targetIdentifier).path
}

func (store *Store) RouterPath(targetIdentifier string, hopNumber int) string {
	return store.routerFile(targetIdentifier, hopNumber).path
}
