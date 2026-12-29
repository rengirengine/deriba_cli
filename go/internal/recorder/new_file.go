package recorder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"deriba/internal/minute"
	"deriba/internal/pinglog"
	"deriba/internal/record"
)

// startFileWhenDue starts a new log file every hour, or if the newest file cannot be continued. It returns
// ErrLocked if another recorder has locked the data directory.
func (recorder *Recorder) startFileWhenDue(now time.Time) error {
	hour := now.Truncate(minute.HourLength())
	if hour.Equal(recorder.fileHour) && recorder.log.IsReady() {
		return nil
	}
	err := recorder.keepDirectory()
	if err != nil {
		return err
	}
	state, err := encodeState(recorder.calculation)
	if err != nil {
		return err
	}
	resultProblem := recorder.syncResults()
	previousNumber := recorder.lastNumber
	line := recorder.number(recorder.describeStart(now), now)
	err = recorder.log.StartFile(now, line.Text, state)
	if err != nil {
		recorder.lastNumber = previousNumber
		return errors.Join(resultProblem, err)
	}
	recorder.codec = pinglog.NewCodec()
	recorder.fileHour = hour
	archiveProblem := recorder.publish(line)
	return errors.Join(resultProblem, archiveProblem)
}

func (recorder *Recorder) describeStart(now time.Time) *pinglog.FileStartedRecord {
	return &pinglog.FileStartedRecord{
		RecordHeader:         pinglog.RecordHeader{Kind: pinglog.KindFileStarted},
		Format:               pinglog.FileFormat,
		UnixSeconds:          pinglog.UnixSeconds(now),
		PreviousRecordNumber: recorder.lastNumber,
		ComputerID:           recorder.computerID,
		RetroVersion:         recorder.options.RetroVersion,
		OperatingSystem:      runtime.GOOS,
		UTCOffsetSeconds:     utcOffsetSeconds(now, localTimePath),
		Targets:              append([]pinglog.TargetDocument{}, recorder.calculation.Targets...),
		Network:              recorder.calculation.currentNetwork(),
		Silences:             recorder.calculation.openSilences(),
	}
}

const localTimePath = "/etc/localtime"

// utcOffsetSeconds returns the difference between local time and UTC. Go reads the time zone only once per
// process, but the time zone of a laptop can change while the recorder is running. Therefore, this function
// reads the file at path again, unless TZ is set.
func utcOffsetSeconds(now time.Time, path string) int {
	location := time.Local
	_, isSetByEnvironment := os.LookupEnv("TZ")
	if !isSetByEnvironment {
		content, err := os.ReadFile(path)
		if err == nil {
			current, err := time.LoadLocationFromTZData("Local", content)
			if err == nil {
				location = current
			}
		}
	}
	_, offsetSeconds := now.In(location).Zone()
	return offsetSeconds
}

// stateLine is the second line of each log file. It contains the state of the calculation at the start of the
// file and the versions of calculation and record.Builder.
type stateLine struct {
	StateVersion   int             `json:"state_version"`
	BuilderVersion int             `json:"builder_version"`
	State          json.RawMessage `json:"state"`
}

func encodeState(calculation *calculation) ([]byte, error) {
	state, err := json.Marshal(calculation)
	if err != nil {
		return nil, fmt.Errorf("the recorder cannot store the state of its calculations: %w", err)
	}
	line := stateLine{StateVersion: stateVersion, BuilderVersion: record.StateVersion, State: state}
	return json.Marshal(line)
}

// startOfFile returns the first record of a file and the calculation at its start. Both are nil if this
// version of Deriba cannot continue the file.
func startOfFile(lines [][]byte) (*pinglog.FileStartedRecord, *calculation) {
	if len(lines) < 2 {
		return nil, nil
	}
	started := pinglog.DecodeFileStart(lines[0])
	calculation := decodeState(lines[1])
	if started == nil || started.Format != pinglog.FileFormat || calculation == nil {
		return nil, nil
	}
	return started, calculation
}

// decodeState returns the calculation of a line, or nil if this version of Deriba cannot continue it.
func decodeState(line []byte) *calculation {
	var decoded stateLine
	err := json.Unmarshal(line, &decoded)
	if err != nil || decoded.StateVersion != stateVersion || decoded.BuilderVersion != record.StateVersion {
		return nil
	}
	calculation := newCalculation(time.Time{})
	err = json.Unmarshal(decoded.State, calculation)
	if err != nil {
		return nil
	}
	return calculation
}
