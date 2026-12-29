package recorder

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

// setClockBack returns the batch that is sent when a clock that was fast by ahead is corrected.
func setClockBack(second int, ahead time.Duration) storyBatch {
	corrected := atSecond(second)
	batch := storyBatch{receivedAt: corrected.Add(time.Second)}
	batch.Observations = []sampler.Observation{sampler.ClockSetBack{From: corrected.Add(ahead), To: corrected}}
	batch.CompleteUntil = corrected
	return batch
}

func copyDirectory(t *testing.T, source string, destination string) {
	t.Helper()
	err := os.RemoveAll(destination)
	if err != nil {
		t.Fatal(err)
	}
	err = os.CopyFS(destination, os.DirFS(source))
	if err != nil {
		t.Fatal(err)
	}
}

// A server already has the records of some minutes when the computer loses them. The clock was fast for the
// first 90 seconds. Consequently, the current time is lower than the numbers in use. Clients that continue
// after the last number they received must still receive each new record.
func TestTheNumbersGrowAfterRecordsAreLost(t *testing.T) {
	tests := []struct {
		name string
		// ahead is the time by which the clock was fast.
		ahead time.Duration
		// silentUntil is the end of an outage that begins after the clock was corrected. It determines whether the
		// silence archive contains a number that is ahead of the clock.
		silentUntil int
		loseRecords func(t *testing.T, directory string, olderCopy string)
	}{
		{
			name:        "somebody deletes the log",
			ahead:       365 * 24 * time.Hour,
			silentUntil: 200,
			loseRecords: func(t *testing.T, directory string, _ string) { deleteLog(t, directory) },
		},
		{
			name:        "somebody deletes the log, and the last number of the archives is not ahead",
			ahead:       15 * time.Minute,
			silentUntil: 90,
			loseRecords: func(t *testing.T, directory string, _ string) { deleteLog(t, directory) },
		},
		{
			name:        "somebody restores an older copy",
			ahead:       365 * 24 * time.Hour,
			silentUntil: 90,
			loseRecords: func(t *testing.T, directory string, olderCopy string) { copyDirectory(t, olderCopy, directory) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			recorder := open(t, directory, storyStart)
			start(t, recorder, storyTargets(), storyStart)
			receive(t, recorder, shifted(answersFrom(0, 90), test.ahead)...)
			receive(t, recorder, setClockBack(90, test.ahead))
			receive(t, recorder, silenceFrom(90, test.silentUntil)...)
			receive(t, recorder, answersFrom(test.silentUntil, 300)...)
			olderCopy := filepath.Join(t.TempDir(), "copy")
			copyDirectory(t, directory, olderCopy)
			receive(t, recorder, answersFrom(300, 600)...)
			closeRecorder(t, recorder)
			known, _ := readLinesOf(t, directory)

			test.loseRecords(t, directory, olderCopy)
			recorder = open(t, directory, atSecond(610))
			start(t, recorder, storyTargets(), atSecond(610))
			receive(t, recorder, answersFrom(610, 900)...)
			closeRecorder(t, recorder)
			requireNewNumbersAfter(t, directory, known)
		})
	}
}

// requireNewNumbersAfter checks that all new records in the log have higher numbers than the known ones.
func requireNewNumbersAfter(t *testing.T, directory string, known []pinglog.RecordLine) {
	t.Helper()
	lastKnownNumber := known[len(known)-1].Number
	records, _ := readLinesOf(t, directory)
	newCount := 0
	for _, record := range records {
		isKnown := slices.ContainsFunc(known, func(earlier pinglog.RecordLine) bool {
			return string(earlier.Text) == string(record.Text)
		})
		if isKnown {
			continue
		}
		newCount++
		if record.Number <= lastKnownNumber {
			t.Errorf("the new record %s does not follow the number %d", record.Text, lastKnownNumber)
		}
	}
	if newCount < 5 {
		t.Errorf("got %d new records, want those of several minutes", newCount)
	}
}

