package replay

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"deriba/internal/sampler"
)

// These constants define the simulated network.
const (
	// routerCount is the number of routers between the computer and each target. The first one is the router at
	// home.
	routerCount = 6
	// lossShare is the share of pings that are lost or delayed outside of outages.
	lossShare = 0.005
	// longestLossByChance is the maximum number of consecutive pings that a series loses by chance. Longer
	// sequences belong to an outage.
	longestLossByChance = 2
	// lateShare is the share of these pings whose response arrives after the timeout. The others do not get a
	// response.
	lateShare = 0.3
	// doubleShare is the share of responses that arrive twice.
	doubleShare = 0.005
	// longestDelayOfTheWiFi is the maximum time from the end of a sleep until the Wi-Fi reconnects.
	// immediateShare is the share of sleeps without this delay, and also without the lead time before the sleep.
	longestDelayOfTheWiFi = 59 * time.Second
	immediateShare        = 0.25
)

// LongestLeadOfTheWiFi is the maximum time between the loss of the Wi-Fi connection and the sleep that
// follows.
const LongestLeadOfTheWiFi = 30 * time.Second

const (
	wifiInterface = "en0"
	routerAddress = "192.168.1.1"
)

// homeNetwork is the network of the computer while the Wi-Fi is connected.
var homeNetwork = sampler.Network{IPv4: "IPv4 through " + wifiInterface}

// Outage is a period in which pings are lost.
type Outage struct {
	StartedAt time.Time
	EndedAt   time.Time
	// BrokenHop is the hop number of the first router that does not respond.
	BrokenHop int
}

type network struct {
	random *rand.Rand
	// outages contains the outages in chronological order. They do not overlap.
	outages []Outage
	// absences contains the periods around sleeps in which the Wi-Fi is not connected.
	absences []Outage
	// lossesByChance contains the number of consecutive pings that each series has currently lost by chance.
	lossesByChance map[series]int
}

// series identifies the pings to a target or to a router on its route.
type series struct {
	targetIdentifier string
	hopNumber        int
}

func newNetwork(random *rand.Rand) network {
	return network{random: random, lossesByChance: map[series]int{}}
}

// outageAt returns the outage at moment. The second result is false if there is none.
func outageAt(outages []Outage, moment time.Time) (Outage, bool) {
	next, _ := slices.BinarySearchFunc(outages, moment, func(outage Outage, moment time.Time) int {
		if outage.StartedAt.After(moment) {
			return 1
		}
		return -1
	})
	if next == 0 || !moment.Before(outages[next-1].EndedAt) {
		return Outage{}, false
	}
	return outages[next-1], true
}

func (network *network) isWiFiConnectedAt(moment time.Time) bool {
	_, isAbsent := outageAt(network.absences, moment)
	return !isAbsent
}

// reply is the simulated response to a ping.
type reply struct {
	isLost       bool
	from         string
	isFromTarget bool
	delay        time.Duration
	isDouble     bool
}

func (network *network) replyTo(request sampler.PingRequest, moment time.Time) reply {
	target := findTarget(request.TargetIdentifier)
	isFromTarget := request.HopNumber == sampler.DirectPing || request.HopNumber >= target.distance
	distance := request.HopNumber
	from := fmt.Sprintf("198.51.100.%d", request.HopNumber)
	switch {
	case isFromTarget:
		distance = target.distance
		from = target.address
	case request.HopNumber == 1:
		from = routerAddress
	}
	outage, isOutage := outageAt(network.outages, moment)
	if isOutage && distance >= outage.BrokenHop {
		return reply{isLost: true}
	}
	jitter := time.Duration(network.random.ExpFloat64() * float64(time.Millisecond))
	delay := time.Duration(distance)*2*time.Millisecond + jitter
	if network.failsByChance(request) {
		if network.random.Float64() >= lateShare {
			return reply{isLost: true}
		}
		delay += 2 * time.Second
	}
	isDouble := network.random.Float64() < doubleShare
	return reply{
		from:         from,
		isFromTarget: isFromTarget,
		delay:        delay,
		isDouble:     isDouble,
	}
}

