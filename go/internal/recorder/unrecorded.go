package recorder

import (
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// Unrecorded contains the measurements that do not have a record yet. The recorder writes a silence only
// after a minute, and a minute only after its end.
type Unrecorded struct {
	// Records contains the records that would be written if the measurement ended now. They do not have numbers.
	Records []pinglog.Record
	// Minutes contains the minutes among Records. The last one is incomplete.
	Minutes []record.Minute
	// KnownUntil is the time of the latest observation.
	KnownUntil time.Time
}

// ReadUnrecorded returns the measurements of a data directory that do not have a record yet. It continues the
// calculation with the newest log file. A recorder can write at the same time, because this function does not
// change any files. The result is empty if there is no file or if this version of Deriba cannot continue it.
func ReadUnrecorded(dataDirectory string) (Unrecorded, error) {
	lines, err := pinglog.ReadNewestFile(dataDirectory)
	if err != nil {
		return Unrecorded{}, err
	}
	_, calculation := startOfFile(lines)
	if calculation == nil {
		return Unrecorded{}, nil
	}
	var unrecorded Unrecorded
	cause := causeOfPanic(func() { unrecorded = calculation.finishWith(lines) })
	if cause != nil {
		// The recorder reports files that it cannot continue.
		return Unrecorded{}, nil
	}
	return unrecorded, nil
}

// finishWith processes the lines of a file and returns the measurements that do not have a record afterward.
// The calculation cannot be continued after this call.
func (calculation *calculation) finishWith(lines [][]byte) Unrecorded {
	codec := pinglog.NewCodec()
	for _, line := range lines {
		decoded, err := codec.Decode(line)
		if err == nil {
			calculation.process(decoded)
		}
	}
	unrecorded := Unrecorded{KnownUntil: calculation.Builder.RecordUnfinished()}
	for _, result := range calculation.takeResults() {
		unrecorded.Records = append(unrecorded.Records, result.document)
		if result.minute != nil {
			unrecorded.Minutes = append(unrecorded.Minutes, *result.minute)
		}
	}
	return unrecorded
}
