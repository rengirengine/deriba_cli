package recorder

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

type savedLog []savedFile

type savedFile struct {
	name    string
	content []byte
}

// TestACutLogGivesTheSameRecords truncates the log within lines and after them, as a crash can. Another
// recorder then receives the batches that are missing from the log. Its records, history and silences must
// match those of a recorder that did not crash. The history and the silences of the newest file are missing
// and must be derived from the log. Those of the earlier file exist, because they are synced to disk before a
// new file begins.
func TestACutLogGivesTheSameRecords(t *testing.T) {
	batches := storyBatches()
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batches...)
	closeRecorder(t, recorder)
	wantRecords := resultsOf(t, readRecords(t, directory))
	wantHistory := describeHistory(t, directory)
	wantSilences := resultsOf(t, readSilences(t, directory))
	cuts := readLog(t, directory).cuts()
	if testing.Short() {
		cuts = everyFifth(cuts)
	}
	for _, cut := range cuts {
		t.Run(cut.describe(), func(t *testing.T) {
			t.Parallel()
			directory := t.TempDir()
			if len(cut) == 2 {
				recordFirstHour(t, directory, batches)
			}
			cut.write(t, directory)
			remaining, restartedAt := cut.batchesAfter(batches)
			recorder := open(t, directory, restartedAt)
			start(t, recorder, storyTargets(), restartedAt)
			receive(t, recorder, remaining...)
			closeRecorder(t, recorder)
			requireSameLines(t, "the records", resultsOf(t, readRecords(t, directory)), wantRecords)
			requireSameLines(t, "the history", describeHistory(t, directory), wantHistory)
			requireSameLines(t, "the silences", resultsOf(t, readSilences(t, directory)), wantSilences)
		})
	}
}

func recordFirstHour(t *testing.T, directory string, batches []storyBatch) {
	t.Helper()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	for _, batch := range batches {
		if batch.receivedAt.Hour() == storyStart.Hour() {
			receive(t, recorder, batch)
		}
	}
	closeRecorder(t, recorder)
}

func everyFifth(cuts []savedLog) []savedLog {
	var chosen []savedLog
	for index := 0; index < len(cuts); index += 5 {
		chosen = append(chosen, cuts[index])
	}
	return chosen
}

func readLog(t *testing.T, directory string) savedLog {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("got the files %q and the error %v, want two files", paths, err)
	}
	var log savedLog
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log = append(log, savedFile{name: filepath.Base(path), content: content})
	}
	return log
}

// cuts returns the truncated logs that a crash can leave. Each cut is after a line, before its line break or
// in its middle. Most lines contain two pings, and only every tenth of them is cut. The first two lines of a
// file are never cut, because they are written before the file is renamed to its final name.
func (log savedLog) cuts() []savedLog {
	var cuts []savedLog
	for index, file := range log {
		position := 0
		for lineNumber, line := range bytes.SplitAfter(file.content, []byte("\n")) {
			isOrdinary := bytes.HasPrefix(line, []byte(`{"from"`)) && lineNumber%10 > 0
			if lineNumber >= 2 && len(line) > 0 && !isOrdinary {
				for _, length := range []int{len(line) / 2, len(line) - 1, len(line)} {
					last := savedFile{name: file.name, content: file.content[:position+length]}
					cuts = append(cuts, append(append(savedLog{}, log[:index]...), last))
				}
			}
			position += len(line)
		}
	}
	return cuts
}

func (log savedLog) describe() string {
	last := log[len(log)-1]
	return fmt.Sprintf("%s after %d bytes", last.name, len(last.content))
}

func (log savedLog) write(t *testing.T, directory string) {
	t.Helper()
	logDirectory := filepath.Join(directory, "pings")
	err := os.MkdirAll(logDirectory, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range log {
		err := os.WriteFile(filepath.Join(logDirectory, file.name), file.content, 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
}

// batchesAfter returns the batches whose last line is not in the log, and the latest time that the log
// contains. A recorder that restarts at this time does not record a pause.
func (log savedLog) batchesAfter(batches []storyBatch) ([]storyBatch, time.Time) {
	latest := storyStart
	completeCount := 0
	for _, file := range log {
		codec := pinglog.NewCodec()
		for line := range bytes.SplitSeq(file.content, []byte("\n")) {
			decoded, err := codec.Decode(line)
			if err != nil {
				continue
			}
			for _, observation := range decoded.Observations {
				if pause, isPause := observation.(sampler.Pause); isPause {
					latest = pause.EndedAt
				}
			}
			if !decoded.CompleteUntil.IsZero() {
				latest = decoded.CompleteUntil
				completeCount++
			}
		}
	}
	return batches[completeCount:], latest
}
