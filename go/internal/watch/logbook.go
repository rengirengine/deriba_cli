package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/safefile"
)

// Logbook adds each completed repair to the event log of the daemon once. Repairs can be performed by the
// command, the app, the helper and the watcher.
type Logbook struct {
	// Path is the file that contains the repairs that were already added to the event log.
	Path string
	// Send adds an event of the kind "repair".
	Send func(description string, details map[string]any) error

	// logged contains the state of each repair in the event log, by record ID. It is nil before the first
	// update.
	logged map[string]repair.State
	// isUnwritten reports whether the file does not contain logged, because it could not be written.
	isUnwritten bool
}

// longestLogDelay is the maximum age of a repair in the event log. Older repairs were completed while the
// recorder was not running.
const longestLogDelay = time.Hour

// keptEntries is the time for which the logbook remembers a repair whose record is missing. The records of
// the helper are temporarily unavailable during its update.
const keptEntries = 30 * 24 * time.Hour

// Update adds new repairs and repairs that were undone.
func (logbook *Logbook) Update(crew *repair.Crew, now time.Time) error {
	records, err := crew.Records()
	if err != nil {
		return err
	}
	if logbook.logged == nil {
		logbook.logged = readLogged(logbook.Path)
	}
	before := maps.Clone(logbook.logged)
	var problems []error
	for _, record := range slices.Backward(records) {
		if record.State == repair.StateWorking || logbook.logged[record.ID] == record.State {
			continue
		}
		if now.Unix()-record.EndedUnixSeconds <= int64(longestLogDelay.Seconds()) {
			err = logbook.Send(DescribeRepair(record), detailsOf(record))
			if err != nil {
				problems = append(problems, fmt.Errorf("Deriba could not write a repair to the event log: %w", err))
				continue
			}
		}
		logbook.logged[record.ID] = record.State
	}
	// Record IDs begin with the date of the repair.
	oldest := now.Add(-keptEntries).UTC().Format("20060102")
	maps.DeleteFunc(logbook.logged, func(id string, _ repair.State) bool {
		return id < oldest && !slices.ContainsFunc(records, func(record repair.Record) bool { return record.ID == id })
	})
	logbook.isUnwritten = logbook.isUnwritten || !maps.Equal(before, logbook.logged)
	if logbook.isUnwritten {
		err = logbook.write()
		logbook.isUnwritten = err != nil
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// DescribeRepair returns a one-line description. It includes the remaining steps for the user if the previous
// setting could not be restored.
func DescribeRepair(record repair.Record) string {
	return strings.TrimSpace(strings.TrimSpace(card.Line(record)) + " " + record.LeftToDo())
}

// detailsOf returns the fields of the event. Its time span is the time in which settings were changed, not
// the time for which a temporary repair was in effect.
func detailsOf(record repair.Record) map[string]any {
	startedUnixSeconds := record.StartedUnixSeconds
	if record.State == repair.StateUndone {
		startedUnixSeconds = record.EndedUnixSeconds
	}
	return map[string]any{
		"started_at_unix_seconds": startedUnixSeconds,
		"ended_at_unix_seconds":   record.EndedUnixSeconds,
		"repair":                  string(record.Repair),
		"state":                   string(record.State),
		"reason":                  string(record.Reason),
		"origin":                  string(record.Origin),
		"record_id":               record.ID,
	}
}

// readLogged returns an empty map if the file is missing or damaged. As a consequence, repairs of the last
// hour can appear twice in the event log.
func readLogged(path string) map[string]repair.State {
	logged := map[string]repair.State{}
	content, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(content, &logged) != nil || logged == nil {
		return map[string]repair.State{}
	}
	return logged
}

func (logbook *Logbook) write() error {
	content, err := json.Marshal(logbook.logged)
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFile(logbook.Path, append(content, '\n'))
}
