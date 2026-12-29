// Package system reads the network settings of the computer and checks whether the connection is currently
// available. The recorder measures continuously, but it does not read settings such as DNS servers, proxies
// or VPNs, which the repairs require.
package system

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner runs a system program and returns its output. Tests use a simulated computer instead.
type Runner interface {
	Run(ctx context.Context, program string, arguments ...string) (string, error)
}

// commandTimeout limits the duration of one program. The programs of macOS usually take less than 50
// milliseconds, but networksetup can wait for a lock that another program holds.
const commandTimeout = 15 * time.Second

// programs contains absolute paths. Otherwise, a program of the same name in the PATH of the user could be
// executed, even as root.
var programs = map[string]string{
	"dscacheutil":  "/usr/bin/dscacheutil",
	"ioreg":        "/usr/sbin/ioreg",
	"killall":      "/usr/bin/killall",
	"netstat":      "/usr/sbin/netstat",
	"networksetup": "/usr/sbin/networksetup",
	"open":         "/usr/bin/open",
	"plutil":       "/usr/bin/plutil",
	"pmset":        "/usr/bin/pmset",
	"scutil":       "/usr/sbin/scutil",
}

// Commands is the Runner that executes the real programs.
type Commands struct{}

func (Commands) Run(ctx context.Context, program string, arguments ...string) (string, error) {
	path, isKnown := programs[program]
	if !isKnown {
		return "", fmt.Errorf("the program %s is not in the list of system programs", program)
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = []string{"LANG=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	output, err := command.CombinedOutput()
	text := string(output)
	if err != nil {
		return text, describeCommandError(program, text, err)
	}
	// networksetup can exit with status 0 despite an error.
	if message, isError := errorMessage(text); isError {
		return text, fmt.Errorf("%s: %s", program, message)
	}
	return text, nil
}

// describeCommandError returns an error with the message that the program printed.
func describeCommandError(program string, output string, err error) error {
	message, isError := errorMessage(output)
	if !isError {
		message = strings.TrimSpace(output)
	}
	var exit *exec.ExitError
	if message == "" || !errors.As(err, &exit) {
		return fmt.Errorf("%s: %w", program, err)
	}
	return fmt.Errorf("%s: %s", program, message)
}

func errorMessage(output string) (string, bool) {
	for line := range strings.Lines(output) {
		message, isError := strings.CutPrefix(strings.TrimSpace(line), "** Error: ")
		if isError {
			return message, true
		}
	}
	return "", false
}
