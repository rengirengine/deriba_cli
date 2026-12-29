package link

// This file runs the helper program of macOS and parses its output. It is also compiled on Linux, so that its
// tests run there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"deriba/internal/textfmt"
)

// readerTimeout limits the run time of the programs that read the Wi-Fi connection. They usually finish
// within a fraction of a second.
const readerTimeout = 3 * time.Second

// helperReading is the JSON document that the helper program prints (contrib/macos/wifi/main.swift). The
// values of the connection have the same names as in WiFiDocument.
type helperReading struct {
	WiFiDocument
	IsWiFi           bool `json:"is_wifi"`
	IsConnected      bool `json:"is_connected"`
	IsOnBattery      bool `json:"on_battery"`
	IsInLowPowerMode bool `json:"low_power_mode"`
}

func readWithHelper(ctx context.Context, interfaceName string, helperProgram string) (Reading, error) {
	if helperProgram == "" {
		return Reading{}, errors.New("the program deriba-wifi, which reads the Wi-Fi connection, is not installed")
	}
	_, err := os.Stat(helperProgram)
	if errors.Is(err, os.ErrNotExist) {
		return Reading{}, fmt.Errorf("the program %s, which reads the Wi-Fi connection, is not installed", helperProgram)
	}
	readContext, cancel := context.WithTimeout(ctx, readerTimeout)
	defer cancel()
	output, err := exec.CommandContext(readContext, helperProgram, interfaceName).Output()
	if err != nil {
		return Reading{}, fmt.Errorf("the program %s could not read the Wi-Fi connection: %w", helperProgram, describeProgramError(err))
	}
	reading, err := parseHelperOutput(output)
	if err != nil {
		return Reading{}, fmt.Errorf("Deriba cannot read the output of the program %s: %w", helperProgram, err)
	}
	return reading, nil
}

// describeProgramError adds the first line of the standard error output to the error of a failed program.
func describeProgramError(err error) error {
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) {
		return err
	}
	firstLine, _, _ := strings.Cut(strings.TrimSpace(string(exitError.Stderr)), "\n")
	if firstLine == "" {
		return err
	}
	return fmt.Errorf("%w (%s)", err, firstLine)
}

func parseHelperOutput(output []byte) (Reading, error) {
	var answer helperReading
	err := json.Unmarshal(output, &answer)
	if err != nil {
		return Reading{}, err
	}
	isSavingEnergy := answer.IsOnBattery || answer.IsInLowPowerMode
	return Reading{IsWiFiInterface: &answer.IsWiFi, WiFi: answer.connection(), IsSavingEnergy: &isSavingEnergy}, nil
}

// connection returns nil if the interface is not a Wi-Fi interface or is not connected to a network.
func (reading helperReading) connection() *WiFi {
	if !reading.IsWiFi || !reading.IsConnected {
		return nil
	}
	connection := reading.WiFi()
	connection.NetworkName = textfmt.Printable(connection.NetworkName)
	connection.AccessPoint = strings.ToLower(connection.AccessPoint)
	return &connection
}
