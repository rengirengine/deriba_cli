// Package link reads the state of the network interface that connects the computer to its router. The state
// consists of the received and sent bytes and the quality of the Wi-Fi connection.
//
// On macOS, a helper program reads the Wi-Fi connection, because Go programs without cgo cannot call
// CoreWLAN. On Linux, the package uses the program iw.
package link

import (
	"math"
	"time"
)

// Counters contains the traffic of an interface since the system created the interface.
type Counters struct {
	ReceivedBytes   uint64
	SentBytes       uint64
	ReceivedPackets uint64
	SentPackets     uint64
}

// Throughput is the average rate of an interface between two readings of its counters. Unknown rates are NaN.
type Throughput struct {
	ReceivedBitsPerSecond float64
	SentBitsPerSecond     float64
}

func UnknownThroughput() Throughput {
	return Throughput{ReceivedBitsPerSecond: math.NaN(), SentBitsPerSecond: math.NaN()}
}

// ThroughputBetween returns the throughput between two readings of the counters of an interface. A rate is
// unknown if elapsed is not positive or if bytesBetween cannot determine the bytes.
func ThroughputBetween(earlier Counters, later Counters, elapsed time.Duration) Throughput {
	return TrafficBetween(earlier, later).Throughput(elapsed)
}

// Traffic is the number of bytes that an interface received and sent between readings of its counters.
// Unknown numbers are NaN.
type Traffic struct {
	ReceivedBytes float64
	SentBytes     float64
}

func TrafficBetween(earlier Counters, later Counters) Traffic {
	return Traffic{
		ReceivedBytes: bytesBetween(earlier.ReceivedBytes, later.ReceivedBytes, earlier.ReceivedPackets, later.ReceivedPackets),
		SentBytes:     bytesBetween(earlier.SentBytes, later.SentBytes, earlier.SentPackets, later.SentPackets),
	}
}

// Plus returns the traffic of two consecutive periods. If a number is unknown in one period, its sum is also
// unknown.
func (traffic Traffic) Plus(other Traffic) Traffic {
	return Traffic{
		ReceivedBytes: traffic.ReceivedBytes + other.ReceivedBytes,
		SentBytes:     traffic.SentBytes + other.SentBytes,
	}
}

// Throughput returns the average rates over the time elapsed. The rates are unknown if elapsed is not
// positive.
func (traffic Traffic) Throughput(elapsed time.Duration) Throughput {
	if elapsed <= 0 {
		return UnknownThroughput()
	}
	return Throughput{
		ReceivedBitsPerSecond: traffic.ReceivedBytes * 8 / elapsed.Seconds(),
		SentBitsPerSecond:     traffic.SentBytes * 8 / elapsed.Seconds(),
	}
}

const counterRangeOf32Bits = 1 << 32

// bytesBetween returns the bytes of one direction between two readings, or NaN if they are unknown.
//
// Programs that are not part of macOS receive 32-bit byte counters, which restart at zero after every 4 GiB.
// If the later reading is lower, the counter restarted, provided that the packet counter of the same
// direction did not decrease. If the packet counter also decreased, the system created the interface again,
// and the bytes are unknown.
//
// The result is too low if the counter restarted more than once between the readings. Programs that measure
// for a long time must therefore read the counters every few seconds and add up the results (see
// Traffic.Plus).
func bytesBetween(earlierBytes uint64, laterBytes uint64, earlierPackets uint64, laterPackets uint64) float64 {
	if laterBytes >= earlierBytes {
		return float64(laterBytes - earlierBytes)
	}
	isRestartOf32BitCounter := laterPackets >= earlierPackets && earlierBytes < counterRangeOf32Bits
	if !isRestartOf32BitCounter {
		return math.NaN()
	}
	return float64(counterRangeOf32Bits - earlierBytes + laterBytes)
}

type WiFi struct {
	// NetworkName is the name of the network (SSID). It is empty if the system withholds the name. macOS
	// withholds it from programs without permission for Location Services.
	NetworkName string
	// AccessPoint is the address of the access point (BSSID), such as "a4:2b:b0:c1:d2:e3". It is empty under the
	// same condition as NetworkName.
	AccessPoint string
	// Channel is 0 if it is unknown.
	Channel int
	// BandGigahertz is 2.4, 5 or 6, or 0 if the band is unknown.
	BandGigahertz float64
	// ChannelWidthMegahertz is the width of the channel, such as 80, or 0 if it is unknown.
	ChannelWidthMegahertz int
	// SignalDBm is the strength of the received signal, such as -55. NoiseDBm is the noise on the channel, such
	// as -92. Unknown values are NaN.
	SignalDBm float64
	NoiseDBm  float64
	// TransmitRateMegabitsPerSecond is the current transmit rate of the interface, or NaN if it is unknown.
	TransmitRateMegabitsPerSecond float64
	// PHYMode is the Wi-Fi generation, such as "802.11ax". It is empty if it is unknown.
	PHYMode string
}

// SignalToNoiseDecibels returns NaN if the signal or the noise is unknown.
func (wifi WiFi) SignalToNoiseDecibels() float64 {
	return wifi.SignalDBm - wifi.NoiseDBm
}

// channelOfFrequency returns the channel number and the band for a center frequency in MHz. Both are 0 for a
// frequency outside the Wi-Fi bands.
func channelOfFrequency(frequencyMegahertz int) (int, float64) {
	switch {
	case frequencyMegahertz == 2484:
		return 14, 2.4
	case frequencyMegahertz >= 2412 && frequencyMegahertz <= 2472:
		return (frequencyMegahertz - 2407) / 5, 2.4
	case frequencyMegahertz >= 5160 && frequencyMegahertz <= 5895:
		return (frequencyMegahertz - 5000) / 5, 5
	case frequencyMegahertz >= 5955 && frequencyMegahertz <= 7115:
		return (frequencyMegahertz - 5950) / 5, 6
	}
	return 0, 0
}
