//go:build !darwin

package agents

// presentProcesses returns nil, because tasks are supported only on macOS.
func presentProcesses() []relative { return nil }
