package pinglog

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"deriba/internal/safefile"
)

// requireRecords reads all available records and expects the numbers from first to last.
func requireRecords(t *testing.T, reader *RecordReader, first int64, last int64, wantMissing bool) {
	t.Helper()
	var want []int64
	for number := first; number <= last; number++ {
		want = append(want, number)
	}
	requireNumbers(t, reader, want, wantMissing)
}

// requireNumbers reads all available records and compares their numbers with want.
func requireNumbers(t *testing.T, reader *RecordReader, want []int64, wantMissing bool) {
	t.Helper()
	var got []int64
	gotMissing := false
	for {
		records, areMissing, err := reader.Read()
		if err != nil {
			t.Fatal(err)
		}
		gotMissing = gotMissing || areMissing
		if len(records) == 0 {
			break
		}
		for _, record := range records {
			got = append(got, record.Number)
		}
	}
	if !slices.Equal(got, want) || gotMissing != wantMissing {
		t.Errorf("got the records %v (missing: %v), want %v (missing: %v)", got, gotMissing, want, wantMissing)
	}
}

func TestAReaderStartsAfterAnyRecord(t *testing.T) {
	log := newTestLog(t)
	for range 3 {
		log.startFile()
		log.append(4)
	}
	for after := range log.lastNumber + 1 {
		requireRecords(t, log.newReader(after), after+1, log.lastNumber, false)
	}
}

func TestAReaderFollowsTheLog(t *testing.T) {
	log := newTestLog(t)
	reader := log.newReader(0)
	requireRecords(t, reader, 1, 0, false)
	log.startFile()
	log.append(2)
	requireRecords(t, reader, 1, 3, false)
	// The recorder has written only half of the line.
	line := string(pauseLine(4)) + "\n"
	_, err := log.writer.file.WriteString(line[:20])
	log.require(err)
	requireRecords(t, reader, 4, 3, false)
	_, err = log.writer.file.WriteString(line[20:])
	log.require(err)
	requireRecords(t, reader, 4, 4, false)
	// The recorder finishes the file and starts the next one between two calls of Read.
	log.lastNumber = 4
	log.append(2)
	log.startFile()
	log.append(1)
	requireRecords(t, reader, 5, 8, false)
}

// The recorder stopped while it was writing a line and continues with a new file.
func TestAnUnfinishedLineDoesNotReachTheNextFile(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(1)
	_, err := log.writer.file.WriteString(`{"record_number":3,"ki`)
	log.require(err)
	reader := log.newReader(0)
	requireRecords(t, reader, 1, 2, false)
	log.startFile()
	log.append(1)
	requireRecords(t, reader, 3, 4, false)
}

func TestAReaderClosesTheFilesBehindIt(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	reader := log.newReader(0)
	requireRecords(t, reader, 1, 1, false)
	first := reader.lines.file
	log.startFile()
	requireRecords(t, reader, 2, 2, false)
	_, err := first.Stat()
	if !errors.Is(err, os.ErrClosed) {
		t.Errorf("the first file is still open (%v)", err)
	}
}

// The reader looks for the next file while the recorder is still appending to the open one.
func TestAReaderFollowsAFastRecorder(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	reader := log.newReader(0)
	const fileCount = 60
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range fileCount {
			log.append(1)
			log.startFile()
		}
	}()
	var numbers []int64
	for isFinished := false; ; {
		records, areMissing, err := reader.Read()
		log.require(err)
		if areMissing {
			t.Fatalf("records are missing after %v", numbers)
		}
		for _, record := range records {
			numbers = append(numbers, record.Number)
		}
		if len(records) > 0 {
			continue
		}
		if isFinished {
			break
		}
		select {
		case <-finished:
			isFinished = true
		default:
		}
	}
	for index, number := range numbers {
		if number != int64(index+1) {
			t.Fatalf("got the records %v", numbers)
		}
	}
	if len(numbers) != 2*fileCount+1 {
		t.Errorf("got %d records, want %d", len(numbers), 2*fileCount+1)
	}
}

func TestAReaderLearnsThatRecordsAreMissing(t *testing.T) {
	log := newTestLog(t)
	for range 4 {
		log.startFile()
		log.append(4)
	}
	readerOfFirstFile := log.newReader(0)
	for _, path := range log.paths()[:2] {
		log.require(os.Remove(path))
	}
	requireRecords(t, log.newReader(0), 11, 20, true)
	requireRecords(t, log.newReader(9), 11, 20, true)
	requireRecords(t, log.newReader(10), 11, 20, false)
	requireRecords(t, log.newReader(20), 21, 20, false)
	// This reader opened the first file before the deletion, but the second file is missing.
	records, areMissing, err := readerOfFirstFile.Read()
	if err != nil || areMissing || len(records) != 5 {
		t.Fatalf("got %d records (missing: %v) and the error %v, want those of the first file", len(records), areMissing, err)
	}
	requireRecords(t, readerOfFirstFile, 11, 20, true)
}

