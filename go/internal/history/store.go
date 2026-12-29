// Package history stores the results of the measurements for years. Each target, each router on the route to
// a target and the link of the computer have their own file. It contains a row for each minute of the last 90
// days (30 days for routers) and a row for each hour of the last five years.
//
// The file begins with a header of 512 bytes, which is a line of JSON. Two ring buffers follow, one for the
// minutes and one for the hours. The start time of a row determines its place in the ring. Each row consists
// of its start time, its values and a checksum. All numbers are little-endian. Readers ignore rows with an
// unexpected start time or an incorrect checksum. Minutes without a result are therefore gaps, a wrong clock
// overwrites only a few rows, and readers never return a partially written row.
//
// When an hour is over, its row is calculated from its minutes. Until then, the row has an incorrect
// checksum, which marks the hour as unfinished. After a restart, the store searches for these rows and
// finishes them.
package history

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// Store writes and reads the history files in a data directory:
//
//	history/targets/Internet.Quad9.history
//	history/routers/Internet.Quad9/05.history
//	history/link.history
//
// One goroutine calls WriteMinutes, FinishHours and Sync. Other goroutines
// and other processes can read at the same time.
type Store struct {
	directory string
	sync      safefile.Sync
	// waiting contains the rows that are not written yet. The keys are file paths.
	waiting map[string]*waitingRows
	// unfinishedHours contains the hours whose minutes changed since their row was calculated.
	unfinishedHours map[hour]bool
	// lastHours contains the hour of the latest written minute for each file path. The search for unfinished
	// hours continues from there.
	lastHours map[string]time.Time
	// changedPaths contains the files that changed since the last call of Sync.
	changedPaths map[string]bool
}

type waitingRows struct {
	file file
	rows []storedRow
}

// longestWait is the maximum number of rows that wait for a file, which corresponds to six hours. If a file
// cannot be written for longer, the oldest rows are discarded.
const longestWait = 6 * minutesPerHour

type hour struct {
	file                 file
	startedAtUnixSeconds int64
}

// NewStore does not create the directory. The first written row does. sync is nil except in tests (see
// safefile.Sync).
func NewStore(dataDirectory string, sync safefile.Sync) *Store {
	return &Store{
		directory:       filepath.Join(dataDirectory, "history"),
		sync:            sync,
		waiting:         map[string]*waitingRows{},
		unfinishedHours: map[hour]bool{},
		lastHours:       map[string]time.Time{},
		changedPaths:    map[string]bool{},
	}
}

// Number of days for which the files keep the minutes.
const (
	keptDays       = 90
	keptRouterDays = 30
)

// KeptMinutes applies to targets and the link.
var KeptMinutes = keptDays * hoursPerDay * hourLength

// KeptRouterMinutes applies to routers.
var KeptRouterMinutes = keptRouterDays * hoursPerDay * hourLength

const fileExtension = ".history"

func (store *Store) targetFile(targetIdentifier string) file {
	header := newHeader(targetContent, keptDays, statisticsRowBytes)
	header.TargetIdentifier = targetIdentifier
	return file{path: filepath.Join(store.directory, "targets", targetIdentifier+fileExtension), header: header}
}

func (store *Store) routerFile(targetIdentifier string, hopNumber int) file {
	header := newHeader(routerContent, keptRouterDays, statisticsRowBytes)
	header.TargetIdentifier = targetIdentifier
	header.HopNumber = hopNumber
	name := fmt.Sprintf("%02d", hopNumber) + fileExtension
	return file{path: filepath.Join(store.directory, "routers", targetIdentifier, name), header: header}
}

func (store *Store) linkFile() file {
	return file{path: filepath.Join(store.directory, "link"+fileExtension), header: newHeader(linkContent, keptDays, linkRowBytes)}
}

// WriteMinutes writes the rows of these minutes and overwrites earlier results of the same minutes. Targets
// and routers without pings do not get a row, unless the computer blocked the pings. The file of a router is
// created when the router responds for the first time.
//
// If a file cannot be written, WriteMinutes continues with the other files and returns all errors together.
// The next call of WriteMinutes or Sync tries to write the remaining rows again.
func (store *Store) WriteMinutes(minutes ...record.Minute) error {
	for _, minute := range minutes {
		for _, target := range minute.Targets {
			row := Row{StartedAt: minute.StartedAt, Address: target.Address, Statistics: target.Statistics}
			store.addStatistics(store.targetFile(target.TargetIdentifier), row)
			for _, router := range target.Routers {
				store.addRouter(target.TargetIdentifier, minute.StartedAt, router)
			}
		}
		if minute.Link != nil {
			row := newLinkRow(minute.StartedAt, *minute.Link)
			store.addRow(store.linkFile(), row.StartedAt, encodeLink(row))
		}
	}
	return store.writeWaitingRows()
}

func (store *Store) addRouter(targetIdentifier string, startedAt time.Time, router record.RouterMinute) {
	file := store.routerFile(targetIdentifier, router.HopNumber)
	row := Row{StartedAt: startedAt, Statistics: router.Statistics}
	if len(router.Addresses) > 0 {
		row.Address = router.Addresses[0]
	}
	if row.answers() > 0 || store.waiting[file.path] != nil || file.exists() {
		store.addStatistics(file, row)
	}
}

func (store *Store) addStatistics(file file, row Row) {
	if row.hasPings() || row.Reason == sampler.ReasonBlocked {
		store.addRow(file, row.StartedAt, encodeStatistics(row))
	}
}

