package recorder

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"deriba/internal/pinglog"
)

// disk simulates the state of a disk after a power failure. Changes to a file since its latest sync are lost,
// as are changes to file names since the latest sync of the directory.
type disk struct {
	t         *testing.T
	directory string
	recorder  *Recorder
	// contents contains the synced content of each file by its inode number.
	contents map[uint64][]byte
	// names contains the inode numbers of the files whose names are synced.
	names    map[string]uint64
	failures []powerFailure
}

// powerFailure is the state after a power failure at one point of the story.
type powerFailure struct {
	files map[string][]byte
	// published contains the numbers of the records that a reader may have received.
	published []int64
	// nextBatch is the index of the first batch that the recorder has not received.
	nextBatch int
}

func newDisk(t *testing.T) *disk {
	return &disk{
		t:         t,
		directory: t.TempDir(),
		contents:  map[uint64][]byte{},
		names:     map[string]uint64{},
	}
}

func fileNumberOf(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}

// sync replaces the real sync (see safefile.Sync).
func (disk *disk) sync(file *os.File) error {
	disk.requireRules()
	path := file.Name()
	info, err := os.Stat(path)
	if err != nil {
		disk.t.Fatal(err)
	}
	if !info.IsDir() {
		content, err := os.ReadFile(path)
		if err != nil {
			disk.t.Fatal(err)
		}
		disk.contents[fileNumberOf(disk.t, path)] = content
		return nil
	}
	maps.DeleteFunc(disk.names, func(name string, _ uint64) bool { return filepath.Dir(name) == path })
	entries, err := os.ReadDir(path)
	if err != nil {
		disk.t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			name := filepath.Join(path, entry.Name())
			disk.names[name] = fileNumberOf(disk.t, name)
		}
	}
	return nil
}

// requireRules checks that records are published only after they are synced, and that the directory is
// locked.
func (disk *disk) requireRules() {
	disk.t.Helper()
	if disk.recorder == nil {
		return
	}
	var log bytes.Buffer
	for name, number := range disk.names {
		if filepath.Base(filepath.Dir(name)) == "pings" {
			log.Write(disk.contents[number])
		}
	}
	for _, record := range disk.recorder.published.records {
		if !bytes.Contains(log.Bytes(), record.Text) {
			disk.t.Fatalf("a reader can get the record %s before it is safe", record.Text)
		}
	}
	_, err := lockDirectory(disk.directory)
	if !errors.Is(err, ErrLocked) {
		disk.t.Fatalf("the recorder is not finished, but its lock returned the error %v", err)
	}
}

func (disk *disk) failAt(nextBatch int) {
	failure := powerFailure{files: map[string][]byte{}, nextBatch: nextBatch}
	for name, number := range disk.names {
		relative, err := filepath.Rel(disk.directory, name)
		if err != nil {
			disk.t.Fatal(err)
		}
		// The content is empty if only the name was synced.
		failure.files[relative] = disk.contents[number]
	}
	failure.published = numbersOf(disk.recorder.published.records)
	disk.failures = append(disk.failures, failure)
}

// TestAPowerFailureLosesNoRecord simulates a power failure after each batch of the story. Readers may already
// have received some records. The next recorder must find all of them in the log, and the silence archive
// must agree with the log.
func TestAPowerFailureLosesNoRecord(t *testing.T) {
	disk := newDisk(t)
	options := testOptions(disk.directory)
	options.Sync = disk.sync
	recorder, err := Open(options, storyStart)
	if err != nil {
		t.Fatal(err)
	}
	disk.recorder = recorder
	start(t, recorder, storyTargets(), storyStart)
	batches := storyBatches()
	for index, batch := range batches {
		receive(t, recorder, batch)
		disk.requireRules()
		if !testing.Short() || index%5 == 0 {
			disk.failAt(index + 1)
		}
	}
	closeRecorder(t, recorder)
	for _, failure := range disk.failures {
		t.Run(fmt.Sprintf("after %d reports", failure.nextBatch), func(t *testing.T) {
			t.Parallel()
			failure.requireAllRecords(t, batches)
		})
	}
}

func (failure powerFailure) requireAllRecords(t *testing.T, batches []storyBatch) {
	t.Helper()
	directory := t.TempDir()
	for name, content := range failure.files {
		path := filepath.Join(directory, name)
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = os.WriteFile(path, content, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	restartedAt := batches[failure.nextBatch-1].receivedAt
	recorder := open(t, directory, restartedAt)
	start(t, recorder, storyTargets(), restartedAt)
	receive(t, recorder, batches[failure.nextBatch:]...)
	closeRecorder(t, recorder)
	numbers := logNumbers(t, directory)
	for _, number := range failure.published {
		if !slices.Contains(numbers, number) {
			t.Errorf("the log does not contain the record %d any more", number)
		}
	}
	inLog := describeKinds(silencesOf(readRecords(t, directory)))
	inArchive := describeKinds(silencesOf(readSilences(t, directory)))
	if inLog != inArchive {
		t.Errorf("the archive contains %q, the log contains %q", inArchive, inLog)
	}
}

func silencesOf(records []loggedRecord) []loggedRecord {
	return slices.DeleteFunc(records, func(record loggedRecord) bool {
		return record.kind() != pinglog.KindSilence
	})
}
