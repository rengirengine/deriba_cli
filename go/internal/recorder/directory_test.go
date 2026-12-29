package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"deriba/internal/safefile"
)

func TestOnlyOneRecorderUsesADirectory(t *testing.T) {
	directory := t.TempDir()
	first := open(t, directory, storyStart)
	_, err := Open(testOptions(directory), storyStart)
	if !errors.Is(err, ErrLocked) {
		t.Errorf("got the error %v, want ErrLocked", err)
	}
	closeRecorder(t, first)
	closeRecorder(t, open(t, directory, storyStart))
}

// If the data directory is deleted while the recorder is running, the recorder creates and locks it again.
func TestTheRecorderLocksANewDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "deriba")
	recorder := open(t, directory, storyStart)
	start(t, recorder, storyTargets(), storyStart)
	receive(t, recorder, answersFrom(0, 30)...)
	err := os.RemoveAll(directory)
	if err != nil {
		t.Fatal(err)
	}
	receive(t, recorder, answersFrom(30, 60)...)
	_, err = Open(testOptions(directory), atSecond(60))
	if !errors.Is(err, ErrLocked) {
		t.Errorf("got the error %v, want ErrLocked", err)
	}
	receive(t, recorder, answersFrom(60, 130)...)
	closeRecorder(t, recorder)
	closeRecorder(t, open(t, directory, atSecond(130)))
}

// Another recorder starts after the deletion. The first recorder must not write to its files.
func TestTheRecorderLeavesTheDirectoryOfAnotherOne(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "deriba")
	first := open(t, directory, storyStart)
	start(t, first, storyTargets(), storyStart)
	err := os.RemoveAll(directory)
	if err != nil {
		t.Fatal(err)
	}
	second := open(t, directory, atSecond(10))
	start(t, second, storyTargets(), atSecond(10))
	batch := answersFrom(10, 15)[0]
	err = first.Receive(batch.Batch, batch.receivedAt)
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Receive returned the error %v, want ErrLocked", err)
	}
	err = first.Start(storyTargets(), atSecond(16))
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Start returned the error %v, want ErrLocked", err)
	}
	receive(t, second, answersFrom(15, 60)...)
	closeRecorder(t, second)
	if names := logFileNames(t, directory); len(names) != 1 {
		t.Errorf("got the files %q, want that of the second recorder", names)
	}
}

// A copy of the data directory on another computer receives a new identifier. Otherwise, a server would
// confuse the two computers.
func TestTheIdentifierBelongsToOneComputer(t *testing.T) {
	const damaged = "{\"compu"
	machine := func(identifier string) func() (string, error) {
		return func() (string, error) { return identifier, nil }
	}
	refusing := func() (string, error) { return "", os.ErrPermission }
	tests := []struct {
		name string
		// first is the computer that wrote the file, and second is the computer that reads it.
		first       func() (string, error)
		second      func() (string, error)
		replacement string
		wantSame    bool
	}{
		{
			name:     "the same computer",
			first:    machine("laptop"),
			second:   machine("laptop"),
			wantSame: true,
		},
		{
			name:   "a copy",
			first:  machine("laptop"),
			second: machine("other laptop"),
		},
		{
			name:     "the system does not tell its identifier any more",
			first:    machine("laptop"),
			second:   refusing,
			wantSame: true,
		},
		{
			name:     "the system tells its identifier for the first time",
			first:    refusing,
			second:   machine("laptop"),
			wantSame: true,
		},
		{
			name:        "the file is damaged",
			first:       machine("laptop"),
			second:      machine("laptop"),
			replacement: damaged,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			first := requireComputerID(t, directory, test.first)
			if test.replacement != "" {
				err := os.WriteFile(filepath.Join(directory, "computer.json"), []byte(test.replacement), 0o644)
				if err != nil {
					t.Fatal(err)
				}
			}
			second := requireComputerID(t, directory, test.second)
			if (second == first) != test.wantSame {
				t.Errorf("got the identifiers %q and %q", first, second)
			}
			if again := requireComputerID(t, directory, test.second); again != second {
				t.Errorf("got the identifier %q at the next start, want %q", again, second)
			}
		})
	}
}

func requireComputerID(t *testing.T, directory string, readMachine func() (string, error)) string {
	t.Helper()
	computerID, err := continueComputerID(directory, safefile.Skip, readMachine)
	if err != nil {
		t.Fatal(err)
	}
	if computerID == "" {
		t.Fatal("the computer did not get an identifier")
	}
	return computerID
}

func TestTheSystemTellsItsIdentifier(t *testing.T) {
	first, err := readMachineIdentifier()
	if errors.Is(err, os.ErrNotExist) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	second, err := readMachineIdentifier()
	if err != nil || first != second || len(first) != 32 {
		t.Errorf("got %q and %q with the error %v, want 32 digits twice", first, second, err)
	}
}
