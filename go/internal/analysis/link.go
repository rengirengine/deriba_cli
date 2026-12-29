package analysis

// This file describes the link between the computer and its router.

import (
	"math"

	"deriba/internal/diagnosis"
	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
)

// LinkDocument describes the link between the computer and its router. The network fields are the same as in
// the network records of the ping log. Unknown values are null.
type LinkDocument struct {
	GatewayAddresses []string `json:"gateway_addresses"`
	// HasTunnel is true if packets to the internet left through a point-to-point interface, such as a VPN, for
	// at least half of the time.
	HasTunnel     bool    `json:"has_tunnel"`
	InterfaceName *string `json:"interface_name"`
	// IsConnected is false if the computer did not have a route to the internet. It is true if this is unknown.
	IsConnected           bool     `json:"is_connected"`
	IsWiFi                *bool    `json:"is_wifi"`
	NoiseDBm              *float64 `json:"noise_dbm"`
	ReceivedBitsPerSecond *float64 `json:"received_bits_per_second"`
	SentBitsPerSecond     *float64 `json:"sent_bits_per_second"`
	SignalDBm             *float64 `json:"signal_dbm"`
	// SignalStrength is strong, moderate or weak.
	SignalStrength       *link.SignalStrength `json:"signal_strength"`
	TunnelInterfaceNames []string             `json:"tunnel_interface_names"`
}

func newLinkDocument(averages diagnosis.Link, network pinglog.NetworkDocument) LinkDocument {
	// The lists are copied into empty lists, because a nil list would become null in JSON.
	return LinkDocument{
		GatewayAddresses:      append([]string{}, network.GatewayAddresses...),
		HasTunnel:             averages.HasTunnel,
		InterfaceName:         network.InterfaceName,
		IsConnected:           averages.IsConnected,
		IsWiFi:                network.IsWiFi,
		NoiseDBm:              jsonvalue.RoundedOrNull(averages.NoiseDBm),
		ReceivedBitsPerSecond: jsonvalue.RoundedOrNull(averages.ReceivedBitsPerSecond),
		SentBitsPerSecond:     jsonvalue.RoundedOrNull(averages.SentBitsPerSecond),
		SignalDBm:             jsonvalue.RoundedOrNull(averages.SignalDBm),
		SignalStrength:        link.StrengthOfSignal(averages.SignalDBm, averages.NoiseDBm).Document(),
		TunnelInterfaceNames:  append([]string{}, network.TunnelInterfaceNames...),
	}
}

// linkDuring returns the averages of the link in a period. The highest rates come from the UsualWindow before
// the period, limited to the same network.
func (connection *connection) linkDuring(period outage.Period, network pinglog.NetworkDocument) diagnosis.Link {
	rows := connection.linkRowsOf(period)
	summary := diagnosis.UnknownLink()
	summary.ReceivedBitsPerSecond = meanOf(rows, receivedBitsPerSecond)
	summary.SentBitsPerSecond = meanOf(rows, sentBitsPerSecond)
	summary.SignalDBm = meanOf(rows, func(row LinkRow) float64 { return row.SignalDBm })
	summary.NoiseDBm = meanOf(rows, func(row LinkRow) float64 { return row.NoiseDBm })
	summary.IsWiFi = !math.IsNaN(summary.SignalDBm)
	if network.InterfaceName != nil && network.IsWiFi != nil {
		summary.InterfaceName = *network.InterfaceName
		summary.IsWiFi = *network.IsWiFi
	}
	tunnelShare := meanOf(rows, func(row LinkRow) float64 { return row.TunnelShare })
	summary.HasTunnel = tunnelShare >= 0.5
	if math.IsNaN(tunnelShare) {
		summary.HasTunnel = len(network.TunnelInterfaceNames) > 0
	}
	if summary.HasTunnel {
		summary.TunnelInterfaceNames = network.TunnelInterfaceNames
	}
	connectedAt, hasTunnel := connection.tunnelConnectedAt(period.StartUnixSeconds)
	if hasTunnel {
		summary.TunnelConnectedAt = connection.clockTime(connectedAt)
	}
	earlierRows := usualRows(connection.LinkRows, period.StartUnixSeconds, connection.timeIn(network))
	summary.HighestReceivedBitsPerSecond = highestOf(earlierRows, receivedBitsPerSecond)
	summary.HighestSentBitsPerSecond = highestOf(earlierRows, sentBitsPerSecond)
	return summary
}

// linkRowsOf returns the rows of the link in a period. The recorder reads the link only once a minute. If the
// period has just begun and does not have a row yet, the latest row before it is returned.
func (connection *connection) linkRowsOf(period outage.Period) []LinkRow {
	rows := outage.Overlapping(connection.LinkRows, period)
	if len(rows) > 0 {
		return rows
	}
	latest := outage.Overlapping(connection.LinkRows, outage.Period{
		StartUnixSeconds: period.StartUnixSeconds - longestWritingDelaySeconds,
		EndUnixSeconds:   period.StartUnixSeconds,
	})
	return latest[max(len(latest)-1, 0):]
}

func receivedBitsPerSecond(row LinkRow) float64 {
	return row.ReceivedBitsPerSecond
}

func sentBitsPerSecond(row LinkRow) float64 {
	return row.SentBitsPerSecond
}

// meanOf returns the mean of a number, weighted by KnownMinutes. It returns NaN if the number is unknown in
// all rows.
func meanOf(rows []LinkRow, number func(LinkRow) float64) float64 {
	sum := 0.0
	knownMinutes := 0
	for _, row := range rows {
		value := number(row)
		if !math.IsNaN(value) {
			sum += value * float64(row.KnownMinutes)
			knownMinutes += row.KnownMinutes
		}
	}
	// Without known minutes, 0/0 results in NaN.
	return sum / float64(knownMinutes)
}

// highestOf returns the highest value of a number, or NaN if it is unknown in all rows.
func highestOf(rows []LinkRow, number func(LinkRow) float64) float64 {
	highest := math.NaN()
	for _, row := range rows {
		value := number(row)
		if math.IsNaN(highest) || value > highest {
			highest = value
		}
	}
	return highest
}
