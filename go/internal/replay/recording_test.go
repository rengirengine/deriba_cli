package replay

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/recorder"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

type recordedLog struct {
	pings          []sampler.Ping
	pauses         []sampler.Pause
	networkChanges []sampler.NetworkChange
	records        []pinglog.Record
	recordNumbers  []int64
	// latest is the latest time that the log contains.
	latest    time.Time
	sizeBytes int
}

func readRecordedLog(t *testing.T, directory string) *recordedLog {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	log := &recordedLog{}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log.sizeBytes += len(content)
		codec := pinglog.NewCodec()
		for line := range bytes.SplitSeq(bytes.TrimSpace(content), []byte("\n")) {
			log.add(t, codec, line)
		}
	}
	return log
}

func (log *recordedLog) add(t *testing.T, codec *pinglog.Codec, line []byte) {
	t.Helper()
	decoded, lineError := codec.Decode(line)
	entry, recordError := pinglog.DecodeRecord(line)
	if err := errors.Join(lineError, recordError); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	if entry != nil {
		log.records = append(log.records, entry)
		log.recordNumbers = append(log.recordNumbers, decoded.RecordNumber)
	}
	for _, observation := range decoded.Observations {
		switch observation := observation.(type) {
		case sampler.Ping:
			log.pings = append(log.pings, observation)
		case sampler.Pause:
			log.pauses = append(log.pauses, observation)
		case sampler.NetworkChange:
			log.networkChanges = append(log.networkChanges, observation)
		}
	}
	if !decoded.CompleteUntil.IsZero() {
		log.latest = decoded.CompleteUntil
	}
}

// results returns the ping counts of the minutes and the silences that have ended.
func (log *recordedLog) results() results {
	got := results{counts: map[string]pingCounts{}}
	for _, entry := range log.records {
		switch entry := entry.(type) {
		case *pinglog.MinuteRecord:
			got.addMinuteRecord(entry)
		case *pinglog.SilenceRecord:
			if entry.EndedBy == nil {
				continue
			}
			silence := record.Silence{
				TargetIdentifier: entry.TargetIdentifier,
				StartedAt:        pinglog.TimeOfUnixSeconds(entry.StartedUnixSeconds),
				EndedAt:          pinglog.TimeOfUnixSeconds(*entry.EndedUnixSeconds),
				EndedBy:          record.SilenceEnd(*entry.EndedBy),
				LostPings:        entry.LostPings,
			}
			if entry.Network.IsConnected {
				silence.Network = homeNetwork
			}
			got.silences = append(got.silences, describeSilence(silence))
		}
	}
	return got
}

func (results *results) addMinuteRecord(minute *pinglog.MinuteRecord) {
	startedAt := time.Unix(minute.StartUnixSeconds, 0).UTC()
	for _, target := range minute.Targets {
		results.addCounts(rowKey(startedAt, target.TargetIdentifier, 0),
			pingCounts{sent: target.Sent, lost: target.Lost, notSent: target.NotSent})
		for _, router := range target.Routers {
			results.addCounts(rowKey(startedAt, target.TargetIdentifier, router.HopNumber),
				pingCounts{sent: router.Sent, lost: router.Lost, notSent: router.NotSent})
		}
	}
}

// TestTheFilesOfTheWeek records the week to files and checks that all files agree with the pings in the log.
func TestTheFilesOfTheWeek(t *testing.T) {
	periods := Week()
	if testing.Short() {
		periods = Day(3)
	}
	directory := t.TempDir()
	options := recorder.Options{DataDirectory: directory, RetroVersion: "1.0.0", Sync: safefile.Skip}
	_, err := Record(options, periods, playStart, 1)
	if err != nil {
		t.Fatal(err)
	}
	stoppedAt := finishMinutes(t, options)
	log := readRecordedLog(t, directory)
	days := stoppedAt.Sub(playStart).Hours() / 24
	t.Logf("%d pings and %d records, %.1f MB a day", len(log.pings), len(log.records), float64(log.sizeBytes)/1e6/days)
	results := log.results()
	stop := sampler.Pause{StartedAt: stoppedAt, EndedAt: stoppedAt.Add(time.Hour), Cause: sampler.PausedByStop}
	results.require(t, expectedResults(log.pings, append(log.pauses, stop), log.networkChanges))
	requireHistory(t, directory, results.counts, stoppedAt)
	requireEachRecordOnce(t, directory, log.recordNumbers)
}

