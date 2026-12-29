package pinglog

import (
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// testLog is a log whose record numbers begin with 1. All records are pauses, except for the first record of
// each file.
type testLog struct {
	t          *testing.T
	directory  string
	writer     *Writer
	lastNumber int64
	hour       int
}

func newTestLog(t *testing.T) *testLog {
	t.Helper()
	log := &testLog{t: t, directory: t.TempDir()}
	log.writer = &Writer{directory: logDirectory(log.directory), sync: safefile.Skip}
	t.Cleanup(func() { log.require(log.writer.Close()) })
	return log
}

func (log *testLog) require(err error) {
	log.t.Helper()
	if err != nil {
		log.t.Fatal(err)
	}
}

// startFile starts the file of the next hour. The first line of the file is a record with the next number.
func (log *testLog) startFile() {
	log.t.Helper()
	startedAt := logStart.Add(time.Duration(log.hour) * time.Hour)
	started := &FileStartedRecord{
		RecordHeader:         RecordHeader{Kind: KindFileStarted},
		Format:               FileFormat,
		UnixSeconds:          UnixSeconds(startedAt),
		PreviousRecordNumber: log.lastNumber,
	}
	log.lastNumber++
	log.require(log.writer.StartFile(startedAt, numbered(started, log.lastNumber)))
	log.hour++
}

// append adds records, each followed by a line with an observation.
func (log *testLog) append(count int) {
	log.t.Helper()
	for range count {
		log.lastNumber++
		log.require(log.writer.Append(pauseLine(log.lastNumber), []byte(`{"until":1000}`)))
	}
}

func pauseLine(number int64) []byte {
	return numbered(NewPauseRecord(record.Pause{StartedAt: logStart, EndedAt: atSecond(1), Cause: sampler.PausedBySleep}), number)
}

func (log *testLog) paths() []string {
	log.t.Helper()
	files, err := listFiles(logDirectory(log.directory))
	log.require(err)
	var paths []string
	for _, file := range files {
		paths = append(paths, file.path)
	}
	return paths
}

func (log *testLog) newReader(after int64) *RecordReader {
	log.t.Helper()
	reader, err := NewRecordReader(log.directory, after)
	log.require(err)
	log.t.Cleanup(reader.Close)
	return reader
}
