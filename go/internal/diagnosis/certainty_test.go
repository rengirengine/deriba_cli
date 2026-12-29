package diagnosis

import (
	"testing"

	"deriba/internal/sampler"
)

// unresolved returns a target whose host name could not be resolved.
func unresolved(identifier string) Reading {
	target := down(identifier, LayerInternet)
	target.Reason = sampler.ReasonNoAddress
	return target
}

func blocked(identifier string) Reading {
	target := unmeasured(identifier)
	target.Reason = sampler.ReasonBlocked
	return target
}

func TestAConnectionWorksOnlyIfATargetOnTheInternetAnswers(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	okPrinter := reading("Local.Printer", LayerLocalNetwork, 5, 0, 5)
	const notMeasuredYet = "The router responds, but Deriba has not measured the targets on the internet long enough to assess your connection."

	requireDiagnoses(t, []diagnosisCase{
		{"the first minute after a sleep", []Reading{okRouter, unmeasured("Internet.A"), unmeasured("Internet.B")}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			notMeasuredYet, []string{"Deriba has to measure the targets on the internet for about a minute after the computer wakes or the recorder starts, and for a few seconds after the connection returns."}},
		{"a target lost one of a few pings", []Reading{okRouter, withPings(4, reading("Internet.A", LayerInternet, 12, 25, 12))}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			notMeasuredYet, nil},
		{"a device in place of the router", []Reading{okPrinter, unmeasured("Internet.A")}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			"The local network responds, but Deriba has not measured the targets on the internet long enough to assess your connection.", nil},
		{"a silent device next to the router", []Reading{okRouter, down("Local.Printer", LayerLocalNetwork), unmeasured("Internet.A")}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			notMeasuredYet, []string{"Local.Printer is not responding."}},
		{"a firewall blocks the pings to the internet", []Reading{okRouter, blocked("Internet.A")}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			"The router responds, but this computer blocks the pings to the internet.", []string{
				"The firewall or another program on the computer can prevent Deriba from sending pings.",
				"This computer blocked the pings to Internet.A.",
			}},
		{"one target answers", []Reading{okRouter, unmeasured("Internet.A"), reading("Internet.B", LayerInternet, 20, 0, 20)}, wifiLink(-52), LocationOK, SeverityOK,
			"Your internet connection is working.", []string{"Internet.A was not measured often enough."}},
		{"only this computer is measured", []Reading{reading("Local.Self", LayerThisComputer, 0.1, 0, 0.1)}, wifiLink(-52), LocationNotMeasured, SeverityUnknown,
			"Your internet connection was not measured in this time window.", []string{"The recorder measured only targets on this computer, whose results do not describe your internet connection."}},
	})
}

func TestAHealthyTargetDoesNotShowWhyAnotherOneHasAProblem(t *testing.T) {
	routerWithLoss := func(lossPercent float64) Reading { return reading("Local.Router", LayerRouter, 85, lossPercent, 3) }
	okOverIPv4 := overIPVersion(4, reading("Internet.A", LayerInternet, 12, 0, 12))
	okB := reading("Internet.B", LayerInternet, 20, 0, 20)
	okC := reading("Internet.C", LayerInternet, 15, 0, 15)

	requireDiagnoses(t, []diagnosisCase{
		{"a dead web page behind a slow router with losses", []Reading{routerWithLoss(20), okOverIPv4, okB, okC, down("Web.Page", LayerInternet)}, wifiLink(-52),
			LocationDestination, SeverityDegraded, "Your internet connection is working, but Web.Page has a problem.", nil},
		{"a dead IPv6 connection behind a router with losses", []Reading{routerWithLoss(10), okOverIPv4, overIPVersion(6, down("Internet.A6", LayerInternet))}, wifiLink(-52),
			LocationIPv6, SeverityDegraded, "The problem is in your IPv6 connection.", nil},
		// The computer retransmits lost TCP packets, so a web target can respond normally despite packet loss.
		{"a target that loses as many pings as the router", []Reading{routerWithLoss(10), reading("Internet.A", LayerInternet, 12, 10, 12), okB, okC}, wifiLink(-52),
			LocationWiFi, SeverityDegraded, "The problem is in your Wi-Fi connection.", nil},
	})
}

