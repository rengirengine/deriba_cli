package diagnosis

import (
	"testing"

	"deriba/internal/sampler"
)

// Every cause that Diagnose can return needs a case here, because the repairs depend on the cause.
func TestDiagnoseNamesTheCause(t *testing.T) {
	okRouter := reading("Local.Router", LayerRouter, 3, 0, 3)
	lossyRouter := reading("Local.Router", LayerRouter, 3, 40, 3)
	silentRouter := silent("Local.Router", LayerRouter)
	hiddenRouter := unmeasured("Local.Router")
	hiddenRouter.Layer = LayerRouter
	okPrinter := reading("Local.Printer", LayerLocalNetwork, 3, 0, 3)
	modem := down("Local.Modem", LayerLocalNetwork)
	modem.StoppedWithInternet = true
	okA := reading("Internet.A", LayerInternet, 12, 0, 12)
	okB := reading("Internet.B", LayerInternet, 20, 0, 20)
	downA := down("Internet.A", LayerInternet)
	downB := down("Internet.B", LayerInternet)
	unresolved := func(target Reading) Reading {
		target.Reason = sampler.ReasonNoAddress
		return target
	}
	slowedByVPN := reading("Internet.A", LayerInternet, 130, 0, 26)
	slowedByVPN.SlowedWithTunnel = true
	blockedA := unmeasured("Internet.A")
	blockedA.Reason = sampler.ReasonBlocked
	blockedRouter := blockedA
	blockedRouter.TargetIdentifier, blockedRouter.Layer = "Local.Router", LayerRouter
	notConnected := UnknownLink()
	notConnected.IsConnected = false
	tunnel := wiredLink()
	tunnel.HasTunnel = true
	tunnel.TunnelInterfaceNames = []string{"utun4"}
	tunnel.TunnelConnectedAt = "07:27:09"
	uploading := wiredLink()
	uploading.SentBitsPerSecond = 8_200_000
	uploading.ReceivedBitsPerSecond = 300_000

	cases := []struct {
		name     string
		readings []Reading
		link     Link
		want     Cause
	}{
		{"everything answers", []Reading{okRouter, okA, okB}, wiredLink(), CauseNone},
		{"nothing is measured", []Reading{unmeasured("Internet.A")}, wiredLink(), CauseNotMeasured},
		{"the pings to the internet are blocked", []Reading{okRouter, blockedA}, wiredLink(), CausePingsBlocked},
		{"all pings are blocked", []Reading{blockedRouter, blockedA}, wiredLink(), CausePingsBlocked},
		{"only the router is blocked", []Reading{blockedRouter, unmeasured("Internet.A")}, wiredLink(), CauseNotMeasured},
		{"no targets", nil, wiredLink(), CauseNotMeasured},
		{"no network", []Reading{downA}, notConnected, CauseNoNetwork},
		{"a weak signal", []Reading{lossyRouter, reading("Internet.A", LayerInternet, 12, 45, 12)}, wifiLink(-81), CauseWiFiSignal},
		{"a strong signal", []Reading{down("Local.Router", LayerRouter), downA, downB}, wifiLink(-52), CauseWiFi},
		{"a cable", []Reading{down("Local.Router", LayerRouter), downA, downB}, wiredLink(), CauseCable},
		{"an unknown link", []Reading{down("Local.Router", LayerRouter), downA, downB}, UnknownLink(), CauseFirstHop},
		{"only the router fails", []Reading{down("Local.Router", LayerRouter), okPrinter, downA, downB}, wiredLink(), CauseRouter},
		{"no addresses", []Reading{okRouter, unresolved(downA), unresolved(downB)}, wiredLink(), CauseNameServer},
		{"one IP version", []Reading{okRouter, overIPVersion(4, okA), overIPVersion(6, downB)}, wiredLink(), CauseIPv6},
		{"one target", []Reading{okRouter, okA, downB}, wiredLink(), CauseTarget},
		{"an upload", []Reading{okRouter, reading("Internet.A", LayerInternet, 150, 0, 12), reading("Internet.B", LayerInternet, 150, 0, 20)}, uploading, CauseTraffic},
		{"a slow VPN", []Reading{okRouter, slowedByVPN}, tunnel, CauseSlowVPN},
		{"a VPN in front of the provider", []Reading{okRouter, downA, downB}, tunnel, CauseVPNOrProvider},
		{"the provider", []Reading{okRouter, downA, downB}, wiredLink(), CauseProvider},
		{"a modem", []Reading{okRouter, modem, downA, downB}, wiredLink(), CauseLocalDevice},
		{"a VPN blocks the router", []Reading{hiddenRouter, downA, downB}, tunnel, CauseRouterHiddenByVPN},
		{"a VPN silences the router", []Reading{silentRouter, downA, downB}, tunnel, CauseRouterHiddenByVPN},
		{"a silent router without a VPN", []Reading{silentRouter, downA, downB}, wiredLink(), CauseRouterSilent},
		{"no router with a VPN", []Reading{downA, downB}, tunnel, CauseRouterNotMeasured},
		{"the only target", []Reading{okRouter, downA}, wiredLink(), CauseOnlyTarget},
		{"no target on the internet", []Reading{silentRouter}, wiredLink(), CauseNoInternetTarget},
	}
	for _, testCase := range cases {
		if got := Diagnose(testCase.readings, testCase.link); got.Cause != testCase.want {
			t.Errorf("%s: cause %q, want %q: %s", testCase.name, got.Cause, testCase.want, got.Summary)
		}
	}
}
