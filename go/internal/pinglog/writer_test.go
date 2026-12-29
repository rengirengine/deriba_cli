package pinglog

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/safefile"
)

func TestTheLastNumberCanBeInAnEarlierFile(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(3)
	log.require(log.writer.StartFile(atSecond(3600), []byte("damaged")))
	lastNumber, err := LastRecordNumber(log.directory)
	if err != nil || lastNumber != 4 {
		t.Errorf("the last number is %d (%v), want 4", lastNumber, err)
	}
}

func TestAWriterContinuesAnUnfinishedLine(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	_, err := log.writer.file.WriteString(`{"from":1000,`)
	log.require(err)
	writer, lines, err := ContinueNewestFile(log.directory, safefile.Skip)
	log.require(err)
	defer writer.Close()
	if len(lines) != 2 || string(lines[1]) != `{"from":1000,` {
		t.Errorf("got the lines %q", lines)
	}
	log.require(writer.Append(pauseLine(2)))
	requireRecords(t, log.newReader(0), 1, 2, false)
	if !writer.IsReady() {
		t.Error("the writer needs another file")
	}
}

func TestAWriterWithoutALogNeedsAFile(t *testing.T) {
	directory := t.TempDir()
	writer, lines, err := ContinueNewestFile(directory, safefile.Skip)
	if err != nil || len(lines) > 0 || writer.IsReady() {
		t.Fatalf("got the lines %q and the error %v from an empty directory", lines, err)
	}
	err = writer.Append([]byte("{}"))
	if err == nil {
		t.Error("the writer wrote without a file")
	}
}

// The newest file can belong to another user, for example after Deriba ran with sudo.
func TestAWriteProtectedFileIsFollowedByAnother(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.append(1)
	log.require(os.Chmod(log.paths()[0], 0o444))
	writer, lines, err := ContinueNewestFile(log.directory, safefile.Skip)
	log.require(err)
	if len(lines) != 3 || writer.IsReady() {
		t.Errorf("got %d lines (ready: %v), want 3 lines and a writer without a file", len(lines), writer.IsReady())
	}
	log.writer = writer
	log.startFile()
	log.append(1)
	requireRecords(t, log.newReader(0), 1, 4, false)
}

func TestTheFilesOfAWeekStay(t *testing.T) {
	log := newTestLog(t)
	directory := logDirectory(log.directory)
	log.require(os.MkdirAll(directory, 0o755))
	for number := range keptFileCount + 4 {
		log.require(os.WriteFile(newNumberedFile(directory, number+1, logStart).path, nil, 0o644))
	}
	notes := filepath.Join(directory, "000001_notes.txt")
	log.require(os.WriteFile(notes, nil, 0o644))
	for _, wantCount := range []int{keptFileCount + 3, keptFileCount + 2, keptFileCount + 1, keptFileCount, keptFileCount} {
		log.startFile()
		paths := log.paths()
		if len(paths) != wantCount {
			t.Errorf("%d files stay, want %d", len(paths), wantCount)
		}
		if !log.writer.IsReady() {
			t.Error("the newest file is gone")
		}
	}
	_, err := os.Stat(notes)
	log.require(err)
}

// The user can lock a file of the log to keep it. The test uses two directories with content instead, because
// they cannot be deleted either.
func TestAFileThatCannotBeDeletedStays(t *testing.T) {
	log := newTestLog(t)
	directory := logDirectory(log.directory)
	for number := range 2 {
		locked := newNumberedFile(directory, number+1, logStart).path
		log.require(os.MkdirAll(filepath.Join(locked, "content"), 0o755))
	}
	log.writer.fileNumber = 2
	for range keptFileCount + 5 {
		log.startFile()
		log.append(1)
	}
	paths := log.paths()
	if len(paths) != keptFileCount+2 {
		t.Errorf("%d files stay, want those of a week and the two locked ones", len(paths))
	}
	last := log.lastNumber
	requireRecords(t, log.newReader(last-2), last-1, last, false)
}

