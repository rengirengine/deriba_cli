package pinglog

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"deriba/internal/safefile"
)

// Archive keeps copies of selected records for years, whereas the log covers 168 hours. It consists of
// numbered files, such as silences/000001_2026-12-22T14.jsonl. Each file begins with the latest record on
// each topic, so readers can interpret a file without the files before it.
type Archive struct {
	archiveKind
	directory string
	sync      safefile.Sync
	// newest is nil when the next write must start a new file.
	newest     *numberedFile
	lastNumber int64
	// latest maps each topic (see topicOf) to its latest record.
	latest map[string]archivedRecord
	// waiting contains records that are not in a file yet, for example after a failed write.
	waiting []archivedRecord
	// isSynced is false when the newest file changed after the last sync.
	isSynced bool
}

type archiveKind struct {
	name          string
	kinds         []RecordKind
	keptFileCount int
}

// maximumArchiveFileBytes is the size at which an archive starts another file. It is small, because readers
// load whole files.
const maximumArchiveFileBytes = 4 << 20

// silenceArchive contains the records that are necessary to explain an outage. A laptop that sleeps very
// often writes 30 MB of silences per year, so 40 files cover about five years.
var silenceArchive = archiveKind{
	name:          "silences",
	kinds:         []RecordKind{KindSilence, KindNetwork, KindTargets, KindClockSetBack},
	keptFileCount: 40,
}

var routeArchive = archiveKind{
	name:          "routes",
	kinds:         []RecordKind{KindRoute},
	keptFileCount: 10,
}

type archivedRecord struct {
	record Record
	line   []byte
}

// archiveFormat must increase when programs for the previous format would misinterpret the files.
const archiveFormat = 1

// archiveStart is the first line of each file of an archive.
type archiveStart struct {
	Format int `json:"format"`
	// PreviousRecordNumber is the number of the last record before this file. The file also repeats some earlier
	// records.
	PreviousRecordNumber int64 `json:"previous_record_number"`
}

// OpenSilenceArchive returns a usable archive even if the files are missing or if it returns an error. After
// an error, the next record starts a new file.
func OpenSilenceArchive(dataDirectory string, sync safefile.Sync) (*Archive, error) {
	return openArchive(silenceArchive, dataDirectory, sync)
}

// OpenRouteArchive returns a usable archive even after an error, like OpenSilenceArchive.
func OpenRouteArchive(dataDirectory string, sync safefile.Sync) (*Archive, error) {
	return openArchive(routeArchive, dataDirectory, sync)
}

func openArchive(kind archiveKind, dataDirectory string, sync safefile.Sync) (*Archive, error) {
	archive := &Archive{
		archiveKind: kind,
		directory:   filepath.Join(dataDirectory, kind.name),
		sync:        sync,
		latest:      map[string]archivedRecord{},
		isSynced:    true,
	}
	files, err := listFiles(archive.directory)
	if err != nil || len(files) == 0 {
		return archive, err
	}
	newest := files[len(files)-1]
	start, records, err := readArchiveFile(newest)
	if err != nil {
		return archive, fmt.Errorf("the recorder cannot open a file in the folder %s of the data directory: %w", kind.name, err)
	}
	for _, archived := range records {
		archive.remember(archived)
	}
	if start.Format == archiveFormat {
		archive.newest = &newest
	}
	return archive, nil
}

// readArchiveFile returns the first line of a file and its records of the given kinds, or all records if
// kinds is empty. The format is 0 if the first line is damaged.
func readArchiveFile(file numberedFile, kinds ...RecordKind) (archiveStart, []archivedRecord, error) {
	content, err := os.ReadFile(file.path)
	if err != nil {
		return archiveStart{}, nil, err
	}
	var start archiveStart
	var records []archivedRecord
	lines, _ := completeLines(content)
	for index, line := range lines {
		if index == 0 {
			// If the line is damaged, the format remains 0.
			_ = json.Unmarshal(line, &start)
		}
		if !mayHaveKind(line, kinds) {
			continue
		}
		record, err := DecodeRecord(line)
		if err == nil && record != nil {
			records = append(records, archivedRecord{record: record, line: line})
		}
	}
	return start, records, nil
}

