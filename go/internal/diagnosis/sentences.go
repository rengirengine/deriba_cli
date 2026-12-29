package diagnosis

// This file contains the texts of the diagnosis.

import (
	"fmt"
	"math"
	"slices"

	"deriba/internal/link"
	"deriba/internal/textfmt"
)

func notMeasured(readings []Reading) Diagnosis {
	isOutside := func(reading Reading) bool { return reading.Layer != LayerThisComputer }
	isPermitted := func(reading Reading) bool { return isOutside(reading) && !reading.isBlocked() }
	if slices.ContainsFunc(readings, isOutside) && !slices.ContainsFunc(readings, isPermitted) {
		return Diagnosis{
			Location:    LocationNotMeasured,
			Cause:       CausePingsBlocked,
			Severity:    SeverityUnknown,
			Summary:     "Deriba cannot measure your internet connection because this computer blocks the pings.",
			Explanation: []string{explanationOfBlockedPings},
		}
	}
	explanation := []string{}
	isMeasuredHere := func(reading Reading) bool {
		return reading.Layer == LayerThisComputer && reading.State() != StateUnknown
	}
	if slices.ContainsFunc(readings, isMeasuredHere) {
		explanation = append(explanation, "The recorder measured only targets on this computer, whose results do not describe your internet connection.")
	}
	return Diagnosis{
		Location:    LocationNotMeasured,
		Cause:       CauseNotMeasured,
		Severity:    SeverityUnknown,
		Summary:     "Your internet connection was not measured in this time window.",
		Explanation: explanation,
	}
}

// internetNotMeasured is used if near targets respond, but the targets on the internet do not have enough
// measurements. This happens in the first minute after the computer wakes and in the first seconds after the
// network returns.
func internetNotMeasured(readings []Reading, router group, local group) Diagnosis {
	subject := "The router responds"
	if len(router.known) == 0 {
		subject = "The local network responds"
	}
	diagnosis := Diagnosis{
		Location: LocationNotMeasured,
		Cause:    CauseNotMeasured,
		Severity: SeverityUnknown,
		Summary:  subject + ", but Deriba has not measured the targets on the internet long enough to assess your connection.",
		Explanation: []string{
			"Deriba has to measure the targets on the internet for about a minute after the computer wakes or the recorder starts, " +
				"and for a few seconds after the connection returns.",
		},
	}
	isPermitted := func(reading Reading) bool { return reading.Layer == LayerInternet && !reading.isBlocked() }
	if !slices.ContainsFunc(readings, isPermitted) {
		diagnosis.Cause = CausePingsBlocked
		diagnosis.Summary = subject + ", but this computer blocks the pings to the internet."
		diagnosis.Explanation = []string{explanationOfBlockedPings}
	}
	nearBad := slices.Concat(router.bad, local.bad)
	if len(nearBad) > 0 {
		diagnosis.Explanation = append(diagnosis.Explanation,
			capitalize(nameTargets(nearBad, "in the local network"))+" "+describeStatesWithNumbers(nearBad)+".")
	}
	return diagnosis
}

const explanationOfBlockedPings = "The firewall or another program on the computer can prevent Deriba from sending pings."

// notConnected uses the latest known connection for its advice.
func notConnected(link Link) Diagnosis {
	advice := "Check the Wi-Fi connection or the network cable of this computer."
	if link.IsWiFi {
		advice = "Turn on Wi-Fi and connect this computer to your network."
	}
	return Diagnosis{
		Location:    LocationNotConnected,
		Cause:       CauseNoNetwork,
		Severity:    SeverityDown,
		Summary:     "This computer is not connected to a network.",
		Explanation: []string{"The computer could not send pings to any of your targets."},
		Advice:      []string{advice},
	}
}

func connectionWorks(router group, local group, internet group) Diagnosis {
	var parts []string
	if len(router.known) > 0 {
		parts = append(parts, "the router")
	}
	if len(local.known) > 0 {
		parts = append(parts, textfmt.Count(len(local.known), "target")+" in the local network")
	}
	if len(internet.known) > 0 {
		parts = append(parts, textfmt.Count(len(internet.known), "target")+" on the internet")
	}
	// The router counts as one subject even if it has several targets.
	isSingular := len(parts) == 1 && (len(router.known) > 0 || len(local.known)+len(internet.known) == 1)
	verb := pick(isSingular, "responds", "respond")
	summary := "Your internet connection is working."
	if len(internet.known) == 0 {
		summary = "The connection to your local network is working, but Deriba does not measure any targets on the internet."
	}
	return Diagnosis{
		Location:    LocationOK,
		Cause:       CauseNone,
		Severity:    SeverityOK,
		Summary:     summary,
		Explanation: []string{capitalize(textfmt.JoinWithConjunction(parts, "and")) + " " + verb + " normally."},
	}
}

