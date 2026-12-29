package diagnosis

import (
	"math"
	"strings"
	"testing"

	"deriba/internal/sampler"
)

// reading returns a target with 300 pings in the window.
func reading(identifier string, layer Layer, medianMilliseconds float64, lossPercent float64, usualMilliseconds float64) Reading {
	return Reading{
		TargetIdentifier:        identifier,
		Layer:                   layer,
		Pings:                   300,
		LostPings:               300 * lossPercent / 100,
		LossPercent:             lossPercent,
		PossibleLossPercent:     lossPercent,
		MedianMilliseconds:      medianMilliseconds,
		UsualMedianMilliseconds: usualMilliseconds,
	}
}

func down(identifier string, layer Layer) Reading {
	return reading(identifier, layer, math.NaN(), 100, 10)
}

// silent returns a target that has never responded, such as a router that ignores pings.
func silent(identifier string, layer Layer) Reading {
	target := down(identifier, layer)
	target.WasSilentBefore = true
	target.UsualMedianMilliseconds = math.NaN()
	return target
}

// withPings returns a copy of target with another number of pings.
func withPings(pings float64, target Reading) Reading {
	target.Pings = pings
	target.LostPings = pings * target.LossPercent / 100
	return target
}

func unmeasured(identifier string) Reading {
	return Reading{
		TargetIdentifier:        identifier,
		Layer:                   LayerInternet,
		MedianMilliseconds:      math.NaN(),
		LossPercent:             math.NaN(),
		UsualMedianMilliseconds: math.NaN(),
	}
}

func overIPVersion(ipVersion int, target Reading) Reading {
	target.IPVersion = ipVersion
	return target
}

func TestStateOfAReading(t *testing.T) {
	cases := []struct {
		name    string
		reading Reading
		want    State
	}{
		{"as usual", reading("A", LayerInternet, 12, 0, 10), StateOK},
		{"slow", reading("A", LayerInternet, 85, 0, 10), StateSlow},
		// 25 ms is 2.5 times the usual 10 ms, but only 15 ms higher.
		{"a small difference", reading("A", LayerInternet, 25, 0, 10), StateOK},
		// 59 ms is 29 ms higher than the usual 30 ms, but less than twice as high.
		{"below the factor", reading("A", LayerInternet, 59, 0, 30), StateOK},
		{"lossy", reading("A", LayerInternet, 12, 20, 10), StateLossy},
		{"lossy and slow", reading("A", LayerInternet, 85, 20, 10), StateLossy},
		{"nearly all lost", reading("A", LayerInternet, 12, 96, 10), StateDown},
		{"down", down("A", LayerInternet), StateDown},
		{"not measured", unmeasured("A"), StateUnknown},
	}
	for _, testCase := range cases {
		if got := testCase.reading.State(); got != testCase.want {
			t.Errorf("%s: State = %q, want %q", testCase.name, got, testCase.want)
		}
	}
	// One lost ping of 15 exceeds 5%, but a single ping shows neither a problem nor a working target.
	oneLostPing := withPings(15, reading("A", LayerInternet, 12, 6.7, 10))
	if got := oneLostPing.State(); got != StateUnknown {
		t.Errorf("one lost ping: State = %q, want unknown", got)
	}
	if got := withPings(1, down("A", LayerInternet)).State(); got != StateUnknown {
		t.Errorf("one lost ping of one: State = %q, want unknown", got)
	}
	oneLostPing.MedianMilliseconds = 85
	if got := oneLostPing.State(); got != StateSlow {
		t.Errorf("one lost ping and slow answers: State = %q, want slow", got)
	}
	// A target without a usual median is never slow.
	newTarget := reading("A", LayerInternet, 85, 0, math.NaN())
	if got := newTarget.State(); got != StateOK {
		t.Errorf("a target with a short history: State = %q, want ok", got)
	}
}

func TestUsualMedian(t *testing.T) {
	nan := math.NaN()
	if got := UsualMedian([]float64{10, 14, nan, 11, 13, 90, 12}); got != 12.5 {
		t.Errorf("UsualMedian of six hours = %v, want 12.5", got)
	}
	if got := UsualMedian([]float64{10, 14, nan, 11, nan, 90, 12}); !math.IsNaN(got) {
		t.Errorf("UsualMedian of five hours = %v, want NaN", got)
	}
}

