package link

import "context"

// ReadComputer uses the helper program, because Go programs without cgo cannot call the frameworks of macOS.
func ReadComputer(ctx context.Context, interfaceName string, helperProgram string) (Reading, error) {
	return readWithHelper(ctx, interfaceName, helperProgram)
}