// nearProblemWithWorkingInternet is used if the near targets have a problem and all targets on the internet
// respond normally. The first hop then works, because the packets to the internet pass through it.
func nearProblemWithWorkingInternet(router group, local group, internet group) Diagnosis {
	if len(router.known) == 0 || len(local.bad) > 0 {
		return destinationProblem(local.bad, "in the local network", true, "The targets on the internet respond normally.")
	}
	diagnosis := connectionWorks(group{}, local, internet)
	diagnosis.Observations = []string{"The router " + describeReading(bestOf(router.bad)) + ", but it forwards the pings to the targets on the internet normally. " +
		"Many routers give the pings to their own address a low priority, which does not affect your connection."}
	return diagnosis
}

// describeBadNear returns what the near targets do, such as "The router loses 33% of the pings". For a router
// with several targets, it describes the one with the lowest loss, because the router may ignore pings over
// one IP version.
func describeBadNear(router group, near group) string {
	if len(router.known) > 0 {
		return "The router " + describeReading(bestOf(near.bad))
	}
	return capitalize(nameTargets(near.bad, "in the local network")) + " " + describeStates(near.bad)
}

const unknownPlace = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."

// UnknownPlace returns the diagnosis for a problem that cannot be located for a reason that Diagnose does not
// detect.
func UnknownPlace(cause Cause, severity Severity, explanation []string, advice []string) Diagnosis {
	return Diagnosis{
		Location:    LocationUnknown,
		Cause:       cause,
		Severity:    severity,
		Summary:     unknownPlace,
		Explanation: explanation,
		Advice:      advice,
	}
}

// DescribeInternet describes the bad targets on the internet, as in "Internet.A and Internet.B are not
// responding." It returns nil if there are none.
func DescribeInternet(readings []Reading) []string {
	internet := layerGroup(readings, LayerInternet)
	if len(internet.bad) == 0 {
		return nil
	}
	return []string{capitalize(nameTargets(internet.bad, "on the internet")) + " " + describeStatesWithNumbers(internet.bad) + "."}
}

// silentTargets is used if only near targets are measured and none of them has ever responded.
func silentTargets(router group, near group) Diagnosis {
	return Diagnosis{
		Location: LocationUnknown,
		Cause:    CauseNoInternetTarget,
		Severity: SeverityUnknown,
		Summary:  "Deriba could not determine whether your internet connection is working.",
		Explanation: []string{describeBadNear(router, near) + ".",
			"Some devices ignore pings. Deriba cannot check your connection, because the recorder did not measure a target on the internet."},
		Advice: []string{"Add a target on the internet, so that Deriba can locate the problem."},
	}
}

