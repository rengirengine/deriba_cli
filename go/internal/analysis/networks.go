package analysis

// This file determines the network of the computer at a time.

import (
	"math"
	"slices"
	"sort"
	"time"

	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

// networkAt returns the network of the computer at a time. If the computer was not connected, it returns the
// previous network. Before the first measurement, all fields are empty.
func (connection *connection) networkAt(unixSeconds float64) pinglog.NetworkDocument {
	return networkAt(connection.Records.Networks, unixSeconds)
}

func networkAt(networks []*pinglog.NetworkRecord, unixSeconds float64) pinglog.NetworkDocument {
	count := sort.Search(len(networks), func(index int) bool {
		return networks[index].UnixSeconds > unixSeconds
	})
	if count == 0 {
		return pinglog.NetworkDocument{}
	}
	return networks[count-1].Network
}

// timeIn returns the periods in which the computer was in a network, including the time without a connection
// that followed.
func (connection *connection) timeIn(network pinglog.NetworkDocument) outage.Periods {
	return timeInNetworks(connection.Records.Networks, func(other pinglog.NetworkDocument) bool { return isSameNetwork(other, network) })
}

// timeInNetworks returns the periods in which the computer was in a network for which includes returns true,
// including the time without a connection that followed.
func timeInNetworks(networks []*pinglog.NetworkRecord, includes func(pinglog.NetworkDocument) bool) outage.Periods {
	period := outage.Period{StartUnixSeconds: math.Inf(-1)}
	current := pinglog.NetworkDocument{}
	var periods []outage.Period
	for _, record := range networks {
		period.EndUnixSeconds = record.UnixSeconds
		if includes(current) {
			periods = append(periods, period)
		}
		period.StartUnixSeconds = record.UnixSeconds
		current = record.Network
	}
	period.EndUnixSeconds = math.Inf(1)
	if includes(current) {
		periods = append(periods, period)
	}
	return outage.NewPeriods(periods...)
}

// usualRows returns the rows of the UsualWindow before unixSeconds during which the computer stayed in the
// same network.
func usualRows[Element interface{ Span() outage.Period }](rows []Element, unixSeconds float64, inNetwork outage.Periods) []Element {
	usualWindow := outage.Period{StartUnixSeconds: unixSeconds - UsualWindow.Seconds(), EndUnixSeconds: unixSeconds}
	var usual []Element
	for _, row := range outage.Overlapping(rows, usualWindow) {
		if row.Span().EndUnixSeconds <= unixSeconds {
			usual = append(usual, row)
		}
	}
	return rowsWithin(usual, inNetwork)
}

func rowsWithin[Element interface{ Span() outage.Period }](rows []Element, periods outage.Periods) []Element {
	var within []Element
	for _, row := range rows {
		if periods.Within(row.Span()).Seconds() == row.Span().Seconds() {
			within = append(within, row)
		}
	}
	return within
}

// connectedNetworks removes the records of the times at which the computer lost its network. The archive of a
// computer does not contain them, and both sources must lead to the same diagnosis.
func connectedNetworks(networks []*pinglog.NetworkRecord) []*pinglog.NetworkRecord {
	return slices.DeleteFunc(slices.Clone(networks), func(record *pinglog.NetworkRecord) bool { return !record.Network.IsConnected })
}

// isSameNetwork returns true if the interface and the router are the same. A VPN does not change the result.
func isSameNetwork(first pinglog.NetworkDocument, second pinglog.NetworkDocument) bool {
	return interfaceName(first) == interfaceName(second) && hasSameRouter(first, second)
}

// hasSameRouter returns true if the networks have a gateway address in common, or if neither of them has one.
// A router can have several addresses.
func hasSameRouter(first pinglog.NetworkDocument, second pinglog.NetworkDocument) bool {
	if len(first.GatewayAddresses)+len(second.GatewayAddresses) == 0 {
		return true
	}
	return slices.ContainsFunc(first.GatewayAddresses, func(address string) bool {
		return slices.Contains(second.GatewayAddresses, address)
	})
}

func interfaceName(network pinglog.NetworkDocument) string {
	if network.InterfaceName == nil {
		return ""
	}
	return *network.InterfaceName
}

// networkChanges returns the times at which the computer lost its network, reconnected, changed to another
// network, or connected or disconnected a VPN. The archive does not contain the losses. They are derived from
// the silences that a network change ended.
func networkChanges(records pinglog.SilenceHistory) []float64 {
	var changes []float64
	for index, next := range records.Networks {
		if index == 0 {
			continue
		}
		previous := records.Networks[index-1].Network
		if !isSameNetwork(previous, next.Network) || !slices.Equal(previous.TunnelInterfaceNames, next.Network.TunnelInterfaceNames) {
			changes = append(changes, next.UnixSeconds)
		}
	}
	for _, silence := range records.Silences {
		if silence.EndedBy != nil && *silence.EndedBy == string(record.EndedByNetworkChange) {
			changes = append(changes, *silence.EndedUnixSeconds)
		}
	}
	slices.Sort(changes)
	return slices.Compact(changes)
}

// tunnelConnectedAt returns the time at which the VPN that was active at unixSeconds connected. The second
// result is false without a VPN. It is also false if the network changed while the VPN was connected, because
// the change may have altered the round-trip times.
func (connection *connection) tunnelConnectedAt(unixSeconds float64) (float64, bool) {
	current := connection.networkAt(unixSeconds)
	if len(current.TunnelInterfaceNames) == 0 {
		return 0, false
	}
	connectedAt := math.Inf(1)
	for _, record := range slices.Backward(connection.Records.Networks) {
		switch {
		case record.UnixSeconds > unixSeconds:
			continue
		case !isSameNetwork(record.Network, current):
			return 0, false
		case len(record.Network.TunnelInterfaceNames) == 0:
			return connectedAt, true
		}
		connectedAt = record.UnixSeconds
	}
	return 0, false
}

// longestNoticeDelay is the longest time until the recorder detects a change of the network.
const longestNoticeDelay = sampler.NetworkCheckInterval + time.Second

// networkChangeAt returns the time of the first network change during a period or within longestNoticeDelay
// of it. The second result is false if there is none.
func (connection *connection) networkChangeAt(period outage.Period) (float64, bool) {
	index := slices.IndexFunc(connection.networkChanges, func(change float64) bool {
		return change >= period.StartUnixSeconds-longestNoticeDelay.Seconds() && change <= period.EndUnixSeconds+longestNoticeDelay.Seconds()
	})
	if index < 0 {
		return 0, false
	}
	return connection.networkChanges[index], true
}

// timeBehindRouterAt returns the periods in which the computer was behind the same router as at unixSeconds.
// The first seconds of these periods are excluded, because the recorder detects a network change with a
// delay.
func (connection *connection) timeBehindRouterAt(unixSeconds float64) outage.Periods {
	network := connection.networkAt(unixSeconds)
	periods := timeInNetworks(connection.Records.Networks, func(other pinglog.NetworkDocument) bool { return hasSameRouter(other, network) })
	for index := range periods {
		periods[index].StartUnixSeconds += longestNoticeDelay.Seconds()
	}
	return outage.NewPeriods(periods...)
}
