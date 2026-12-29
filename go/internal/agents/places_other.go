//go:build !darwin

package agents

// checkAccessLists returns nil, because tasks are supported only on macOS.
func checkAccessLists(string, []string) error { return nil }
