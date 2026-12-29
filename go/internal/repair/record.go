package repair

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"deriba/internal/safefile"
)

// State is the progress or the outcome of a repair.
type State string

const (
	// StateWorking is a repair that is being applied, checked or undone. If its process has exited, the previous
	// settings must be restored.
	StateWorking State = "working"
	StateDone    State = "done"
	// StateNotDone is a repair that did not solve the problem. The previous settings were restored.
	StateNotDone State = "not_done"
	// StateUndone is a repair that was undone after a success or an interruption. The previous settings were
	// restored, except after ReasonNotRestored.
	StateUndone State = "undone"
)

// Reason explains the states not_done and undone. In the state done, it is set only for ReasonInterrupted and
// ReasonStays. In the state working, it is the reason for the undo in progress.
type Reason string

const (
	ReasonDidNotHelp Reason = "did_not_help"
	// ReasonFailed means that a command failed. Record.Problem contains its message.
	ReasonFailed      Reason = "failed"
	ReasonInterrupted Reason = "interrupted"
	ReasonAsked       Reason = "asked"
	// ReasonOldWayWorks means that a temporary repair is no longer necessary.
	ReasonOldWayWorks Reason = "old_way_works"
	// ReasonOtherNetwork means that the computer left the network of a temporary repair.
	ReasonOtherNetwork Reason = "other_network"
	// ReasonStays means that the change was kept although the problem persists, because the user has to
	// continue, for example by choosing a Wi-Fi network.
	ReasonStays Reason = "stays"
	// ReasonNotRestored means that all attempts to undo the repair failed, so the change is still in effect.
	// Record.Problem contains the last error message.
	ReasonNotRestored Reason = "not_restored"
)

// Origin is the source of the request for a repair.
type Origin string

const (
	OriginAsked Origin = "asked"
	OriginAlone Origin = "alone"
	// OriginCompany is a request from the dashboard of the company.
	OriginCompany Origin = "company"
)

// Record is a repair with the previous settings. Each record is stored in its own file, so that a later
// process can undo the repair.
type Record struct {
	ID     string `json:"record_id"`
	Repair ID     `json:"repair"`
	State  State  `json:"state"`
	Reason Reason `json:"reason,omitempty"`
	Origin Origin `json:"origin"`
	// Problem is the error message of a failed command.
	Problem string `json:"problem,omitempty"`
	Saved   Saved  `json:"saved"`

	StartedUnixSeconds int64 `json:"started_unix_seconds"`
	// EndedUnixSeconds is 0 until the repair is finished.
	EndedUnixSeconds int64 `json:"ended_unix_seconds,omitempty"`
	// TriesOldWayUnixSeconds is the time at which Deriba next tests the previous settings of a temporary repair
	// without oldWayWorks.
	TriesOldWayUnixSeconds int64 `json:"tries_old_way_unix_seconds,omitempty"`
	// FailedUndos is the number of failed attempts to restore the previous settings.
	FailedUndos int `json:"failed_undos,omitempty"`
}

// Seconds returns the duration of the repair.
func (record Record) Seconds() int64 {
	return max(record.EndedUnixSeconds-record.StartedUnixSeconds, 0)
}

// isKnown returns false for a repair that exists only in another version of Deriba.
func (record Record) isKnown() bool {
	_, isKnown := Find(record.Repair)
	return isKnown
}

func (record Record) CanBeUndone() bool {
	repair, isKnown := Find(record.Repair)
	return isKnown && repair.HasUndo && record.State == StateDone
}

// waitsForItsUndo returns true if macOS refused to restore the previous setting. Another request to undo the
// repair then starts a new attempt.
func (record Record) waitsForItsUndo() bool {
	repair, isKnown := Find(record.Repair)
	return isKnown && repair.HasUndo && (record.State == StateWorking || record.Reason == ReasonNotRestored)
}

// IsDetour returns true for a temporary repair that is in effect.
func (record Record) IsDetour() bool {
	repair, isKnown := Find(record.Repair)
	return isKnown && repair.IsTemporary && record.State == StateDone
}

// LeftToDo returns an instruction for the user after all attempts to restore the previous setting have
// failed. Otherwise, it returns an empty string.
func (record Record) LeftToDo() string {
	if record.Reason != ReasonNotRestored {
		return ""
	}
	repair, _ := Find(record.Repair)
	return repair.leftToDo
}

// Undoable returns the repair that is undone without a record ID: the latest repair, or a temporary repair
// that is still in effect. It ignores other older repairs, because the user would not expect a change that
// was made weeks ago to be undone. The records must be sorted with the latest first.
func Undoable(records []Record) (Record, bool) {
	for index, record := range records {
		if index == 0 && record.CanBeUndone() || record.IsDetour() {
			return record, true
		}
	}
	return Record{}, false
}

// recordFile matches the names of the record files. The names begin with the time, so their alphabetical
// order is chronological.
var recordFile = regexp.MustCompile(`^\d{8}T\d{6}-[a-z_0-9]+\.json$`)

func newRecordID(now time.Time, repair ID) string {
	return now.UTC().Format("20060102T150405") + "-" + string(repair)
}

type store struct{ directory string }

func (store store) write(record Record) error {
	err := os.MkdirAll(store.directory, 0o700)
	if err != nil {
		return err
	}
	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFile(filepath.Join(store.directory, record.ID+".json"), append(content, '\n'))
}

// read returns the latest record first. It skips unreadable files, because a damaged file must not prevent
// the next repair.
func (store store) read() ([]Record, error) {
	entries, err := os.ReadDir(store.directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Deriba cannot read the records of its repairs: %w", err)
	}
	var records []Record
	for _, entry := range slices.Backward(entries) {
		if !recordFile.MatchString(entry.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(store.directory, entry.Name()))
		if err != nil {
			continue
		}
		var record Record
		if json.Unmarshal(content, &record) == nil && record.ID+".json" == entry.Name() && record.isKnown() {
			records = append(records, record)
		}
	}
	return records, nil
}

const keptRecords = 200

// removeOld removes the oldest completed records beyond keptRecords.
func (store store) removeOld() {
	records, err := store.read()
	if err != nil || len(records) <= keptRecords {
		return
	}
	for _, record := range records[keptRecords:] {
		if record.State != StateWorking && !record.IsDetour() {
			// The error is ignored, because removeOld runs again after the next repair.
			_ = os.Remove(filepath.Join(store.directory, record.ID+".json"))
		}
	}
}

// ErrBusy is returned while another repair is running.
var ErrBusy = errors.New("Deriba has not finished another repair")

// lock ensures that only one process changes the settings. The operating system releases the lock when the
// process exits, also after a crash.
func (store store) lock() (release func(), err error) { return store.lockFile("lock") }

// lockFile returns ErrBusy if another process holds the lock with this name.
func (store store) lockFile(name string) (release func(), err error) {
	err = os.MkdirAll(store.directory, 0o700)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(store.directory, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

func oneLine(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}
