//go:build !darwin

package company

import (
	"context"
	"os"
	"strings"

	"deriba/internal/system"
)

func hardwareNumber(context.Context, system.Runner) (string, error) {
	content, err := os.ReadFile("/etc/machine-id")
	return strings.TrimSpace(string(content)), err
}

// Describe returns the data that the company receives about this computer.
func Describe(_ context.Context, _ system.Runner, version string) Computer {
	name, _ := os.Hostname()
	return Computer{Name: name, DeribaVersion: version, IsServer: true}
}
