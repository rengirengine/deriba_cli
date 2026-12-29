package recorder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/pinglog"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// batchesUntil returns the part of the story before this second.
func batchesUntil(second int) []storyBatch {
	batches := storyBatches()
	end := slices.IndexFunc(batches, func(batch storyBatch) bool {
		return batch.CompleteUntil.After(atSecond(second))
	})
	return batches[:end]
}

// answersFrom returns batches in which both targets respond to all pings.
func answersFrom(second int, end int) []storyBatch {
	var batches []storyBatch
	for ; second < end; second += 5 {
		batches = append(batches, storyBatch{
			receivedAt: atSecond(second + 1),
			Batch: pinglog.Batch{
				Observations:  []sampler.Observation{storyPing("Office", second), storyPing("Site", second)},
				CompleteUntil: atSecond(second + 1),
			},
		})
	}
	return batches
}

// silenceFrom returns batches in which the office does not respond.
func silenceFrom(second int, end int) []storyBatch {
	batches := answersFrom(second, end)
	for _, batch := range batches {
		office := batch.Observations[0].(sampler.Ping)
		lose(&office)
		batch.Observations[0] = office
	}
	return batches
}

// describeKinds returns the kinds of the calculated records in one line, without the minutes.
func describeKinds(records []loggedRecord) string {
	var kinds []string
	for _, record := range records {
		switch record.kind() {
		case pinglog.KindSilence:
			kinds = append(kinds, fmt.Sprintf("silence of %v until %v", record["host"], record["ended_by"]))
		case pinglog.KindPause:
			kinds = append(kinds, fmt.Sprintf("pause by %v", record["cause"]))
		}
	}
	return strings.Join(kinds, ", ")
}

func requireKinds(t *testing.T, records []loggedRecord, want string) {
	t.Helper()
	got := describeKinds(records)
	if got != want {
		t.Errorf("got the records %q, want %q", got, want)
	}
}

func TestATimeWithoutARecorderIsAPause(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(195)...)
	closeRecorder(t, recorder)
	recorder = open(t, directory, atSecond(4000))
	start(t, recorder, storyTargets(), atSecond(4000))
	receive(t, recorder, answersFrom(4000, 4100)...)
	closeRecorder(t, recorder)
	requireKinds(t, readRecords(t, directory), "silence of office.example.com until <nil>, silence of office.example.com until stop, pause by stop")
}

func shifted(batches []storyBatch, by time.Duration) []storyBatch {
	var moved []storyBatch
	for _, batch := range batches {
		batch.receivedAt = batch.receivedAt.Add(by)
		batch.CompleteUntil = batch.CompleteUntil.Add(by)
		var observations []sampler.Observation
		for _, observation := range batch.Observations {
			if ping, isPing := observation.(sampler.Ping); isPing {
				ping.SentAt = ping.SentAt.Add(by)
				observations = append(observations, ping)
			}
		}
		batch.Observations = observations
		moved = append(moved, batch)
	}
	return moved
}

// The clock is corrected by one hour, once while the recorder is running and once while it is not. The record
// numbers must increase in both cases.
func TestTheRecorderAcceptsAWrongClock(t *testing.T) {
	tests := []struct {
		name string
		by   time.Duration
		want string
	}{
		{name: "back", by: -time.Hour, want: ""},
		{name: "forward", by: time.Hour, want: "pause by stop"},
	}
	for _, test := range tests {
		t.Run(test.name+" while it is not running", func(t *testing.T) {
			directory := t.TempDir()
			recorder := open(t, directory, storyStart)
			start(t, recorder, storyTargets(), storyStart)
			receive(t, recorder, answersFrom(0, 300)...)
			closeRecorder(t, recorder)
			restartedAt := atSecond(300).Add(test.by)
			recorder = open(t, directory, restartedAt)
			start(t, recorder, storyTargets(), restartedAt)
			receive(t, recorder, shifted(answersFrom(300, 700), test.by)...)
			closeRecorder(t, recorder)
			requireKinds(t, readRecords(t, directory), test.want)
			requireMinuteCount(t, directory, 11)
		})
	}
	t.Run("back while it is running", func(t *testing.T) {
		directory := t.TempDir()
		recorder := open(t, directory, storyStart)
		start(t, recorder, storyTargets(), storyStart)
		receive(t, recorder, answersFrom(0, 300)...)
		change := storyBatch{receivedAt: atSecond(301).Add(-time.Hour)}
		change.Observations = []sampler.Observation{sampler.ClockSetBack{From: atSecond(300), To: atSecond(300).Add(-time.Hour)}}
		change.CompleteUntil = atSecond(300).Add(-time.Hour)
		receive(t, recorder, change)
		receive(t, recorder, shifted(answersFrom(300, 700), -time.Hour)...)
		closeRecorder(t, recorder)
		requireKinds(t, readRecords(t, directory), "")
		requireMinuteCount(t, directory, 11)
	})
}

