package pinglog

import "time"

// ObservationReader returns the lines of the log since a given time, including the individual pings. A
// recorder may append further lines at the same time.
type ObservationReader struct {
	lines *lineReader
	codec *Codec
}

// NewObservationReader returns a reader for all pings since the given time. The first pings can be older,
// because the reader begins at the start of an hourly file. The log covers the last seven days.
func NewObservationReader(dataDirectory string, since time.Time) (*ObservationReader, error) {
	reader := &ObservationReader{
		lines: &lineReader{directory: logDirectory(dataDirectory)},
		codec: NewCodec(),
	}
	err := reader.lines.openFirstFile(func(started *FileStartedRecord) bool {
		return started.UnixSeconds <= UnixSeconds(since)
	})
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func (reader *ObservationReader) Close() {
	reader.lines.close()
}

// Read returns the next lines and omits damaged ones. The list is empty if the log does not contain further
// lines yet.
func (reader *ObservationReader) Read() ([]Line, error) {
	for {
		texts, _, err := reader.lines.read()
		if err != nil || len(texts) == 0 {
			return nil, err
		}
		var lines []Line
		for _, text := range texts {
			started := DecodeFileStart(text)
			if started != nil {
				// The definitions of series and failures apply to a single file.
				reader.codec = NewCodec()
			}
			line, err := reader.codec.Decode(text)
			if err == nil {
				line.FileStart = started
				lines = append(lines, line)
			}
		}
		if len(lines) > 0 {
			return lines, nil
		}
	}
}