// failsByChance determines whether a ping outside of an outage is lost or its response is delayed beyond the
// timeout.
func (network *network) failsByChance(request sampler.PingRequest) bool {
	series := series{targetIdentifier: request.TargetIdentifier, hopNumber: request.HopNumber}
	fails := network.random.Float64() < lossShare && network.lossesByChance[series] < longestLossByChance
	if fails {
		network.lossesByChance[series]++
	} else {
		network.lossesByChance[series] = 0
	}
	return fails
}

// inventAbsences disconnects the Wi-Fi before the sleeps and reconnects it afterward. For some sleeps, the
// Wi-Fi disconnects only when the sleep begins, or it is connected immediately after the wake.
func (network *network) inventAbsences(spans []span) {
	for _, sleep := range spans {
		if sleep.isAwake {
			continue
		}
		absence := Outage{
			StartedAt: sleep.startedAt.Add(-network.randomGap(LongestLeadOfTheWiFi)),
			EndedAt:   sleep.endedAt.Add(network.randomGap(longestDelayOfTheWiFi)),
		}
		last := len(network.absences) - 1
		if last >= 0 && !absence.StartedAt.After(network.absences[last].EndedAt) {
			network.absences[last].EndedAt = later(network.absences[last].EndedAt, absence.EndedAt)
			continue
		}
		network.absences = append(network.absences, absence)
	}
}

// inventOutages adds outages of different lengths to the longer periods in which the computer is awake. Some
// outages overlap a sleep: They begin 20 seconds before it, or they last from two minutes before the sleep
// until two minutes after it.
func (network *network) inventOutages(spans []span) {
	const quietTime = 4 * time.Minute
	lengths := []time.Duration{2 * time.Second, 4 * time.Second, 15 * time.Second, 40 * time.Second, 5 * time.Minute}
	for index, awake := range spans {
		if !awake.isAwake || awake.duration() < 4*quietTime {
			continue
		}
		start := awake.startedAt.Add(quietTime + network.randomDuration(quietTime))
		for {
			length := lengths[network.random.IntN(len(lengths))]
			if start.Add(length + quietTime).After(awake.endedAt) {
				break
			}
			network.addOutage(start, start.Add(length))
			start = start.Add(length + quietTime + network.randomDuration(20*time.Minute))
		}
		isFollowedByLongWake := index+2 < len(spans) && spans[index+2].duration() >= 2*quietTime
		switch {
		case network.random.IntN(3) == 0:
			network.addOutage(awake.endedAt.Add(-20*time.Second), awake.endedAt)
		case isFollowedByLongWake:
			network.addOutage(awake.endedAt.Add(-2*time.Minute), spans[index+2].startedAt.Add(2*time.Minute))
		}
	}
}

// outagesWhileConnected returns the outages without the periods in which the Wi-Fi was not connected, because
// the laptop cannot detect outages in these periods. An outage that lasts through a sleep is divided into two
// parts.
func (network *network) outagesWhileConnected() []Outage {
	var parts []Outage
	for _, outage := range network.outages {
		rest := outage
		for _, absence := range network.absences {
			isApart := !absence.StartedAt.Before(rest.EndedAt) || !absence.EndedAt.After(rest.StartedAt)
			if isApart {
				continue
			}
			if absence.StartedAt.After(rest.StartedAt) {
				part := rest
				part.EndedAt = absence.StartedAt
				parts = append(parts, part)
			}
			rest.StartedAt = absence.EndedAt
		}
		if rest.EndedAt.After(rest.StartedAt) {
			parts = append(parts, rest)
		}
	}
	return parts
}

// addOutage adds an outage that begins at a random hop.
func (network *network) addOutage(startedAt time.Time, endedAt time.Time) {
	brokenHop := 1 + network.random.IntN(routerCount+1)
	network.outages = append(network.outages, Outage{StartedAt: startedAt, EndedAt: endedAt, BrokenHop: brokenHop})
}

// randomGap returns the time between a sleep and the previous or the next Wi-Fi connection.
func (network *network) randomGap(longest time.Duration) time.Duration {
	if network.random.Float64() < immediateShare {
		return 0
	}
	return network.randomDuration(longest)
}

func (network *network) randomDuration(longest time.Duration) time.Duration {
	return time.Duration(network.random.Int64N(int64(longest)))
}

func later(first time.Time, second time.Time) time.Time {
	if first.After(second) {
		return first
	}
	return second
}