// firstHopProblem is used if the near targets and the targets on the internet have a problem.
func firstHopProblem(router group, local group, internet group, link Link) Diagnosis {
	near := nearTargets(router, local)
	diagnosis := Diagnosis{Severity: SeverityDegraded, Explanation: []string{describeBadNear(router, near) + "."}}
	isInternetDown := len(internet.known) > 0 && !internet.answers()
	if isInternetDown || !near.answers() {
		diagnosis.Severity = SeverityDown
	}
	switch {
	case len(router.known) > 0 && len(local.ok) > 0:
		diagnosis.Location = LocationLocalNetwork
		diagnosis.Cause = CauseRouter
		diagnosis.Summary = "The problem is at your router."
		diagnosis.Explanation = append(diagnosis.Explanation, fmt.Sprintf("The computer can reach other devices in the local network, because %s %s normally.",
			nameTargets(local.ok, "in the local network"), pick(len(local.ok) == 1, "responds", "respond")))
		diagnosis.Advice = []string{"Restart the router."}
	case link.IsWiFi:
		diagnosis.Location = LocationWiFi
		diagnosis.Cause = CauseWiFi
		if isWeakWiFi(link) {
			diagnosis.Cause = CauseWiFiSignal
		}
		diagnosis.Summary = "The problem is in your Wi-Fi connection."
		diagnosis.Explanation = append(diagnosis.Explanation, describeWiFiLink(link))
		diagnosis.Advice = wifiAdvice(link)
	case link.InterfaceName != "":
		diagnosis.Location = LocationLocalNetwork
		diagnosis.Cause = CauseCable
		diagnosis.Summary = "The problem is in your local network."
		diagnosis.Explanation = append(diagnosis.Explanation,
			fmt.Sprintf("The computer is connected to the router through %s instead of Wi-Fi.", link.InterfaceName))
		diagnosis.Advice = []string{"Check the cable between this computer and the router. Then restart the router."}
	default:
		diagnosis.Location = LocationLocalNetwork
		diagnosis.Cause = CauseFirstHop
		diagnosis.Summary = "The problem is in your local network."
		diagnosis.Explanation = append(diagnosis.Explanation,
			"Deriba could not determine whether the computer uses Wi-Fi or a cable. The cause can be this connection or the router.")
		diagnosis.Advice = []string{"Check the Wi-Fi connection or the network cable of this computer. Then restart the router."}
	}
	if len(internet.bad) > 0 {
		diagnosis.Explanation = append(diagnosis.Explanation, "The targets on the internet have the same problem, because their pings also pass through the router.")
	}
	return diagnosis
}

func describeWiFiLink(link Link) string {
	sentence := "The computer is connected to the router over Wi-Fi."
	if link.InterfaceName != "" {
		sentence = fmt.Sprintf("The computer is connected to the router over Wi-Fi (%s).", link.InterfaceName)
	}
	if math.IsNaN(link.SignalDBm) {
		return sentence
	}
	if isWeakWiFi(link) {
		return sentence + " " + describeWeakSignal(link)
	}
	return sentence + fmt.Sprintf(" The signal is %s (%.0f dBm). Therefore, interference or a busy channel is a more likely cause than the distance to the access point.",
		strengthOfSignal(link), link.SignalDBm)
}

func wifiAdvice(link Link) []string {
	if isWeakWiFi(link) {
		return []string{"Move the computer closer to the router or Wi-Fi access point, or remove obstacles between them."}
	}
	return []string{"Restart the router, or select another Wi-Fi channel in its settings."}
}

func isWeakWiFi(connection Link) bool {
	return strengthOfSignal(connection) == link.SignalWeak
}

func strengthOfSignal(connection Link) link.SignalStrength {
	return link.StrengthOfSignal(connection.SignalDBm, connection.NoiseDBm)
}

func describeWeakSignal(connection Link) string {
	if connection.SignalDBm < link.WeakSignalDBm {
		return fmt.Sprintf("The signal is weak (%.0f dBm).", connection.SignalDBm)
	}
	return fmt.Sprintf("The signal (%.0f dBm) is close to the noise (%.0f dBm).", connection.SignalDBm, connection.NoiseDBm)
}

// weakWiFiObservation describes a weak Wi-Fi connection that did not cause the problem.
func weakWiFiObservation(connection Link) string {
	if connection.SignalDBm < link.WeakSignalDBm {
		return fmt.Sprintf("The Wi-Fi signal of the computer is weak (%.0f dBm).", connection.SignalDBm)
	}
	return fmt.Sprintf("The Wi-Fi signal of the computer (%.0f dBm) is close to the noise (%.0f dBm).", connection.SignalDBm, connection.NoiseDBm)
}

// destinationProblem is used if some targets have a problem and the others in the same layer respond
// normally. Without measurements of the internet, the summary mentions only the local network.
func destinationProblem(bad []Reading, place string, isInternetMeasured bool, comparison string) Diagnosis {
	names := nameTargets(bad, place)
	return Diagnosis{
		Location: LocationDestination,
		Cause:    CauseTarget,
		Severity: SeverityDegraded,
		Summary: fmt.Sprintf("%s is working, but %s %s a problem.", pick(isInternetMeasured, "Your internet connection", "The connection to your local network"),
			names, pick(len(bad) == 1, "has", "have")),
		Explanation: []string{capitalize(names) + " " + describeStatesWithNumbers(bad) + ".", comparison},
	}
}

