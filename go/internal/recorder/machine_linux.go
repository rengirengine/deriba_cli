package recorder

import (
	"os"
	"strings"
)

// readMachineIdentifier returns the identifier of the Linux installation (see `man machine-id`).
func readMachineIdentifier() (string, error) {
	content, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(content)), nil
}
