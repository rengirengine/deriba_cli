package link

import "math"

// SignalStrength describes the quality of a Wi-Fi signal. It is empty if the signal is unknown.
type SignalStrength string

const (
	SignalStrong   SignalStrength = "strong"
	SignalModerate SignalStrength = "moderate"
	// SignalWeak means that the connection often loses and retransmits packets.
	SignalWeak SignalStrength = "weak"
)

// Limits of the signal strengths in dBm.
const (
	strongSignalDBm = -60
	// WeakSignalDBm is the signal below which a Wi-Fi connection is weak.
	WeakSignalDBm = -70
)

// lowSignalToNoiseDecibels is the signal-to-noise ratio below which a Wi-Fi connection is unreliable,
// regardless of the strength of its signal.
const lowSignalToNoiseDecibels = 15

// StrengthOfSignal also returns SignalWeak if the signal is close to the noise. The noise can be NaN.
func StrengthOfSignal(signalDBm float64, noiseDBm float64) SignalStrength {
	switch {
	case math.IsNaN(signalDBm):
		return ""
	case signalDBm < WeakSignalDBm, signalDBm-noiseDBm < lowSignalToNoiseDecibels:
		return SignalWeak
	case signalDBm < strongSignalDBm:
		return SignalModerate
	}
	return SignalStrong
}

// Document returns nil for an unknown signal, which becomes null in JSON.
func (strength SignalStrength) Document() *SignalStrength {
	if strength == "" {
		return nil
	}
	return &strength
}