func nameResolutionProblem(internet group) Diagnosis {
	isSingular := len(internet.bad) == 1
	diagnosis := Diagnosis{
		Location: LocationNameResolution,
		Cause:    CauseNameServer,
		Severity: SeverityDegraded,
		Summary: fmt.Sprintf("Your DNS server %s an IP address for the %s of %s.", pick(internet.anyDown(), "does not return", "does not always return"),
			pick(isSingular, "host name", "host names"), nameTargets(internet.bad, "on the internet")),
		Explanation: []string{"The DNS server translates host names into IP addresses, which the computer requires to reach websites."},
		Advice: []string{"Restart the router, or select another DNS server in the network settings of this computer. " +
			"If the computer can reach websites, check the host of the target in the configuration file."},
	}
	if len(internet.ok) > 0 {
		diagnosis.Explanation = append(diagnosis.Explanation, "The other targets on the internet respond normally.")
	}
	return diagnosis
}

func ipVersionProblem(ipVersion int, internet group) Diagnosis {
	otherVersion := 4
	if ipVersion == 4 {
		otherVersion = 6
	}
	location, cause := LocationIPv6, CauseIPv6
	if ipVersion == 4 {
		location, cause = LocationIPv4, CauseIPv4
	}
	return Diagnosis{
		Location: location,
		Cause:    cause,
		Severity: SeverityDegraded,
		Summary:  fmt.Sprintf("The problem is in your IPv%d connection.", ipVersion),
		Explanation: []string{
			fmt.Sprintf("%s %s.", capitalize(nameTargets(internet.bad, fmt.Sprintf("measured over IPv%d", ipVersion))), describeStatesWithNumbers(internet.bad)),
			fmt.Sprintf("The targets measured over IPv%d respond normally.", otherVersion),
		},
		Advice: []string{fmt.Sprintf("Restart the router. If your IPv%d connection still does not work, report the problem to your internet provider.", ipVersion)},
	}
}

// loadProblem is used if the targets on the internet are slow or lossy while this computer uses most of the
// capacity.
func loadProblem(router group, near group, internet group, link Link) Diagnosis {
	bitsPerSecond, isSending, _ := link.busyTraffic()
	activity, transfers := "receives", "Downloads"
	if isSending {
		activity, transfers = "sends", "Uploads and backups"
	}
	explanation := []string{}
	if near.answers() {
		explanation = append(explanation, describeAnsweringNear(router, near))
	}
	explanation = append(explanation,
		capitalize(nameTargets(internet.bad, "on the internet"))+" "+describeStatesWithNumbers(internet.bad)+".",
		fmt.Sprintf("The computer %s %s on average at the same time. %s delay all other packets if they use the full capacity of the connection.",
			activity, textfmt.BitRate(bitsPerSecond), transfers))
	return Diagnosis{
		Location:    LocationLoad,
		Cause:       CauseTraffic,
		Severity:    SeverityDegraded,
		Summary:     fmt.Sprintf("Your internet connection is slow while this computer %s %s.", activity, textfmt.BitRate(bitsPerSecond)),
		Explanation: explanation,
		Advice: []string{"Pause the transfer, and check whether the connection recovers. " +
			"Run `deriba load` to compare earlier minutes with and without traffic."},
	}
}

// tunnelProblem is used if the targets on the internet became slower when the VPN connected. It does not
// require pings to the router, because many VPNs block them.
func tunnelProblem(router group, near group, internet group, link Link) Diagnosis {
	var explanation []string
	if len(near.ok) > 0 {
		explanation = append(explanation, describeAnsweringNear(router, near))
	}
	explanation = append(explanation,
		capitalize(nameTargets(internet.bad, "on the internet"))+" "+describeStatesWithNumbers(internet.bad)+".",
		fmt.Sprintf("The round-trip times increased at about the time when the VPN connected (%s).", link.TunnelConnectedAt))
	return Diagnosis{
		Location:    LocationVPNOrProvider,
		Cause:       CauseSlowVPN,
		Severity:    SeverityDegraded,
		Summary:     "Your VPN is probably slowing your internet connection.",
		Explanation: explanation,
		Advice:      []string{"Disconnect the VPN, and check whether the connection becomes faster. If it does, select another server in the VPN app."},
	}
}

