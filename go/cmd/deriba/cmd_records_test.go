package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deriba/internal/recorder"
	"deriba/internal/replay"
	"deriba/internal/safefile"
)

// recordQuarterOfAnHour writes 15 minutes of simulated measurements of a laptop to a data directory.
func recordQuarterOfAnHour(t *testing.T, dataDirectory string, start time.Time) {
	t.Helper()
	options := recorder.Options{DataDirectory: dataDirectory, RetroVersion: "1.0.0", Sync: safefile.Skip}
	periods := []replay.Period{{IsAwake: true, Duration: 15 * time.Minute}}
	_, err := replay.Record(options, periods, start, 1)
	if err != nil {
		t.Fatal(err)
	}
}

// writeDataConfiguration writes a configuration with the data directory and returns its path.
func writeDataConfiguration(t *testing.T, dataDirectory string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deriba.conf")
	text := fmt.Sprintf("*** General ***\ndatadir = %s\n*** Probes ***\n+ ICMP\n*** Targets ***\nprobe = ICMP\n+ Router\nhost = 127.0.0.1\n", dataDirectory)
	err := os.WriteFile(path, []byte(text), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func recordNumbersOf(t *testing.T, output string) []int64 {
	t.Helper()
	var numbers []int64
	for line := range strings.Lines(output) {
		var record struct {
			RecordNumber int64  `json:"record_number"`
			Kind         string `json:"kind"`
		}
		err := json.Unmarshal([]byte(line), &record)
		if err != nil || record.RecordNumber == 0 || record.Kind == "" {
			t.Fatalf("%q is not a record: %v", line, err)
		}
		numbers = append(numbers, record.RecordNumber)
	}
	return numbers
}

func TestRecordsContinueAfterANumber(t *testing.T) {
	dataDirectory := t.TempDir()
	recordQuarterOfAnHour(t, dataDirectory, time.Now().Add(-time.Hour))
	configurationPath := writeDataConfiguration(t, dataDirectory)
	all := runCLI(t, t.TempDir(), "records", "--config", configurationPath)
	requireSuccess(t, all)
	numbers := recordNumbersOf(t, all.stdout)
	if len(numbers) < 15 {
		t.Fatalf("got %d records of 15 minutes:\n%s", len(numbers), all.stdout)
	}
	middle := len(numbers) / 2
	rest := runCLI(t, t.TempDir(), "records", "--config", configurationPath, "--after", fmt.Sprint(numbers[middle]))
	requireSuccess(t, rest)
	if !strings.HasSuffix(all.stdout, "\n"+rest.stdout) || len(recordNumbersOf(t, rest.stdout)) != len(numbers)-middle-1 {
		t.Errorf("the records after %d are\n%s\nwant the end of\n%s", numbers[middle], rest.stdout, all.stdout)
	}
	last := numbers[len(numbers)-1]
	nothing := runCLI(t, t.TempDir(), "records", "--config", configurationPath, "--after", fmt.Sprint(last))
	requireSuccess(t, nothing)
	if nothing.stdout != "" {
		t.Errorf("got records after the last one:\n%s", nothing.stdout)
	}
	// This number belongs to a log that was deleted.
	other := runCLI(t, t.TempDir(), "records", "--config", configurationPath, "--after", fmt.Sprint(last+1))
	requireSuccess(t, other)
	if other.stdout != "{\"records_are_missing\":true}\n"+all.stdout {
		t.Errorf("got\n%s\nwant a line about the missing records and then all records", other.stdout)
	}
}

func TestRecordsFollowPrintsNewRecords(t *testing.T) {
	shortenFollowPollInterval(t)
	dataDirectory := t.TempDir()
	start := time.Now().Add(-2 * time.Hour)
	recordQuarterOfAnHour(t, dataDirectory, start)
	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	stop := make(chan struct{})
	finished := make(chan int)
	go func() {
		finished <- printRecords(invocation, dataDirectory, recordsOptions{follow: true}, stop)
	}()
	waitForOutput(t, output, `"kind":"minute"`)
	// The recorder starts again an hour later.
	recordQuarterOfAnHour(t, dataDirectory, start.Add(time.Hour))
	waitForOutput(t, output, `"kind":"pause"`)
	deadline := time.Now().Add(5 * time.Second)
	for strings.Count(output.String(), `"kind":"minute"`) < 28 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(stop)
	exitCode := <-finished
	if exitCode != exitSuccess {
		t.Fatalf("exit code %d:\n%s", exitCode, output.String())
	}
	numbers := recordNumbersOf(t, output.String())
	for index := range numbers[1:] {
		if numbers[index+1] <= numbers[index] {
			t.Errorf("the record %d follows %d", numbers[index+1], numbers[index])
		}
	}
	if got := strings.Count(output.String(), `"kind":"minute"`); got < 28 {
		t.Errorf("got %d minutes, want those of both times", got)
	}
}

func TestRecordsRefusesWrongArguments(t *testing.T) {
	for _, arguments := range [][]string{{"--after", "-1"}, {"--after", "yesterday"}, {"Router"}} {
		result := runCLI(t, t.TempDir(), append([]string{"records"}, arguments...)...)
		if result.exitCode != exitUsage {
			t.Errorf("%q: exit code %d, want %d", arguments, result.exitCode, exitUsage)
		}
	}
}
