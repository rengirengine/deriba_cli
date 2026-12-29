package history

import (
	"os"
	"syscall"
	"unsafe"
)

// punchHoleCommand is F_PUNCHHOLE of fcntl(2).
const punchHoleCommand = 99

// blockBytes is the block size of APFS. Holes must be aligned to blocks.
const blockBytes = 4096

// hole corresponds to fpunchhole_t in C, the argument of F_PUNCHHOLE.
type hole struct {
	Flags    uint32
	Reserved uint32
	Offset   int64
	Length   int64
}

// extendWithHole extends a new file to this size without allocating disk space after the first block. After
// Truncate alone, APFS fills the gap before a new row with zeros unless the gap is larger than 16 MiB.
func extendWithHole(file *os.File, size int64) error {
	err := file.Truncate(size)
	if err != nil {
		return err
	}
	afterFirstBlock := hole{Offset: blockBytes, Length: (size - blockBytes) / blockBytes * blockBytes}
	// Ignore the error, because file systems other than APFS do not support the command, and the hole only saves
	// disk space.
	_, _, _ = syscall.Syscall(syscall.SYS_FCNTL, file.Fd(), punchHoleCommand, uintptr(unsafe.Pointer(&afterFirstBlock)))
	return nil
}
