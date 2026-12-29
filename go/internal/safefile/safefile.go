// Package safefile writes files that remain complete after a crash or a power failure.
package safefile

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Sync waits until the content of a file, or the list of files in a directory, is stored on the disk. The
// zero value calls File.Sync. Only tests use other functions, to save time or to record the order of the
// calls.
type Sync func(file *os.File) error

// Skip is the Sync of tests that simulate weeks within seconds.
func Skip(*os.File) error {
	return nil
}

func (sync Sync) File(file *os.File) error {
	if sync == nil {
		return file.Sync()
	}
	return sync(file)
}

func (sync Sync) Path(path string) error {
	opened, err := os.Open(path)
	if err != nil {
		return err
	}
	defer opened.Close()
	err = sync.File(opened)
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		// Some file systems do not support this call for directories. No further protection is possible there.
		return nil
	}
	return err
}

// CreateFile creates or replaces the file at path. It renames the new file only after its content is stored
// on the disk, so a reader never finds an incomplete file.
func (sync Sync) CreateFile(path string, content []byte) error {
	return sync.CreateFileWith(path, func(file *os.File) error {
		_, err := file.Write(content)
		return err
	})
}

// CreateFileWith is CreateFile with a function that writes the content.
//
// The unfinished file is always new and has a random name. Otherwise, another user could place a link at its
// path in a directory to which root writes.
func (sync Sync) CreateFileWith(path string, write func(file *os.File) error) error {
	directory := filepath.Dir(path)
	temporaryPath := filepath.Join(directory, "unfinished_file_"+rand.Text()[:12])
	file, err := os.OpenFile(temporaryPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = write(file)
	if err == nil {
		err = sync.File(file)
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = os.Rename(temporaryPath, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temporaryPath))
	}
	return sync.Path(directory)
}

// Read reads a regular file of at most longest bytes. Root uses it for files that another account can write.
// Therefore, it does not follow a link at path, does not block on a pipe and limits the memory that it uses.
func Read(path string, longest int64) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	information, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !information.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	content, err := io.ReadAll(io.LimitReader(file, longest+1))
	if err == nil && int64(len(content)) > longest {
		return nil, fmt.Errorf("the file %s is larger than %d bytes", path, longest)
	}
	return content, err
}

// IsStillAt returns false if the opened file was deleted or moved, or if another file has replaced it at
// path.
func IsStillAt(opened *os.File, path string) bool {
	openedInfo, err := opened.Stat()
	if err != nil {
		return false
	}
	namedInfo, err := os.Stat(path)
	return err == nil && os.SameFile(openedInfo, namedInfo)
}
