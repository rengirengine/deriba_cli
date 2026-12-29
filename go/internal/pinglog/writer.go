package pinglog

import (
	"errors"
	"fmt"
	"os"
	"time"

	"deriba/internal/safefile"
)

// maximumWaitingBytes limits the lines that remain in memory because they cannot be written, for example on a
// full disk. It corresponds to several hours of pings.
const maximumWaitingBytes = 4 << 20

// Writer appends lines to the newest file of the log. Only one writer may use a data directory at a time.
//
// Lines that cannot be written remain in memory until the next call. If they exceed maximumWaitingBytes, the
// writer drops them and closes the file. The file is then incomplete, and the writer needs a new one.
type Writer struct {
	directory string
	sync      safefile.Sync
	// fileNumber is the number of the newest file. The next file gets a higher number, even if the user deleted
	// the newest one.
	fileNumber int
	// file is nil when the writer needs a new file.
	file    *os.File
	waiting []byte
}

// ContinueNewestFile returns a writer for the newest file of the log and the lines of this file. The lines
// are nil if the log does not have a file. The writer needs a new file if the newest one is write-protected,
// for example because it belongs to another user.
func ContinueNewestFile(dataDirectory string, sync safefile.Sync) (*Writer, [][]byte, error) {
	writer := &Writer{directory: logDirectory(dataDirectory), sync: sync}
	files, err := listFiles(writer.directory)
	if err != nil || len(files) == 0 {
		return writer, nil, err
	}
	newest := files[len(files)-1]
	writer.fileNumber = newest.number
	lines, hasUnfinishedLine, err := newest.readLines()
	if err != nil {
		return writer, nil, err
	}
	file, err := openForAppending(newest.path)
	if err != nil {
		return writer, lines, nil
	}
	writer.file = file
	if hasUnfinishedLine {
		writer.waiting = []byte("\n")
	}
	return writer, lines, nil
}

// IsReady returns false when the writer needs a new file, for example after the user deleted the newest one.
func (writer *Writer) IsReady() bool {
	return writer.file != nil && safefile.IsStillAt(writer.file, writer.file.Name())
}

// StartFile creates a file with these lines and deletes the files that are too old. If the new file cannot be
// created, StartFile returns an error and the writer continues the previous file.
func (writer *Writer) StartFile(startedAt time.Time, firstLines ...[]byte) error {
	err := os.MkdirAll(writer.directory, 0o755)
	if err != nil {
		return fmt.Errorf("the recorder cannot create the folder for the pings: %w", err)
	}
	files, err := listFiles(writer.directory)
	if err != nil {
		return err
	}
	// Try to write the waiting lines to the previous file. An error is irrelevant, because the new file does not
	// depend on these lines.
	_ = writer.Sync()
	number := writer.fileNumber + 1
	if len(files) > 0 {
		number = max(number, files[len(files)-1].number+1)
	}
	created := newNumberedFile(writer.directory, number, startedAt)
	err = writer.sync.CreateFile(created.path, joinLines(firstLines))
	if err != nil {
		// The file can exist although the sync of its directory failed. Readers would then expect all later lines
		// in it.
		_ = os.Remove(created.path)
		return fmt.Errorf("the recorder cannot create a file for the pings: %w", err)
	}
	file, err := openForAppending(created.path)
	if err != nil {
		_ = os.Remove(created.path)
		return fmt.Errorf("the recorder cannot create a file for the pings: %w", err)
	}
	// An error of Close is irrelevant, because the previous file does not receive further lines.
	_ = writer.Close()
	writer.fileNumber = number
	writer.file = file
	writer.waiting = nil
	deleteOldFiles(append(files, created), keptFileCount)
	return nil
}

// Append writes the waiting lines and then these lines.
func (writer *Writer) Append(lines ...[]byte) error {
	writer.waiting = append(writer.waiting, joinLines(lines)...)
	if len(writer.waiting) == 0 {
		return nil
	}
	if writer.file == nil {
		writer.dropTooManyLines()
		return errors.New("the recorder cannot store the pings, because it could not create a file for them")
	}
	written, err := writer.file.Write(writer.waiting)
	writer.waiting = writer.waiting[written:]
	if err != nil {
		writer.dropTooManyLines()
		return fmt.Errorf("the recorder cannot store the pings: %w", err)
	}
	return nil
}

func (writer *Writer) dropTooManyLines() {
	if len(writer.waiting) > maximumWaitingBytes {
		writer.waiting = nil
		// The writes to this file have already failed, so an error of Close is irrelevant.
		_ = writer.Close()
	}
}

// Sync writes the waiting lines and returns when all lines are stored on the disk.
func (writer *Writer) Sync() error {
	err := writer.Append()
	if err != nil || writer.file == nil {
		return err
	}
	err = writer.sync.File(writer.file)
	if err != nil {
		return fmt.Errorf("the recorder cannot save the file with the individual pings: %w", err)
	}
	return nil
}

// Close closes the file. The writer then needs a new one.
func (writer *Writer) Close() error {
	if writer.file == nil {
		return nil
	}
	err := writer.file.Close()
	writer.file = nil
	if err != nil {
		return fmt.Errorf("the recorder cannot close the file with the individual pings: %w", err)
	}
	return nil
}
