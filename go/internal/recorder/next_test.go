package recorder

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deriba/internal/pinglog"
)

// recordMinutes records count minutes, starting at the given second of the story.
func recordMinutes(t *testing.T, recorder *Recorder, second int, count int) {
	t.Helper()
	receive(t, recorder, answersFrom(second, second+60*count+5)...)
}

func numbersOf(records []pinglog.RecordLine) []int64 {
	var numbers []int64
	for _, record := range records {
		numbers = append(numbers, record.Number)
	}
	return numbers
}

// readAll calls Next until it receives the record with the number last. It returns the numbers of the records
// in the order in which they were received.
func readAll(t *testing.T, recorder *Recorder, after int64, last int64) []int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var numbers []int64
	for after < last {
		answer, err := recorder.Next(ctx, after)
		if err != nil || len(answer.Records) == 0 || answer.RecordsAreMissing {
			t.Errorf("got %+v and the error %v after the record %d", answer, err, after)
			return numbers
		}
		numbers = append(numbers, numbersOf(answer.Records)...)
		after = numbers[len(numbers)-1]
	}
	return numbers
}

func logNumbers(t *testing.T, directory string) []int64 {
	t.Helper()
	var numbers []int64
	for _, record := range readRecords(t, directory) {
		numbers = append(numbers, int64(record["record_number"].(float64)))
	}
	return numbers
}

// The first records are read from the log, because only the newest ones are in memory. Some readers start
// while the recorder is still writing.
func TestEachReaderGetsEachRecordOnce(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	recordMinutes(t, recorder, 0, recentRecordCount+20)
	const last = (recentRecordCount + 20) * 60
	var readers sync.WaitGroup
	numbers := make([][]int64, 4)
	lastNumber := atSecond(last + 60*60).UnixMilli()
	for index := range numbers {
		readers.Go(func() {
			numbers[index] = readAll(t, recorder, 0, lastNumber)
		})
	}
	recordMinutes(t, recorder, last+5, 61)
	readers.Wait()
	closeRecorder(t, recorder)
	want := logNumbers(t, directory)
	for _, got := range numbers {
		if len(got) == 0 || !slices.Equal(got, want[:len(got)]) || got[len(got)-1] < lastNumber {
			t.Errorf("got %d records that differ from the %d records of the log", len(got), len(want))
		}
	}
	// A new recorder loads only the newest file into memory.
	recorder = open(t, directory, atSecond(20000))
	defer closeRecorder(t, recorder)
	for _, start := range []int{0, 1, 77, len(want) - 2, len(want) - 1} {
		got := readAll(t, recorder, want[start], want[len(want)-1])
		if !slices.Equal(got, want[start+1:]) {
			t.Errorf("got %d records after the record %d, want %d", len(got), start, len(want)-start-1)
		}
	}
}

func TestNextWaitsForARecord(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	recordMinutes(t, recorder, 0, 1)
	numbers := logNumbers(t, directory)
	last := numbers[len(numbers)-1]
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	answer, err := recorder.Next(ctx, last)
	if err != nil || len(answer.Records) > 0 {
		t.Fatalf("got %+v and the error %v, want nothing at the end of the wait", answer, err)
	}
	answers := make(chan Answer)
	go func() {
		// If Next fails, the empty answer makes the check below fail.
		answer, _ := recorder.Next(t.Context(), last)
		answers <- answer
	}()
	recordMinutes(t, recorder, 65, 1)
	answer = <-answers
	if len(answer.Records) != 1 || answer.Records[0].Number <= last {
		t.Errorf("got the records %v after %d, want one", numbersOf(answer.Records), last)
	}
}

func TestNextSaysThatRecordsAreMissing(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	recordMinutes(t, recorder, 0, 200)
	closeRecorder(t, recorder)
	numbers := logNumbers(t, directory)
	paths, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	err = os.Remove(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	recorder = open(t, directory, atSecond(12100))
	defer closeRecorder(t, recorder)
	answer, err := recorder.Next(t.Context(), numbers[1])
	if err != nil || !answer.RecordsAreMissing || len(answer.Records) == 0 {
		t.Errorf("got %d records, missing: %v, error: %v", len(answer.Records), answer.RecordsAreMissing, err)
	}
	// This number belongs to a deleted log.
	answer, err = recorder.Next(t.Context(), numbers[len(numbers)-1]+1000)
	if err != nil || !answer.RecordsAreMissing || len(answer.Records) == 0 {
		t.Errorf("got %d records, missing: %v, error: %v", len(answer.Records), answer.RecordsAreMissing, err)
	}
}

// A record that is published between the two steps of Next must end its wait. Otherwise, the reader would
// wait another minute for the next record.
func TestNextNeverMissesARecord(t *testing.T) {
	recorder := open(t, t.TempDir(), storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	last := recorder.lastNumber
	random := rand.New(rand.NewPCG(1, 1))
	for range 50000 {
		next := pinglog.RecordLine{Number: last + 1}
		delay := random.IntN(60)
		var isStarted atomic.Bool
		published := make(chan struct{})
		go func() {
			for !isStarted.Load() || delay > 0 {
				if isStarted.Load() {
					delay--
				}
			}
			recorder.published.add(next)
			close(published)
		}()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		isStarted.Store(true)
		answer, err := recorder.Next(ctx, last)
		cancel()
		<-published
		if err != nil || len(answer.Records) != 1 {
			t.Fatalf("got %+v and the error %v although the record %d was published", answer, err, next.Number)
		}
		last = next.Number
	}
}

// The daemon requests records for months without a restart.
func TestNextUsesLittleMemoryAndFewFiles(t *testing.T) {
	recorder := open(t, t.TempDir(), storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	recordMinutes(t, recorder, 0, recentRecordCount+30)
	if count := len(recorder.published.records); count > recentRecordCount {
		t.Errorf("%d records are in the memory, want at most %d", count, recentRecordCount)
	}
	before := countOpenFiles(t)
	for range 40 {
		_, err := recorder.Next(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	if after := countOpenFiles(t); after > before+10 {
		t.Errorf("40 calls of Next left %d files open", after-before)
	}
}

func countOpenFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skip(err)
	}
	return len(entries)
}

// Waiting readers receive the new targets immediately.
func TestAReaderGetsTheNewTargets(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, answersFrom(0, 30)...)
	numbers := logNumbers(t, directory)
	targets := storyTargets()
	targets[1].Host = "other.example.com"
	start(t, recorder, targets, atSecond(31))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	answer, err := recorder.Next(ctx, numbers[len(numbers)-1])
	if err != nil || len(answer.Records) != 1 || decodeFreely(t, answer.Records[0].Text).kind() != pinglog.KindTargets {
		t.Errorf("got %+v and the error %v, want the record of the targets", answer, err)
	}
	silences := readSilences(t, directory)
	if silences[len(silences)-1].kind() != pinglog.KindTargets {
		t.Error("the archive of the silences lacks the new targets")
	}
}

// Two readers share the same lines. If one of them appends a line break, the line of the other one must not
// change.
func TestReadersDoNotChangeTheLinesOfOthers(t *testing.T) {
	recorder := open(t, t.TempDir(), storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	recordMinutes(t, recorder, 0, 10)
	first, err := recorder.Next(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := recorder.Next(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for index := range first.Records {
		line := append(first.Records[index].Text, '\n')
		_ = append(second.Records[index].Text, ',')
		if line[len(line)-1] != '\n' {
			t.Fatalf("the second reader changed the line %d of the first one", index)
		}
	}
}
