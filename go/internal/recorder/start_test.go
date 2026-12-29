package recorder

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/record"
)

func TestAnotherVersionStartsAnotherFile(t *testing.T) {
	batches := storyBatches()
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batches...)
	closeRecorder(t, recorder)
	want := resultsOf(t, readRecords(t, directory))

	directory = t.TempDir()
	recorder = open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batches[:30]...)
	closeRecorder(t, recorder)
	restartedAt := batches[29].CompleteUntil
	options := testOptions(directory)
	options.RetroVersion = "1.1.0"
	recorder, err := Open(options, restartedAt)
	if err != nil {
		t.Fatal(err)
	}
	start(t, recorder, storyTargets(), restartedAt)
	receive(t, recorder, batches[30:]...)
	closeRecorder(t, recorder)
	records := readRecords(t, directory)
	var versions []string
	for _, record := range records {
		if record.kind() == pinglog.KindFileStarted {
			versions = append(versions, record["retro_version"].(string))
		}
	}
	if !slices.Equal(versions, []string{"1.0.0", "1.1.0", "1.1.0"}) {
		t.Errorf("got files of the versions %q", versions)
	}
	requireSameLines(t, "the records", resultsOf(t, records), want)
}

// impossibleState contains a pending lost ping whose minute is not open.
var impossibleState = fmt.Sprintf(`{"state_version":%d,"builder_version":%d,"state":{`, stateVersion, record.StateVersion) +
	`"targets":[{"target_identifier":"Office"}],` +
	`"builder":{` +
	`"now":"2026-03-02T07:57:00Z",` +
	`"minutes":[{"started_at":"2026-03-02T07:57:00Z","targets":{}}],` +
	`"targets":[{"identifier":"Office","held":[{"target_identifier":"Office","outcome":"lost","sent_at":"2026-03-02T07:50:00Z"}]}]` +
	`}}}` + "\n"

// If a damaged log made the start fail, each later start would fail as well.
func TestADamagedLogDoesNotPreventTheStart(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(100)...)
	closeRecorder(t, recorder)
	paths, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("got the files %q and the error %v, want one file", paths, err)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(content, []byte("\n"))
	const damagedLine = "{\"record_num\n"
	tests := []struct {
		name string
		// replacements contains the damaged lines by their positions.
		replacements map[int]string
		wantProblem  bool
	}{
		{name: "the first line is damaged", replacements: map[int]string{0: damagedLine}},
		{name: "the state is damaged", replacements: map[int]string{1: "\x00\x00\n"}},
		{name: "the state belongs to another version", replacements: map[int]string{1: "{\"state_version\":0}\n"}},
		{name: "the state is impossible", replacements: map[int]string{1: impossibleState, 2: damagedLine}, wantProblem: true},
		{name: "the targets are damaged", replacements: map[int]string{2: damagedLine}},
		{name: "a line of the pings is damaged", replacements: map[int]string{12: "\x00\n"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			damaged := slices.Clone(lines)
			for index, replacement := range test.replacements {
				damaged[index] = []byte(replacement)
			}
			directory := t.TempDir()
			savedLog{{name: filepath.Base(paths[0]), content: bytes.Join(damaged, nil)}}.write(t, directory)
			recorder := open(t, directory, atSecond(100))
			err := recorder.Start(storyTargets(), atSecond(100))
			if (err != nil) != test.wantProblem {
				t.Errorf("got the error %v", err)
			}
			receive(t, recorder, answersFrom(100, 300)...)
			closeRecorder(t, recorder)
			// The second result is ignored, because the log reports missing records if the first one is damaged.
			records, _ := readLogOf(t, directory)
			got := records[len(records)-1]["start_unix_seconds"]
			if got != pinglog.UnixSeconds(atSecond(180)) {
				t.Errorf("the last minute starts at %v, want %v", got, pinglog.UnixSeconds(atSecond(180)))
			}
			// The next recorder does not encounter the problem again.
			recorder = open(t, directory, atSecond(300))
			start(t, recorder, storyTargets(), atSecond(300))
			closeRecorder(t, recorder)
		})
	}
}

// changeLog replaces a string in the newest log file.
func changeLog(t *testing.T, directory string, old string, new string) {
	t.Helper()
	names := logFileNames(t, directory)
	path := filepath.Join(directory, "pings", names[len(names)-1])
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(content, []byte(old), []byte(new), 1)
	if bytes.Equal(changed, content) {
		t.Fatalf("%s does not contain %s", path, old)
	}
	err = os.WriteFile(path, changed, 0o644)
	if err != nil {
		t.Fatal(err)
	}
}

// If an update changes the calculation, the new version cannot continue the state of the old one. It must end
// the silences of the old version and record the time without a recorder as a pause.
func TestAnUpdateCanCalculateInAnotherWay(t *testing.T) {
	for field, version := range map[string]int{"state_version": stateVersion, "builder_version": record.StateVersion} {
		t.Run(field, func(t *testing.T) {
			directory := t.TempDir()
			recorder := open(t, directory, storyStart)
			start(t, recorder, storyTargets(), storyStart)
			receive(t, recorder, batchesUntil(195)...)
			closeRecorder(t, recorder)
			want := logNumbers(t, directory)
			changeLog(t, directory, fmt.Sprintf(`"%s":%d`, field, version), fmt.Sprintf(`"%s":9`, field))

			recorder = open(t, directory, atSecond(300))
			start(t, recorder, storyTargets(), atSecond(300))
			receive(t, recorder, answersFrom(300, 400)...)
			// Readers still receive the records of the old version.
			got := readAll(t, recorder, 0, want[len(want)-1])
			if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Errorf("got the records %v, want them to begin with %v", got, want)
			}
			closeRecorder(t, recorder)
			wantKinds := "silence of office.example.com until <nil>, silence of office.example.com until stop, pause by stop"
			requireKinds(t, readRecords(t, directory), wantKinds)
			requireKinds(t, readSilences(t, directory), "silence of office.example.com until <nil>, silence of office.example.com until stop")
		})
	}
}