// mayHaveKind searches the undecoded line for the kinds. Decoding every line would be slow, because the
// archive can contain many thousands of silences.
func mayHaveKind(line []byte, kinds []RecordKind) bool {
	return len(kinds) == 0 || slices.ContainsFunc(kinds, func(kind RecordKind) bool {
		return bytes.Contains(line, []byte(`"kind":"`+string(kind)+`"`))
	})
}

// topicOf returns the topic of a record and its content on this topic. The archive omits a record whose
// content equals that of the latest record on the topic. Each silence has its own topic.
func topicOf(record Record) (string, any) {
	switch record := record.(type) {
	case *NetworkRecord:
		return "network", record.Network
	case *TargetsRecord:
		return "targets", record.Targets
	case *RouteRecord:
		return "route to " + record.TargetIdentifier, record.Route
	case *ClockSetBackRecord:
		return "clock", [2]float64{record.FromUnixSeconds, record.ToUnixSeconds}
	case *SilenceRecord:
		return fmt.Sprintf("silence of %s since %.3f", record.TargetIdentifier, record.StartedUnixSeconds), record.EndedUnixSeconds
	}
	return "", nil
}

// remember stores the latest record on each topic. It removes a silence that has ended, because the next file
// does not need to repeat it.
func (archive *Archive) remember(archived archivedRecord) {
	archive.lastNumber = max(archive.lastNumber, archived.record.header().RecordNumber)
	topic, _ := topicOf(archived.record)
	silence, isSilence := archived.record.(*SilenceRecord)
	if isSilence && silence.EndedUnixSeconds != nil {
		delete(archive.latest, topic)
		return
	}
	// The line can be a slice of the whole file content, which would otherwise remain in memory.
	archived.line = slices.Clone(archived.line)
	archive.latest[topic] = archived
}

// LastRecordNumber returns 0 for an empty archive.
func (archive *Archive) LastRecordNumber() int64 {
	return archive.lastNumber
}

// OpenSilences returns the silences without an end in the order of their records. It also considers the
// records that are not in a file yet.
func (archive *Archive) OpenSilences() []*SilenceRecord {
	var silences []*SilenceRecord
	for _, archived := range append(archive.latestRecords(), archive.waiting...) {
		silence, isSilence := archived.record.(*SilenceRecord)
		if !isSilence {
			continue
		}
		silences = slices.DeleteFunc(silences, func(earlier *SilenceRecord) bool {
			return earlier.Key() == silence.Key()
		})
		if silence.EndedUnixSeconds == nil {
			silences = append(silences, silence)
		}
	}
	return silences
}

func (archive *Archive) latestRecords() []archivedRecord {
	return slices.SortedFunc(maps.Values(archive.latest), func(first archivedRecord, second archivedRecord) int {
		return cmp.Compare(first.record.header().RecordNumber, second.record.header().RecordNumber)
	})
}

// Add writes a copy of a record unless the archive already contains the record or does not need it. After a
// failed write, the next call of Add or Sync tries again.
func (archive *Archive) Add(line RecordLine) error {
	if line.Number <= archive.lastNumber {
		return nil
	}
	record, err := DecodeRecord(line.Text)
	if err != nil {
		return err
	}
	if record == nil || !archive.needs(record) {
		return nil
	}
	archive.waiting = append(archive.waiting, archivedRecord{record: record, line: line.Text})
	return archive.writeWaitingRecords()
}

func (archive *Archive) needs(record Record) bool {
	if !slices.Contains(archive.kinds, record.header().Kind) {
		return false
	}
	network, isNetwork := record.(*NetworkRecord)
	if isNetwork && !network.Network.IsConnected {
		// Laptops lose their network whenever they sleep and usually return to the same one.
		return false
	}
	topic, statement := topicOf(record)
	for _, archived := range slices.Backward(archive.waiting) {
		waitingTopic, waitingStatement := topicOf(archived.record)
		if waitingTopic == topic {
			return !reflect.DeepEqual(statement, waitingStatement) || isCorrectedRoute(record, archived.record)
		}
	}
	latest, isKnown := archive.latest[topic]
	if !isKnown {
		return true
	}
	_, latestStatement := topicOf(latest.record)
	return !reflect.DeepEqual(statement, latestStatement) || isCorrectedRoute(record, latest.record)
}

