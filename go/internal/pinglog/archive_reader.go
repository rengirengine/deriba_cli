package pinglog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// SilenceHistory contains the archived records that are necessary to explain the outages since a given time.
// Each list begins with the oldest record and can contain records from before that time.
type SilenceHistory struct {
	// Silences contains one record per silence. If a silence does not have an end, it is still open, or the
	// recorder has not run since then.
	Silences []*SilenceRecord
	// Networks and TargetLists begin with the state at the given time. Networks does not contain the loss of a
	// network.
	Networks    []*NetworkRecord
	TargetLists []*TargetsRecord
}

// ReadSilences returns empty lists if the computer has not been measured yet.
func ReadSilences(dataDirectory string, since time.Time) (SilenceHistory, error) {
	records, err := readArchive(silenceArchive, dataDirectory, since)
	if err != nil {
		return SilenceHistory{}, err
	}
	var history SilenceHistory
	history.Add(records...)
	return history, nil
}

// Add appends later records and ignores records of other kinds.
func (history *SilenceHistory) Add(records ...Record) {
	indexes := map[SilenceKey]int{}
	for index, silence := range history.Silences {
		indexes[silence.Key()] = index
	}
	for _, record := range records {
		switch record := record.(type) {
		case *SilenceRecord:
			// A long silence has one record while it is open and another record with its end.
			index, isRepeated := indexes[record.Key()]
			if isRepeated {
				history.Silences[index] = record
				continue
			}
			indexes[record.Key()] = len(history.Silences)
			history.Silences = append(history.Silences, record)
		case *NetworkRecord:
			if record.Network.IsConnected {
				history.Networks = append(history.Networks, record)
			}
		case *TargetsRecord:
			history.TargetLists = append(history.TargetLists, record)
		case *ClockSetBackRecord:
			setTimesBack(history.Networks, history.TargetLists, record.ToUnixSeconds)
		}
	}
}

// setTimesBack corrects the networks and lists that were recorded while the clock was fast. They were valid at
// the time of the correction, and the lists must be in the order of their times.
func setTimesBack(networks []*NetworkRecord, targetLists []*TargetsRecord, latestUnixSeconds float64) {
	for index, network := range networks {
		if network.UnixSeconds > latestUnixSeconds {
			corrected := *network
			corrected.UnixSeconds = latestUnixSeconds
			networks[index] = &corrected
		}
	}
	for index, list := range targetLists {
		if list.UnixSeconds > latestUnixSeconds {
			corrected := *list
			corrected.UnixSeconds = latestUnixSeconds
			targetLists[index] = &corrected
		}
	}
}

// Circumstances contains the networks and the lists of targets since a given time. Both lists begin with the
// state at that time and can also contain older records.
type Circumstances struct {
	Networks    []*NetworkRecord
	TargetLists []*TargetsRecord
}

// ReadCircumstances is faster than ReadSilences, because it does not decode the silences.
func ReadCircumstances(dataDirectory string, since time.Time) (Circumstances, error) {
	records, err := readArchive(silenceArchive, dataDirectory, since, KindNetwork, KindTargets, KindClockSetBack)
	if err != nil {
		return Circumstances{}, err
	}
	var circumstances Circumstances
	for _, record := range records {
		switch record := record.(type) {
		case *NetworkRecord:
			circumstances.Networks = append(circumstances.Networks, record)
		case *TargetsRecord:
			circumstances.TargetLists = append(circumstances.TargetLists, record)
		case *ClockSetBackRecord:
			setTimesBack(circumstances.Networks, circumstances.TargetLists, record.ToUnixSeconds)
		}
	}
	return circumstances, nil
}

// ReadRoutes returns the routes to a target since a given time. The first one is the route at that time or an
// older one.
func ReadRoutes(dataDirectory string, targetIdentifier string, since time.Time) ([]*RouteRecord, error) {
	records, err := readArchive(routeArchive, dataDirectory, since)
	if err != nil {
		return nil, err
	}
	var routes []*RouteRecord
	for _, record := range records {
		route, isRoute := record.(*RouteRecord)
		if isRoute && route.TargetIdentifier == targetIdentifier {
			routes = append(routes, route)
		}
	}
	return routes, nil
}

// readArchive returns the records of the given kinds, or all records if kinds is empty, from the files that
// cover the time after since. The number of a record is never smaller than the Unix time in milliseconds at
// which it was written. Therefore, files before one whose PreviousRecordNumber is not later than since are
// not necessary.
func readArchive(archive archiveKind, dataDirectory string, since time.Time, kinds ...RecordKind) ([]Record, error) {
	files, err := listFiles(filepath.Join(dataDirectory, archive.name))
	if err != nil {
		return nil, err
	}
	var recordsOfFiles [][]archivedRecord
	for _, file := range slices.Backward(files) {
		start, records, err := readArchiveFile(file, kinds...)
		if errors.Is(err, os.ErrNotExist) {
			// The recorder has deleted the oldest files since the directory was listed.
			break
		}
		if err != nil {
			return nil, fmt.Errorf("Deriba cannot read a file in the folder %s of the data directory: %w", archive.name, err)
		}
		if start.Format > archiveFormat {
			return nil, fmt.Errorf("a later version of Deriba wrote the files in the folder %s of the data directory. Install the latest version to read these files", archive.name)
		}
		recordsOfFiles = append(recordsOfFiles, records)
		isDamaged := start.Format == 0
		if !isDamaged && start.PreviousRecordNumber <= since.UnixMilli() {
			break
		}
	}
	var records []Record
	lastNumber := int64(0)
	for _, recordsOfFile := range slices.Backward(recordsOfFiles) {
		for _, archived := range recordsOfFile {
			// Each file repeats some records of the files before it.
			number := archived.record.header().RecordNumber
			if number > lastNumber {
				lastNumber = number
				records = append(records, archived.record)
			}
		}
	}
	return records, nil
}
