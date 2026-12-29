package history

// This file contains the functions that read series and combine their rows into longer ones.

import (
	"os"
	"slices"
	"time"
)

type Window struct {
	StartedAt time.Time
	EndedAt   time.Time
	// RowLength is the requested length of the rows. The series can have longer rows (see Series).
	RowLength time.Duration
}

// Series contains the rows that lie completely within the window.
type Series struct {
	// RowLength is the requested length, rounded up to a supported one. It is at least an hour if the file no
	// longer contains the minutes at the start of the window.
	RowLength time.Duration
	// Rows includes gaps. It omits the latest rows as long as the result of their last minute can still arrive.
	Rows []Row
	// DataStartedAt is the start of the first minute with a result. The target was not measured before this
	// time.
	DataStartedAt time.Time
}

// LinkSeries is the equivalent of Series for the link.
type LinkSeries struct {
	RowLength time.Duration
	Rows      []LinkRow
}

// possibleRowLength rounds a length up to a supported one. Supported lengths divide a day evenly or are
// multiples of a day. Lengths of at least an hour are multiples of an hour, so they can be calculated from
// the hourly rows.
func possibleRowLength(atLeast time.Duration) time.Duration {
	for _, minutes := range []time.Duration{1, 2, 3, 4, 5, 6, 10, 12, 15, 20, 30, 60, 120, 180, 240, 360, 480, 720} {
		length := minutes * minuteLength
		if length >= atLeast {
			return length
		}
	}
	day := hoursPerDay * hourLength
	return (atLeast + day - 1) / day * day
}

// ReadTarget returns an error that matches os.ErrNotExist if the target does not have results yet.
func (store *Store) ReadTarget(targetIdentifier string, window Window, now time.Time) (Series, error) {
	return readStatistics(store.targetFile(targetIdentifier), window, now)
}

// ReadRouter returns an error that matches os.ErrNotExist if the router has never responded.
func (store *Store) ReadRouter(targetIdentifier string, hopNumber int, window Window, now time.Time) (Series, error) {
	return readStatistics(store.routerFile(targetIdentifier, hopNumber), window, now)
}

func readStatistics(file file, window Window, now time.Time) (Series, error) {
	stored, err := file.read(window, now)
	if err != nil {
		return Series{}, err
	}
	series := Series{RowLength: stored.rowLength, DataStartedAt: stored.dataStartedAt}
	for _, row := range stored.rows {
		series.Rows = append(series.Rows, decodeStatistics(row))
	}
	return series, nil
}

// ReadLink returns an error that matches os.ErrNotExist if the link does not have results yet.
func (store *Store) ReadLink(window Window, now time.Time) (LinkSeries, error) {
	stored, err := store.linkFile().read(window, now)
	if err != nil {
		return LinkSeries{}, err
	}
	series := LinkSeries{RowLength: stored.rowLength}
	for _, row := range stored.rows {
		series.Rows = append(series.Rows, decodeLink(row))
	}
	return series, nil
}

// storedSeries is a Series or a LinkSeries with encoded rows.
type storedSeries struct {
	rowLength     time.Duration
	rows          []storedRow
	dataStartedAt time.Time
}

func (file file) read(window Window, now time.Time) (storedSeries, error) {
	opened, err := file.open(os.O_RDONLY)
	if err != nil {
		return storedSeries{}, err
	}
	defer opened.Close()
	series := storedSeries{rowLength: opened.rowLength(window, now)}
	startedAt := roundUp(window.StartedAt, series.rowLength)
	endedAt := window.EndedAt.Truncate(series.rowLength)
	parts, err := opened.parts(startedAt, endedAt, series.rowLength, now)
	if err != nil {
		return storedSeries{}, err
	}
	series.dataStartedAt, err = opened.dataStart(parts, now)
	if err != nil {
		return storedSeries{}, err
	}
	for startedAt.Before(endedAt) {
		row := storedRow{startedAt: startedAt, endedAt: startedAt.Add(series.rowLength)}
		count := 0
		for count < len(parts) && parts[count].startedAt.Before(row.endedAt) {
			count++
		}
		row.values = opened.header.Content.combine(parts[:count])
		parts = parts[count:]
		series.rows = append(series.rows, row)
		startedAt = row.endedAt
	}
	series.rows, err = opened.withoutUnfinishedRows(series.rows, now)
	return series, err
}

// withoutUnfinishedRows removes the latest rows if their last minute can still arrive, because their values
// would change.
func (file *openFile) withoutUnfinishedRows(rows []storedRow, now time.Time) ([]storedRow, error) {
	for len(rows) > 0 {
		latest := rows[len(rows)-1]
		if !latest.canStillChange(now) {
			return rows, nil
		}
		if latest.values != nil {
			lastMinute, err := file.minutes.read(latest.endedAt.Add(-minuteLength), latest.endedAt)
			if err != nil || len(lastMinute) > 0 {
				return rows, err
			}
		}
		rows = rows[:len(rows)-1]
	}
	return rows, nil
}

