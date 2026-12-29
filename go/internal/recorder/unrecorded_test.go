package recorder

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// silenceSince returns the identity of an ongoing silence of the office.
func silenceSince(second int) string {
	return fmt.Sprintf("silence of Office from %.3f until now", pinglog.UnixSeconds(atSecond(second)))
}

func minuteFrom(second int) string {
	return fmt.Sprintf("minute %d", atSecond(second).Unix())
}

// requireUnrecorded compares the unrecorded measurements with the identities of the expected records.
func requireUnrecorded(t *testing.T, directory string, wantKnownUntil time.Time, want ...string) Unrecorded {
	t.Helper()
	unrecorded, err := ReadUnrecorded(directory)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, record := range unrecorded.Records {
		got = append(got, pinglog.ResultIdentity(record))
	}
	if !slices.Equal(got, want) || !unrecorded.KnownUntil.Equal(wantKnownUntil) {
		t.Errorf("got the records %q until %v, want %q until %v", got, unrecorded.KnownUntil, want, wantKnownUntil)
	}
	return unrecorded
}

// In the story, the office stops responding at second 120. The recorder writes this 60 seconds later, at the
// same time as the second log file begins.
func TestAReaderKnowsWhatIsNotRecordedYet(t *testing.T) {
	directory := t.TempDir()
	requireUnrecorded(t, directory, time.Time{})
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	received := 0
	receiveUntil := func(second int) {
		t.Helper()
		batches := batchesUntil(second)
		receive(t, recorder, batches[received:]...)
		received = len(batches)
	}
	receiveUntil(126)
	requireUnrecorded(t, directory, atSecond(126), minuteFrom(120))
	receiveUntil(131)
	unrecorded := requireUnrecorded(t, directory, atSecond(131), silenceSince(120), minuteFrom(120))
	minute := unrecorded.Minutes[0]
	if minute.Targets[0].Lost != 3 || minute.Targets[1].Sent != 3 || minute.Targets[1].Lost != 0 {
		t.Errorf("the minute that is not over contains %+v", minute.Targets)
	}
	receiveUntil(191)
	requireUnrecorded(t, directory, atSecond(191), silenceSince(120), minuteFrom(180))
	receiveUntil(206)
	requireUnrecorded(t, directory, atSecond(206), minuteFrom(180))
	closeRecorder(t, recorder)
	requireUnrecorded(t, directory, atSecond(206), minuteFrom(180))
}

func TestAReaderOfADamagedLog(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(131)...)
	path := filepath.Join(directory, "pings", logFileNames(t, directory)[0])
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(content []byte) {
		t.Helper()
		err := os.WriteFile(path, content, 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
	lines := bytes.SplitAfter(bytes.TrimSpace(content), []byte("\n"))
	last := len(lines) - 1
	// This simulates that the recorder is still writing the last line.
	write(slices.Concat(bytes.Join(lines[:last], nil), lines[last][:len(lines[last])/2]))
	requireUnrecorded(t, directory, atSecond(126), minuteFrom(120))
	write(slices.Concat(lines[0], []byte(impossibleState), bytes.Join(lines[2:], nil)))
	requireUnrecorded(t, directory, time.Time{})
	write(lines[0])
	requireUnrecorded(t, directory, time.Time{})
	write(content)
	changeLog(t, directory, fmt.Sprintf(`"builder_version":%d`, record.StateVersion), `"builder_version":9`)
	requireUnrecorded(t, directory, time.Time{})
	if got := logFileNames(t, directory); len(got) != 1 {
		t.Errorf("the reader left the files %q, want one file", got)
	}
}

func TestAReaderReadsWhileTheRecorderWrites(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	finished := make(chan error)
	go func() {
		var problems []error
		for _, batch := range storyBatches() {
			problems = append(problems, recorder.Receive(batch.Batch, batch.receivedAt))
		}
		finished <- errors.Join(problems...)
	}()
	knownUntil := time.Time{}
	for isRecording := true; isRecording; {
		select {
		case problem := <-finished:
			isRecording = false
			if problem != nil {
				t.Fatal(problem)
			}
		default:
		}
		unrecorded, err := ReadUnrecorded(directory)
		if err != nil {
			t.Fatal(err)
		}
		if unrecorded.KnownUntil.Before(knownUntil) {
			t.Fatalf("the reader knew the time until %v, and later only until %v", knownUntil, unrecorded.KnownUntil)
		}
		knownUntil = unrecorded.KnownUntil
	}
	closeRecorder(t, recorder)
	if !knownUntil.Equal(atSecond(1496)) {
		t.Errorf("the reader knows the time until %v, want %v", knownUntil, atSecond(1496))
	}
}