// internetProblem is used if every measured target on the internet has a problem and the near targets do not
// explain it.
func internetProblem(readings []Reading, hasRouterTarget bool, router group, local group, internet group, link Link) Diagnosis {
	near := nearTargets(router, local)
	diagnosis := Diagnosis{Severity: SeverityDegraded}
	if !internet.answers() {
		diagnosis.Severity = SeverityDown
	}
	problem := capitalize(nameTargets(internet.bad, "on the internet")) + " " + describeStatesWithNumbers(internet.bad) + "."
	deciding := internet.answeredBefore().known
	if len(deciding) == 0 {
		// No target has ever responded, for example if Deriba was installed during an outage.
		deciding = internet.known
	}
	tunnels := link.describeTunnel()
	failing := groupOf(local.bad, func(reading Reading) bool {
		losesUnusually := reading.State() == StateLossy && reading.HarmlessLossPercent == 0
		failsWithInternet := reading.StoppedWithInternet || (internet.answers() && losesUnusually)
		return failsWithInternet && !bestOf(internet.bad).losesFarMoreThan(reading)
	}).known
	switch {
	case !near.answers() && link.hidesRouter(readings):
		diagnosis.Location = LocationUnknown
		diagnosis.Cause = CauseRouterHiddenByVPN
		diagnosis.Summary = "Your internet connection is slow or interrupted, but Deriba cannot determine the cause while the VPN is connected."
		diagnosis.Explanation = []string{problem,
			fmt.Sprintf("Many VPNs block the pings to the router. Therefore, Deriba cannot check your router while the VPN is connected (%s).", tunnels)}
		diagnosis.Advice = []string{"Disconnect the VPN, and check whether the problem continues. If it does not, select another server in the VPN app."}
	case !near.answers() || isNearInDoubt(near, internet):
		diagnosis.Location = LocationUnknown
		diagnosis.Cause = causeOfDoubt(router, near)
		diagnosis.Summary = unknownPlace
		diagnosis.Explanation = append([]string{problem}, describeDoubt(router, hasRouterTarget, near, tunnels)...)
		diagnosis.Advice = []string{"Restart the router. If the problem continues, report it to your internet provider."}
		if diagnosis.Cause == CauseRouterNotMeasured && !hasRouterTarget {
			diagnosis.Advice = []string{"Add your router as a target with the host _gateway, so that Deriba can check it."}
		}
	case len(failing) > 0:
		diagnosis.Cause = CauseLocalDevice
		names := nameTargets(failing, "in the local network")
		behavior := pick(internet.answers(), "also "+describeStates(failing)+" at this time", "stopped responding at about the same time")
		diagnosis.Location = LocationUnknown
		diagnosis.Summary = unknownPlace
		diagnosis.Explanation = []string{problem, capitalize(names) + " " + behavior + ". " +
			pick(len(failing) == 1, "This device may be", "One of these devices may be") + " a modem or a second router on the way to the internet."}
		diagnosis.Advice = []string{"Check the power supply and the cables of " + names + ". If the problem continues, report it to your internet provider."}
	case len(deciding) == 1:
		target := deciding[0].TargetIdentifier
		diagnosis.Location = LocationUnknown
		diagnosis.Cause = CauseOnlyTarget
		diagnosis.Summary = target + " has a problem, but Deriba could not determine the cause."
		reason := target + " is the only target on the internet with enough measurements"
		if len(internet.known) > 1 {
			reason = target + " is the only target on the internet that responded before the problem"
		}
		diagnosis.Explanation = []string{problem, describeAnsweringNear(router, near),
			reason + ". Therefore, the cause can be the internet provider or the target itself."}
		diagnosis.Advice = []string{"Add a second target on the internet to distinguish the two causes."}
	case tunnels != "":
		diagnosis.Location = LocationVPNOrProvider
		diagnosis.Cause = CauseVPNOrProvider
		diagnosis.Summary = "The problem is in your VPN or in the network of your internet provider (ISP)."
		diagnosis.Explanation = []string{describeAnsweringNear(router, near), problem,
			fmt.Sprintf("The computer sends its internet traffic through %s, which usually %s to a VPN.", tunnels, pick(len(link.TunnelInterfaceNames) > 1, "belong", "belongs"))}
		diagnosis.Advice = []string{"Disconnect the VPN, and check whether the problem continues."}
	default:
		diagnosis.Location = LocationProvider
		diagnosis.Cause = CauseProvider
		diagnosis.Summary = "The problem is in the network of your internet provider (ISP)."
		diagnosis.Explanation = []string{describeAnsweringNear(router, near), problem,
			"Therefore, the problem is between your router and the internet."}
		diagnosis.Advice = []string{"Restart the modem or the router. If the problem continues, report it to your internet provider. " +
			"Run `deriba outages --report` to create a report that you can send to the provider."}
	}
	return diagnosis
}

