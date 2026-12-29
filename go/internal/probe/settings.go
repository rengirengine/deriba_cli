package probe

// This file converts the settings of a probe section and its targets from text to typed values and checks
// them.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

// SettingError is an error about an invalid setting. TargetIdentifier is empty for settings of the probe
// section. SettingName is empty if the problem is not caused by a single setting. The configuration loader
// uses these fields to report the line of the setting.
type SettingError struct {
	TargetIdentifier string
	SettingName      string
	Problem          string
}

func (settingError *SettingError) Error() string {
	if settingError.TargetIdentifier != "" {
		return "target " + settingError.TargetIdentifier + ": " + settingError.Problem
	}
	return settingError.Problem
}

func newSettingError(settingName string, format string, arguments ...any) error {
	return &SettingError{SettingName: settingName, Problem: fmt.Sprintf(format, arguments...)}
}

// forTarget adds the target identifier to an error.
func forTarget(targetIdentifier string, err error) error {
	var settingError *SettingError
	if errors.As(err, &settingError) {
		copied := *settingError
		copied.TargetIdentifier = targetIdentifier
		return &copied
	}
	return fmt.Errorf("target %s: %w", targetIdentifier, err)
}

// Settings contains the values of the settings by name, for example "1.5" for "timeout", exactly as they were
// written in the configuration file or on the command line. The methods below convert and check them. Their
// errors contain the name of the setting.
type Settings map[string]string

// overlaidWith returns a copy of the settings in which the values of override take precedence.
func (settings Settings) overlaidWith(override Settings) Settings {
	merged := Settings{}
	maps.Copy(merged, settings)
	maps.Copy(merged, override)
	return merged
}

// checkSettingNames checks that the probe section contains only settings of its probe type, and that the
// targets contain only settings that can be set per target.
func (description TypeDescription) checkSettingNames(probeSettings Settings, targets []Target) error {
	var settingNames []string
	for _, setting := range description.Settings {
		settingNames = append(settingNames, setting.Name)
	}
	err := probeSettings.checkNames(description.Type, "", settingNames)
	if err != nil {
		return err
	}
	targetSettingNames := description.TargetSettingNames()
	for _, target := range targets {
		err = target.Settings.checkNames(description.Type, target.Identifier, targetSettingNames)
		if err != nil {
			return err
		}
	}
	return nil
}

// checkNames returns an error about the first setting that is not in knownNames. It uses the alphabetical
// order, so that the error is always the same.
func (settings Settings) checkNames(probeTypeName string, targetIdentifier string, knownNames []string) error {
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		if slices.Contains(knownNames, name) {
			continue
		}
		return &SettingError{
			TargetIdentifier: targetIdentifier,
			SettingName:      name,
			Problem:          DescribeUnknownSetting(probeTypeName, name, knownNames),
		}
	}
	return nil
}

// DescribeUnknownSetting returns the message for a setting that is not in knownNames.
func DescribeUnknownSetting(probeTypeName string, name string, knownNames []string) string {
	return fmt.Sprintf("%s probes do not have the setting %q%s. Run `deriba probes %s` to list all settings",
		probeTypeName, name, suggest.DidYouMean(name, knownNames), probeTypeName)
}

const shortestTimeoutSeconds = 0.001

// timeout reads the setting timeout in seconds, or returns its default.
func (settings Settings) timeout(defaultSeconds float64, maximumSeconds float64) (time.Duration, error) {
	timeoutSeconds := defaultSeconds
	text, isSet := settings["timeout"]
	if isSet {
		parsedSeconds, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		isInRange := parsedSeconds >= shortestTimeoutSeconds && parsedSeconds <= maximumSeconds
		if err != nil || !isInRange {
			return 0, newSettingError("timeout", "timeout = %q is not valid. Write a number of seconds from %v to %v",
				text, shortestTimeoutSeconds, maximumSeconds)
		}
		timeoutSeconds = parsedSeconds
	}
	return time.Duration(timeoutSeconds * float64(time.Second)), nil
}

// integer reads a setting that is a whole number, or returns its default. The value must be between minimum
// and maximum.
func (settings Settings) integer(name string, defaultValue int, minimum int, maximum int) (int, error) {
	value := defaultValue
	text, isSet := settings[name]
	if isSet {
		parsedValue, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || parsedValue < minimum || parsedValue > maximum {
			return 0, newSettingError(name, "%s = %q is not valid. Write a whole number from %d to %d", name, text, minimum, maximum)
		}
		value = parsedValue
	}
	return value, nil
}

// boolean reads a yes-or-no setting, whose default is no. It is case-insensitive.
func (settings Settings) boolean(name string) (bool, error) {
	text, isSet := settings[name]
	if !isSet {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "yes", "true", "on", "1":
		return true, nil
	case "no", "false", "off", "0":
		return false, nil
	}
	return false, newSettingError(name, "%s = %q is not valid. Write yes or no", name, text)
}

// text reads a text setting without surrounding spaces, or returns its default.
func (settings Settings) text(name string, defaultValue string) string {
	value, isSet := settings[name]
	if isSet {
		return strings.TrimSpace(value)
	}
	return defaultValue
}

// choice reads a setting that must be one of allowedValues, regardless of case, or returns its default. The
// result has the spelling of allowedValues.
func (settings Settings) choice(name string, defaultValue string, allowedValues []string) (string, error) {
	value := settings.text(name, defaultValue)
	for _, allowedValue := range allowedValues {
		if strings.EqualFold(value, allowedValue) {
			return allowedValue, nil
		}
	}
	return "", newSettingError(name, "%s = %q is not valid. Write %s", name, value, textfmt.JoinWithConjunction(allowedValues, "or"))
}
