package history

// This file contains the format of the history files. The values within the rows are in statistics.go and
// link.go.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"deriba/internal/minute"
	"deriba/internal/safefile"
)

// Increment formatVersion when the format of the files changes.
const formatVersion = 1

const (
	headerBytes   = 512
	startBytes    = 8
	checksumBytes = 4
)

const (
	minutesPerHour = 60
	hoursPerDay    = 24
	// Five years.
	keptHours = 5 * 365 * hoursPerDay
)

var (
	minuteLength = minute.Length()
	hourLength   = minute.HourLength()
)

type content string

const (
	targetContent content = "target"
	routerContent content = "router"
	linkContent   content = "link"
)

// header is the first line of a file, in JSON.
type header struct {
	Format           int     `json:"format"`
	Content          content `json:"content"`
	TargetIdentifier string  `json:"target_identifier"`
	HopNumber        int     `json:"hop_number"`
	MinuteSeconds    int64   `json:"minute_seconds"`
	MinuteRows       int64   `json:"minute_rows"`
	HourRows         int64   `json:"hour_rows"`
	RowBytes         int64   `json:"row_bytes"`
	// FirstMinuteUnixSeconds is the start of the first minute that was written to the file.
	FirstMinuteUnixSeconds int64 `json:"first_minute_unix_seconds"`
}

// newHeader does not set FirstMinuteUnixSeconds.
func newHeader(content content, keptDays int64, rowBytes int64) header {
	return header{
		Format:        formatVersion,
		Content:       content,
		MinuteSeconds: int64(minuteLength / time.Second),
		MinuteRows:    keptDays * hoursPerDay * minutesPerHour,
		HourRows:      keptHours,
		RowBytes:      rowBytes,
	}
}

// write writes the header and extends the file to its final size.
func (header header) write(created *os.File) error {
	line, err := json.Marshal(header)
	if err != nil {
		return err
	}
	spaces := headerBytes - len(line) - len("\n")
	if spaces < 0 {
		return fmt.Errorf("the header has more than %d bytes", headerBytes)
	}
	line = append(line, bytes.Repeat([]byte(" "), spaces)...)
	line = append(line, '\n')
	_, err = created.Write(line)
	if err != nil {
		return err
	}
	return extendWithHole(created, headerBytes+(header.MinuteRows+header.HourRows)*header.RowBytes)
}

func readHeader(opened *os.File) (header, error) {
	line := make([]byte, headerBytes)
	_, err := opened.ReadAt(line, 0)
	if err != nil {
		return header{}, fmt.Errorf("its header cannot be read: %w", err)
	}
	var found header
	err = json.Unmarshal(line, &found)
	if err != nil {
		return header{}, fmt.Errorf("its header is not valid JSON: %w", err)
	}
	return found, nil
}

// check returns an error if the header of an existing file has a different format, content, minute length or
// row size. The number of rows can differ.
func (header header) check(found header) error {
	switch {
	case found.Format != header.Format:
		return fmt.Errorf("its format is %d instead of %d", found.Format, header.Format)
	case found.Content != header.Content:
		return fmt.Errorf("its content is %q instead of %q", found.Content, header.Content)
	case found.MinuteSeconds != header.MinuteSeconds:
		return fmt.Errorf("its minutes have %d seconds instead of %d", found.MinuteSeconds, header.MinuteSeconds)
	case found.RowBytes != header.RowBytes || found.MinuteRows < 1 || found.HourRows < 1:
		return errors.New("its header contains wrong sizes")
	}
	return nil
}

// file describes a history file, which may not exist yet.
type file struct {
	path string
	// header is written when the file is created.
	header header
}

func (file file) exists() bool {
	_, err := os.Stat(file.path)
	return !errors.Is(err, os.ErrNotExist)
}

// create creates the file without rows. firstMinute is the start of the first minute that will be written.
func (file file) create(firstMinute time.Time, sync safefile.Sync) error {
	header := file.header
	header.FirstMinuteUnixSeconds = firstMinute.Unix()
	err := os.MkdirAll(filepath.Dir(file.path), 0o755)
	if err != nil {
		return err
	}
	return sync.CreateFileWith(file.path, header.write)
}

type openFile struct {
	*os.File
	header  header
	minutes ring
	hours   ring
}

// open opens the file and checks its header. flag is os.O_RDONLY or os.O_RDWR.
func (file file) open(flag int) (*openFile, error) {
	opened, err := os.OpenFile(file.path, flag, 0)
	if err != nil {
		return nil, fmt.Errorf("Deriba cannot open a file with stored measurements: %w", err)
	}
	found, err := readHeader(opened)
	if err == nil {
		err = file.header.check(found)
	}
	if err != nil {
		opened.Close()
		return nil, fmt.Errorf("Deriba cannot use the file %s with stored measurements, because %w. "+
			"Deriba has not changed the file. If you move the file to another folder, the recorder creates a new one", file.path, err)
	}
	minutes := ring{
		file:      opened,
		offset:    headerBytes,
		places:    found.MinuteRows,
		rowBytes:  found.RowBytes,
		rowLength: minuteLength,
	}
	hours := ring{
		file:      opened,
		offset:    headerBytes + found.MinuteRows*found.RowBytes,
		places:    found.HourRows,
		rowBytes:  found.RowBytes,
		rowLength: hourLength,
	}
	return &openFile{
		File:    opened,
		header:  found,
		minutes: minutes,
		hours:   hours,
	}, nil
}