func wifiLink(signalDBm float64) Link {
	link := UnknownLink()
	link.InterfaceName = "en0"
	link.IsWiFi = true
	link.SignalDBm = signalDBm
	link.NoiseDBm = -94
	return link
}

func wiredLink() Link {
	link := UnknownLink()
	link.InterfaceName = "en5"
	return link
}

// diagnosisCase contains the readings of a window and the expected diagnosis. wantTexts must occur in the
// explanation, the advice or the observations.
type diagnosisCase struct {
	name         string
	readings     []Reading
	link         Link
	wantLocation Location
	wantSeverity Severity
	wantSummary  string
	wantTexts    []string
}

func requireDiagnoses(t *testing.T, cases []diagnosisCase) {
	t.Helper()
	for _, testCase := range cases {
		diagnosis := Diagnose(testCase.readings, testCase.link)
		if diagnosis.Location != testCase.wantLocation || diagnosis.Severity != testCase.wantSeverity || diagnosis.Summary != testCase.wantSummary {
			t.Errorf("%s: location %q, severity %q, summary %q", testCase.name, diagnosis.Location, diagnosis.Severity, diagnosis.Summary)
		}
		text := strings.Join(diagnosis.Explanation, " ") + " " + strings.Join(diagnosis.Advice, " ") + " " + strings.Join(diagnosis.Observations, " ")
		for _, want := range testCase.wantTexts {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the texts lack %q:\n%s", testCase.name, want, text)
			}
		}
	}
}

