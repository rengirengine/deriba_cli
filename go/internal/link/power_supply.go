package link

// This file reads the power supplies of a Linux computer. It is also compiled on macOS, so that its test runs
// there.

import (
	"os"
	"path/filepath"
	"strings"
)

// powerSupplyDirectory contains a directory for each power supply. Tests replace it.
var powerSupplyDirectory = "/sys/class/power_supply"

// isOnBattery returns true if a battery of the computer is discharging and no other power supply is
// connected. It returns false for computers without a battery, such as most servers.
func isOnBattery() bool {
	// The directory is missing in some containers.
	supplies, _ := os.ReadDir(powerSupplyDirectory)
	isDischarging := false
	for _, supply := range supplies {
		if readPowerSupply(supply.Name(), "scope") == "Device" {
			// This is the battery of a connected device, such as a mouse.
			continue
		}
		if readPowerSupply(supply.Name(), "online") == "1" {
			return false
		}
		if readPowerSupply(supply.Name(), "status") == "Discharging" {
			isDischarging = true
		}
	}
	return isDischarging
}

// readPowerSupply returns a property of a power supply, or an empty string if the property does not exist.
func readPowerSupply(supplyName string, property string) string {
	content, err := os.ReadFile(filepath.Join(powerSupplyDirectory, supplyName, property))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}
