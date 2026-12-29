package recorder

import (
	"context"
	"slices"
	"sync"

	"deriba/internal/pinglog"
)

// Answer contains the records after a number. The text of the records must not be modified, because several
// readers share it.
type Answer struct {
	Records []pinglog.RecordLine
	// RecordsAreMissing is true if the log no longer contains all records between the requested number and the
	// first entry of Records.
	RecordsAreMissing bool
}

// Next returns records after a number, but not necessarily all of them. If there are no newer records, it
// waits for the next one. It returns an empty Answer if ctx ends first. Close does not end the wait.
func (recorder *Recorder) Next(ctx context.Context, after int64) (Answer, error) {
	for {
		// The channel must be requested before the records. Otherwise, a record that is published between the two
		// calls would not end the wait.
		isPublished := recorder.published.waitForNext()
		answer, err := recorder.recordsAfter(after)
		if err != nil || len(answer.Records) > 0 {
			return answer, err
		}
		select {
		case <-isPublished:
		case <-ctx.Done():
			return Answer{}, nil
		}
	}
}

// recordsAfter returns the records after a number from memory, or from the log if they are older.
func (recorder *Recorder) recordsAfter(number int64) (Answer, error) {
	records, isInMemory := recorder.published.after(number)
	if isInMemory {
		return Answer{Records: records}, nil
	}
	reader, err := pinglog.NewRecordReader(recorder.options.DataDirectory, number)
	if err != nil {
		return Answer{}, err
	}
	defer reader.Close()
	records, areMissing, err := reader.Read()
	return Answer{Records: records, RecordsAreMissing: areMissing}, err
}

// recentRecordCount is the number of records that are kept in memory. This corresponds to the minutes of
// about two hours.
const recentRecordCount = 120

// publishedRecords contains the newest records. It is safe for concurrent use.
type publishedRecords struct {
	mutex   sync.Mutex
	records []pinglog.RecordLine
	// numberBefore is the number of the record before the first one in records.
	numberBefore int64
	// next is closed when a record is added. It is nil if no reader is waiting.
	next chan struct{}
}

// beginAfter removes all records. The next record follows the record with this number.
func (published *publishedRecords) beginAfter(number int64) {
	published.mutex.Lock()
	defer published.mutex.Unlock()
	published.records = nil
	published.numberBefore = number
}

func (published *publishedRecords) add(record pinglog.RecordLine) {
	published.mutex.Lock()
	defer published.mutex.Unlock()
	published.records = append(published.records, record)
	if len(published.records) > recentRecordCount {
		published.numberBefore = published.records[0].Number
		published.records = slices.Delete(published.records, 0, 1)
	}
	if published.next != nil {
		close(published.next)
		published.next = nil
	}
}

// waitForNext returns a channel that is closed when the next record is added.
func (published *publishedRecords) waitForNext() <-chan struct{} {
	published.mutex.Lock()
	defer published.mutex.Unlock()
	if published.next == nil {
		published.next = make(chan struct{})
	}
	return published.next
}

// after returns the records that follow the record with this number. The second result is false if that
// record is not in memory, for example because it is older or belongs to a deleted log.
func (published *publishedRecords) after(number int64) ([]pinglog.RecordLine, bool) {
	published.mutex.Lock()
	defer published.mutex.Unlock()
	if number == published.numberBefore {
		return slices.Clone(published.records), true
	}
	for index, record := range published.records {
		if record.Number == number {
			return slices.Clone(published.records[index+1:]), true
		}
	}
	return nil, false
}
