package recorder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"deriba/internal/pinglog"
)

// refuseFiles prevents new files from being created in a directory. The returned function permits them again.
func refuseFiles(t *testing.T, path string) func() {
	t.Helper()
	err := os.Chmod(path, 0o555)
	if err != nil {
		t.Fatal(err)
	}
	allow := func() {
		err := os.Chmod(path, 0o755)
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(allow)
	return allow
}

// receiveWithProblems returns the number of batches that led to an error.
func receiveWithProblems(recorder *Recorder, batches ...storyBatch) int {
	problemCount := 0
	for _, batch := range batches {
		err := recorder.Receive(batch.Batch, batch.receivedAt)
		if err != nil {
			problemCount++
		}
	}
	return problemCount
}

// The recorder continues to write to the old file as long as a new file cannot be created.
func TestTheRecorderContinuesWithoutANewFile(t *testing.T) {
	batches := storyBatches()
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batches[:30]...)
	allow := refuseFiles(t, filepath.Join(directory, "pings"))
	problemCount := receiveWithProblems(recorder, batches[30:60]...)
	if problemCount == 0 || problemCount == 30 {
		t.Errorf("%d of 30 calls returned an error, want those after the hour", problemCount)
	}
	allow()
	receive(t, recorder, batches[60:]...)
	closeRecorder(t, recorder)
	requireKinds(t, readRecords(t, directory), "silence of office.example.com until <nil>, silence of office.example.com until answer, pause by sleep")
	files := 0
	for _, record := range readRecords(t, directory) {
		if record.kind() == pinglog.KindFileStarted {
			files++
		}
	}
	if files != 2 {
		t.Errorf("got %d files, want 2", files)
	}
}

// The first call of Start returns an error that occurred in Open, but the recorder measures nevertheless.
func TestTheHistoryCanBeRefusedAtTheStart(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(130)...)
	closeRecorder(t, recorder)
	err := os.RemoveAll(filepath.Join(directory, "history"))
	if err != nil {
		t.Fatal(err)
	}
	allow := refuseFiles(t, directory)
	recorder = open(t, directory, atSecond(130))
	err = recorder.Start(storyTargets(), atSecond(130))
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("got the error %v, want the refused history", err)
	}
	allow()
	start(t, recorder, storyTargets(), atSecond(131))
	receive(t, recorder, answersFrom(135, 300)...)
	closeRecorder(t, recorder)
	requireMinuteCount(t, directory, 4)
}

func changeModes(t *testing.T, directory string, mode fs.FileMode) {
	t.Helper()
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		return os.Chmod(path, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The silence file cannot be written during an outage. The silence must be in the file afterward, even if no
// other silence follows.
func TestARefusedSilenceIsNotLost(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	batches := storyBatches()
	receive(t, recorder, batches[:30]...)
	silences := filepath.Join(directory, "silences")
	changeModes(t, silences, 0o444)
	allow := refuseFiles(t, silences)
	problemCount := receiveWithProblems(recorder, batches[30:60]...)
	if problemCount == 0 {
		t.Error("the recorder did not return an error while the disk refused the file")
	}
	allow()
	changeModes(t, silences, 0o644)
	closeRecorder(t, recorder)
	inLog := describeKinds(readRecords(t, directory))
	inArchive := describeKinds(readSilences(t, directory))
	if inLog != inArchive || inLog == "" {
		t.Errorf("the archive contains %q, the log contains %q", inArchive, inLog)
	}
}

// The history cannot be written for some minutes. These minutes must be written later.
func TestTheHistoryGetsItsRefusedMinutes(t *testing.T) {
	batches := storyBatches()
	record := func(refused []storyBatch, later []storyBatch) (string, int) {
		directory := t.TempDir()
		recorder := open(t, directory, storyStart)
		start(t, recorder, storyTargets(), storyStart)
		receive(t, recorder, batches[:len(batches)-len(refused)-len(later)]...)
		changeModes(t, filepath.Join(directory, "history"), 0o444)
		problemCount := receiveWithProblems(recorder, refused...)
		changeModes(t, filepath.Join(directory, "history"), 0o644)
		receive(t, recorder, later...)
		closeRecorder(t, recorder)
		return describeHistory(t, directory), problemCount
	}
	want, _ := record(nil, nil)
	for name, parts := range map[string][2][]storyBatch{
		"in the middle": {batches[20:40], batches[40:]},
		"at the end":    {batches[40:], nil},
	} {
		got, problemCount := record(parts[0], parts[1])
		if problemCount == 0 {
			t.Errorf("%s: the recorder did not return an error while the disk refused the history", name)
		}
		requireSameLines(t, "the histories", got, want)
	}
}
