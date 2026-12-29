package analysis

// This file prepares the measurements of a window for the diagnosis. It determines which targets were
// measured at a time, and in which network layer they were.

import (
	"cmp"
	"math"
	"slices"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/minute"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

// connection contains the facts about a window in the form that the diagnosis requires.
type connection struct {
	Facts
	window  outage.Period
	targets []measuredTarget
	// listings contains the periods in which the targets were measured, with their settings.
	listings []listing
	// router contains the measurements of the router. It is empty if none of the targets is the router.
	router   []outage.Target
	internet []outage.Target
	// timeWithoutNetwork contains the periods in which the computer was not connected to a network.
	timeWithoutNetwork outage.Periods
	// routerSilentTime contains the periods with a network in which the router did not respond, and
	// routerAnsweredTime those in which it responded. The remaining time is unknown. If several targets measure
	// the router, one response suffices.
	routerSilentTime   outage.Periods
	routerAnsweredTime outage.Periods
	// networkChanges contains the times at which the network of the computer changed, in chronological order.
	networkChanges []float64
}

type measuredTarget struct {
	Target
	silences []silence
	// unwrittenTime is the time after the last row in which the target was measured. It ends now while the
	// recorder is running.
	unwrittenTime outage.Period
	// answeredAddresses contains the addresses from which the target responded in the window or in the
	// UsualWindow before it.
	answeredAddresses map[string]bool
	// all contains the measurements of the target in all network layers.
	all outage.Target
}

// silence is a period in which a target did not respond. The address is empty if it is unknown.
type silence struct {
	outage.Silence
	address string
}

func newConnection(facts Facts) *connection {
	facts.Records.Networks = connectedNetworks(facts.Records.Networks)
	connection := &connection{
		Facts:  facts,
		window: facts.Window.period(),
	}
	recordsByTarget := map[string][]*pinglog.SilenceRecord{}
	for _, record := range facts.Records.Silences {
		recordsByTarget[record.TargetIdentifier] = append(recordsByTarget[record.TargetIdentifier], record)
	}
	for _, target := range facts.Targets {
		measured := newMeasuredTarget(target, recordsByTarget[target.TargetIdentifier], pinglog.UnixSeconds(facts.Now))
		measured.all = measured.measurements(func(string, float64) bool { return true })
		connection.targets = append(connection.targets, measured)
		connection.listings = append(connection.listings, measured.listings(facts.Records.TargetLists)...)
	}
	connection.router = connection.inLayer(diagnosis.LayerRouter)
	connection.internet = connection.inLayer(diagnosis.LayerInternet)
	connection.timeWithoutNetwork = timeWithoutNetwork(slices.Concat(connection.router, connection.internet))
	silentTime, answeredTime := timesOf(connection.router)
	connection.routerSilentTime = silentTime.Subtract(answeredTime).Subtract(connection.timeWithoutNetwork)
	connection.routerAnsweredTime = answeredTime
	connection.networkChanges = slices.DeleteFunc(networkChanges(facts.Records), func(change float64) bool {
		return connection.repairAt(outage.Period{StartUnixSeconds: change, EndUnixSeconds: change})
	})
	return connection
}

// longestWritingDelaySeconds is the longest time between the end of a minute and the time at which the
// recorder writes its row. If the latest row is older, the recorder is not running.
const longestWritingDelaySeconds = float64(minute.LongestDelay / time.Second)

func newMeasuredTarget(target Target, records []*pinglog.SilenceRecord, now float64) measuredTarget {
	// Rows that start in the future were written while the system clock was fast.
	target.Rows = slices.DeleteFunc(slices.Clone(target.Rows), func(row Row) bool { return row.StartUnixSeconds >= now })
	measured := measuredTarget{
		Target:            target,
		answeredAddresses: map[string]bool{},
	}
	for _, rows := range [][]Row{target.Hours, target.Rows} {
		for _, row := range rows {
			if row.Pings > row.LostPings {
				measured.answeredAddresses[row.Address] = true
			}
		}
	}
	if len(target.Rows) > 0 {
		lastRowEnd := target.Rows[len(target.Rows)-1].EndUnixSeconds
		measured.unwrittenTime = outage.Period{StartUnixSeconds: lastRowEnd, EndUnixSeconds: lastRowEnd}
		if now-lastRowEnd <= longestWritingDelaySeconds {
			measured.unwrittenTime.EndUnixSeconds = now
		}
	}
	for _, record := range records {
		silence := newSilence(record, measured.unwrittenTime.EndUnixSeconds)
		silence.EndUnixSeconds = min(silence.EndUnixSeconds, now, target.answeredAgainAt(silence.Period))
		if silence.Seconds() > 0 {
			measured.silences = append(measured.silences, silence)
		}
	}
	// The silences can be out of order if the system clock was set back.
	slices.SortStableFunc(measured.silences, func(first silence, second silence) int {
		return cmp.Compare(first.StartUnixSeconds, second.StartUnixSeconds)
	})
	return measured
}

// answeredAgainAt returns the time of the first response within a silence according to the rows, or infinity
// without one. The end of a silence can be missing in a damaged file or wrong after a change of the system
// clock.
func (target Target) answeredAgainAt(silence outage.Period) float64 {
	for _, row := range outage.Overlapping(target.Rows, silence) {
		if row.StartUnixSeconds >= silence.StartUnixSeconds && row.EndUnixSeconds <= silence.EndUnixSeconds && row.Pings > row.LostPings {
			return row.StartUnixSeconds + row.LossPercent/100*row.MeasuredSeconds
		}
	}
	return math.Inf(1)
}

// newSilence converts a record of the ping log. A silence without an end lasts until knownUntil.
func newSilence(record *pinglog.SilenceRecord, knownUntil float64) silence {
	result := silence{Silence: outage.Silence{
		Period:     outage.Period{StartUnixSeconds: record.StartedUnixSeconds, EndUnixSeconds: knownUntil},
		HasNetwork: record.Network.IsConnected,
	}}
	if record.EndedUnixSeconds != nil {
		result.EndUnixSeconds = *record.EndedUnixSeconds
		result.LostPings = float64(record.LostPings)
	}
	if record.Reason != nil {
		result.Reason = sampler.Reason(*record.Reason)
	}
	if record.Address != nil {
		result.address = *record.Address
	}
	return result
}

// addressDuring returns the address that was pinged last in a period, or an empty string if it is unknown.
func (target measuredTarget) addressDuring(period outage.Period) string {
	address, since := "", math.Inf(-1)
	for _, row := range slices.Backward(outage.Overlapping(target.Rows, period)) {
		if row.Address != "" {
			address, since = row.Address, row.StartUnixSeconds
			break
		}
	}
	for _, silence := range slices.Backward(outage.Overlapping(target.silences, period)) {
		if silence.address != "" && silence.StartUnixSeconds >= since {
			address = silence.address
			break
		}
	}
	return address
}

// wasSilentBefore returns true if the target did not respond during the minute before unixSeconds or has
// never responded. In the local network, only responses from the same address count, because the router of
// another network may ignore pings.
func (target measuredTarget) wasSilentBefore(unixSeconds float64, address string, layer diagnosis.Layer) bool {
	hasAnswered := target.answeredAddresses[address]
	if address == "" || layer == diagnosis.LayerInternet {
		hasAnswered = len(target.answeredAddresses) > 0
	}
	return !hasAnswered || target.all.WasSilentBefore(unixSeconds)
}

// usualMedianBefore returns the usual round-trip time of the target, based on the hours before unixSeconds in
// which the computer was in the same network.
func (target measuredTarget) usualMedianBefore(unixSeconds float64, inNetwork outage.Periods) float64 {
	var medians []float64
	for _, hour := range usualRows(target.Hours, unixSeconds, inNetwork) {
		medians = append(medians, hour.MedianMilliseconds)
	}
	return diagnosis.UsualMedian(medians)
}

// longestTimeAroundTunnel limits the comparison of round-trip times before and after a VPN connected. Beyond
// this time, other causes are more likely.
const longestTimeAroundTunnel = 3 * time.Hour

// slowedWithTunnel returns true if the round-trip times of the target increased when a VPN connected. It
// compares the last full hour before connectedAt with the first full hour after it, or with the window if
// there is no such hour.
func (target measuredTarget) slowedWithTunnel(connectedAt float64, window outage.Period, inNetwork outage.Periods) bool {
	before, after := math.NaN(), math.NaN()
	earliest := connectedAt - longestTimeAroundTunnel.Seconds()
	latest := connectedAt + longestTimeAroundTunnel.Seconds()
	if window.StartUnixSeconds <= latest {
		after = target.Statistics.MedianMilliseconds
	}
	for _, hour := range slices.Backward(usualRows(target.Hours, window.StartUnixSeconds, inNetwork)) {
		switch {
		case math.IsNaN(hour.MedianMilliseconds):
			continue
		case hour.StartUnixSeconds >= connectedAt && hour.EndUnixSeconds <= latest:
			after = hour.MedianMilliseconds
		case hour.EndUnixSeconds <= connectedAt && hour.StartUnixSeconds >= earliest && math.IsNaN(before):
			before = hour.MedianMilliseconds
		}
	}
	return diagnosis.IsDelayed(after, before)
}

func (connection *connection) layerAt(target measuredTarget, address string, unixSeconds float64) diagnosis.Layer {
	return diagnosis.LayerOf(target.Host, address, connection.networkAt(unixSeconds).GatewayAddresses)
}