// isCorrectedRoute returns true if the clock was set back after the latest record of the same route. The
// time of the latest record is then in the future.
func isCorrectedRoute(record Record, latest Record) bool {
	route, isRoute := record.(*RouteRecord)
	if !isRoute {
		return false
	}
	latestRoute, isRoute := latest.(*RouteRecord)
	return isRoute && route.UnixSeconds < latestRoute.UnixSeconds
}

func (archive *Archive) writeWaitingRecords() error {
	if len(archive.waiting) == 0 {
		return nil
	}
	archive.isSynced = false
	isContinued, err := archive.continueNewestFile()
	if err == nil && !isContinued {
		err = archive.startFile()
	}
	if err != nil {
		return fmt.Errorf("the recorder cannot write to the folder %s of the data directory: %w", archive.name, err)
	}
	for _, archived := range archive.waiting {
		archive.remember(archived)
	}
	archive.waiting = nil
	return nil
}

// continueNewestFile appends the waiting records to the newest file. It returns false if this file is full,
// missing or write-protected.
func (archive *Archive) continueNewestFile() (bool, error) {
	if archive.newest == nil {
		return false, nil
	}
	file, err := os.OpenFile(archive.newest.path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return false, nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() == 0 || info.Size() >= maximumArchiveFileBytes {
		return false, nil
	}
	lastByte := make([]byte, 1)
	_, err = file.ReadAt(lastByte, info.Size()-1)
	if err != nil {
		return false, err
	}
	text := joinRecords(archive.waiting)
	if lastByte[0] != '\n' {
		// The last write was interrupted. The line break separates its incomplete line from the next record.
		text = append([]byte("\n"), text...)
	}
	_, err = file.Write(text)
	return true, err
}

// startFile creates the next file. It repeats the latest record on each topic before the waiting records.
func (archive *Archive) startFile() error {
	err := os.MkdirAll(archive.directory, 0o755)
	if err != nil {
		return err
	}
	files, err := listFiles(archive.directory)
	if err != nil {
		return err
	}
	number := 1
	if len(files) > 0 {
		number = files[len(files)-1].number + 1
	}
	start, err := json.Marshal(archiveStart{Format: archiveFormat, PreviousRecordNumber: archive.lastNumber})
	if err != nil {
		return err
	}
	records := append(archive.latestRecords(), archive.waiting...)
	startNumber := archive.lastNumber
	if len(archive.waiting) > 0 {
		startNumber = archive.waiting[0].record.header().RecordNumber
	}
	created := newNumberedFile(archive.directory, number, time.UnixMilli(startNumber))
	err = archive.sync.CreateFile(created.path, append(append(start, '\n'), joinRecords(records)...))
	if err != nil {
		return err
	}
	archive.newest = &created
	deleteOldFiles(append(files, created), archive.keptFileCount)
	return nil
}

func joinRecords(records []archivedRecord) []byte {
	var lines [][]byte
	for _, archived := range records {
		lines = append(lines, archived.line)
	}
	return joinLines(lines)
}

// Sync writes the waiting records and returns when all records are stored on the disk.
func (archive *Archive) Sync() error {
	err := archive.writeWaitingRecords()
	if err != nil || archive.newest == nil {
		return err
	}
	_, err = os.Stat(archive.newest.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// The user deleted the file. The new one repeats the latest record on each topic.
		err = archive.startFile()
	case !archive.isSynced:
		err = archive.sync.Path(archive.newest.path)
	}
	if err != nil {
		return fmt.Errorf("the recorder cannot save a file in the folder %s of the data directory: %w", archive.name, err)
	}
	archive.isSynced = true
	return nil
}
