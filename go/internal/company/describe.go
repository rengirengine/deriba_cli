package company

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"deriba/internal/system"
)

var errNoMachine = errors.New("Deriba did not find the hardware ID of this computer")

// MachineOf returns a digest of the hardware ID of a Mac, or of /etc/machine-id on Linux. With it, the company
// recognizes a computer that joins again, without receiving the ID itself.
func MachineOf(ctx context.Context, runner system.Runner) (string, error) {
	number, err := hardwareNumber(ctx, runner)
	if err != nil {
		return "", err
	}
	if number == "" {
		return "", errNoMachine
	}
	sum := sha256.Sum256([]byte("deriba:" + strings.ToLower(number)))
	return hex.EncodeToString(sum[:16]), nil
}