// causeOfDoubt returns why the near targets do not locate a problem on the internet.
func causeOfDoubt(router group, near group) Cause {
	switch {
	case near.answers():
		return CauseRouterUncertain
	case len(router.known) == 0:
		return CauseRouterNotMeasured
	}
	return CauseRouterSilent
}

// describeDoubt explains why the near targets do not locate a problem on the internet.
func describeDoubt(router group, hasRouterTarget bool, near group, tunnels string) []string {
	switch {
	case near.hasHarmlessLoss():
		best := bestOf(near.known)
		return []string{fmt.Sprintf("%s loses %.0f%% of the pings, but it also lost %.0f%% before the problem. Therefore, this loss does not indicate the location of the problem.",
			pick(len(router.known) > 0, "The router", best.TargetIdentifier), best.LossPercent, best.HarmlessLossPercent)}
	case near.answers():
		return []string{pick(len(router.known) > 0, "The router", "The targets in the local network") +
			" may have lost at least half as many pings as the targets on the internet at this time. " +
			"Therefore, the problem can be in your local network or between the router and the internet."}
	}
	reason := "The router is not a target of Deriba."
	if hasRouterTarget {
		reason = pick(len(router.known) > 0, "The router is not responding, but some routers ignore pings.", "The router was not measured often enough.")
	}
	sentences := []string{reason + " The cause can be the local network or the internet provider."}
	if tunnels != "" {
		sentences = append(sentences, fmt.Sprintf("The cause can also be a VPN, because the computer sends its internet traffic through %s.", tunnels))
	}
	return sentences
}

// describeAnsweringNear explains why the near targets are not the cause: they respond normally or lose far
// fewer pings than the targets on the internet.
func describeAnsweringNear(router group, near group) string {
	switch {
	case len(near.ok) == 0:
		best := bestOf(near.bad)
		subject := capitalize(best.TargetIdentifier)
		if len(router.known) > 0 {
			subject = "The router"
		}
		return fmt.Sprintf("%s %s, but the targets on the internet lose far more pings.", subject, describeReading(best))
	case len(router.ok) > 0:
		return "Your local network is working, because the router responds normally."
	}
	return "Your local network is working, because its targets respond normally."
}

func observations(readings []Reading, location Location, link Link) []string {
	var sentences []string
	if link.IsWiFi && location != LocationWiFi && isWeakWiFi(link) {
		sentences = append(sentences, weakWiFiObservation(link))
	}
	bitsPerSecond, isSending, isBusy := link.busyTraffic()
	if isBusy && canBeSlowedByTraffic(location) {
		activity := pick(isSending, "sent", "received")
		sentences = append(sentences, fmt.Sprintf("The computer %s %s on average at the same time, which can slow the connection.", activity, textfmt.BitRate(bitsPerSecond)))
	}
	var blocked, notMeasured []Reading
	for _, reading := range readings {
		switch {
		case reading.Layer == LayerThisComputer || reading.isMeasured():
			continue
		case reading.isBlocked():
			blocked = append(blocked, reading)
		default:
			notMeasured = append(notMeasured, reading)
		}
	}
	if len(blocked) > 0 {
		sentences = append(sentences, fmt.Sprintf("This computer blocked the pings to %s.", nameTargets(blocked, "")))
	}
	if len(notMeasured) > 0 && location != LocationNotMeasured {
		sentences = append(sentences, fmt.Sprintf("%s %s not measured often enough.",
			capitalize(nameTargets(notMeasured, "")), pick(len(notMeasured) == 1, "was", "were")))
	}
	return sentences
}

// canBeSlowedByTraffic returns true if the diagnosis is a problem that does not already mention the traffic.
func canBeSlowedByTraffic(location Location) bool {
	switch location {
	case LocationLoad, LocationOK, LocationNotMeasured, LocationNotConnected:
		return false
	}
	return true
}