// The recorder restarts after the copy was made and before it is restored. The gap of this restart is lost as
// well. The new numbers can be lower than the lost ones, but they must be different.
func TestAnOlderCopyDoesNotRepeatNumbers(t *testing.T) {
	const ahead = 365 * 24 * time.Hour
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, shifted(answersFrom(0, 90), ahead)...)
	receive(t, recorder, setClockBack(90, ahead))
	receive(t, recorder, answersFrom(90, 300)...)
	closeRecorder(t, recorder)
	olderCopy := filepath.Join(t.TempDir(), "copy")
	copyDirectory(t, directory, olderCopy)
	measureFrom := func(from int, until int) {
		recorder := open(t, directory, atSecond(from))
		start(t, recorder, storyTargets(), atSecond(from))
		receive(t, recorder, answersFrom(from, until)...)
		closeRecorder(t, recorder)
	}
	measureFrom(310, 600)
	textOfNumber := map[int64]string{}
	known, _ := readLinesOf(t, directory)
	for _, record := range known {
		textOfNumber[record.Number] = string(record.Text)
	}

	copyDirectory(t, olderCopy, directory)
	measureFrom(610, 900)
	records, _ := readLinesOf(t, directory)
	newCount := 0
	for _, record := range records {
		text, isKnown := textOfNumber[record.Number]
		if !isKnown {
			newCount++
		} else if text != string(record.Text) {
			t.Errorf("the number %d returned with another content: %s", record.Number, record.Text)
		}
	}
	if newCount < 5 {
		t.Errorf("got %d new records, want those of several minutes", newCount)
	}
}

// The recorder cannot number its first record while the disk is full. The gap must be kept for the next
// attempt.
func TestAFailedStartKeepsTheGapInTheNumbers(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart.Add(24*time.Hour))
	start(t, recorder, storyTargets(), storyStart.Add(24*time.Hour))
	closeRecorder(t, recorder)
	deleteLog(t, directory)
	recorder = open(t, directory, storyStart)
	defer closeRecorder(t, recorder)
	lastNumber := recorder.LastRecordNumber()
	// This file prevents the recorder from creating the directory of the log.
	blocker := filepath.Join(directory, "pings")
	err := os.WriteFile(blocker, nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	err = recorder.startFileWhenDue(storyStart)
	if err == nil {
		t.Fatal("the recorder started a file without a directory")
	}
	err = os.Remove(blocker)
	if err != nil {
		t.Fatal(err)
	}
	start(t, recorder, storyTargets(), storyStart)
	records, _ := readLinesOf(t, directory)
	if records[0].Number <= lastNumber+smallestGap {
		t.Errorf("the first number is %d, want a gap after %d", records[0].Number, lastNumber)
	}
}

func TestOnlyUncertainNumbersNeedAGap(t *testing.T) {
	now := storyStart.UnixMilli()
	tests := []struct {
		name             string
		lastNumber       int64
		lastLoggedNumber int64
		// wantAfter is the number after which the gap begins, or 0 if there is no gap.
		wantAfter int64
	}{
		{name: "a new data directory"},
		{name: "an ordinary start", lastNumber: now - 1, lastLoggedNumber: now - 1},
		{name: "a start in the millisecond of the last record", lastNumber: now, lastLoggedNumber: now},
		{name: "numbers that are ahead of the clock", lastNumber: now + 5, lastLoggedNumber: now + 5, wantAfter: now + 5},
		{name: "a deleted log", lastNumber: now - 10*time.Hour.Milliseconds(), wantAfter: now},
		{name: "a deleted log with numbers that were ahead", lastNumber: now + 9, wantAfter: now + 9},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := map[int64]bool{}
			for range 20 {
				number := smallestNumberAfter(test.lastNumber, test.lastLoggedNumber, storyStart)
				got[number] = true
				isInGap := number >= test.wantAfter+smallestGap && number < test.wantAfter+2*smallestGap
				if (test.wantAfter == 0 && number != 0) || (test.wantAfter != 0 && !isInGap) {
					t.Errorf("got the number %d after %d", number, test.wantAfter)
				}
			}
			isRandom := len(got) > 1
			if isRandom != (test.wantAfter != 0) {
				t.Errorf("20 starts got %d different numbers", len(got))
			}
		})
	}
}
