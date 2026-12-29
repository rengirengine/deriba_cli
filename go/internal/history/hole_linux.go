package history

import "os"

// extendWithHole extends a new file to this size. The new part is a hole, which does not occupy disk space
// until it is written.
func extendWithHole(file *os.File, size int64) error {
	return file.Truncate(size)
}
