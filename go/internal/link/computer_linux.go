package link

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
)

// wirelessStatisticsFile contains the signal and the noise of the wireless interfaces. Tests replace it.
var wirelessStatisticsFile = "/proc/net/wireless"

// ReadComputer returns the power state even if it returns an error. The last argument is the helper program,
// which is required only on macOS.
func ReadComputer(ctx context.Context, interfaceName string, _ string) (Reading, error) {
	isSavingEnergy := isOnBattery()
	reading := Reading{IsSavingEnergy: &isSavingEnergy}
	if !isInterfaceName(interfaceName) {
		return reading, fmt.Errorf("%q is not the name of a network interface", interfaceName)
	}
	isWiFiInterface := isWirelessInterface(interfaceName)
	reading.IsWiFiInterface = &isWiFiInterface
	if !isWiFiInterface {
		return reading, nil
	}
	var err error
	reading.WiFi, err = readWirelessConnection(ctx, interfaceName)
	return reading, err
}

// readWirelessConnection returns nil if the interface is not connected to a network. If the program iw is not
// installed, only the signal and the noise are known.
func readWirelessConnection(ctx context.Context, interfaceName string) (*WiFi, error) {
	signalDBm, noiseDBm := readWirelessStatistics(interfaceName)
	iwProgram, err := exec.LookPath("iw")
	if err != nil {
		if math.IsNaN(signalDBm) {
			return nil, nil
		}
		wifi := &WiFi{SignalDBm: signalDBm, NoiseDBm: noiseDBm, TransmitRateMegabitsPerSecond: math.NaN()}
		return wifi, nil
	}
	readContext, cancel := context.WithTimeout(ctx, readerTimeout)
	defer cancel()
	output, err := exec.CommandContext(readContext, iwProgram, "dev", interfaceName, "link").Output()
	if err != nil {
		return nil, fmt.Errorf("the command `%s dev %s link` failed: %w", iwProgram, interfaceName, describeProgramError(err))
	}
	wifi, isConnected := parseIwLink(string(output))
	if !isConnected {
		return nil, nil
	}
	if math.IsNaN(wifi.SignalDBm) {
		wifi.SignalDBm = signalDBm
	}
	wifi.NoiseDBm = noiseDBm
	return wifi, nil
}

func isWirelessInterface(interfaceName string) bool {
	for _, name := range []string{"wireless", "phy80211"} {
		_, err := os.Stat(filepath.Join(interfaceDirectory, interfaceName, name))
		if err == nil {
			return true
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return false
}

// readWirelessStatistics returns the signal and the noise of the interface in dBm. Values that the system
// does not report are NaN.
func readWirelessStatistics(interfaceName string) (float64, float64) {
	content, err := os.ReadFile(wirelessStatisticsFile)
	if err != nil {
		return math.NaN(), math.NaN()
	}
	return parseWirelessStatistics(string(content), interfaceName)
}
