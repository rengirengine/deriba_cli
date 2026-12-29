package pinglog

// This file contains functions for the numbered files of the log and the archives.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// keptFileCount is the number of hourly files in seven days.
const keptFileCount = 7 * 24

type numberedFile struct {
	number int
	path   string
}

// fileNamePattern matches the names of the numbered files. The number determines the order of the files,
// because their hours can repeat after the clock is set back.
var fileNamePattern = regexp.MustCompile(`^(\d{6,})_\d{4}-\d{2}-\d{2}T\d{2}\.jsonl$`)

func logDirectory(dataDirectory string) string {
	return filepath.Join(dataDirectory, "pings")
}

func newNumberedFile(directory string, number int, startedAt time.Time) numberedFile {
	name := fmt.Sprintf("%06d_%s.jsonl", number, startedAt.UTC().Format("2006-01-02T15"))
	return numberedFile{number: number, path: filepath.Join(directory, name)}
}

// listFiles returns the numbered files of a directory in ascending order, or an empty list if the directory
// does not exist.
func listFiles(directory string) ([]numberedFile, error) {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Deriba cannot list the files in the data directory: %w", err)
	}
	var files []numberedFile
	for _, entry := range entries {
		matches := fileNamePattern.FindStringSubmatch(entry.Name())
		if matches == nil {
			continue
		}
		number, err := strconv.Atoi(matches[1])
		if err != nil {
			continue
		}
		files = append(files, numberedFile{number: number, path: filepath.Join(directory, entry.Name())})
	}
	slices.SortFunc(files, func(first numberedFile, second numberedFile) int {
		return first.number - second.number
	})
	return files, nil
}

// deleteOldFiles deletes the oldest files until keptCount files remain, but at most two files per call. This
// limit protects the log if the list is wrong. Files that cannot be deleted are skipped, because the user may
// have locked them intentionally.
func deleteOldFiles(files []numberedFile, keptCount int) {
	deletedCount := 0
	for _, file := range files[:max(len(files)-keptCount, 0)] {
		err := os.Remove(file.path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			deletedCount++
		}
		if deletedCount == 2 {
			return
		}
	}
}

func openForAppending(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
}

// ReadNewestFile returns the lines of the newest file of the log, or nil if the log does not have a file. The
// last line can be incomplete while a recorder is writing it.
func ReadNewestFile(dataDirectory string) ([][]byte, error) {
	files, err := listFiles(logDirectory(dataDirectory))
	if err != nil || len(files) == 0 {
		return nil, err
	}
	lines, _, err := files[len(files)-1].readLines()
	return lines, err
}

// readLines returns the lines of a file. The second result is true if the last line lacks a line break, for
// example after a crash. The result includes this line, because the rest of it can be complete.
func (file numberedFile) readLines() ([][]byte, bool, error) {
	content, err := os.ReadFile(file.path)
	if err != nil {
		return nil, false, fmt.Errorf("Deriba cannot read the latest file with individual pings: %w", err)
	}
	lines, unfinished := completeLines(content)
	if len(unfinished) == 0 {
		return lines, false, nil
	}
	return append(lines, unfinished), true, nil
}

// completeLines returns the lines that end with a line break, and the remaining text.
func completeLines(text []byte) ([][]byte, []byte) {
	lines := bytes.Split(text, []byte("\n"))
	last := len(lines) - 1
	return lines[:last], lines[last]
}

func joinLines(lines [][]byte) []byte {
	var text []byte
	for _, line := range lines {
		text = append(text, line...)
		text = append(text, '\n')
	}
	return text
}
