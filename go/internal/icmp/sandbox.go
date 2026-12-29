package icmp

import (
	"os"
	"runtime"

	"deriba/internal/paths"
)

// insideAppSandbox returns true in the App Store version of Deriba, whose sandbox denies raw sockets.
// paths.AppSandboxContainer checks the path of HOME, which the worker inherits from the daemon.
func insideAppSandbox() bool {
	_, isSandboxed := paths.AppSandboxContainer(runtime.GOOS, os.Getenv("HOME"))
	return isSandboxed
}
