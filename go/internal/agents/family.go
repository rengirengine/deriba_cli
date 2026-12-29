package agents

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"deriba/internal/safefile"
)

// family contains the processes of one run: the agent and all programs that it started. Codex runs each
// command in a separate process group, so a signal to the process group of the agent does not reach them.
type family struct {
	// path is a file with the list of members. If Deriba crashes, EndLeftovers reads it to end the processes. It
	// is empty for short commands such as the check of the sign-in.
	path string

	mutex   sync.Mutex
	members []member
}

// member identifies a process. The system reuses process IDs, so the start time is also necessary.
type member struct {
	Number              int   `json:"number"`
	StartedMicroseconds int64 `json:"started_microseconds"`
}

// relative is an entry of the process table of the system.
type relative struct {
	member
	parent, group int
}

const (
	// timeBetweenLooks is short, because a program whose parent exits between two calls of look is not found.
	timeBetweenLooks = 100 * time.Millisecond
	// longestFamily is the size limit in bytes. Normal files are much smaller.
	longestFamily = 1 << 20
)

func (family *family) begin(number int) {
	family.mutex.Lock()
	defer family.mutex.Unlock()
	for _, process := range presentProcesses() {
		if process.Number == number {
			family.members = []member{process.member}
			family.write()
		}
	}
}

// look adds the programs that the members have started and returns all members that are still running.
func (family *family) look() []member {
	family.mutex.Lock()
	defer family.mutex.Unlock()
	processes := presentProcesses()
	// Ignore a process ID that now belongs to another process. Keep the ID of a member that has exited, because
	// its process group may still contain programs.
	numbers := map[int]bool{}
	for _, known := range family.members {
		index := slices.IndexFunc(processes, func(process relative) bool { return process.Number == known.Number })
		numbers[known.Number] = index < 0 || processes[index].member == known
	}
	before := len(family.members)
	for hasGrown := true; hasGrown; {
		hasGrown = false
		for _, process := range processes {
			if !numbers[process.Number] && (numbers[process.parent] || numbers[process.group]) {
				family.members = append(family.members, process.member)
				numbers[process.Number], hasGrown = true, true
			}
		}
	}
	if len(family.members) > before {
		family.write()
	}
	return stillRunning(family.members, processes)
}

func stillRunning(members []member, processes []relative) []member {
	return slices.DeleteFunc(slices.Clone(members), func(known member) bool {
		return !slices.ContainsFunc(processes, func(process relative) bool { return process.member == known })
	})
}

// write ignores errors, because the file is needed only after a crash.
func (family *family) write() {
	if family.path != "" {
		_ = writePrivately(family.path, family.members)
	}
}

// watch calls look regularly until the returned function is called.
func (family *family) watch() func() {
	ended := make(chan struct{})
	var group sync.WaitGroup
	group.Go(func() {
		for {
			select {
			case <-ended:
				return
			case <-time.After(timeBetweenLooks):
				family.look()
			}
		}
	})
	return func() {
		close(ended)
		group.Wait()
	}
}

// signal returns false if no member is running anymore.
func (family *family) signal(signal syscall.Signal) bool {
	present := family.look()
	for _, known := range present {
		_ = syscall.Kill(known.Number, signal)
	}
	return len(present) > 0
}

// end kills all members. It repeats this, because a member may have started another program in the meantime.
func (family *family) end() error {
	for range 100 {
		if !family.signal(syscall.SIGKILL) {
			err := os.Remove(family.path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("Deriba could not end a program that the previous task had started. Restart the Mac to end this program")
}

// EndLeftovers ends the programs of a task after a crash of Deriba. The path is Toolbox.Processes.
func EndLeftovers(path string) error {
	content, err := safefile.Read(path, longestFamily)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var known []member
	if err == nil {
		// If the file is damaged, no processes are ended.
		_ = json.Unmarshal(content, &known)
	}
	// After a restart of the Mac, other processes can have the IDs of the former members, so only members with
	// the same start time are used.
	left := family{path: path, members: stillRunning(known, presentProcesses())}
	return left.end()
}
