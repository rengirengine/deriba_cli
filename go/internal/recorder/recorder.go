// Package recorder writes the results of the measurements to the data directory:
//
//	pings/000123_2026-12-22T14.jsonl       the ping log (package pinglog)
//	silences/000001_2026-12-22T14.jsonl    the silences of years (pinglog.Archive)
//	routes/000001_2026-12-22T14.jsonl      the routes of years (pinglog.Archive)
//	history/                               the minutes and hours (package history)
//	computer.json                          the identifier of the computer
//	recorder.lock                          locked while a recorder is open
//
// The recorder first writes the observations to the ping log. It then decodes the same lines and calculates
// the records from them. After a crash, the next recorder reads the lines again, obtains the same records and
// writes the missing ones. Thus, only the ping log has to survive a crash.
package recorder

import (
	"errors"
	"fmt"
	"os"
	"time"

	"deriba/internal/history"
	"deriba/internal/minute"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/safefile"
)

type Options struct {
	DataDirectory string
	RetroVersion  string
	// Sync is nil except in tests (see safefile.Sync).
	Sync safefile.Sync
}

// Recorder records the measurements. Start, Receive and Close must be called from one goroutine. Next can be
// called concurrently from other goroutines.
//
// An error of Start or Receive means that some files are temporarily incomplete. The recorder continues and
// writes the missing lines of the ping log later. Only after ErrLocked, it does not record anything.
type Recorder struct {
	options    Options
	lock       *os.File
	computerID string

	log      *pinglog.Writer
	codec    *pinglog.Codec
	history  *history.Store
	silences *pinglog.Archive
	routes   *pinglog.Archive

	calculation *calculation
	lastNumber  int64
	// smallestNumber is the smallest number that a new record can have. Lower numbers may belong to lost records
	// (see smallestNumberAfter).
	smallestNumber int64
	// fileHour is the hour in which the newest log file was started. It is the zero time if a new file is
	// required.
	fileHour time.Time
	// startProblem is an error of Open that did not prevent the start.
	startProblem error
	// startResults contains results that Open could not write, because the newest log file cannot be continued.
	startResults []result
	published    publishedRecords
}

// Start begins the measurement of these targets or replaces the current ones. The first call also returns the
// errors that occurred in Open.
func (recorder *Recorder) Start(targets []pinglog.TargetDocument, at time.Time) error {
	startProblem := recorder.startProblem
	recorder.startProblem = nil
	fileProblem := recorder.startFileWhenDue(at)
	if errors.Is(fileProblem, ErrLocked) {
		return errors.Join(startProblem, fileProblem)
	}
	resultProblem := recorder.record(recorder.startResults, at)
	recorder.startResults = nil
	line := recorder.number(pinglog.NewTargetsRecord(targets, at), at)
	logProblem := recorder.save([]pinglog.RecordLine{line})
	archiveProblem := recorder.publish(line)
	calculationProblem := recorder.calculate([][]byte{line.Text}, at)
	return errors.Join(startProblem, fileProblem, resultProblem, logProblem, archiveProblem, calculationProblem)
}

func (recorder *Recorder) Receive(batch pinglog.Batch, now time.Time) error {
	fileProblem := recorder.startFileWhenDue(now)
	if errors.Is(fileProblem, ErrLocked) {
		return fileProblem
	}
	lines := recorder.codec.Encode(batch)
	logProblem := recorder.log.Append(lines...)
	calculationProblem := recorder.calculate(lines, now)
	return errors.Join(fileProblem, logProblem, calculationProblem)
}

// LastRecordNumber must be called from the goroutine that calls Start and Receive.
func (recorder *Recorder) LastRecordNumber() int64 {
	return recorder.lastNumber
}

// Close syncs all files and unlocks the data directory. It also writes the row of the current hour, because
// the minutes may have been overwritten before the next recorder starts.
func (recorder *Recorder) Close() error {
	logProblem := recorder.log.Sync()
	closeProblem := recorder.log.Close()
	hourProblem := recorder.history.FinishHours(recorder.fileHour.Add(minute.HourLength()))
	resultProblem := recorder.syncResults()
	lockProblem := recorder.lock.Close()
	return errors.Join(logProblem, closeProblem, hourProblem, resultProblem, lockProblem)
}

// calculate decodes lines of the log and records the results.
func (recorder *Recorder) calculate(lines [][]byte, now time.Time) error {
	var results []result
	for _, line := range lines {
		decoded, err := recorder.codec.Decode(line)
		if err != nil {
			return fmt.Errorf("the recorder cannot read a line of the file with the individual pings: %w", err)
		}
		results = append(results, recorder.calculation.process(decoded)...)
	}
	return recorder.record(results, now)
}

// record writes results to the log. They are synced before they are published and written to the other files.
func (recorder *Recorder) record(results []result, now time.Time) error {
	if len(results) == 0 {
		return nil
	}
	var lines []pinglog.RecordLine
	for _, result := range results {
		lines = append(lines, recorder.number(result.document, now))
	}
	problems := []error{recorder.save(lines), recorder.writeHistory(results)}
	for _, line := range lines {
		problems = append(problems, recorder.publish(line))
	}
	return errors.Join(problems...)
}

// number assigns the next number to a document and returns its line. The number is the time in milliseconds,
// or the last number plus one if that is higher. Two records of a computer must never have the same number,
// even if the log was deleted, because servers reject numbers that they already have.
func (recorder *Recorder) number(document pinglog.Record, now time.Time) pinglog.RecordLine {
	recorder.lastNumber = max(recorder.lastNumber+1, recorder.smallestNumber, now.UnixMilli())
	return pinglog.EncodeRecord(document, recorder.lastNumber)
}

// save writes records to the log and syncs it.
func (recorder *Recorder) save(records []pinglog.RecordLine) error {
	var lines [][]byte
	for _, record := range records {
		lines = append(lines, record.Text)
	}
	err := recorder.log.Append(lines...)
	if err != nil {
		return err
	}
	return recorder.log.Sync()
}

// publish passes a record of the log to the readers and to the archives.
func (recorder *Recorder) publish(line pinglog.RecordLine) error {
	recorder.published.add(line)
	silenceProblem := recorder.silences.Add(line)
	routeProblem := recorder.routes.Add(line)
	return errors.Join(silenceProblem, routeProblem)
}

// writeHistory writes the finished minutes among these results to the history, and the hours that ended with
// them. It ignores the other results.
func (recorder *Recorder) writeHistory(results []result) error {
	var minutes []record.Minute
	for _, result := range results {
		if result.minute != nil {
			minutes = append(minutes, *result.minute)
		}
	}
	if len(minutes) == 0 {
		return nil
	}
	minuteProblem := recorder.history.WriteMinutes(minutes...)
	hourProblem := recorder.history.FinishHours(minutes[len(minutes)-1].StartedAt.Add(minute.Length()))
	return errors.Join(minuteProblem, hourProblem)
}

// syncResults syncs the files outside the log. This must happen before a new log file begins, because a
// recorder that restarts reads only the newest log file.
func (recorder *Recorder) syncResults() error {
	historyProblem := recorder.history.Sync()
	silenceProblem := recorder.silences.Sync()
	routeProblem := recorder.routes.Sync()
	return errors.Join(historyProblem, silenceProblem, routeProblem)
}
