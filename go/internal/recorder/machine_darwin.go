package recorder

import (
	"encoding/hex"
	"syscall"
	"unsafe"
)

// readMachineIdentifier returns the UUID that macOS assigned to this Mac (see `man gethostuuid`).
func readMachineIdentifier() (string, error) {
	var identifier [16]byte
	// The timeout can be 0, because the kernel returns the value from memory.
	var patience syscall.Timespec
	_, _, errorNumber := syscall.Syscall(
		syscall.SYS_GETHOSTUUID,
		uintptr(unsafe.Pointer(&identifier)),
		uintptr(unsafe.Pointer(&patience)),
		0,
	)
	if errorNumber != 0 {
		return "", errorNumber
	}
	return hex.EncodeToString(identifier[:]), nil
}
