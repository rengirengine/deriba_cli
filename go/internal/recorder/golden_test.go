package recorder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deriba/internal/sampler"
)

// The other tests compare the results of the recorder with and without a crash. They cannot detect errors
// that occur in both cases. This test compares the records of the story with a manually reviewed file.
func TestTheStoryHasTheseRecords(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, storyBatches()...)
	// The next hour begins while the computer is asleep. The new file repeats the current network.
	sleep := storyBatch{receivedAt: atSecond(3790)}
	sleep.Observations = []sampler.Observation{sampler.Pause{StartedAt: atSecond(1500), EndedAt: atSecond(3790), Cause: sampler.PausedBySleep}}
	sleep.CompleteUntil = atSecond(3790)
	receive(t, recorder, sleep)
	receive(t, recorder, answersFrom(3790, 3870)...)
	closeRecorder(t, recorder)
	var got strings.Builder
	records, _ := readLinesOf(t, directory)
	for _, record := range records {
		line := strings.Replace(string(record.Text), recorder.computerID, "THE-COMPUTER", 1)
		line = strings.Replace(line, fmt.Sprintf("%q:%q", "operating_system", runtime.GOOS), `"operating_system":"THE-SYSTEM"`, 1)
		got.WriteString(line + "\n")
	}
	path := filepath.Join("testdata", "story.jsonl")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v. The records are now\n%s", err, got.String())
	}
	requireSameLines(t, "the records", got.String(), string(want))
}

// TestTheStateHasTheFormOfItsVersion fails if the form of the state changes. In this case, increment
// stateVersion. Otherwise, other versions of Deriba would read the state incorrectly.
func TestTheStateHasTheFormOfItsVersion(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(150)...)
	encoded, err := encodeState(recorder.calculation)
	if err != nil {
		t.Fatal(err)
	}
	closeRecorder(t, recorder)
	var got bytes.Buffer
	err = json.Indent(&got, encoded, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got.WriteByte('\n')
	path := filepath.Join("testdata", fmt.Sprintf("state_%d.json", stateVersion))
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v. The state is now\n%s", err, got.String())
	}
	if got.String() != string(want) {
		t.Errorf("the state differs from %s. Increase stateVersion and add a file for the new form. The state is now\n%s", path, got.String())
	}
}