// requireMinuteCount checks the number of finished minutes in the log.
func requireMinuteCount(t *testing.T, directory string, want int) {
	t.Helper()
	got := 0
	for _, record := range readRecords(t, directory) {
		if record.kind() == pinglog.KindMinute {
			got++
		}
	}
	if got != want {
		t.Errorf("got %d minutes, want %d", got, want)
	}
}

func deleteLog(t *testing.T, directory string) {
	t.Helper()
	err := os.RemoveAll(filepath.Join(directory, "pings"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheRecorderContinuesWithoutItsLog(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	batches := storyBatches()
	receive(t, recorder, batches[:28]...)
	deleteLog(t, directory)
	receive(t, recorder, batches[28:]...)
	closeRecorder(t, recorder)
	records, areMissing := readLogOf(t, directory)
	if !areMissing {
		t.Error("the log does not say that its first records are missing")
	}
	// The outage began before the log was deleted.
	requireKinds(t, records, "silence of office.example.com until <nil>, silence of office.example.com until answer, pause by sleep")
}

// If the host of a target changes, the silence of the old host ends, because it does not apply to the new
// host.
func TestAnotherHostEndsTheSilence(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, batchesUntil(150)...)
	targets := storyTargets()
	targets[0].Host = "other.example.com"
	start(t, recorder, targets, atSecond(151))
	receive(t, recorder, silenceFrom(155, 300)...)
	closeRecorder(t, recorder)
	requireKinds(t, readRecords(t, directory), "silence of office.example.com until stop, silence of other.example.com until <nil>")
}

// A server can interpret a log file without the previous files.
func TestAFileRepeatsWhatIsKnown(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, storyBatches()[:1]...)
	receive(t, recorder, answersFrom(5, 60)...)
	receive(t, recorder, silenceFrom(60, 200)...)
	closeRecorder(t, recorder)
	var starts []*pinglog.FileStartedRecord
	lines, _ := readLinesOf(t, directory)
	for _, line := range lines {
		record, err := pinglog.DecodeRecord(line.Text)
		if err != nil {
			t.Fatal(err)
		}
		started, isStart := record.(*pinglog.FileStartedRecord)
		if isStart {
			starts = append(starts, started)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("got %d files, want 2", len(starts))
	}
	got := starts[1]
	if !reflect.DeepEqual(got.Targets, storyTargets()) {
		t.Errorf("got the targets %+v", got.Targets)
	}
	if got.Network == nil || !reflect.DeepEqual(*got.Network, networkDetails[homeNetwork]) {
		t.Errorf("got the network %+v", got.Network)
	}
	wantSilences := []pinglog.SilenceKey{{TargetIdentifier: "Office", StartedUnixSeconds: pinglog.UnixSeconds(atSecond(60))}}
	if !slices.Equal(got.Silences, wantSilences) {
		t.Errorf("got the silences %+v, want %+v", got.Silences, wantSilences)
	}
}

func logFileNames(t *testing.T, directory string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, path := range paths {
		names = append(names, filepath.Base(path))
	}
	return names
}

func TestTheLogHasAFileForEachHour(t *testing.T) {
	directory := t.TempDir()
	steps := []struct {
		second    int
		wantFiles int
	}{
		{second: 0, wantFiles: 1},
		{second: 60, wantFiles: 1},
		{second: 120, wantFiles: 1},
		{second: 3 * 3600, wantFiles: 2},
	}
	for _, step := range steps {
		recorder := open(t, directory, atSecond(step.second))
		start(t, recorder, storyTargets(), atSecond(step.second))
		receive(t, recorder, answersFrom(step.second, step.second+30)...)
		closeRecorder(t, recorder)
		names := logFileNames(t, directory)
		if len(names) != step.wantFiles {
			t.Errorf("got the files %q after a start at second %d, want %d", names, step.second, step.wantFiles)
		}
	}
}

// The next file begins immediately, not in the next hour.
func TestTheRecorderReplacesADeletedLog(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, answersFrom(0, 30)...)
	deleteLog(t, directory)
	receive(t, recorder, answersFrom(30, 40)...)
	names := logFileNames(t, directory)
	if len(names) != 1 {
		t.Errorf("got the files %q, want a new one", names)
	}
}

// A clock that was fast by a year must not cause the recorder to use the same file for a year.
func TestAClockThatWasSetBackStartsAFile(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, answersFrom(0, 30)...)
	receive(t, recorder, shifted(answersFrom(30, 60), -3*time.Hour)...)
	names := logFileNames(t, directory)
	if len(names) != 2 || !strings.HasSuffix(names[1], "T04.jsonl") {
		t.Errorf("got the files %q, want one of 7 o'clock and one of 4 o'clock", names)
	}
}