func (file *openFile) firstMinute() time.Time {
	return time.Unix(file.header.FirstMinuteUnixSeconds, 0)
}

// storedRow is a row in the binary format of the file. values is nil for a gap.
type storedRow struct {
	startedAt time.Time
	endedAt   time.Time
	values    []byte
}

// ring is a ring buffer in a file, with places for a fixed number of rows. The start time of a row determines
// its place, so a new row overwrites the row that is older by the length of the ring.
type ring struct {
	file *os.File
	// offset is the position of the first place in the file, in bytes.
	offset    int64
	places    int64
	rowBytes  int64
	rowLength time.Duration
}

func (ring ring) place(startedAt time.Time) int64 {
	place := startedAt.Unix() / int64(ring.rowLength/time.Second) % ring.places
	if place < 0 {
		// The remainder is negative for times before 1970, which occur if the clock is wrong.
		return place + ring.places
	}
	return place
}

// oldestStart returns the start of the oldest row that newer rows cannot have overwritten yet. Older rows can
// still exist if newer ones were not written.
func (ring ring) oldestStart(now time.Time) time.Time {
	return now.Truncate(ring.rowLength).Add(-time.Duration(ring.places) * ring.rowLength)
}

func (ring ring) write(startedAt time.Time, values []byte) error {
	return ring.writeBytes(startedAt, encodeRow(startedAt, values))
}

// writeUnfinished marks a row as unfinished by writing its start time with an incorrect checksum. Readers
// treat such a row as missing.
func (ring ring) writeUnfinished(startedAt time.Time) error {
	encoded := encodeRow(startedAt, make([]byte, ring.rowBytes-startBytes-checksumBytes))
	encoded[len(encoded)-1]++
	return ring.writeBytes(startedAt, encoded)
}

func (ring ring) writeBytes(startedAt time.Time, encoded []byte) error {
	_, err := ring.file.WriteAt(encoded, ring.offset+ring.place(startedAt)*ring.rowBytes)
	return err
}

// read returns the valid rows between two times. It omits gaps.
func (ring ring) read(startedAt time.Time, endedAt time.Time) ([]storedRow, error) {
	var rows []storedRow
	err := ring.visit(startedAt, endedAt, func(startedAt time.Time, encoded []byte) {
		row := storedRow{
			startedAt: startedAt,
			endedAt:   startedAt.Add(ring.rowLength),
			values:    decodeRow(startedAt, encoded),
		}
		if row.values != nil {
			rows = append(rows, row)
		}
	})
	return rows, err
}

// readUnfinished returns the start times of the unfinished rows between two times. An interrupted write also
// leaves an unfinished row.
func (ring ring) readUnfinished(startedAt time.Time, endedAt time.Time) ([]time.Time, error) {
	var starts []time.Time
	err := ring.visit(startedAt, endedAt, func(startedAt time.Time, encoded []byte) {
		if hasStart(startedAt, encoded) && decodeRow(startedAt, encoded) == nil {
			starts = append(starts, startedAt)
		}
	})
	return starts, err
}

// visit calls visitPlace with the start time and the bytes of each place between two times.
func (ring ring) visit(startedAt time.Time, endedAt time.Time, visitPlace func(startedAt time.Time, encoded []byte)) error {
	for startedAt.Before(endedAt) {
		place := ring.place(startedAt)
		count := min(int64(endedAt.Sub(startedAt)/ring.rowLength), ring.places-place)
		// If the file was truncated, the missing bytes remain zero, which is not a valid row.
		encodedRows := make([]byte, count*ring.rowBytes)
		_, err := ring.file.ReadAt(encodedRows, ring.offset+place*ring.rowBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for encoded := range slices.Chunk(encodedRows, int(ring.rowBytes)) {
			visitPlace(startedAt, encoded)
			startedAt = startedAt.Add(ring.rowLength)
		}
	}
	return nil
}

// encodeRow returns the start time, the values and a CRC-32 checksum.
func encodeRow(startedAt time.Time, values []byte) []byte {
	encoded := binary.LittleEndian.AppendUint64(nil, uint64(startedAt.Unix()))
	encoded = append(encoded, values...)
	return binary.LittleEndian.AppendUint32(encoded, crc32.ChecksumIEEE(encoded))
}

// decodeRow returns the values of a row. It returns nil if the place contains a row with a different start
// time or an incorrect checksum.
func decodeRow(startedAt time.Time, encoded []byte) []byte {
	checksumOffset := len(encoded) - checksumBytes
	storedChecksum := binary.LittleEndian.Uint32(encoded[checksumOffset:])
	if !hasStart(startedAt, encoded) || storedChecksum != crc32.ChecksumIEEE(encoded[:checksumOffset]) {
		return nil
	}
	return encoded[startBytes:checksumOffset]
}

func hasStart(startedAt time.Time, encoded []byte) bool {
	return int64(binary.LittleEndian.Uint64(encoded)) == startedAt.Unix()
}
