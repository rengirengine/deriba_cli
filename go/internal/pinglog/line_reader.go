package pinglog

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"deriba/internal/safefile"
)

// lineReader reads the lines of the log while a recorder may append further lines. After the end of a file,
// it continues with the next file.
type lineReader struct {
	directory string
	// file is nil until the reader opens its first file.
	file       *os.File
	fileNumber int
	// unfinished is the start of a line that the recorder is still writing.
	unfinished []byte
}

// openFirstFile opens the newest file that isEarlyEnough accepts, or the oldest file if it does not accept
// any. After an error, no file is open.
func (reader *lineReader) openFirstFile(isEarlyEnough func(started *FileStartedRecord) bool) error {
	files, err := listFiles(reader.directory)
	if err != nil {
		return err
	}
	for _, file := range slices.Backward(files) {
		started, err := readFileStart(file)
		if err == nil {
			err = reader.open(file)
		}
		if errors.Is(err, os.ErrNotExist) {
			// The recorder has just deleted this file and all older ones. The reader begins with the next newer file,
			// which is already open.
			return nil
		}
		if err != nil {
			reader.close()
			return fmt.Errorf("Deriba cannot open the stored pings: %w", err)
		}
		if started != nil && isEarlyEnough(started) {
			return nil
		}
	}
	return nil
}

// readFileStart returns the first line of a file, or nil if the line is damaged.
func readFileStart(file numberedFile) (*FileStartedRecord, error) {
	opened, err := os.Open(file.path)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	firstLine, err := bufio.NewReader(opened).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return DecodeFileStart(firstLine), nil
}

func (reader *lineReader) open(file numberedFile) error {
	opened, err := os.Open(file.path)
	if err != nil {
		return err
	}
	reader.close()
	reader.file = opened
	reader.fileNumber = file.number
	reader.unfinished = nil
	return nil
}

// startOver makes the next call of read begin with the oldest file.
func (reader *lineReader) startOver() {
	reader.close()
	reader.fileNumber = 0
}

func (reader *lineReader) close() {
	if reader.file != nil {
		// An error of Close is irrelevant, because the file was opened only for reading.
		_ = reader.file.Close()
		reader.file = nil
	}
}

// read returns the next lines of the open file or, after its end, those of the next file. The result is empty
// if the log does not contain further lines yet. The second result is true if the user deleted the log and
// these are the first lines of a new one.
func (reader *lineReader) read() ([][]byte, bool, error) {
	isAnotherLog := false
	for {
		lines, err := reader.readOpenFile()
		if err != nil || len(lines) > 0 {
			return lines, isAnotherLog, err
		}
		next, isInAnotherLog, err := reader.findNextFile()
		if err != nil || next == nil {
			return nil, isAnotherLog, err
		}
		// The recorder may have appended lines before it started the next file. Now that the next file exists, the
		// open file no longer changes.
		lines, err = reader.readOpenFile()
		if err != nil || len(lines) > 0 {
			return lines, isAnotherLog, err
		}
		err = reader.open(*next)
		isDeleted := errors.Is(err, os.ErrNotExist)
		if err != nil && !isDeleted {
			return nil, false, fmt.Errorf("Deriba cannot open the stored pings: %w", err)
		}
		isAnotherLog = isAnotherLog || isInAnotherLog
	}
}

func (reader *lineReader) readOpenFile() ([][]byte, error) {
	if reader.file == nil {
		return nil, nil
	}
	content, err := io.ReadAll(reader.file)
	if err != nil {
		return nil, fmt.Errorf("Deriba cannot read the stored pings: %w", err)
	}
	lines, unfinished := completeLines(append(reader.unfinished, content...))
	reader.unfinished = unfinished
	return lines, nil
}

// findNextFile returns the file after the open one, or nil if the open file is the newest. The second result
// is true if the file belongs to a new log, because the user deleted the log of the open file.
func (reader *lineReader) findNextFile() (*numberedFile, bool, error) {
	next, isInAnotherLog, err := reader.findNextListedFile()
	if err != nil || next == nil || isInAnotherLog || next.number == reader.fileNumber+1 {
		return next, isInAnotherLog, err
	}
	// If the recorder creates files while the directory is being read, the list can contain a new file without
	// its predecessor. A second list contains both, because the predecessor already exists before the second
	// reading.
	return reader.findNextListedFile()
}

// findNextListedFile returns the results of findNextFile according to a single list of the directory.
func (reader *lineReader) findNextListedFile() (*numberedFile, bool, error) {
	files, err := listFiles(reader.directory)
	if err != nil || len(files) == 0 {
		return nil, false, err
	}
	if reader.isOutside(files) {
		return &files[0], true, nil
	}
	for _, file := range files {
		if file.number > reader.fileNumber {
			return &file, false, nil
		}
	}
	return nil, false, nil
}

// isOutside returns true if the open file does not belong to the log that consists of these files. The
// absence of the open file is not sufficient, because the recorder deletes old files.
func (reader *lineReader) isOutside(files []numberedFile) bool {
	if reader.file == nil {
		return false
	}
	for _, file := range files {
		if file.number == reader.fileNumber {
			return !safefile.IsStillAt(reader.file, file.path)
		}
	}
	return files[len(files)-1].number < reader.fileNumber
}
