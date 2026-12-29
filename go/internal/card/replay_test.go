package card

import (
	"testing"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// TestRealProblems covers ten problems that a Mac had within four days, with the cause that the recorder
// identified for each one. The recorder cannot determine afterwards whether the VPN or the provider caused a
// problem. Such problems have one row for each of the two possibilities.
func TestRealProblems(t *testing.T) {
	vpn := diagnosis.CauseRouterHiddenByVPN
	tests := []struct {
		name     string
		mac      *fakemac.Mac
		cause    diagnosis.Cause
		severity diagnosis.Severity
		headline string
		repair   repair.ID
	}{
		{
			"1: the Wi-Fi is off during a move", &fakemac.Mac{WiFiIsOff: true},
			diagnosis.CauseNoNetwork, diagnosis.SeverityDown, "Your Mac is offline because Wi-Fi is turned off.", repair.TurnOnWiFi,
		},
		{
			"1: nothing arrives after the move", &fakemac.Mac{IsStuck: true},
			diagnosis.CauseNoNetwork, diagnosis.SeverityDown, "Your Mac cannot reach the router over Wi-Fi.", repair.RestartWiFi,
		},
		{
			"2: a loss that is already over", &fakemac.Mac{},
			diagnosis.CauseNone, diagnosis.SeverityOK, "Your internet connection is working.", "",
		},
		{
			"3: the provider loses data", &fakemac.Mac{},
			diagnosis.CauseProvider, diagnosis.SeverityDegraded, "Your internet provider has a problem.", "",
		},
		{
			"4, 5, 9 and 10: loss behind a VPN", &fakemac.Mac{VPNIsConnected: true},
			vpn, diagnosis.SeverityDegraded, "Your internet connection is slow or interrupted, but Deriba cannot determine the cause while the VPN is connected.", "",
		},
		{
			"5 and 9: the seconds without any answer, if the VPN is at fault", &fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true},
			vpn, diagnosis.SeverityDown, "Your Mac cannot reach the internet through the VPN.", repair.DisconnectVPN,
		},
		{
			"5 and 9: the same, if the provider is at fault", &fakemac.Mac{VPNIsConnected: true, ProviderIsDown: true},
			vpn, diagnosis.SeverityDown, "Your internet provider has a problem.", "",
		},
		{
			"6: a transfer fills the connection", &fakemac.Mac{VPNIsConnected: true},
			diagnosis.CauseTraffic, diagnosis.SeverityDegraded, "Your internet connection is slow because your Mac is transferring large amounts of data.", "",
		},
		{
			"7: the VPN ends and comes back", &fakemac.Mac{VPNIsConnected: true},
			diagnosis.CauseSlowVPN, diagnosis.SeverityDegraded, "Your VPN is slowing your internet connection.", "",
		},
		{
			"8: fifteen seconds after a sleep", &fakemac.Mac{VPNIsConnected: true},
			diagnosis.CauseNotMeasured, diagnosis.SeverityUnknown, "Your internet connection is working.", "",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := inputOf(t, test.mac)
			input.Diagnosis = &analysis.DiagnoseDocument{Cause: test.cause, Severity: test.severity}
			card := New(input)
			var got repair.ID
			if card.Action != nil {
				got = card.Action.Repair
			}
			if card.Headline != test.headline || got != test.repair {
				t.Errorf("got %q with the repair %q, want %q with %q", card.Headline, got, test.headline, test.repair)
			}
			if card.IsBroken && card.Action == nil && card.Advice == "" {
				t.Error("the card says neither what Deriba can do nor what the user can do")
			}
			chosen, isFound := Choose(input)
			if isFound && chosen.ID == repair.DisconnectVPN && chosen.MayRunAlone {
				t.Error("Deriba would disconnect a VPN without a question")
			}
		})
	}
}
