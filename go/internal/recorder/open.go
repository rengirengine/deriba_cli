package recorder

// This file contains the start of a recorder. The recorder reads the newest log file again, because the
// previous recorder may have crashed.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"deriba/internal/history"
	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// Open locks the data directory and continues its log. It returns ErrLocked if another recorder is using the
// directory. Damaged files do not prevent the start. Their errors are returned by the first call of Start.
func Open(options Options, now time.Time) (*Recorder, error) {
	recorder := &Recorder{
		options: options,
		codec:   pinglog.NewCodec(),
		history: history.NewStore(options.DataDirectory, options.Sync),
	}
	err := recorder.takeDirectory()
	if err != nil {
		return nil, err
	}
	recorder.startProblem = recorder.continueFiles(now)
	return recorder, nil
}

// continueFiles restores the state of the previous recorder from the files of the data directory.
func (recorder *Recorder) continueFiles(now time.Time) error {
	directory := recorder.options.DataDirectory
	silences, silenceProblem := pinglog.OpenSilenceArchive(directory, recorder.options.Sync)
	recorder.silences = silences
	routes, routeProblem := pinglog.OpenRouteArchive(directory, recorder.options.Sync)
	recorder.routes = routes
	lastLoggedNumber, numberProblem := pinglog.LastRecordNumber(directory)
	recorder.lastNumber = max(lastLoggedNumber, silences.LastRecordNumber(), routes.LastRecordNumber())
	recorder.smallestNumber = smallestNumberAfter(recorder.lastNumber, lastLoggedNumber, now)
	log, lines, logProblem := pinglog.ContinueNewestFile(directory, recorder.options.Sync)
	recorder.log = log

	missing, repetitionProblem := recorder.continueCalculation(lines, now)
	missing = append(missing, recorder.endForgottenSilences(missing, now)...)
	var recordProblem error
	if recorder.log.IsReady() {
		recordProblem = recorder.record(missing, now)
	} else {
		recorder.startResults = missing
	}
	return errors.Join(silenceProblem, routeProblem, numberProblem, logProblem, repetitionProblem, recordProblem)
}

// smallestGap is the minimum number of record numbers that are skipped if records may have been lost. The
// recorder writes fewer records in a year. After an older copy was restored, the new numbers can still be
// lower than the lost ones, because each earlier start may have added a gap. They differ nevertheless,
// because part of each gap is random.
const smallestGap = 1_000_000

// smallestNumberAfter returns the smallest number that the next record can have, or 0 without a restriction.
//
// The latest records can be missing because an older copy was restored or the log was deleted. Usually, the
// current time in milliseconds is still higher than all numbers that were ever used. This does not apply if
// the numbers are ahead of the clock, which was fast at some time. The last number is then unknown, and the
// recorder skips a range of numbers. It also does so if the log was deleted, because the archives do not
// contain the last record. Part of the range is random. Otherwise, a copy that is restored twice would lead
// to the same numbers twice.
func smallestNumberAfter(lastNumber int64, lastLoggedNumber int64, now time.Time) int64 {
	isAheadOfClock := lastNumber > now.UnixMilli()
	isLogDeleted := lastNumber > lastLoggedNumber
	if !isAheadOfClock && !isLogDeleted {
		return 0
	}
	return max(lastNumber, now.UnixMilli()) + smallestGap + rand.Int64N(smallestGap)
}

// continueCalculation processes the newest file and returns the results that the file does not contain. If
// the file cannot be continued, it starts a new calculation, and Start creates a new file.
func (recorder *Recorder) continueCalculation(lines [][]byte, now time.Time) ([]result, error) {
	var problem error
	repetition := recorder.newRepetition(lines)
	if repetition != nil {
		cause := causeOfPanic(func() {
			for _, line := range lines {
				repetition.readLine(line)
			}
		})
		if cause == nil {
			return repetition.finish()
		}
		problem = fmt.Errorf("the recorder could not calculate the results of the latest pings again: %v", cause)
	}
	recorder.calculation = newCalculation(recorder.lastKnownMoment(now))
	recorder.published.beginAfter(recorder.lastNumber)
	// An error of Close is irrelevant, because the recorder does not write to this file anymore.
	_ = recorder.log.Close()
	return nil, problem
}

// lastKnownMoment returns the time of the last record, or the zero time without a record. The number of a
// record is its time in milliseconds, unless the numbers are ahead of the clock. In that case, the current
// time is returned.
func (recorder *Recorder) lastKnownMoment(now time.Time) time.Time {
	if recorder.lastNumber == 0 {
		return time.Time{}
	}
	return time.UnixMilli(min(recorder.lastNumber, now.UnixMilli())).UTC()
}

// causeOfPanic runs a task and returns the value of its panic, or nil. Without this function, a log that
// causes a panic would prevent each start.
func causeOfPanic(task func()) any {
	var cause any
	func() {
		defer func() {
			cause = recover()
		}()
		task()
	}()
	return cause
}

// endForgottenSilences returns the ends of the silences that are open in the archive but unknown to the
// calculation and to the missing results. This happens after an update that cannot continue the calculation.
// These silences end with the last record, because the time of the next response is unknown.
func (recorder *Recorder) endForgottenSilences(missing []result, now time.Time) []result {
	known := recorder.calculation.openSilences()
	for _, result := range missing {
		silence, isSilence := result.document.(*pinglog.SilenceRecord)
		if isSilence {
			known = append(known, silence.Key())
		}
	}
	var ends []result
	for _, silence := range recorder.silences.OpenSilences() {
		if slices.Contains(known, silence.Key()) {
			continue
		}
		endedAt := recorder.lastKnownMoment(now)
		startedAt := pinglog.TimeOfUnixSeconds(silence.StartedUnixSeconds)
		if startedAt.After(endedAt) {
			// The silence began while the clock was fast.
			endedAt = startedAt
		}
		ends = append(ends, result{document: silence.Ended(endedAt, record.EndedByStop)})
	}
	return ends
}
