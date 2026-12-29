package link

// This file parses the output of `iw dev INTERFACE link` and the file /proc/net/wireless. It is also compiled
// on macOS, so that its tests run there.

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"deriba/internal/textfmt"
)

// channelWidthPattern matches the width in a bit rate line of iw, as in
// "866.7 MBit/s VHT-MCS 9 80MHz short GI VHT-NSS 2".
var channelWidthPattern = regexp.MustCompile(`\b(\d+)MHz\b`)

// parseIwLink reads the output of `iw dev INTERFACE link`. It returns false
// for an interface that is not connected, for which iw prints
// "Not connected.". The output of a connected interface looks like this:
//
//	Connected to a4:2b:b0:c1:d2:e3 (on wlan0)
//		SSID: Home
//		freq: 5180
//		signal: -52 dBm
//		tx bitrate: 866.7 MBit/s VHT-MCS 9 80MHz short GI VHT-NSS 2
func parseIwLink(output string) (*WiFi, bool) {
	lines := strings.Split(output, "\n")
	firstFields := strings.Fields(lines[0])
	if len(firstFields) < 3 || firstFields[0] != "Connected" || firstFields[1] != "to" {
		return nil, false
	}
	wifi := &WiFi{
		AccessPoint:                   strings.ToLower(firstFields[2]),
		SignalDBm:                     math.NaN(),
		NoiseDBm:                      math.NaN(),
		TransmitRateMegabitsPerSecond: math.NaN(),
	}
	for _, line := range lines[1:] {
		name, value, hasValue := strings.Cut(strings.TrimSpace(line), ":")
		if !hasValue {
			continue
		}
		value = strings.TrimSpace(value)
		switch name {
		case "SSID":
			wifi.NetworkName = textfmt.Printable(value)
		case "freq":
			// Newer versions of iw print the frequency with a decimal, as in
			// "5180.0".
			frequencyMegahertz := firstNumber(value)
			if !math.IsNaN(frequencyMegahertz) {
				wifi.Channel, wifi.BandGigahertz = channelOfFrequency(int(math.Round(frequencyMegahertz)))
			}
		case "signal":
			wifi.SignalDBm = firstNumber(value)
		case "tx bitrate":
			wifi.TransmitRateMegabitsPerSecond = firstNumber(value)
			wifi.ChannelWidthMegahertz = channelWidthOfBitrate(value)
			wifi.PHYMode = phyModeOfBitrate(value)
		}
	}
	return wifi, true
}

// firstNumber returns the number at the start of a text such as "-52 dBm" or "866.7 MBit/s", or NaN if the
// text does not start with a number.
func firstNumber(text string) float64 {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return math.NaN()
	}
	number, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return math.NaN()
	}
	return number
}

// channelWidthOfBitrate returns the channel width in a bit rate line of iw, or 0 if the line does not contain
// it. iw omits the width of 20 MHz connections with 802.11n.
func channelWidthOfBitrate(bitrate string) int {
	match := channelWidthPattern.FindStringSubmatch(bitrate)
	if match == nil {
		return 0
	}
	// The pattern matches only digits, so Atoi can only fail if the number is too large.
	widthMegahertz, _ := strconv.Atoi(match[1])
	return widthMegahertz
}

// phyModeOfBitrate derives the Wi-Fi generation from the type of the modulation index (MCS) in a bit rate
// line of iw. It returns an empty string if the line does not contain an index.
func phyModeOfBitrate(bitrate string) string {
	switch {
	case strings.Contains(bitrate, "EHT-MCS"):
		return "802.11be"
	case strings.Contains(bitrate, "HE-MCS"):
		return "802.11ax"
	case strings.Contains(bitrate, "VHT-MCS"):
		return "802.11ac"
	case strings.Contains(bitrate, "MCS"):
		return "802.11n"
	}
	return ""
}

// parseWirelessStatistics returns the signal and the noise of the
// interface in the content of /proc/net/wireless, in dBm. A value is NaN
// when the file does not contain the interface, or when the driver reports
// the value in another unit. The line of an interface looks like this:
//
//	wlan0: 0000   70.  -40.  -256        0      0      0      0      0        0
//
// The fields after the name are the status, the link quality, the signal
// level and the noise level. Drivers report -256 for an unknown noise.
func parseWirelessStatistics(content string, interfaceName string) (float64, float64) {
	for line := range strings.SplitSeq(content, "\n") {
		name, values, isInterfaceLine := strings.Cut(strings.TrimSpace(line), ":")
		if !isInterfaceLine || name != interfaceName {
			continue
		}
		fields := strings.Fields(values)
		if len(fields) < 4 {
			break
		}
		return decibelMilliwatts(fields[2]), decibelMilliwatts(fields[3])
	}
	return math.NaN(), math.NaN()
}

// decibelMilliwatts parses a level of /proc/net/wireless, such as "-40.". It returns NaN for values that are
// not plausible levels in dBm.
func decibelMilliwatts(field string) float64 {
	level, err := strconv.ParseFloat(strings.TrimSuffix(field, "."), 64)
	if err != nil || level >= 0 || level <= -200 {
		return math.NaN()
	}
	return level
}
