package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestAFileGetsItsNameAfterItsContentIsSafe(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "files")
	err := os.Mkdir(directory, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "computer.json")
	var names []string
	sync := Sync(func(file *os.File) error {
		_, err := os.Stat(path)
		isNamed := err == nil
		if isFirst := len(names) == 0; isNamed == isFirst {
			t.Errorf("the file has its name: %v before the sync of %s", isNamed, file.Name())
		}
		name, _, _ := strings.Cut(filepath.Base(file.Name()), "_file_")
		names = append(names, name)
		return nil
	})
	err = sync.CreateFile(path, []byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"unfinished", "files"}; !slices.Equal(names, want) {
		t.Errorf("got the syncs %v, want %v", names, want)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "content" {
		t.Errorf("got %q and %v", content, err)
	}
}

func TestARefusedContentDoesNotReplaceAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "computer.json")
	err := Sync(nil).CreateFile(path, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	refuse := Sync(func(*os.File) error { return syscall.EIO })
	err = refuse.CreateFile(path, []byte("second"))
	if !errors.Is(err, syscall.EIO) {
		t.Errorf("got the error %v, want EIO", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "first" {
		t.Errorf("got %q and %v, want the first content", content, err)
	}
}

// Root writes to directories of other accounts, which could otherwise place a link at the path of the
// unfinished file.
func TestTheNameOfAnUnfinishedFileIsRandom(t *testing.T) {
	names := map[string]bool{}
	path := filepath.Join(t.TempDir(), "computer.json")
	for range 3 {
		err := Sync(Skip).CreateFileWith(path, func(file *os.File) error {
			names[file.Name()] = true
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(names) != 3 {
		t.Errorf("somebody can know the names %v before", names)
	}
}

func TestReadAcceptsOnlyANormalFile(t *testing.T) {
	directory := t.TempDir()
	normal, link, pipe := filepath.Join(directory, "normal"), filepath.Join(directory, "link"), filepath.Join(directory, "pipe")
	err := errors.Join(os.WriteFile(normal, []byte("12345"), 0o600), os.Symlink(normal, link), syscall.Mkfifo(pipe, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	content, err := Read(normal, 5)
	if err != nil || string(content) != "12345" {
		t.Errorf("got %q, %v", content, err)
	}
	for _, path := range []string{link, pipe, directory} {
		_, err = Read(path, 5)
		if err == nil {
			t.Errorf("%s was accepted", path)
		}
	}
	_, err = Read(normal, 4)
	if err == nil {
		t.Error("a file that is too long was accepted")
	}
	_, err = Read(filepath.Join(directory, "missing"), 4)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file is the error %v", err)
	}
}

func TestADirectoryWithoutSyncIsNotAProblem(t *testing.T) {
	refuseDirectories := Sync(func(file *os.File) error {
		info, err := file.Stat()
		if err == nil && info.IsDir() {
			return &os.PathError{Op: "sync", Path: file.Name(), Err: syscall.EINVAL}
		}
		return err
	})
	err := refuseDirectories.CreateFile(filepath.Join(t.TempDir(), "file"), nil)
	if err != nil {
		t.Error(err)
	}
}
