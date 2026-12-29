// Package diagnosis locates connection problems and describes them in complete sentences. It compares the
// measurements of the router, the local network and the internet. If the router responds badly over Wi-Fi,
// the problem is the Wi-Fi. If the router responds normally but the targets on the internet do not, the
// problem is the internet provider.
package diagnosis

import (
	"slices"
)

// Location is the part of the connection that has the problem.
type Location string

const (
	LocationOK Location = "ok"
	// LocationNotMeasured means that the window does not contain enough measurements.
	LocationNotMeasured  Location = "not_measured"
	LocationNotConnected Location = "not_connected"
	LocationWiFi         Location = "wifi"
	LocationLocalNetwork Location = "local_network"
	LocationProvider     Location = "provider"
	// LocationVPNOrProvider is a problem behind the router while the traffic to the internet passes through a
	// tunnel.
	LocationVPNOrProvider Location = "vpn_or_provider"
	LocationIPv4          Location = "ipv4"
	LocationIPv6          Location = "ipv6"
	// LocationNameResolution means that the host names of the targets cannot be resolved.
	LocationNameResolution Location = "name_resolution"
	// LocationDestination is a problem of some targets while the others in the same layer respond normally.
	LocationDestination Location = "destination"
	// LocationLoad means that the connection is slow because this computer uses most of its capacity.
	LocationLoad Location = "load"
	// LocationUnknown means that the measurements do not locate the problem, for example because the
	// router does not respond.
	LocationUnknown Location = "unknown_location"
)

// Severity is the state of the whole connection.
type Severity string

const (
	SeverityOK       Severity = "ok"
	SeverityDegraded Severity = "degraded"
	SeverityDown     Severity = "down"
	SeverityUnknown  Severity = "unknown"
)

type Diagnosis struct {
	Location Location
	// The repairs depend on Cause, not on Location.
	Cause    Cause
	Severity Severity
	// Summary is one sentence, such as "The problem is in your Wi-Fi connection."
	Summary string
	// Explanation contains the measurements that support the result.
	Explanation []string
	// Advice contains recommendations for the user.
	Advice []string
	// Observations are facts that do not affect the location, such as a weak Wi-Fi signal on a working
	// connection.
	Observations []string
}

// Diagnose locates the problem that the readings show. link must describe the same window.
func Diagnose(readings []Reading, link Link) Diagnosis {
	comparable := comparableReadings(readings)
	local := layerGroup(comparable, LayerLocalNetwork)
	internet := internetGroup(comparable)
	router := routerGroup(comparable, internet)
	near := nearTargets(router, local)
	var diagnosis Diagnosis
	switch {
	case !link.IsConnected:
		diagnosis = notConnected(link)
	case len(near.known)+len(internet.known) == 0:
		diagnosis = notMeasured(readings)
	case len(internet.known) == 0 && !near.allBad() && hasTargetsOnTheInternet(readings):
		diagnosis = internetNotMeasured(readings, router, local)
	case len(router.bad)+len(local.bad)+len(internet.bad) == 0:
		diagnosis = connectionWorks(router, local, internet)
	default:
		hasRouterTarget := slices.ContainsFunc(readings, func(reading Reading) bool { return reading.Layer == LayerRouter })
		diagnosis = diagnoseProblem(comparable, hasRouterTarget, router, local, internet, link)
	}
	diagnosis.Observations = append(diagnosis.Observations, observations(readings, diagnosis.Location, link)...)
	return diagnosis
}

// internetGroup returns the readings of the targets on the internet. If all of them are down, it also
// includes targets in StateUnknown that responded at least once. For example, a web page can load in a
// network that blocks pings, which shows that the connection works.
func internetGroup(readings []Reading) group {
	internet := layerGroup(readings, LayerInternet)
	if len(internet.bad) == 0 || slices.ContainsFunc(internet.known, func(reading Reading) bool { return reading.State() != StateDown }) {
		return internet
	}
	for _, reading := range readings {
		if reading.Layer == LayerInternet && reading.State() == StateUnknown && reading.LossPercent < downLossPercent {
			internet.known = append(internet.known, reading)
			internet.ok = append(internet.ok, reading)
		}
	}
	return internet
}

// routerGroup returns the readings of the router. If the router is in StateUnknown because of a single lost
// ping, the readings count when the targets on the internet lose far more pings. The problem is then behind
// the router.
func routerGroup(readings []Reading, internet group) group {
	router := layerGroup(readings, LayerRouter)
	if len(router.known) > 0 || len(internet.bad) == 0 {
		return router
	}
	var unclear []Reading
	for _, reading := range readings {
		if reading.Layer == LayerRouter && reading.isMeasured() {
			unclear = append(unclear, reading)
		}
	}
	if len(unclear) == 0 || !bestOf(internet.bad).losesFarMoreThan(bestOf(unclear)) {
		return router
	}
	return group{known: unclear, bad: unclear}
}