// finishMinutes starts the recorder again one hour later to finish the last minutes. It returns the time at
// which the recorder had stopped.
func finishMinutes(t *testing.T, options recorder.Options) time.Time {
	t.Helper()
	stoppedAt := readRecordedLog(t, options.DataDirectory).latest
	restarted, err := recorder.Open(options, stoppedAt.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(restarted.Start(targetDocuments(), stoppedAt.Add(time.Hour)), restarted.Close())
	if err != nil {
		t.Fatal(err)
	}
	return stoppedAt
}

// requireHistory compares the rows of the history with the ping counts of the minutes.
func requireHistory(t *testing.T, directory string, counts map[string]pingCounts, end time.Time) {
	t.Helper()
	store := history.NewStore(directory, safefile.Skip)
	missing := maps.Clone(counts)
	maps.DeleteFunc(missing, func(key string, _ pingCounts) bool {
		// The search for the end of the route also pings the hop of the target. Routers never respond there, so
		// this hop does not have a history file.
		return strings.HasSuffix(key, fmt.Sprintf("/%d", routerCount+1))
	})
	compare := func(targetIdentifier string, hopNumber int, series history.Series, err error) {
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range series.Rows {
			got := pingCounts{sent: row.Sent, lost: row.Lost, notSent: row.NotSent}
			if got == (pingCounts{}) {
				continue
			}
			key := rowKey(row.StartedAt, targetIdentifier, hopNumber)
			delete(missing, key)
			if got != counts[key] {
				t.Fatalf("the history contains %+v for %s, want %+v", got, key, counts[key])
			}
		}
	}
	now := end.Add(time.Hour)
	for start := playStart; start.Before(end); start = start.Add(24 * time.Hour) {
		window := history.Window{StartedAt: start, EndedAt: start.Add(24 * time.Hour), RowLength: time.Minute}
		for _, target := range targets {
			identifier := target.document.TargetIdentifier
			series, err := store.ReadTarget(identifier, window, now)
			compare(identifier, 0, series, err)
			if target.document.RouteIntervalSeconds == nil {
				continue
			}
			for hopNumber := 1; hopNumber <= routerCount; hopNumber++ {
				series, err := store.ReadRouter(identifier, hopNumber, window, now)
				compare(identifier, hopNumber, series, err)
			}
		}
	}
	if len(missing) > 0 {
		t.Errorf("the history does not contain these rows: %v", missing)
	}
}

// requireEachRecordOnce reads the records like a client that repeatedly stops and later continues after the
// number of its last record.
func requireEachRecordOnce(t *testing.T, directory string, want []int64) {
	t.Helper()
	random := rand.New(rand.NewPCG(1, 1))
	var got []int64
	after := int64(0)
	for {
		reader, err := pinglog.NewRecordReader(directory, after)
		if err != nil {
			t.Fatal(err)
		}
		records, areMissing, err := reader.Read()
		reader.Close()
		if err != nil || areMissing {
			t.Fatalf("records are missing: %v, error: %v", areMissing, err)
		}
		if len(records) == 0 {
			break
		}
		for _, record := range records[:1+random.IntN(len(records))] {
			got = append(got, record.Number)
		}
		after = got[len(got)-1]
	}
	if !slices.Equal(got, want) {
		t.Errorf("a reader got %d records, want the %d records of the log", len(got), len(want))
	}
}
