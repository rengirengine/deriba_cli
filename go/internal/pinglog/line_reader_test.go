package pinglog

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// The recorder can delete the oldest file after a reader has opened it to read the first line. The test
// replaces the file with a named pipe, which blocks the reader until the test has deleted the path.
func TestTheFirstFileOfAReaderCanDisappear(t *testing.T) {
	log := newTestLog(t)
	for range 3 {
		log.startFile()
		log.append(1)
	}
	path := log.paths()[0]
	content, err := os.ReadFile(path)
	log.require(err)
	log.require(os.Remove(path))
	log.require(syscall.Mkfifo(path, 0o600))
	written := make(chan error, 1)
	go func() {
		// This call blocks until the reader opens the pipe.
		pipe, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			written <- err
			return
		}
		deleteError := os.Remove(path)
		_, writeError := pipe.Write(content)
		written <- errors.Join(deleteError, writeError, pipe.Close())
	}()
	reader := log.newReader(0)
	log.require(<-written)
	requireRecords(t, reader, 3, 6, true)
}

func TestAReaderWithAnErrorDoesNotKeepAFile(t *testing.T) {
	log := newTestLog(t)
	for range 3 {
		log.startFile()
	}
	// The directory causes a read error.
	path := log.paths()[1]
	log.require(os.Remove(path))
	log.require(os.Mkdir(path, 0o755))
	reader := &lineReader{directory: logDirectory(log.directory)}
	err := reader.openFirstFile(func(*FileStartedRecord) bool { return false })
	if err == nil || reader.file != nil {
		t.Errorf("got the error %v and the open file %v, want an error alone", err, reader.file)
	}
}
