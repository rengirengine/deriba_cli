package analysis

// This file selects the measurements of one network, because different networks can have different internet
// providers.

import (
	"slices"

	"deriba/internal/outage"
	"deriba/internal/pinglog"
)

// OfLastNetwork returns the facts about the network in which the computer was at the end of the window. The
// second result is true if the computer was also in another network during the window.
//
// Networks are identified by the address of their router. Wi-Fi and Ethernet at home thus count as the same
// network. Two networks whose routers have the same address cannot be distinguished.
func (facts Facts) OfLastNetwork() (Facts, bool) {
	networks := connectedNetworks(facts.Records.Networks)
	last := networkAt(networks, pinglog.UnixSeconds(facts.Window.End))
	elsewhere := timeInNetworks(networks, func(network pinglog.NetworkDocument) bool {
		// Before the first measurement, the network is unknown.
		return network.IsConnected && !hasSameRouter(network, last)
	})
	inNetwork := outage.Periods{allTime}.Subtract(elsewhere)

	facts.Targets = slices.Clone(facts.Targets)
	for index := range facts.Targets {
		target := &facts.Targets[index]
		target.Rows = rowsWithin(target.Rows, inNetwork)
		target.Hours = rowsWithin(target.Hours, inNetwork)
	}
	facts.LinkRows = rowsWithin(facts.LinkRows, inNetwork)
	facts.Records.Silences = slices.DeleteFunc(slices.Clone(facts.Records.Silences), func(silence *pinglog.SilenceRecord) bool {
		return elsewhere.Contains(silence.StartedUnixSeconds)
	})
	return facts, len(elsewhere.Within(facts.Window.period())) > 0
}