// A new version can calculate an additional kind of record from the same lines. It must add only the records
// of this kind.
func TestAnUpdateAddsTheMissingRecords(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, storyBatches()...)
	closeRecorder(t, recorder)
	names := logFileNames(t, directory)
	newest := filepath.Join(directory, "pings", names[len(names)-1])
	content, err := os.ReadFile(newest)
	if err != nil {
		t.Fatal(err)
	}
	// The old version did not support pauses.
	lines := bytes.SplitAfter(content, []byte("\n"))
	lines = slices.DeleteFunc(lines, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"kind":"pause"`))
	})
	err = os.WriteFile(newest, bytes.Join(lines, nil), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	options := testOptions(directory)
	options.RetroVersion = "1.1.0"
	recorder, err = Open(options, atSecond(1500))
	if err != nil {
		t.Fatal(err)
	}
	start(t, recorder, storyTargets(), atSecond(1500))
	closeRecorder(t, recorder)
	counts := map[string]int{}
	pauseCount := 0
	for _, record := range readRecords(t, directory) {
		switch record.kind() {
		case pinglog.KindMinute:
			counts[fmt.Sprint(record["start_unix_seconds"])]++
		case pinglog.KindPause:
			pauseCount++
		}
	}
	for minute, count := range counts {
		if count != 1 {
			t.Errorf("the log contains the minute %s %d times", minute, count)
		}
	}
	if pauseCount != 1 {
		t.Errorf("the log contains %d pauses, want 1", pauseCount)
	}
}

// Log files become large over the years. The recorder must not keep their text in memory.
func TestTheRecorderForgetsTheTextOfItsFiles(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(150)...)
	closeRecorder(t, recorder)
	paths, err := filepath.Glob(filepath.Join(directory, "silences", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("got the files %q and the error %v, want one", paths, err)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	filler := fmt.Appendf(nil, "{\"record_number\":1,\"kind\":\"silence\",\"message\":\"%s\"}\n", bytes.Repeat([]byte("x"), 1000))
	const wantBytes = 12 << 20
	large := append(content, bytes.Repeat(filler, wantBytes/len(filler))...)
	err = os.WriteFile(paths[0], large, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	before := usedMemoryBytes()
	recorder = open(t, directory, atSecond(150))
	start(t, recorder, storyTargets(), atSecond(150))
	grownBytes := usedMemoryBytes() - before
	if grownBytes > wantBytes/3 {
		t.Errorf("the recorder keeps %d bytes", grownBytes)
	}
	closeRecorder(t, recorder)
}

func usedMemoryBytes() int64 {
	runtime.GC()
	var statistics runtime.MemStats
	runtime.ReadMemStats(&statistics)
	return int64(statistics.HeapAlloc)
}

// The numbers are ahead because the clock was once fast. The recorder cannot continue the calculation, and
// the last number does not reveal when the previous recorder stopped. No record may have a time in the
// future.
func TestANewCalculationDoesNotBeginInTheFuture(t *testing.T) {
	const ahead = 365 * 24 * time.Hour
	restartedAt := atSecond(600)
	beginSilence := map[string]struct {
		batches []storyBatch
		wantEnd time.Time
	}{
		"after the correction of the clock": {
			batches: slices.Concat(shifted(answersFrom(0, 90), ahead), []storyBatch{setClockBack(90, ahead)}, silenceFrom(90, 250)),
			wantEnd: restartedAt,
		},
		"while the clock is ahead": {
			batches: shifted(slices.Concat(answersFrom(0, 60), silenceFrom(60, 250)), ahead),
			wantEnd: atSecond(60).Add(ahead),
		},
	}
	forget := map[string]func(t *testing.T, directory string){
		"the log is gone": deleteLog,
		"the state belongs to another version": func(t *testing.T, directory string) {
			changeLog(t, directory, fmt.Sprintf(`"state_version":%d`, stateVersion), `"state_version":9`)
		},
	}
	for beginning, silence := range beginSilence {
		for cause, forgetCalculation := range forget {
			t.Run("a silence begins "+beginning+", and "+cause, func(t *testing.T) {
				directory := t.TempDir()
				recorder := open(t, directory, storyStart)
				start(t, recorder, storyTargets(), storyStart)
				receive(t, recorder, silence.batches...)
				lastNumber := recorder.LastRecordNumber()
				closeRecorder(t, recorder)
				forgetCalculation(t, directory)

				recorder = open(t, directory, restartedAt)
				start(t, recorder, storyTargets(), restartedAt)
				receive(t, recorder, answersFrom(600, 800)...)
				closeRecorder(t, recorder)
				silences := readSilences(t, directory)
				end := silences[len(silences)-1]
				if end["ended_by"] != "stop" || end["ended_unix_seconds"] != pinglog.UnixSeconds(silence.wantEnd) {
					t.Errorf("the silence ends with the record %v, want the end %v", end, pinglog.UnixSeconds(silence.wantEnd))
				}
				records, _ := readLogOf(t, directory)
				for _, record := range records {
					isNew := int64(record["record_number"].(float64)) > lastNumber
					startedAt, isMinute := record["start_unix_seconds"].(float64)
					isInFuture := isMinute && startedAt > pinglog.UnixSeconds(atSecond(800))
					if isNew && (isInFuture || record.kind() == pinglog.KindClockSetBack) {
						t.Errorf("the recorder wrote %v", record)
					}
				}
			})
		}
	}
}