func TestDiagnoseNamesThePlaceOfTheProblem(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	slowRouter := reading("Local.Router", LayerRouter, 85.2, 0, 4.1)
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	okB := reading("Internet.B", LayerInternet, 20, 0, 20)
	slowA := reading("Internet.A", LayerInternet, 150, 0, 12)
	tunnel := wiredLink()
	tunnel.TunnelInterfaceNames = []string{"utun4"}
	uploading := wiredLink()
	uploading.SentBitsPerSecond = 8_200_000
	uploading.ReceivedBitsPerSecond = 300_000
	uploading.HighestSentBitsPerSecond = 9_000_000
	streaming := wiredLink()
	streaming.ReceivedBitsPerSecond = 5_000_000
	streaming.SentBitsPerSecond = 100_000
	streaming.HighestReceivedBitsPerSecond = 300_000_000

	requireDiagnoses(t, []diagnosisCase{
		{"everything answers", []Reading{okRouter, okA, okB}, wifiLink(-52), LocationOK, SeverityOK,
			"Your internet connection is working.", []string{"The router and 2 targets on the internet respond normally."}},
		{"only the router is measured", []Reading{okRouter}, UnknownLink(), LocationOK, SeverityOK,
			"The connection to your local network is working, but Deriba does not measure any targets on the internet.", []string{"The router responds normally."}},
		{"nothing is measured", []Reading{unmeasured("Internet.A")}, UnknownLink(), LocationNotMeasured, SeverityUnknown,
			"Your internet connection was not measured in this time window.", nil},
		{"a slow router over weak Wi-Fi", []Reading{slowRouter, slowA, down("Internet.B", LayerInternet)}, wifiLink(-78), LocationWiFi, SeverityDegraded,
			"The problem is in your Wi-Fi connection.", []string{
				"The router responds slowly (85.2 ms instead of the usual 4.10 ms).",
				"The computer is connected to the router over Wi-Fi (en0). The signal is weak (-78 dBm).",
				"The targets on the internet have the same problem, because their pings also pass through the router.",
				"Move the computer closer to the router or Wi-Fi access point",
			}},
		{"a lossy router over strong Wi-Fi", []Reading{reading("Local.Router", LayerRouter, 4, 33, 4), slowA}, wifiLink(-52), LocationWiFi, SeverityDegraded,
			"The problem is in your Wi-Fi connection.", []string{
				"The router loses 33% of the pings.",
				"The signal is strong (-52 dBm). Therefore, interference or a busy channel is a more likely cause than the distance to the access point.",
				"select another Wi-Fi channel",
			}},
		{"a dead router on a cable", []Reading{down("Local.Router", LayerRouter), down("Internet.A", LayerInternet)}, wiredLink(), LocationLocalNetwork, SeverityDown,
			"The problem is in your local network.", []string{"The router is not responding.", "through en5 instead of Wi-Fi", "Check the cable"}},
		{"a dead router on an unknown link", []Reading{down("Local.Router", LayerRouter)}, UnknownLink(), LocationLocalNetwork, SeverityDown,
			"The problem is in your local network.", []string{"Deriba could not determine whether the computer uses Wi-Fi or a cable. The cause can be this connection or the router."}},
		{"the internet is down behind a working router", []Reading{okRouter, down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{
				"Your local network is working, because the router responds normally.",
				"Internet.A and Internet.B are not responding.",
				"Therefore, the problem is between your router and the internet.",
				"Run `deriba outages --report` to create a report that you can send to the provider.",
			}},
		{"the internet is slow behind a working router", []Reading{okRouter, slowA, reading("Internet.B", LayerInternet, 20, 12, 20)}, wiredLink(), LocationProvider, SeverityDegraded,
			"The problem is in the network of your internet provider (ISP).", []string{"Internet.A and Internet.B respond slowly or lose pings."}},
		{"the internet is down through a tunnel", []Reading{okRouter, down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, tunnel, LocationVPNOrProvider, SeverityDown,
			"The problem is in your VPN or in the network of your internet provider (ISP).", []string{"The computer sends its internet traffic through utun4, which usually belongs to a VPN", "Disconnect the VPN"}},
		{"one of two targets is down", []Reading{okRouter, down("Internet.A", LayerInternet), okB}, wiredLink(), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Internet.A has a problem.", []string{"Internet.A is not responding.", "The other targets on the internet respond normally."}},
		{"the only target on the internet is down", []Reading{okRouter, down("Internet.A", LayerInternet)}, wiredLink(), LocationUnknown, SeverityDown,
			"Internet.A has a problem, but Deriba could not determine the cause.", []string{
				"Internet.A is the only target on the internet with enough measurements. Therefore, the cause can be the internet provider or the target itself.",
				"Add a second target on the internet",
			}},
		{"the router is not measured", []Reading{down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, tunnel, LocationUnknown, SeverityDown,
			"Your internet connection is slow or interrupted, but Deriba could not determine the cause.", []string{
				"The router is not a target of Deriba. The cause can be the local network or the internet provider.",
				"The cause can also be a VPN, because the computer sends its internet traffic through utun4.",
				"Add your router as a target with the host _gateway, so that Deriba can check it.",
			}},
		{"an upload fills the connection", []Reading{okRouter, slowA, reading("Internet.B", LayerInternet, 140, 0, 20)}, uploading, LocationLoad, SeverityDegraded,
			"Your internet connection is slow while this computer sends 8.20 Mbit/s.", []string{
				"Your local network is working, because the router responds normally.",
				"Internet.A and Internet.B respond slowly.",
				"Uploads and backups delay all other packets if they use the full capacity of the connection.",
				"Pause the transfer",
			}},
		// 5 Mbit/s is far below the highest rate of this connection.
		{"ordinary traffic on a fast connection", []Reading{okRouter, slowA, reading("Internet.B", LayerInternet, 140, 0, 20)}, streaming, LocationProvider, SeverityDegraded,
			"The problem is in the network of your internet provider (ISP).", nil},
	})
}

// A VPN adds a similar delay to all targets. This delay does not double the round-trip time of a distant
// target.
func TestDiagnoseASlowTunnel(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	blockedRouter := unmeasured("Local.Router")
	blockedRouter.Layer = LayerRouter
	blockedRouter.Reason = sampler.ReasonBlocked
	near := reading("Internet.Near", LayerInternet, 130, 0, 26)
	far := reading("Internet.Far", LayerInternet, 129, 0, 68)
	withTunnel := func(target Reading) Reading {
		target.SlowedWithTunnel = true
		return target
	}
	tunnel := wiredLink()
	tunnel.HasTunnel = true
	tunnel.TunnelInterfaceNames = []string{"utun4"}
	tunnel.TunnelConnectedAt = "07:27:09"
	uploading := tunnel
	uploading.SentBitsPerSecond = 8_200_000
	uploading.ReceivedBitsPerSecond = 300_000
	const slowVPN = "Your VPN is probably slowing your internet connection."
	const increased = "The round-trip times increased at about the time when the VPN connected (07:27:09)."

	requireDiagnoses(t, []diagnosisCase{
		{"the targets became slower with the VPN", []Reading{okRouter, withTunnel(near), withTunnel(far)}, tunnel, LocationVPNOrProvider, SeverityDegraded,
			slowVPN, []string{"Your local network is working", "Internet.Near responds slowly (130.0 ms instead of the usual 26.0 ms).", increased, "Disconnect the VPN"}},
		{"the VPN also blocks the router", []Reading{blockedRouter, withTunnel(near), withTunnel(far)}, tunnel, LocationVPNOrProvider, SeverityDegraded,
			slowVPN, []string{increased, "This computer blocked the pings to Local.Router."}},
		{"the usual time of a target is unknown", []Reading{okRouter, withTunnel(near), reading("Internet.New", LayerInternet, 90, 0, math.NaN())}, tunnel,
			LocationVPNOrProvider, SeverityDegraded, slowVPN, nil},
		{"the targets became slower at another time", []Reading{okRouter, near, far}, tunnel, LocationVPNOrProvider, SeverityDegraded,
			"The problem is in your VPN or in the network of your internet provider (ISP).", []string{"Disconnect the VPN"}},
		{"the place is unknown behind a blocked router", []Reading{blockedRouter, near, far}, tunnel, LocationUnknown, SeverityDegraded,
			"Your internet connection is slow or interrupted, but Deriba cannot determine the cause while the VPN is connected.", []string{
				"Many VPNs block the pings to the router. Therefore, Deriba cannot check your router while the VPN is connected (utun4).",
				"Disconnect the VPN, and check whether the problem continues. If it does not, select another server in the VPN app.",
				"This computer blocked the pings to Local.Router.",
			}},
		{"one target answers as usual through the VPN", []Reading{okRouter, withTunnel(near), reading("Internet.Far", LayerInternet, 70, 0, 68)}, tunnel,
			LocationDestination, SeverityDegraded, "Your internet connection is working, but Internet.Near has a problem.", nil},
		{"a target loses pings through the VPN", []Reading{okRouter, withTunnel(near), reading("Internet.Far", LayerInternet, 129, 20, 68)}, tunnel,
			LocationVPNOrProvider, SeverityDegraded, "The problem is in your VPN or in the network of your internet provider (ISP).", nil},
		{"an upload fills the connection through the VPN", []Reading{okRouter, withTunnel(near), withTunnel(far)}, uploading, LocationLoad, SeverityDegraded,
			"Your internet connection is slow while this computer sends 8.20 Mbit/s.", nil},
		{"the same times without a VPN", []Reading{okRouter, near, far}, wiredLink(), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Internet.Near has a problem.", nil},
	})
}

func TestDiagnoseComparesTheRouterWithTheTargetsBehindIt(t *testing.T) {
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	okB := reading("Internet.B", LayerInternet, 20, 0, 20)
	okC := reading("Internet.C", LayerInternet, 15, 0, 15)
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)
	routerWithLoss := func(lossPercent float64) Reading { return reading("Local.Router", LayerRouter, 3, lossPercent, 3) }
	slowRouter := reading("Local.Router", LayerRouter, 85, 0, 3)
	silentRouter := silent("Local.Router", LayerRouter)
	uploading := wiredLink()
	uploading.SentBitsPerSecond = 8_200_000
	uploading.ReceivedBitsPerSecond = 300_000
	const unknownPlace = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."

	requireDiagnoses(t, []diagnosisCase{
		// The router did not respond for five minutes of a one-hour outage, because the user restarted it.
		{"the provider fails while the router restarts", []Reading{routerWithLoss(8.3), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{
				"The router loses 8% of the pings, but the targets on the internet lose far more pings.",
				"Internet.A and Internet.B are not responding.",
				"Therefore, the problem is between your router and the internet.",
			}},
		{"the provider fails while the router responds slowly", []Reading{slowRouter, downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{
				"The router responds slowly (85.0 ms instead of the usual 3.00 ms), but the targets on the internet lose far more pings.",
			}},
		{"the only target on the internet is down behind a router with losses", []Reading{routerWithLoss(20), downA}, wifiLink(-52), LocationUnknown, SeverityDown,
			"Internet.A has a problem, but Deriba could not determine the cause.", []string{"The router loses 20% of the pings, but"}},
		{"an upload fills the connection behind a router with losses",
			[]Reading{routerWithLoss(8), reading("Internet.A", LayerInternet, 150, 40, 12), reading("Internet.B", LayerInternet, 140, 30, 20)}, uploading, LocationLoad, SeverityDegraded,
			"Your internet connection is slow while this computer sends 8.20 Mbit/s.", []string{"The router loses 8% of the pings, but"}},
		// The loss of the router explains the loss behind it if it is at least half as high.
		{"the router loses half of the pings", []Reading{routerWithLoss(50), downA, downB}, wifiLink(-52), LocationWiFi, SeverityDown,
			"The problem is in your Wi-Fi connection.", []string{"The router loses 50% of the pings."}},
		{"the router loses less than half of the pings", []Reading{routerWithLoss(49), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", nil},
		// The target with the lowest loss decides, because the other one can have an additional problem of its own.
		{"a target loses as many pings as the router", []Reading{routerWithLoss(20), reading("Internet.A", LayerInternet, 12, 30, 12), downB}, wifiLink(-52), LocationWiFi, SeverityDegraded,
			"The problem is in your Wi-Fi connection.", nil},
		// A single lost ping is not packet loss, so the slow router explains the slow targets.
		{"a slow router and slow targets that lost one ping", []Reading{slowRouter, reading("Internet.A", LayerInternet, 150, 1.7, 12), reading("Internet.B", LayerInternet, 140, 1.7, 20)}, wifiLink(-52), LocationWiFi, SeverityDegraded,
			"The problem is in your Wi-Fi connection.", nil},
		// A router that ignores pings does not indicate a problem.
		{"a slow web page behind a silent router", []Reading{silentRouter, okA, okB, okC, reading("Web.Page", LayerInternet, 900, 0, 120)}, wifiLink(-52), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Web.Page has a problem.", []string{"The other targets on the internet respond normally."}},
		{"a dead web page behind a router that stopped responding", []Reading{down("Local.Router", LayerRouter), okA, okB, okC, down("Web.Page", LayerInternet)}, wifiLink(-52), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Web.Page has a problem.", nil},
		{"the provider fails behind a silent router", []Reading{silentRouter, downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			unknownPlace, []string{
				"Internet.A and Internet.B are not responding.",
				"The router is not responding, but some routers ignore pings. The cause can be the local network or the internet provider.",
				"Restart the router. If the problem continues, report it to your internet provider.",
			}},
		// Internet.B responded before the failure.
		{"the Wi-Fi fails and one target answered before", []Reading{down("Local.Router", LayerRouter), downA, reading("Internet.B", LayerInternet, 20, 89, 20)}, wifiLink(-52), LocationWiFi, SeverityDown,
			"The problem is in your Wi-Fi connection.", []string{"The router is not responding."}},
		// The network blocks pings, but web pages load.
		{"one web page answers behind a router that stopped responding", []Reading{down("Local.Router", LayerRouter), downA, downB, reading("Web.Page", LayerInternet, 120, 0, 120)}, wifiLink(-52), LocationDestination, SeverityDegraded,
			"Your internet connection is working, but Internet.A and Internet.B have a problem.", nil},
		{"packet loss behind a router that stopped responding", []Reading{down("Local.Router", LayerRouter), reading("Internet.A", LayerInternet, 12, 40, 12), downB}, wifiLink(-52), LocationUnknown, SeverityDegraded,
			unknownPlace, []string{"The router is not responding, but some routers ignore pings."}},
		// The device with the lowest loss represents the local network.
		{"two devices in place of the router", []Reading{reading("Home.Printer", LayerLocalNetwork, 5, 60, 5), reading("Home.NAS", LayerLocalNetwork, 2, 8, 2), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{"Home.NAS loses 8% of the pings, but the targets on the internet lose far more pings."}},
		{"a silent device in place of the router", []Reading{silent("Home.NAS", LayerLocalNetwork), downA, downB}, wifiLink(-52), LocationUnknown, SeverityDown,
			unknownPlace, []string{
				"The router is not a target of Deriba. The cause can be the local network or the internet provider.",
				"Add your router as a target with the host _gateway, so that Deriba can check it.",
			}},
		{"a silent router alone", []Reading{silentRouter, unmeasured("Internet.A")}, wifiLink(-52), LocationUnknown, SeverityUnknown,
			"Deriba could not determine whether your internet connection is working.", []string{
				"The router is not responding. Some devices ignore pings. Deriba cannot check your connection, because the recorder did not measure a target on the internet.",
				"Add a target on the internet, so that Deriba can locate the problem.",
				"Internet.A was not measured often enough.",
			}},
		// The router ignores pings over IPv6 and responds to most pings over IPv4.
		{"a router that is silent over one IP version", []Reading{routerWithLoss(8), silent("Local.Router6", LayerRouter), downA, downB}, wifiLink(-52), LocationProvider, SeverityDown,
			"The problem is in the network of your internet provider (ISP).", []string{"The router loses 8% of the pings, but the targets on the internet lose far more pings."}},
	})
}

func TestATargetWithFewPingsRefutesSilenceAlone(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	lossyA := reading("Internet.A", LayerInternet, 12, 10, 12)
	lossyB := reading("Internet.B", LayerInternet, 20, 12, 20)
	// The page was loaded once in each of the five minutes.
	okPage := withPings(5, reading("Web.Page", LayerInternet, 120, 0, 120))

	requireDiagnoses(t, []diagnosisCase{
		{"packet loss while a web page loads", []Reading{okRouter, lossyA, lossyB, okPage}, wifiLink(-52), LocationProvider, SeverityDegraded,
			"The problem is in the network of your internet provider (ISP).", []string{"Internet.A and Internet.B lose pings."}},
		{"slow answers while a web page loads", []Reading{okRouter, reading("Internet.A", LayerInternet, 150, 0, 12), okPage}, wifiLink(-52), LocationUnknown, SeverityDegraded,
			"Internet.A has a problem, but Deriba could not determine the cause.", []string{
				"Internet.A is the only target on the internet with enough measurements",
			}},
		{"a web page loads while the others are silent", []Reading{okRouter, down("Internet.A", LayerInternet), down("Internet.B", LayerInternet), okPage}, wifiLink(-52),
			LocationDestination, SeverityDegraded, "Your internet connection is working, but Internet.A and Internet.B have a problem.", nil},
		// A target counts if it sent at least a fifth of the pings.
		{"packet loss at two of three targets", []Reading{okRouter, lossyA, lossyB, withPings(60, reading("Internet.C", LayerInternet, 15, 0, 15))}, wifiLink(-52),
			LocationDestination, SeverityDegraded, "Your internet connection is working, but Internet.A and Internet.B have a problem.", nil},
		// Five responses of the router do not prove that the Wi-Fi works.
		{"packet loss behind a router with few pings", []Reading{withPings(5, okRouter), lossyA, lossyB}, wifiLink(-52), LocationUnknown, SeverityDegraded,
			"Your internet connection is slow or interrupted, but Deriba could not determine the cause.", []string{
				"The router was not measured often enough. The cause can be the local network or the internet provider.",
				"Restart the router. If the problem continues, report it to your internet provider.",
			}},
	})
}

func TestDiagnoseAComputerWithoutANetwork(t *testing.T) {
	readings := []Reading{down("Local.Router", LayerRouter), down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}
	const summary = "This computer is not connected to a network."
	wifi := wifiLink(math.NaN())
	wifi.IsConnected = false
	wired := wiredLink()
	wired.IsConnected = false
	requireDiagnoses(t, []diagnosisCase{
		{"the Wi-Fi is off", readings, wifi, LocationNotConnected, SeverityDown, summary, []string{
			"The computer could not send pings to any of your targets.",
			"Turn on Wi-Fi and connect this computer to your network.",
		}},
		{"the cable is not connected", readings, wired, LocationNotConnected, SeverityDown, summary, []string{"Check the Wi-Fi connection or the network cable of this computer."}},
	})
}

func TestDiagnoseTheIPVersions(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	okOverIPv4 := overIPVersion(4, reading("Internet.A", LayerInternet, 12, 0, 12))
	okOverIPv6 := overIPVersion(6, reading("Internet.A6", LayerInternet, 12, 0, 12))
	downOverIPv4 := overIPVersion(4, down("Internet.A", LayerInternet))
	downOverIPv6 := overIPVersion(6, down("Internet.A6", LayerInternet))
	downOverEither := down("Web.Site", LayerInternet)

	diagnosis := Diagnose([]Reading{okRouter, okOverIPv4, downOverIPv6}, wiredLink())
	if diagnosis.Location != LocationIPv6 || diagnosis.Severity != SeverityDegraded || diagnosis.Summary != "The problem is in your IPv6 connection." {
		t.Errorf("IPv6 down: %+v", diagnosis)
	}
	explanation := strings.Join(diagnosis.Explanation, " ")
	if !strings.Contains(explanation, "Internet.A6 is not responding.") || !strings.Contains(explanation, "The targets measured over IPv4 respond normally.") {
		t.Errorf("IPv6 down: explanation %q", explanation)
	}

	diagnosis = Diagnose([]Reading{okRouter, downOverIPv4, okOverIPv6}, wiredLink())
	if diagnosis.Location != LocationIPv4 || diagnosis.Summary != "The problem is in your IPv4 connection." {
		t.Errorf("IPv4 down: %+v", diagnosis)
	}

	// A target without a fixed IP version also has a problem, so the location is not IPv6.
	diagnosis = Diagnose([]Reading{okRouter, okOverIPv4, downOverIPv6, downOverEither}, wiredLink())
	if diagnosis.Location != LocationDestination {
		t.Errorf("IPv6 and another target down: location %q", diagnosis.Location)
	}
	if !strings.Contains(strings.Join(diagnosis.Explanation, " "), "your internet provider may have lost its connection to a part of the internet") {
		t.Errorf("most targets down: explanation %q", diagnosis.Explanation)
	}

	diagnosis = Diagnose([]Reading{okRouter, downOverIPv4, downOverIPv6}, wiredLink())
	if diagnosis.Location != LocationProvider {
		t.Errorf("both versions down: location %q", diagnosis.Location)
	}
}

func TestDiagnoseTheLocalNetwork(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	okB := reading("Internet.B", LayerInternet, 12, 0, 12)

	// Losses of the router are harmless if the targets behind it respond normally.
	diagnosis := Diagnose([]Reading{reading("Local.Router", LayerRouter, 3, 40, 3), okA, okB}, wifiLink(-52))
	if diagnosis.Location != LocationOK || diagnosis.Severity != SeverityOK || len(diagnosis.Observations) != 1 ||
		!strings.Contains(diagnosis.Observations[0], "The router loses 40% of the pings, but it forwards the pings to the targets on the internet normally.") ||
		diagnosis.Explanation[0] != "2 targets on the internet respond normally." {
		t.Errorf("a router that answers badly: %+v", diagnosis)
	}

	diagnosis = Diagnose([]Reading{okRouter, down("Home.NAS", LayerLocalNetwork), okA}, wiredLink())
	if diagnosis.Location != LocationDestination || diagnosis.Summary != "Your internet connection is working, but Home.NAS has a problem." {
		t.Errorf("a device of the local network: %+v", diagnosis)
	}

	// The local network replaces a router that is not measured.
	diagnosis = Diagnose([]Reading{reading("Home.NAS", LayerLocalNetwork, 2, 0, 2), down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, wiredLink())
	if diagnosis.Location != LocationProvider || !strings.Contains(diagnosis.Explanation[0], "Your local network is working, because its targets respond normally.") {
		t.Errorf("a working device without a router target: %+v", diagnosis)
	}
	diagnosis = Diagnose([]Reading{down("Home.NAS", LayerLocalNetwork), down("Internet.A", LayerInternet)}, wifiLink(-60))
	if diagnosis.Location != LocationWiFi || diagnosis.Explanation[0] != "Home.NAS is not responding." {
		t.Errorf("a dead device without a router target: %+v", diagnosis)
	}

	// Some routers do not respond to pings over IPv6.
	diagnosis = Diagnose([]Reading{okRouter, down("Local.Router6", LayerRouter), okA}, wiredLink())
	if diagnosis.Location != LocationDestination || diagnosis.Summary != "Your internet connection is working, but Local.Router6 has a problem." {
		t.Errorf("one of two router targets: %+v", diagnosis)
	}

	// Targets on the computer itself are ignored.
	diagnosis = Diagnose([]Reading{down("Local.Self", LayerThisComputer), okA}, wiredLink())
	if diagnosis.Location != LocationOK || len(diagnosis.Observations) != 0 {
		t.Errorf("a target of the computer itself: %+v", diagnosis)
	}
}

func TestObservations(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)

	diagnosis := Diagnose([]Reading{okRouter, okA, unmeasured("Internet.New")}, wifiLink(-78))
	if diagnosis.Location != LocationOK || len(diagnosis.Observations) != 2 ||
		diagnosis.Observations[0] != "The Wi-Fi signal of the computer is weak (-78 dBm)." ||
		diagnosis.Observations[1] != "Internet.New was not measured often enough." {
		t.Errorf("observations = %q", diagnosis.Observations)
	}

	diagnosis = Diagnose([]Reading{okRouter, okA, blocked("Internet.B")}, wifiLink(-52))
	if diagnosis.Location != LocationOK || len(diagnosis.Observations) != 1 ||
		diagnosis.Observations[0] != "This computer blocked the pings to Internet.B." {
		t.Errorf("observations about a blocked target = %q", diagnosis.Observations)
	}
	diagnosis = Diagnose([]Reading{blocked("Internet.B")}, wifiLink(-52))
	if diagnosis.Location != LocationNotMeasured || len(diagnosis.Observations) != 1 {
		t.Errorf("a blocked target alone: %+v", diagnosis)
	}

	// A good signal is also classified as weak if the noise level is high.
	noisy := wifiLink(-62)
	noisy.NoiseDBm = -50
	diagnosis = Diagnose([]Reading{okRouter, okA}, noisy)
	if len(diagnosis.Observations) != 1 || diagnosis.Observations[0] != "The Wi-Fi signal of the computer (-62 dBm) is close to the noise (-50 dBm)." {
		t.Errorf("observations in a noisy place = %q", diagnosis.Observations)
	}

	// The traffic of the computer appears as an observation if it does not determine the location.
	busy := wiredLink()
	busy.ReceivedBitsPerSecond = 40_000_000
	busy.SentBitsPerSecond = 1_000_000
	diagnosis = Diagnose([]Reading{okRouter, down("Internet.A", LayerInternet), down("Internet.B", LayerInternet)}, busy)
	if diagnosis.Location != LocationProvider || len(diagnosis.Observations) != 1 ||
		diagnosis.Observations[0] != "The computer received 40.0 Mbit/s on average at the same time, which can slow the connection." {
		t.Errorf("observations with a busy link = %+v", diagnosis)
	}
	diagnosis = Diagnose([]Reading{okRouter, okA}, busy)
	if len(diagnosis.Observations) != 0 {
		t.Errorf("observations of a working connection with a busy link = %q", diagnosis.Observations)
	}

	// Sentences state the number of targets instead of their names if there are more than three.
	var many []Reading
	for _, name := range []string{"A", "B", "C", "D"} {
		many = append(many, down("Internet."+name, LayerInternet))
	}
	diagnosis = Diagnose(append(many, okRouter), wiredLink())
	if diagnosis.Location != LocationProvider || diagnosis.Explanation[1] != "4 targets on the internet are not responding." {
		t.Errorf("many targets: %+v", diagnosis)
	}
}