// The recorder drops lines if the disk remains full for hours.
func TestAReaderNoticesDroppedRecords(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(2)
	reader := log.newReader(0)
	requireRecords(t, reader, 1, 3, false)
	log.lastNumber += 5
	log.startFile()
	requireRecords(t, reader, 9, 9, true)
}

func TestALogThatWasDeletedIsNew(t *testing.T) {
	log := newTestLog(t)
	for range 3 {
		log.startFile()
		log.append(1)
	}
	reader := log.newReader(6)
	log.require(os.RemoveAll(logDirectory(log.directory)))
	if log.writer.IsReady() {
		t.Error("the writer continues a deleted file")
	}
	// A program continues with the last number of the deleted log.
	other := newTestLog(t)
	other.startFile()
	other.append(1)
	requireRecords(t, other.newReader(6), 1, 2, true)
	// Another recorder creates the first file again and continues with the next record number.
	log.writer = &Writer{directory: logDirectory(log.directory), sync: safefile.Skip}
	log.startFile()
	requireRecords(t, reader, 7, 7, false)
}

// The user deletes the log and restarts Deriba. The new log also begins with file 1.
func TestAReaderNoticesANewLogWithTheSameFiles(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(3)
	reader := log.newReader(0)
	requireRecords(t, reader, 1, 4, false)
	for _, lastNumber := range []int64{0, 10} {
		log.require(os.RemoveAll(logDirectory(log.directory)))
		log.writer = &Writer{directory: logDirectory(log.directory), sync: safefile.Skip}
		log.lastNumber = lastNumber
		log.startFile()
		log.append(1)
		requireRecords(t, reader, lastNumber+1, lastNumber+2, true)
		log.append(1)
		requireRecords(t, reader, lastNumber+3, lastNumber+3, false)
	}
}

// The user restores an older copy of the files, and the recorder leaves gaps before its new records. If a
// program continues with a number that this log does not contain, the reader must return all records. Some of
// the new records can have lower numbers.
func TestAReaderNoticesARestoredLog(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(3)
	log.startFile()
	log.append(1)
	log.lastNumber = 10
	log.append(2)
	log.startFile()
	log.lastNumber = 20
	log.append(1)
	all := []int64{1, 2, 3, 4, 5, 6, 11, 12, 13, 21}
	for index, after := range all {
		requireNumbers(t, log.newReader(after), all[index+1:], false)
	}
	for _, after := range []int64{7, 10, 14, 20, 22} {
		requireNumbers(t, log.newReader(after), all, true)
	}
}

// If the first line of a file is damaged, the reader begins with the file before it. It must also search the
// damaged file before it reports that the record is missing.
func TestAReaderFindsARecordAfterADamagedLine(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(2)
	log.startFile()
	log.append(3)
	path := log.paths()[1]
	content, err := os.ReadFile(path)
	log.require(err)
	content[0] = 'x'
	log.require(os.WriteFile(path, content, 0o600))
	requireRecords(t, log.newReader(6), 7, 7, false)
	requireRecords(t, log.newReader(7), 1, 0, false)
	requireNumbers(t, log.newReader(4), []int64{1, 2, 3, 5, 6, 7}, true)
}

// The reader must tolerate a first file whose first line is incomplete.
func TestAReaderWaitsForTheFirstLine(t *testing.T) {
	log := newTestLog(t)
	reader := log.newReader(0)
	requireNumbers(t, reader, nil, false)
	log.startFile()
	path := log.paths()[0]
	content, err := os.ReadFile(path)
	log.require(err)
	log.require(os.Truncate(path, 10))
	requireNumbers(t, reader, nil, false)
	log.require(os.WriteFile(path, content, 0o600))
	requireRecords(t, reader, 1, 1, false)
}

func TestAReaderRefusesALaterFormat(t *testing.T) {
	log := newTestLog(t)
	started := &FileStartedRecord{RecordHeader: RecordHeader{Kind: KindFileStarted}, Format: FileFormat + 1, RetroVersion: "9.0.0"}
	log.require(log.writer.StartFile(logStart, numbered(started, 1)))
	_, _, err := log.newReader(0).Read()
	if err == nil || !strings.Contains(err.Error(), "9.0.0") {
		t.Errorf("got the error %v, want the version of deriba", err)
	}
}

func TestDamagedLinesDoNotCount(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(1)
	log.require(log.writer.Append([]byte(`{"record_number":77,"kind":"pau`), []byte("\x00\x00")))
	log.append(1)
	requireRecords(t, log.newReader(0), 1, 3, false)
	lastNumber, err := LastRecordNumber(log.directory)
	if err != nil || lastNumber != 3 {
		t.Errorf("the last number is %d (%v), want 3", lastNumber, err)
	}
}