// The numbers determine the order of the files, because hours repeat after the clock is set back.
func TestTheFilesAreOrderedByTheirNumbers(t *testing.T) {
	directory := t.TempDir()
	for _, file := range []numberedFile{
		newNumberedFile(directory, 999999, atSecond(7200)),
		newNumberedFile(directory, 1000000, atSecond(3600)),
		newNumberedFile(directory, 1000001, logStart),
	} {
		err := os.WriteFile(file.path, nil, 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
	files, err := listFiles(directory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range files {
		names = append(names, filepath.Base(file.path))
	}
	want := []string{"999999_2026-03-02T09.jsonl", "1000000_2026-03-02T08.jsonl", "1000001_2026-03-02T07.jsonl"}
	if !slices.Equal(names, want) {
		t.Errorf("got the files %q, want %q", names, want)
	}
}

func TestADeletedFileKeepsItsNumber(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.startFile()
	log.require(os.RemoveAll(logDirectory(log.directory)))
	log.startFile()
	paths := log.paths()
	if len(paths) != 1 || !strings.HasPrefix(filepath.Base(paths[0]), "000003_") {
		t.Errorf("got the files %q, want the number 3", paths)
	}
}

// refuseWrites makes each write fail, as on a full disk.
func (log *testLog) refuseWrites() {
	log.t.Helper()
	readOnly, err := os.Open(log.writer.file.Name())
	log.require(err)
	log.require(log.writer.file.Close())
	log.writer.file = readOnly
}

// allowWrites undoes refuseWrites.
func (log *testLog) allowWrites() {
	log.t.Helper()
	working, err := openForAppending(log.writer.file.Name())
	log.require(err)
	log.require(log.writer.file.Close())
	log.writer.file = working
}

func TestLinesWaitForTheDisk(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.refuseWrites()
	for number := range int64(3) {
		err := log.writer.Append(pauseLine(number + 2))
		if err == nil {
			t.Fatal("a line was written")
		}
	}
	requireRecords(t, log.newReader(1), 2, 1, false)
	log.allowWrites()
	log.require(log.writer.Append(pauseLine(5)))
	requireRecords(t, log.newReader(1), 2, 5, false)
}

func TestTooManyWaitingLinesNeedAnotherFile(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.refuseWrites()
	// Including its line break, the line has a quarter of maximumWaitingBytes.
	line := []byte(strings.Repeat("x", maximumWaitingBytes/4-1))
	for range 5 {
		if !log.writer.IsReady() {
			t.Fatal("the writer dropped the lines too early")
		}
		err := log.writer.Append(line)
		if err == nil {
			t.Fatal("a line was written")
		}
	}
	if log.writer.IsReady() || len(log.writer.waiting) > 0 {
		t.Errorf("%d bytes still wait", len(log.writer.waiting))
	}
	log.lastNumber = 1
	log.startFile()
	log.append(1)
	requireRecords(t, log.newReader(1), 2, 3, false)
}

func TestTooManyLinesWithoutAFileAreDropped(t *testing.T) {
	writer := &Writer{directory: t.TempDir(), sync: safefile.Skip}
	line := []byte(strings.Repeat("x", maximumWaitingBytes/4))
	for range 20 {
		err := writer.Append(line)
		if err == nil {
			t.Fatal("a line was written")
		}
		if len(writer.waiting) > maximumWaitingBytes {
			t.Fatalf("%d bytes wait", len(writer.waiting))
		}
	}
}

// The disk has free space again when the next file begins.
func TestWaitingLinesReachTheirFileBeforeTheNextOne(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.refuseWrites()
	err := log.writer.Append(pauseLine(2))
	if err == nil {
		t.Fatal("a line was written")
	}
	log.allowWrites()
	log.lastNumber = 2
	log.startFile()
	requireRecords(t, log.newReader(0), 1, 3, false)
}

// A line can contain numbers that are defined only in its own file.
func TestWaitingLinesDoNotReachTheNextFile(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.refuseWrites()
	err := log.writer.Append([]byte(`{"from":1000,"until":2000,"pings":[[1,0,-1]]}`))
	if err == nil {
		t.Fatal("a line was written")
	}
	log.startFile()
	log.append(1)
	content, err := os.ReadFile(log.paths()[1])
	log.require(err)
	if strings.Contains(string(content), `"pings"`) {
		t.Errorf("the next file contains a line of the file before it:\n%s", content)
	}
}

// A full disk can accept a part of a write.
func TestTheRestOfAWriteFollows(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	reading, writing, err := os.Pipe()
	log.require(err)
	defer reading.Close()
	log.require(log.writer.file.Close())
	log.writer.file = writing
	log.require(writing.SetWriteDeadline(time.Now().Add(20 * time.Millisecond)))
	text := strings.Repeat("0123456789", 50_000)
	err = log.writer.Append([]byte(text))
	if !errors.Is(err, os.ErrDeadlineExceeded) || len(log.writer.waiting) == len(text)+1 {
		t.Fatalf("got the error %v while %d bytes wait, want a pipe that is full", err, len(log.writer.waiting))
	}
	log.require(writing.SetWriteDeadline(time.Time{}))
	received := make(chan string)
	go func() {
		content := make([]byte, len(text)+1)
		// A read error leaves zeros, which the comparison detects.
		_, _ = io.ReadFull(reading, content)
		received <- string(content)
	}()
	log.require(log.writer.Append())
	if got := <-received; got != text+"\n" {
		t.Errorf("got %d bytes that differ from the line", len(got))
	}
}

func TestAFileThatCannotBeStartedDoesNotEndTheOldOne(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	directory := logDirectory(log.directory)
	log.require(os.Chmod(directory, 0o555))
	defer os.Chmod(directory, 0o755)
	err := log.writer.StartFile(atSecond(3600), []byte("{}"))
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("got the error %v, want a refused file", err)
	}
	log.append(1)
	requireRecords(t, log.newReader(0), 1, 2, false)
	if len(log.paths()) != 1 {
		t.Errorf("got the files %q", log.paths())
	}
}
