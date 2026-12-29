package agents

import (
	"os"

	"golang.org/x/sys/unix"
)

// zombie is the state SZOMB of a process that has exited but whose parent has not yet called wait.
const zombie = 5

// presentProcesses returns the processes of the current user. An agent cannot start processes as another
// user.
func presentProcesses() []relative {
	table, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil
	}
	processes := make([]relative, 0, len(table))
	for _, entry := range table {
		if entry.Proc.P_stat == zombie {
			continue
		}
		processes = append(processes, relative{
			member: member{Number: int(entry.Proc.P_pid), StartedMicroseconds: entry.Proc.P_starttime.Nano() / 1000},
			parent: int(entry.Eproc.Ppid), group: int(entry.Eproc.Pgid),
		})
	}
	return processes
}
