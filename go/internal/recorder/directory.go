package recorder

// This file contains the lock of the data directory and the identifier of the computer.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"deriba/internal/safefile"
)

// ErrLocked is returned by Open if another recorder is using the data directory. Start and Receive return it
// if the files of this recorder were deleted and another recorder has locked the directory since then.
var ErrLocked = errors.New("another recorder already uses the data directory. Stop one of the two recorders")

// takeDirectory creates the data directory if necessary, locks it and reads the identifier of the computer.
func (recorder *Recorder) takeDirectory() error {
	directory := recorder.options.DataDirectory
	err := os.MkdirAll(directory, 0o755)
	if err != nil {
		return fmt.Errorf("the recorder cannot create the data directory: %w", err)
	}
	lock, err := lockDirectory(directory)
	if err != nil {
		return err
	}
	computerID, err := continueComputerID(directory, recorder.options.Sync, readMachineIdentifier)
	if err != nil {
		// Closing the file releases the lock. The first error is the relevant one.
		_ = lock.Close()
		return err
	}
	recorder.lock = lock
	recorder.computerID = computerID
	return nil
}

// keepDirectory creates and locks the data directory again if it was deleted.
func (recorder *Recorder) keepDirectory() error {
	if safefile.IsStillAt(recorder.lock, lockPath(recorder.options.DataDirectory)) {
		return nil
	}
	deletedLock := recorder.lock
	err := recorder.takeDirectory()
	if err != nil {
		return err
	}
	// An error of Close is irrelevant, because the file was deleted.
	_ = deletedLock.Close()
	return nil
}

func lockPath(dataDirectory string) string {
	return filepath.Join(dataDirectory, "recorder.lock")
}

// lockDirectory locks the data directory until the returned file is closed or the process exits.
func lockDirectory(dataDirectory string) (*os.File, error) {
	file, err := os.OpenFile(lockPath(dataDirectory), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("the recorder cannot lock the data directory: %w", err)
	}
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return file, nil
	}
	// An error of Close is irrelevant, because the file is empty.
	_ = file.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, ErrLocked
	}
	return nil, fmt.Errorf("the recorder cannot lock the data directory: %w", err)
}

// computerDocument is the content of computer.json.
type computerDocument struct {
	ComputerID string `json:"computer_id"`
	// MachineHash identifies the computer on which the file was written. It is empty if the operating system
	// does not provide an identifier.
	MachineHash string `json:"machine_hash"`
}

// continueComputerID returns the identifier by which a server recognizes the computer, even after an update
// or a change of the computer name. It is random and does not reveal the computer or its owner.
//
// A new identifier is created if the file is missing, damaged or copied from another computer. Otherwise, a
// server would confuse the two computers. The function readMachine returns the machine identifier of the
// operating system. It never leaves the computer, and the file contains only its hash.
func continueComputerID(dataDirectory string, sync safefile.Sync, readMachine func() (string, error)) (string, error) {
	path := filepath.Join(dataDirectory, "computer.json")
	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("the recorder cannot read the identifier of this computer: %w", err)
	}
	var stored computerDocument
	// If the file is damaged, the identifier remains empty.
	_ = json.Unmarshal(content, &stored)
	machine, err := readMachine()
	isMachineKnown := err == nil && machine != ""
	isCopy := isMachineKnown && stored.MachineHash != "" && stored.MachineHash != hashOfMachine(stored.ComputerID, machine)
	computer := stored
	if computer.ComputerID == "" || isCopy {
		computer = computerDocument{ComputerID: rand.Text()}
	}
	if isMachineKnown {
		computer.MachineHash = hashOfMachine(computer.ComputerID, machine)
	}
	if computer == stored {
		return computer.ComputerID, nil
	}
	content, err = json.Marshal(computer)
	if err == nil {
		err = sync.CreateFile(path, append(content, '\n'))
	}
	if err != nil {
		return "", fmt.Errorf("the recorder cannot store the identifier of this computer: %w", err)
	}
	return computer.ComputerID, nil
}

// hashOfMachine includes the computer ID in the hash. Otherwise, equal hashes would reveal that two data
// directories belong to the same computer.
func hashOfMachine(computerID string, machine string) string {
	hash := sha256.Sum256([]byte(computerID + " " + machine))
	return hex.EncodeToString(hash[:])
}