// nearTargets returns the targets that measure the first hop: the router, or the local network if the router
// is not measured.
func nearTargets(router group, local group) group {
	if len(router.known) == 0 {
		return local
	}
	return router
}

func hasTargetsOnTheInternet(readings []Reading) bool {
	return slices.ContainsFunc(readings, func(reading Reading) bool { return reading.Layer == LayerInternet })
}

// diagnoseProblem determines the location if at least one target has a problem. hasRouterTarget is also true if
// the readings do not contain the router because it was not measured often enough.
func diagnoseProblem(readings []Reading, hasRouterTarget bool, router group, local group, internet group, link Link) Diagnosis {
	near := nearTargets(router, local)
	if near.allBad() {
		switch {
		case len(internet.known) > 0 && len(internet.bad) == 0:
			return nearProblemWithWorkingInternet(router, local, internet)
		case isFirstHopProblem(near, internet):
			return firstHopProblem(router, local, internet, link)
		case len(internet.known) == 0:
			return silentTargets(router, near)
		}
	}
	if len(internet.bad) == 0 {
		// Some near targets respond and others do not, for example a device in the local network behind a working
		// router.
		return destinationProblem(slices.Concat(router.bad, local.bad), "in the local network", len(internet.known) > 0, "The other targets respond normally.")
	}
	if internet.isUnresolved() {
		return nameResolutionProblem(internet)
	}
	// If a tunnel delays all targets, the targets that are not in StateSlow do not prove that the connection
	// works.
	isTunnelSlow := link.describeTunnel() != "" && internet.sharesDelay()
	family, isFamilyProblem := familyProblem(readings, internet)
	if isFamilyProblem && !isTunnelSlow {
		return ipVersionProblem(family, internet)
	}
	if len(internet.ok) > 0 && !isTunnelSlow {
		diagnosis := destinationProblem(internet.bad, "on the internet", true, "The other targets on the internet respond normally.")
		if len(internet.bad) >= 2 && len(internet.bad) > len(internet.ok) {
			diagnosis.Explanation = append(diagnosis.Explanation,
				"If most targets have a problem at the same time, your internet provider may have lost its connection to a part of the internet.")
		}
		return diagnosis
	}
	_, _, isBusy := link.busyTraffic()
	if isBusy && !internet.anyDown() {
		return loadProblem(router, near, internet, link)
	}
	if isTunnelSlow && internet.slowedWithTunnel() {
		return tunnelProblem(router, near, internet, link)
	}
	return internetProblem(readings, hasRouterTarget, router, local, internet, link)
}

// isFirstHopProblem returns true if the bad results of the near targets explain the problem. All packets to
// the internet pass through the first hop, so its loss also affects the internet. A far higher loss on the
// internet has another cause.
//
// The function compares the bad target with the lowest loss, because the other targets can have additional
// problems of their own. Two kinds of near targets do not explain a problem: targets that did not respond
// before the problem either, and targets that do not respond while a target on the internet responds to most
// of its pings. The loss before the problem is subtracted, because many routers respond to their own pings
// with a low priority.
func isFirstHopProblem(near group, internet group) bool {
	if near.hasHarmlessLoss() && len(internet.bad) > 0 && bestOf(internet.bad).losesFarMoreThan(bestOf(near.known).withoutHarmlessLoss()) {
		return false
	}
	if near.answers() {
		return len(internet.bad) == 0 || !bestOf(internet.bad).losesFarMoreThan(bestOf(near.known))
	}
	if len(near.answeredBefore().known) == 0 {
		return false
	}
	return len(internet.known) == 0 || !bestOf(near.known).losesFarMoreThan(bestOf(internet.known))
}

// isNearInDoubt returns true if the near targets possibly lost at least half as many pings as the targets on
// the internet. It uses PossibleLossPercent, because the near targets may have lost their pings outside the
// worst minutes of the internet targets.
func isNearInDoubt(near group, internet group) bool {
	lossy := slices.DeleteFunc(slices.Clone(internet.bad), func(reading Reading) bool { return !reading.hasLoss() })
	return lowestPossibleLoss(lossy) <= farMoreLossFactor*lowestPossibleLoss(near.known)
}

// familyProblem returns the IP version whose targets on the internet all have a problem while all targets of
// the other version respond normally. It returns false if a target without a fixed IP version also has a
// problem.
func familyProblem(readings []Reading, internet group) (int, bool) {
	overIPv4 := groupOf(readings, func(reading Reading) bool { return reading.Layer == LayerInternet && reading.IPVersion == 4 })
	overIPv6 := groupOf(readings, func(reading Reading) bool { return reading.Layer == LayerInternet && reading.IPVersion == 6 })
	switch {
	case overIPv6.allBad() && len(overIPv4.ok) > 0 && len(overIPv4.bad) == 0 && len(internet.bad) == len(overIPv6.bad):
		return 6, true
	case overIPv4.allBad() && len(overIPv6.ok) > 0 && len(overIPv6.bad) == 0 && len(internet.bad) == len(overIPv4.bad):
		return 4, true
	}
	return 0, false
}