func (store *Store) addRow(file file, startedAt time.Time, values []byte) {
	waiting := store.waiting[file.path]
	if waiting == nil {
		waiting = &waitingRows{file: file}
		store.waiting[file.path] = waiting
	}
	waiting.rows = append(waiting.rows, storedRow{startedAt: startedAt, values: values})
}

// writeWaitingRows opens each file only once.
func (store *Store) writeWaitingRows() error {
	var failures []error
	for _, path := range slices.Sorted(maps.Keys(store.waiting)) {
		waiting := store.waiting[path]
		err := store.writeRows(waiting.file, waiting.rows)
		if err != nil {
			failures = append(failures, err)
			waiting.rows = waiting.rows[max(0, len(waiting.rows)-longestWait):]
			continue
		}
		delete(store.waiting, path)
	}
	return errors.Join(failures...)
}

// writeRows creates the file if necessary.
func (store *Store) writeRows(file file, rows []storedRow) error {
	opened, err := file.open(os.O_RDWR)
	if errors.Is(err, os.ErrNotExist) {
		err = file.create(rows[0].startedAt, store.sync)
		if err != nil {
			return fmt.Errorf("the recorder cannot create a file for the measurements: %w", err)
		}
		opened, err = file.open(os.O_RDWR)
	}
	if err != nil {
		return err
	}
	store.changedPaths[file.path] = true
	for _, row := range rows {
		err = store.writeRow(file, opened, row)
		if err != nil {
			break
		}
	}
	err = errors.Join(err, opened.Close())
	if err != nil {
		return fmt.Errorf("the recorder cannot store the statistics of a minute: %w", err)
	}
	return nil
}

// writeRow writes the row of a minute. It must mark the hour as unfinished first, so that a crash cannot
// leave an outdated hour.
func (store *Store) writeRow(file file, opened *openFile, row storedRow) error {
	err := store.findUnfinishedHours(file, opened, row.startedAt)
	if err != nil {
		return err
	}
	err = store.markHour(file, opened, row.startedAt.Truncate(hourLength))
	if err != nil {
		return err
	}
	return opened.minutes.write(row.startedAt, row.values)
}

// findUnfinishedHours searches for hours before this minute that an earlier store left unfinished. The first
// search covers all hours with minutes in the file. Later searches begin at the hour of the latest minute,
// unless the clock was set back. They are necessary because the clock can be wrong when the computer starts.
func (store *Store) findUnfinishedHours(file file, opened *openFile, minuteStartedAt time.Time) error {
	startedAt := opened.minutes.oldestStart(minuteStartedAt).Truncate(hourLength)
	endedAt := minuteStartedAt.Truncate(hourLength)
	lastHour := store.lastHours[file.path]
	if lastHour.After(startedAt) && !lastHour.After(endedAt) {
		startedAt = lastHour
	}
	unfinished, err := opened.hours.readUnfinished(startedAt, endedAt)
	if err != nil {
		return err
	}
	for _, startOfHour := range unfinished {
		store.unfinishedHours[hour{file: file, startedAtUnixSeconds: startOfHour.Unix()}] = true
	}
	store.lastHours[file.path] = endedAt
	return nil
}

// markHour marks the row of an hour as unfinished before one of its minutes changes. If this store cannot
// finish the hour, a later one finds the mark. The function reads the file each time, because the user may
// have deleted it since the last minute.
func (store *Store) markHour(file file, opened *openFile, startedAt time.Time) error {
	unfinished, err := opened.hours.readUnfinished(startedAt, startedAt.Add(hourLength))
	if err != nil {
		return err
	}
	if len(unfinished) == 0 {
		err = opened.hours.writeUnfinished(startedAt)
		if err != nil {
			return err
		}
	}
	store.unfinishedHours[hour{file: file, startedAtUnixSeconds: startedAt.Unix()}] = true
	return nil
}

// FinishHours calculates the rows of the unfinished hours that ended at or before this time. Minutes that
// arrive later mark their hour as unfinished again. Hours of an earlier store are included after
// findUnfinishedHours has found them.
func (store *Store) FinishHours(until time.Time) error {
	var failures []error
	for hour := range store.unfinishedHours {
		startedAt := time.Unix(hour.startedAtUnixSeconds, 0)
		if startedAt.Add(hourLength).After(until) {
			continue
		}
		err := store.finishHour(hour.file, startedAt)
		// The hour is no longer needed if the user deleted the file.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
			continue
		}
		delete(store.unfinishedHours, hour)
	}
	return errors.Join(failures...)
}

func (store *Store) finishHour(file file, startedAt time.Time) error {
	opened, err := file.open(os.O_RDWR)
	if err != nil {
		return err
	}
	row, err := opened.combineHour(startedAt)
	if err == nil && row.values != nil {
		err = opened.hours.write(startedAt, row.values)
	}
	err = errors.Join(err, opened.Close())
	if err != nil {
		return fmt.Errorf("the recorder cannot store the statistics of an hour: %w", err)
	}
	store.changedPaths[file.path] = true
	return nil
}

// Sync writes the waiting rows and waits until all changed files are on the disk.
func (store *Store) Sync() error {
	failures := []error{store.writeWaitingRows()}
	for path := range store.changedPaths {
		err := store.sync.Path(path)
		// The file does not need to be synchronized if the user deleted it.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
			continue
		}
		delete(store.changedPaths, path)
	}
	return errors.Join(failures...)
}