// Laptops can change their network thousands of times.
func TestTheStateForgetsOldNetworks(t *testing.T) {
	recorder := open(t, t.TempDir(), storyStart)
	defer closeRecorder(t, recorder)
	start(t, recorder, storyTargets(), storyStart)
	for second := range 100 {
		network := sampler.Network{IPv4: fmt.Sprintf("IPv4 through en%d", second)}
		batch := storyBatch{receivedAt: atSecond(second + 1)}
		batch.Observations = []sampler.Observation{sampler.NetworkChange{At: atSecond(second), Network: network}}
		batch.CompleteUntil = atSecond(second)
		receive(t, recorder, batch)
	}
	if count := len(recorder.calculation.Networks); count > 5 {
		t.Errorf("the state contains %d networks", count)
	}
}

// Minutes are kept for 90 days and hours for five years. If the row of an hour is missing, readers calculate
// it from its minutes. Therefore, the test removes the minutes to check that the recorder wrote the hours.
// The second hour is incomplete when the recorder stops.
func TestTheHoursOutliveTheirMinutes(t *testing.T) {
	directory := t.TempDir()
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, storyBatches()...)
	closeRecorder(t, recorder)
	store := history.NewStore(directory, safefile.Skip)
	pingsPerHour := func() []int {
		firstHour := storyStart.Truncate(time.Hour)
		window := history.Window{StartedAt: firstHour, EndedAt: firstHour.Add(2 * time.Hour), RowLength: time.Hour}
		series, err := store.ReadTarget("Office", window, window.EndedAt.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var sent []int
		for _, row := range series.Rows {
			sent = append(sent, row.Sent)
		}
		return sent
	}
	want := pingsPerHour()
	forgetMinutes(t, filepath.Join(directory, "history", "targets", "Office.history"))
	got := pingsPerHour()
	if len(want) != 2 || slices.Contains(want, 0) || !slices.Equal(got, want) {
		t.Errorf("the two hours have %v pings without their minutes, want %v", got, want)
	}
}

// forgetMinutes overwrites the minutes of a history file, as happens after 90 days.
func forgetMinutes(t *testing.T, path string) {
	t.Helper()
	const headerBytes = 512
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	text := make([]byte, headerBytes)
	_, err = file.ReadAt(text, 0)
	if err != nil {
		t.Fatal(err)
	}
	var header struct {
		MinuteRows int64 `json:"minute_rows"`
		RowBytes   int64 `json:"row_bytes"`
	}
	err = json.Unmarshal(text, &header)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt(make([]byte, header.MinuteRows*header.RowBytes), headerBytes)
	if err != nil {
		t.Fatal(err)
	}
}

// The time zone of a laptop can change while the recorder is running.
func TestTheOffsetFollowsTheLocalTime(t *testing.T) {
	value, isSet := os.LookupEnv("TZ")
	err := os.Unsetenv("TZ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if isSet {
			t.Setenv("TZ", value)
		}
	})
	path := filepath.Join(t.TempDir(), "localtime")
	for _, test := range []struct {
		zone        string
		wantSeconds int
	}{
		{zone: "Europe/Berlin", wantSeconds: 3600},
		{zone: "America/New_York", wantSeconds: -5 * 3600},
	} {
		content, err := os.ReadFile(filepath.Join("/usr/share/zoneinfo", test.zone))
		if err != nil {
			t.Skip(err)
		}
		err = os.WriteFile(path, content, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		got := utcOffsetSeconds(storyStart, path)
		if got != test.wantSeconds {
			t.Errorf("got the offset %d in %s, want %d", got, test.zone, test.wantSeconds)
		}
	}
}
