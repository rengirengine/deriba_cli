package recorder

import (
	"errors"
	"slices"

	"deriba/internal/minute"
	"deriba/internal/pinglog"
)

// repetition calculates the records of the newest log file again. It also passes the records and minutes to
// the archives and the history, which may have lost them in a crash.
type repetition struct {
	recorder *Recorder
	started  *pinglog.FileStartedRecord
	results  []result
	// recorded counts the results in the file by their identities.
	recorded   map[string]int
	lastNumber int64
	problems   []error
}

// newRepetition returns nil if the file cannot be continued.
func (recorder *Recorder) newRepetition(lines [][]byte) *repetition {
	started, calculation := startOfFile(lines)
	if calculation == nil {
		return nil
	}
	recorder.calculation = calculation
	recorder.published.beginAfter(started.PreviousRecordNumber)
	return &repetition{recorder: recorder, started: started, recorded: map[string]int{}}
}

func (repetition *repetition) readLine(line []byte) {
	recorder := repetition.recorder
	decoded, err := recorder.codec.Decode(line)
	if err != nil {
		// The line was damaged by a crash. Later lines can still be intact.
		return
	}
	if decoded.RecordNumber != 0 {
		repetition.lastNumber = decoded.RecordNumber
		err := recorder.publish(pinglog.RecordLine{Number: decoded.RecordNumber, Text: slices.Clip(line)})
		repetition.problems = append(repetition.problems, err)
	}
	if decoded.Kind.IsResult() {
		document, err := pinglog.DecodeRecord(line)
		repetition.problems = append(repetition.problems, err)
		repetition.recorded[pinglog.ResultIdentity(document)]++
	}
	repetition.results = append(repetition.results, recorder.calculation.process(decoded)...)
}

// finish determines whether the recorder can continue the file. It returns the results that were not written
// to the file because of a crash.
func (repetition *repetition) finish() ([]result, error) {
	recorder := repetition.recorder
	hasSameWriter := repetition.started.RetroVersion == recorder.options.RetroVersion &&
		repetition.started.ComputerID == recorder.computerID
	hasAllRecords := repetition.lastNumber >= recorder.lastNumber
	if hasSameWriter && hasAllRecords {
		recorder.fileHour = pinglog.TimeOfUnixSeconds(repetition.started.UnixSeconds).Truncate(minute.HourLength())
	}
	if !hasAllRecords {
		// An archive contains records that are missing from the log. Readers are informed of missing records at the
		// start of the next file.
		recorder.published.beginAfter(recorder.lastNumber)
	}
	var recorded []result
	var missing []result
	for _, result := range repetition.results {
		identity := pinglog.ResultIdentity(result.document)
		if repetition.recorded[identity] == 0 {
			missing = append(missing, result)
			continue
		}
		repetition.recorded[identity]--
		recorded = append(recorded, result)
	}
	repetition.problems = append(repetition.problems, recorder.writeHistory(recorded))
	return missing, errors.Join(repetition.problems...)
}
