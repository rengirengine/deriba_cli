package pinglog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

// RecordReader returns each record of the log once, in the order of the record numbers. A recorder may append
// further records at the same time. Programs can store the last number and continue later with a new reader.
type RecordReader struct {
	lines *lineReader
	// lastNumber is the number of the last returned record, or initially the number that NewRecordReader
	// received.
	lastNumber int64
	// hasFoundLastNumber is true if the log contains the record with the number lastNumber. The records after it
	// are then complete.
	hasFoundLastNumber bool
	areMissing         bool
	// hasBegun is true after the reader has determined whether the log contains the record with the initial
	// number.
	hasBegun bool
}

// NewRecordReader returns a reader for the records after the given number. The number 0 stands for the
// beginning of the log. If the log does not contain the given record, the reader returns all records. The
// user may have deleted the log or restored an older copy of it, so records with lower numbers can be new.
func NewRecordReader(dataDirectory string, after int64) (*RecordReader, error) {
	reader := &RecordReader{lines: &lineReader{directory: logDirectory(dataDirectory)}, lastNumber: after}
	err := reader.lines.openFirstFile(func(started *FileStartedRecord) bool {
		return started.PreviousRecordNumber <= after
	})
	if err != nil {
		return nil, err
	}
	return reader, nil
}

// beginAnotherLog makes the reader return all records of a log whose numbers do not continue the previous
// ones.
func (reader *RecordReader) beginAnotherLog() {
	reader.areMissing = true
	reader.lastNumber = 0
}

func (reader *RecordReader) Close() {
	reader.lines.close()
}

// Read returns the next records. The list is empty if the log does not contain further records yet. The
// second result is true if the log no longer contains some of the records between the last returned one and
// these ones.
func (reader *RecordReader) Read() ([]RecordLine, bool, error) {
	for {
		lines, isAnotherLog, err := reader.lines.read()
		if err != nil {
			return nil, false, err
		}
		if isAnotherLog && len(lines) > 0 {
			first, _ := decodeHeader(lines[0])
			if first.RecordNumber <= reader.lastNumber {
				reader.beginAnotherLog()
			}
		}
		if !reader.hasBegun && !reader.findStart(lines) {
			reader.beginAnotherLog()
			reader.lines.startOver()
			continue
		}
		var records []RecordLine
		for _, line := range lines {
			isNew, number, err := reader.checkLine(line)
			if err != nil {
				return nil, false, err
			}
			if isNew {
				records = append(records, RecordLine{Number: number, Text: slices.Clip(line)})
			}
		}
		if len(records) > 0 || len(lines) == 0 {
			areMissing := reader.areMissing
			reader.areMissing = false
			return records, areMissing, nil
		}
	}
}

// findStart searches the next lines for the record with the initial number. It returns false if the log does
// not contain this record.
func (reader *RecordReader) findStart(lines [][]byte) bool {
	if len(lines) == 0 {
		// The reader has reached the end of the log. If the log does not have a file yet, the result remains open.
		reader.hasBegun = reader.lines.file != nil && reader.lastNumber > 0
		return !reader.hasBegun
	}
	for _, line := range lines {
		header, isRecord := decodeHeader(line)
		if !isRecord {
			continue
		}
		started := DecodeFileStart(line)
		isBeforeFile := started != nil && started.PreviousRecordNumber == reader.lastNumber
		if isBeforeFile || header.RecordNumber >= reader.lastNumber {
			reader.hasBegun = true
			return isBeforeFile || header.RecordNumber == reader.lastNumber
		}
	}
	return true
}

// checkLine returns true and the record number if the line is a record that the reader has not returned yet.
func (reader *RecordReader) checkLine(line []byte) (bool, int64, error) {
	header, isRecord := decodeHeader(line)
	if !isRecord {
		return false, 0, nil
	}
	if header.Kind == KindFileStarted {
		err := reader.checkStart(line)
		if err != nil {
			return false, 0, err
		}
	}
	isNew := header.RecordNumber > reader.lastNumber
	if isNew {
		// Records can only be missing before the first record of a list, because a list never contains lines of two
		// files.
		reader.areMissing = reader.areMissing || !reader.hasFoundLastNumber
		reader.lastNumber = header.RecordNumber
	}
	if header.RecordNumber == reader.lastNumber {
		reader.hasFoundLastNumber = true
	}
	return isNew, header.RecordNumber, nil
}

// checkStart determines whether the last returned record is the last one before this file. It returns an
// error if a newer version of Deriba wrote the file.
func (reader *RecordReader) checkStart(line []byte) error {
	var started FileStartedRecord
	err := json.Unmarshal(line, &started)
	if err != nil {
		return fmt.Errorf("Deriba cannot read the first line of a file with individual pings: %w", err)
	}
	if started.Format > FileFormat {
		return fmt.Errorf("version %s of Deriba stored the pings, which this older version cannot read. Install the latest version", started.RetroVersion)
	}
	reader.hasFoundLastNumber = started.PreviousRecordNumber == reader.lastNumber
	return nil
}

// DecodeFileStart returns nil if the line is not the first line of a file.
func DecodeFileStart(line []byte) *FileStartedRecord {
	record, err := DecodeRecord(line)
	if err != nil {
		return nil
	}
	started, _ := record.(*FileStartedRecord)
	return started
}

// LastRecordNumber returns the number of the last record in the log, or 0 if the log does not contain
// records. It ignores files that cannot be read.
func LastRecordNumber(dataDirectory string) (int64, error) {
	files, err := listFiles(logDirectory(dataDirectory))
	if err != nil {
		return 0, err
	}
	for _, file := range slices.Backward(files) {
		content, err := os.ReadFile(file.path)
		if err != nil {
			continue
		}
		// The loop includes the last line, because a crash can leave a record without its line break.
		for _, line := range slices.Backward(bytes.Split(content, []byte("\n"))) {
			header, isRecord := decodeHeader(line)
			if isRecord {
				return header.RecordNumber, nil
			}
		}
	}
	return 0, nil
}
