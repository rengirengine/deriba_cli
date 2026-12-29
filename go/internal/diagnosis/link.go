package diagnosis

import (
	"math"

	"deriba/internal/textfmt"
)

// Link describes the link between the computer and its router in the window of the diagnosis. Unknown numbers
// are NaN.
type Link struct {
	IsConnected bool
	// InterfaceName is empty if it is unknown.
	InterfaceName string
	IsWiFi        bool
	SignalDBm     float64
	NoiseDBm      float64
	// HasTunnel is true if the packets to the internet left through a point-to-point interface, as with a VPN.
	// It can be true although TunnelInterfaceNames is empty.
	HasTunnel            bool
	TunnelInterfaceNames []string
	// TunnelConnectedAt is the formatted time at which the VPN connected, or empty if it is unknown.
	TunnelConnectedAt string
	// ReceivedBitsPerSecond and SentBitsPerSecond are averages over the window.
	ReceivedBitsPerSecond float64
	SentBitsPerSecond     float64
	// HighestReceivedBitsPerSecond and HighestSentBitsPerSecond are the highest stored rates before the window.
	HighestReceivedBitsPerSecond float64
	HighestSentBitsPerSecond     float64
}

// describeTunnel returns the names of the point-to-point interfaces, such as "utun4", or "a point-to-point
// interface" if they are unknown. It returns an empty string without a tunnel.
func (link Link) describeTunnel() string {
	if len(link.TunnelInterfaceNames) > 0 {
		return textfmt.JoinWithConjunction(link.TunnelInterfaceNames, "and")
	}
	if link.HasTunnel {
		return "a point-to-point interface"
	}
	return ""
}

// UnknownLink returns the link of a connected computer without any further information.
func UnknownLink() Link {
	return Link{
		IsConnected:                  true,
		SignalDBm:                    math.NaN(),
		NoiseDBm:                     math.NaN(),
		ReceivedBitsPerSecond:        math.NaN(),
		SentBitsPerSecond:            math.NaN(),
		HighestReceivedBitsPerSecond: math.NaN(),
		HighestSentBitsPerSecond:     math.NaN(),
	}
}

// The traffic of the computer can explain a slow connection if it reaches busyBitsPerSecond in one direction
// and busyShareOfHighest of the highest earlier rate. The second condition excludes ordinary traffic on a
// fast connection.
const (
	busyBitsPerSecond  = 1_000_000
	busyShareOfHighest = 0.5
)

// busyTraffic returns the higher of the two rates. The second result is true if the computer sent more than
// it received. The third result is true if the traffic can explain a slow connection.
func (link Link) busyTraffic() (float64, bool, bool) {
	bitsPerSecond, highestBitsPerSecond, isSending := link.ReceivedBitsPerSecond, link.HighestReceivedBitsPerSecond, false
	if link.SentBitsPerSecond > link.ReceivedBitsPerSecond {
		bitsPerSecond, highestBitsPerSecond, isSending = link.SentBitsPerSecond, link.HighestSentBitsPerSecond, true
	}
	if math.IsNaN(bitsPerSecond) || bitsPerSecond < busyBitsPerSecond {
		return bitsPerSecond, isSending, false
	}
	isBusy := math.IsNaN(highestBitsPerSecond) || bitsPerSecond >= busyShareOfHighest*highestBitsPerSecond
	return bitsPerSecond, isSending, isBusy
}