// dataStart returns the start of the first minute with a result that the file still contains. parts contains
// the rows of the window.
func (file *openFile) dataStart(parts []storedRow, now time.Time) (time.Time, error) {
	dataStart := file.firstMinute()
	oldestHour := file.hours.oldestStart(now)
	if dataStart.Before(oldestHour) {
		dataStart = oldestHour
	}
	if len(parts) > 0 && !parts[0].endedAt.After(dataStart) {
		// The clock was ahead when the file was created, so the time in the header is later than the first row.
		return file.firstMinuteUntil(parts[0], now)
	}
	return dataStart, nil
}

// firstMinuteUntil returns the start of the first minute with a result. The search ends with the given row,
// which contains results.
func (file *openFile) firstMinuteUntil(row storedRow, now time.Time) (time.Time, error) {
	hours, err := file.hours.read(file.hours.oldestStart(now), row.startedAt.Truncate(hourLength))
	if err != nil {
		return time.Time{}, err
	}
	searchStart := file.minutes.oldestStart(now)
	if len(hours) > 0 {
		row = hours[0]
		searchStart = row.startedAt
	}
	minutes, err := file.minutes.read(searchStart, row.endedAt)
	if err != nil {
		return time.Time{}, err
	}
	if len(minutes) > 0 {
		return minutes[0].startedAt, nil
	}
	return row.startedAt, nil
}

// canStillChange returns true if the last minute of the row can still arrive. Package record completes
// minutes with lost pings up to a minute after their end.
func (row storedRow) canStillChange(now time.Time) bool {
	return now.Sub(row.endedAt) < minuteLength*3/2
}

// rowLength returns the length of the rows of the series (see Series).
func (file *openFile) rowLength(window Window, now time.Time) time.Duration {
	length := possibleRowLength(window.RowLength)
	if roundUp(window.StartedAt, length).Before(file.minutes.oldestStart(now)) {
		return max(length, hourLength)
	}
	return length
}

// roundUp returns the first multiple of length at or after moment.
func roundUp(moment time.Time, length time.Duration) time.Time {
	multiple := moment.Truncate(length)
	if multiple.Before(moment) {
		return multiple.Add(length)
	}
	return multiple
}

// parts returns the stored rows from which the rows of the series are calculated: hours for lengths of at
// least an hour, and minutes otherwise.
func (file *openFile) parts(startedAt time.Time, endedAt time.Time, rowLength time.Duration, now time.Time) ([]storedRow, error) {
	if rowLength < hourLength {
		return file.minutes.read(startedAt, endedAt)
	}
	return file.readHours(startedAt, endedAt, now)
}

// readHours returns the hourly rows between two times without gaps. It calculates unfinished hours from their
// minutes. It also does so for recent hours without a row, because a wrong clock may have overwritten the
// row. Older hours are not checked, because that would take too long.
func (file *openFile) readHours(startedAt time.Time, endedAt time.Time, now time.Time) ([]storedRow, error) {
	oldestRecentHour := file.minutes.oldestStart(now).Truncate(hourLength)
	var hours []storedRow
	err := file.hours.visit(startedAt, endedAt, func(startedAt time.Time, encoded []byte) {
		if hasStart(startedAt, encoded) || !startedAt.Before(oldestRecentHour) {
			hours = append(hours, storedRow{
				startedAt: startedAt,
				endedAt:   startedAt.Add(hourLength),
				values:    decodeRow(startedAt, encoded),
			})
		}
	})
	if err != nil {
		return nil, err
	}
	for index, hour := range hours {
		if hour.values != nil {
			continue
		}
		hours[index], err = file.combineHour(hour.startedAt)
		if err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(hours, func(hour storedRow) bool {
		return hour.values == nil
	}), nil
}

// combineHour calculates the row of an hour from its minutes.
func (file *openFile) combineHour(startedAt time.Time) (storedRow, error) {
	endedAt := startedAt.Add(hourLength)
	minutes, err := file.minutes.read(startedAt, endedAt)
	if err != nil {
		return storedRow{}, err
	}
	return storedRow{startedAt: startedAt, endedAt: endedAt, values: file.header.Content.combine(minutes)}, nil
}

// combine merges rows into one longer row. It returns nil if there are no rows.
func (content content) combine(rows []storedRow) []byte {
	switch {
	case len(rows) == 0:
		return nil
	case content == linkContent:
		return combineLinks(rows)
	}
	return combineStatistics(rows)
}
