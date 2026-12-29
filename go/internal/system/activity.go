package system

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// UsesMicrophone returns true if a program is recording audio. This indicates a call.
func UsesMicrophone(ctx context.Context, runner Runner) bool {
	text, err := runner.Run(ctx, "pmset", "-g", "assertions")
	return err == nil && strings.Contains(text, "Resources: audio-in")
}

// remoteSession matches a connection to port 22 (SSH) or 5900 (screen sharing) in the output of `netstat
// -an`. The port is the last part of an address.
var remoteSession = regexp.MustCompile(`\.(22|5900)\s.*ESTABLISHED`)

// HasRemoteSession returns true if a remote session to or from this computer is active.
func HasRemoteSession(ctx context.Context, runner Runner) bool {
	text, err := runner.Run(ctx, "netstat", "-anp", "tcp")
	return err == nil && slices.ContainsFunc(strings.Split(text, "\n"), remoteSession.MatchString)
}

// IsHalfAwake returns true during a dark wake, in which macOS performs background tasks while the computer
// sleeps. Wi-Fi may then be off intentionally.
func IsHalfAwake(ctx context.Context, runner Runner) bool {
	text, err := runner.Run(ctx, "pmset", "-g", "systemstate")
	_, capabilities, isFound := strings.Cut(text, "Capabilities are:")
	return err == nil && isFound && !strings.Contains(capabilities, "Graphics")
}