// In a network that blocks pings, only a web page can show that the connection works. The page loads once a
// minute, and one failed load is not an outage.
func TestAWebPageThatLostOneLoadInANetworkThatBlocksPings(t *testing.T) {
	pageWithLoss := func(lossPercent float64) Reading {
		return withPings(5, reading("Web.Page", LayerInternet, 200, lossPercent, 200))
	}
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)

	requireDiagnoses(t, []diagnosisCase{
		{"one of five loads was lost", []Reading{okRouter, downA, downB, pageWithLoss(20)}, wifiLink(-52), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Internet.A and Internet.B have a problem.", nil},
		{"the page is lost as well", []Reading{okRouter, downA, downB, down("Web.Page", LayerInternet)}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
	})
}

// One lost ping of three does not indicate a problem of the router. It does not prove that the router works
// either.
func TestARouterThatLostOnePingOfAShortOutage(t *testing.T) {
	routerWithLoss := func(lossPercent float64) Reading {
		return withPings(3, reading("Local.Router", LayerRouter, 3, lossPercent, 3))
	}
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)

	requireDiagnoses(t, []diagnosisCase{
		{"the router answered two of three pings", []Reading{routerWithLoss(33.3), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{"The router loses 33% of the pings, but the targets on the internet lose far more pings."}},
		{"the router lost most of the time", []Reading{routerWithLoss(63), downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			"Your internet connection is slow or interrupted, but Deriba could not determine the cause.", []string{
				"The router was not measured often enough",
			}},
	})
}

// possiblyLosing returns a copy of target with the PossibleLossPercent.
func possiblyLosing(lossPercent float64, target Reading) Reading {
	target.PossibleLossPercent = lossPercent
	return target
}

func TestARouterThatPossiblyLostHalfAsManyPings(t *testing.T) {
	routerWithLoss := func(lossPercent float64) Reading { return reading("Local.Router", LayerRouter, 3, lossPercent, 3) }
	internetWithLoss := func(lossPercent float64) []Reading {
		return []Reading{reading("Internet.A", LayerInternet, 12, lossPercent, 12), reading("Internet.B", LayerInternet, 20, lossPercent+5, 20)}
	}
	worstMinutes := internetWithLoss(30)
	for index := range worstMinutes {
		worstMinutes[index] = possiblyLosing(10, worstMinutes[index])
	}
	slowTargets := []Reading{reading("Internet.A", LayerInternet, 150, 0, 12), reading("Internet.B", LayerInternet, 160, 0, 20)}
	const unknownSummary = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."
	inDoubt := []string{"The router may have lost at least half as many pings as the targets on the internet at this time."}

	requireDiagnoses(t, []diagnosisCase{
		{"the router lost its pings in the other minutes", append(worstMinutes, possiblyLosing(6, routerWithLoss(0))), wifiLink(-52),
			LocationUnknown, SeverityDegraded, unknownSummary, inDoubt},
		{"the router lost fewer pings in the other minutes", append(worstMinutes, possiblyLosing(4, routerWithLoss(0))), wifiLink(-52),
			LocationProvider, SeverityDegraded, "The problem is in the network of your internet provider (ISP).", nil},
		{"a router whose loss is not a problem yet", append(internetWithLoss(7), routerWithLoss(4)), wifiLink(-52),
			LocationUnknown, SeverityDegraded, unknownSummary, inDoubt},
		{"slow targets behind a router that lost a few pings", append(slowTargets, routerWithLoss(1)), wifiLink(-52),
			LocationProvider, SeverityDegraded, "The problem is in the network of your internet provider (ISP).", nil},
	})
}

// Many routers respond to their own pings with a low priority, so they lose pings without a problem.
func TestARouterThatAlwaysLosesPings(t *testing.T) {
	routerWithLoss := func(harmlessLossPercent float64, lossPercent float64) Reading {
		router := reading("Local.Router", LayerRouter, 3, lossPercent, 3)
		router.HarmlessLossPercent = harmlessLossPercent
		return router
	}
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)
	const unknownSummary = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."

	requireDiagnoses(t, []diagnosisCase{
		{"the same loss as before", []Reading{routerWithLoss(90, 90), downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			unknownSummary, []string{
				"The router loses 90% of the pings, but it also lost 90% before the problem. Therefore, this loss does not indicate the location of the problem.",
			}},
		{"the router lost 48% of its usual answers", []Reading{routerWithLoss(50, 74), downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			unknownSummary, nil},
		{"the router lost 52% of its usual answers", []Reading{routerWithLoss(50, 76), downA, downB}, wifiLink(-52), LocationWiFi, SeverityDown,
			"The problem is in your Wi-Fi connection.", nil},
		{"the router lost far fewer pings", []Reading{routerWithLoss(30, 30), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
	})
}

func TestADeviceThatStoppedWithTheInternet(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)
	box := down("Local.Box", LayerLocalNetwork)
	stoppedBox := box
	stoppedBox.StoppedWithInternet = true
	interruptedBox := reading("Local.Box", LayerLocalNetwork, 5, 40, 5)
	interruptedBox.StoppedWithInternet = true

	requireDiagnoses(t, []diagnosisCase{
		{"at the same time", []Reading{okRouter, stoppedBox, downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			"Your internet connection is slow or interrupted, but Deriba could not determine the cause.", []string{
				"Local.Box stopped responding at about the same time. This device may be a modem or a second router on the way to the internet.",
			}},
		{"at another time", []Reading{okRouter, box, downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
		{"at the same time for a moment", []Reading{okRouter, interruptedBox, downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
	})
}

// The server of such a target may no longer exist.
func TestATargetThatWasSilentBeforeDoesNotShowAProblemOfTheProvider(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	dead := silent("Internet.Dead", LayerInternet)
	downA := down("Internet.A", LayerInternet)

	requireDiagnoses(t, []diagnosisCase{
		{"one other target", []Reading{okRouter, dead, downA}, wifiLink(-52), LocationUnknown, SeverityDown,
			"Internet.A has a problem, but Deriba could not determine the cause.", []string{
				"Internet.Dead and Internet.A are not responding.",
				"Internet.A is the only target on the internet that responded before the problem. Therefore, the cause can be the internet provider or the target itself.",
			}},
		{"two other targets", []Reading{okRouter, dead, downA, down("Internet.B", LayerInternet)}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
		{"an installation during an outage", []Reading{okRouter, dead, silent("Internet.A", LayerInternet)}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
		{"one target that has never answered", []Reading{okRouter, dead}, wifiLink(-52), LocationUnknown, SeverityDown,
			"Internet.Dead has a problem, but Deriba could not determine the cause.", []string{"Internet.Dead is the only target on the internet with enough measurements"}},
		{"a target that answers", []Reading{okRouter, dead, reading("Internet.A", LayerInternet, 12, 0, 12)}, wifiLink(-52), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Internet.Dead has a problem.", nil},
	})
}

func TestARouterWithSeveralTargetsIsDescribedByItsBestAnswer(t *testing.T) {
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	lossyRouter := reading("Local.Router", LayerRouter, 3, 30, 3)
	silentOverIPv6 := down("Local.Router6", LayerRouter)

	requireDiagnoses(t, []diagnosisCase{
		{"the router is the problem", []Reading{silentOverIPv6, lossyRouter, down("Internet.A", LayerInternet), reading("Internet.B", LayerInternet, 20, 40, 20)}, wifiLink(-52),
			LocationWiFi, SeverityDegraded, "The problem is in your Wi-Fi connection.", []string{"The router loses 30% of the pings."}},
		{"the targets behind the router answer", []Reading{silentOverIPv6, lossyRouter, okA}, wifiLink(-52), LocationOK, SeverityOK,
			"Your internet connection is working.", []string{"The router loses 30% of the pings, but it forwards the pings to the targets on the internet normally."}},
		{"the provider is the problem", []Reading{silentOverIPv6, lossyRouter, down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, wifiLink(-52),
			LocationProvider, SeverityDown, "The problem is in the network of your internet provider (ISP).", []string{"The router loses 30% of the pings, but the targets on the internet lose far more pings."}},
	})
}

func TestNamesThatCannotBeResolved(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	lossyPage := reading("Web.Page", LayerInternet, 120, 30, 120)
	lossyPage.Reason = sampler.ReasonNoAddress

	requireDiagnoses(t, []diagnosisCase{
		{"one web page", []Reading{okRouter, okA, unresolved("Web.Page")}, wifiLink(-52), LocationNameResolution, SeverityDegraded,
			"Your DNS server does not return an IP address for the host name of Web.Page.", []string{
				"The DNS server translates host names into IP addresses, which the computer requires to reach websites.",
				"The other targets on the internet respond normally.",
				"Restart the router, or select another DNS server in the network settings of this computer.",
			}},
		{"names alone are measured", []Reading{okRouter, unresolved("Web.Page"), unresolved("Web.Shop")}, wifiLink(-52), LocationNameResolution, SeverityDegraded,
			"Your DNS server does not return an IP address for the host names of Web.Page and Web.Shop.", nil},
		{"the DNS server answers some of the questions", []Reading{okRouter, okA, lossyPage}, wifiLink(-52), LocationNameResolution, SeverityDegraded,
			"Your DNS server does not always return an IP address for the host name of Web.Page.", nil},
		// The provider is down, so its DNS server cannot be reached.
		{"a target without a name is not responding either", []Reading{okRouter, down("Internet.A", LayerInternet), unresolved("Web.Page")}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
		{"the router is not responding either", []Reading{down("Local.Router", LayerRouter), unresolved("Web.Page")}, wifiLink(-52), LocationWiFi, SeverityDown,
			"The problem is in your Wi-Fi connection.", nil},
	})
}

func TestAnotherDeviceShowsThatTheRouterIsTheProblem(t *testing.T) {
	okPrinter := reading("Local.Printer", LayerLocalNetwork, 5, 0, 5)
	downRouter := down("Local.Router", LayerRouter)
	downA := down("Internet.A", LayerInternet)

	requireDiagnoses(t, []diagnosisCase{
		{"the printer answers", []Reading{downRouter, okPrinter, downA}, wifiLink(-52), LocationLocalNetwork, SeverityDown,
			"The problem is at your router.", []string{
				"The router is not responding. The computer can reach other devices in the local network, because Local.Printer responds normally.",
				"Restart the router.",
			}},
		{"the printer is not responding", []Reading{downRouter, down("Local.Printer", LayerLocalNetwork), downA}, wifiLink(-52), LocationWiFi, SeverityDown,
			"The problem is in your Wi-Fi connection.", nil},
	})
}
