package card

import (
	"fmt"
	"slices"
	"strings"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/repair"
	"deriba/internal/textfmt"
)

// The texts name the symptom and its cause for users without technical knowledge. Terms from System Settings,
// such as DNS, are allowed. A test checks the length of the sentences. Card.Why contains the technical
// details.

// problemWords contains the texts for a problem without a repair.
type problemWords struct {
	headline string
	// advice is empty if the user does not have to act.
	advice string
}

const (
	callProvider  = "Call your internet provider if the problem lasts longer than an hour."
	restartRouter = "Restart your router by unplugging its power cable for 10 seconds."
	openVPNApp    = "Disconnect the VPN in your VPN app."
	chooseNetwork = "Select your Wi-Fi network in the menu bar or connect a network cable."
	testVPN       = "Disconnect the VPN for a minute. If the connection improves, select another server in the VPN app. Otherwise, call your internet provider."
	waitForDevice = "The connection usually returns within two minutes."
	hasAProblem   = "Your internet connection is slow or interrupted, but Deriba could not determine the cause."
)

var wordsOfCauses = map[diagnosis.Cause]problemWords{
	diagnosis.CauseNone:         {"Your internet connection is working.", ""},
	diagnosis.CauseNotMeasured:  {"Your internet connection is working.", "Deriba has to measure the connection for a few more minutes before it can detect lost data."},
	diagnosis.CausePingsBlocked: {"Deriba cannot measure your internet connection because this Mac blocks the measurements.", "Allow Deriba to access the network in the settings of your firewall."},
	diagnosis.CauseNoNetwork:    {"Your Mac is not connected to a network.", chooseNetwork},
	diagnosis.CauseWiFiSignal:   {"The Wi-Fi signal is too weak for a stable connection.", "Move your Mac closer to your router, or remove obstacles between them."},
	diagnosis.CauseWiFi:         {"Your Wi-Fi connection is unstable.", "Move your Mac closer to your router. If the connection remains unstable, restart the router."},
	diagnosis.CauseCable:        {"Your Mac cannot reliably reach the router over the network cable.", "Check whether the cable is firmly plugged in at both ends, or replace it."},
	diagnosis.CauseFirstHop:     {"The connection between your Mac and your router is unstable.", restartRouter},
	diagnosis.CauseRouter:       {"Your router is not working properly.", restartRouter},
	diagnosis.CauseNameServer:   {"Your Mac cannot reach websites because the DNS server is not responding.", restartRouter},
	diagnosis.CauseIPv4:         {"Your Mac cannot reach many websites because your IPv4 connection is not working.", restartRouter + " " + callProvider},
	diagnosis.CauseIPv6:         {"Websites load slowly because your IPv6 connection is not working.", restartRouter},
	diagnosis.CauseTarget:       {"Your internet connection is working, but one website is not responding.", "The operator of the website has to solve this problem. Try again later."},
	diagnosis.CauseTraffic:      {"Your internet connection is slow because your Mac is transferring large amounts of data.", "Pause large downloads, uploads and backups."},
	diagnosis.CauseSlowVPN:      {"Your VPN is slowing your internet connection.", "Disconnect the VPN, or select another server in the VPN app."},
	diagnosis.CauseVPNOrProvider: {
		"Your VPN or your internet provider has a problem.", testVPN,
	},
	diagnosis.CauseProvider:    {"Your internet provider has a problem.", "Your Mac and your router are working. " + callProvider},
	diagnosis.CauseLocalDevice: {"The modem or another device between your router and the internet has a problem.", "Restart your modem first and your router afterwards."},
	diagnosis.CauseRouterHiddenByVPN: {
		"Your internet connection is slow or interrupted, but Deriba cannot determine the cause while the VPN is connected.", testVPN,
	},
	diagnosis.CauseRouterSilent:      {hasAProblem, restartRouter + " " + callProvider},
	diagnosis.CauseRouterUncertain:   {hasAProblem, restartRouter + " " + callProvider},
	diagnosis.CauseRouterNotMeasured: {hasAProblem, restartRouter + " " + callProvider},
	diagnosis.CauseOnlyTarget:        {hasAProblem, restartRouter},
	diagnosis.CauseNoInternetTarget:  {"Your router is not responding.", restartRouter},
	diagnosis.CauseScatteredLoss:     {"A small part of the data that your Mac sends and receives is lost.", "Move your Mac closer to your router if you use Wi-Fi."},
	diagnosis.CauseNetworkChange:     {"Your internet connection is slow or interrupted, probably because your Mac connected to another network.", "The connection usually returns within a minute."},
	diagnosis.CauseRouterRestart:     {"Your internet connection is slow or interrupted, probably because your router restarted.", waitForDevice},
	diagnosis.CauseDeviceRestart:     {"Your internet connection is slow or interrupted, probably because a device in your network restarted.", waitForDevice},
}

// mostNamedTargets is the largest number of failing targets that the headline names. For more targets, it
// contains only their number.
const mostNamedTargets = 3

// wordsOfTarget returns the texts for websites or devices that fail while the connection is working. It names
// them by the last part of their identifiers. The argument since is empty if the start of the failure is
// unknown.
func (input Input) wordsOfTarget(since string) (headline string, advice string) {
	words, plural := wordsOfCauses[diagnosis.CauseTarget], "websites"
	failing := FailingTargets(input.Diagnosis.Targets)
	if len(failing) == 0 {
		return words.headline, words.advice
	}
	if failing[0].Layer == diagnosis.LayerLocalNetwork {
		words.advice, plural = "Check whether the device is turned on.", "devices"
	}
	if len(failing) > 1 {
		words.advice = "The cause is probably outside of your network. Try again later."
		if plural == "devices" {
			words.advice = "Check whether the devices are turned on."
		}
	}
	names := make([]string, 0, len(failing))
	isSilent := true
	for _, target := range failing {
		names = append(names, target.TargetIdentifier[strings.LastIndex(target.TargetIdentifier, ".")+1:])
		isSilent = isSilent && target.State == diagnosis.StateDown
	}
	who, is, has := textfmt.JoinWithConjunction(names, "and"), "is", "has"
	if len(names) > 1 {
		is, has = "are", "have"
	}
	if len(names) > mostNamedTargets {
		who = fmt.Sprintf("%d %s", len(names), plural)
	}
	what := is + " not responding"
	switch {
	case !isSilent:
		what = is + " slow or unreliable"
	case since != "":
		what = has + " not responded since " + since
	}
	return fmt.Sprintf("Your internet connection is working, but %s %s.", who, what), words.advice
}

// FailingTargets returns the targets that the headline names: the failing targets on the internet, or those in
// the local network if there are none.
func FailingTargets(targets []analysis.DiagnoseTargetDocument) []analysis.DiagnoseTargetDocument {
	for _, layer := range []diagnosis.Layer{diagnosis.LayerInternet, diagnosis.LayerLocalNetwork} {
		failing := slices.DeleteFunc(slices.Clone(targets), func(target analysis.DiagnoseTargetDocument) bool {
			return target.Layer != layer || target.State == diagnosis.StateOK || target.State == diagnosis.StateUnknown
		})
		if len(failing) > 0 {
			return failing
		}
	}
	return nil
}

// repairWords contains the texts for all states of a repair.
type repairWords struct {
	// cause is reported to the server of a company.
	cause diagnosis.Cause
	// problem is the headline before the repair, and past is the headline after it.
	problem string
	past    string
	// byHand is the advice if Deriba is not permitted to make the repair or if the repair failed.
	byHand string
	button string
	risk   string
	// working is the headline during the repair.
	working string
	// did describes the finished repair in lists.
	did string
	// done is the result of the repair, and undone is the result after the user undid it.
	done   string
	undone string
}

const settingsUnchanged = "The settings of your Mac are the same as before."

var wordsOfRepairs = map[repair.ID]repairWords{
	repair.OpenSignInPage: {
		cause:   diagnosis.CauseNoNetwork,
		problem: "This network requires a sign-in before you can use the internet.",
		past:    "The network required a sign-in.",
		byHand:  "Open any website and sign in on the page that appears.",
		button:  "Open the sign-in page",
		risk:    "The page belongs to the operator of the network. Do not enter the password of your Mac there.",
		working: "Deriba is opening the sign-in page of the network.",
		did:     "Deriba opened the sign-in page of the network.",
		done:    "Deriba opened the sign-in page, and your internet connection is working now.",
	},
	repair.TurnOnWiFi: {
		cause:   diagnosis.CauseNoNetwork,
		problem: "Your Mac is offline because Wi-Fi is turned off.",
		past:    "Wi-Fi was turned off.",
		byHand:  "Turn on Wi-Fi in the menu bar.",
		button:  "Turn on Wi-Fi",
		risk:    "Your Mac will connect to a Wi-Fi network that you have used before.",
		working: "Deriba is turning on Wi-Fi.",
		did:     "Deriba turned on Wi-Fi.",
		done:    "Wi-Fi is on, and your internet connection is working.",
		undone:  "Deriba turned Wi-Fi off again.",
	},
	repair.TurnOffProxy: {
		cause:   diagnosis.CauseNameServer,
		problem: "Your Mac cannot reach websites because the proxy server is not responding.",
		past:    "The proxy server was not responding.",
		byHand:  "Ask the person who set up this Mac to check its proxy settings.",
		button:  "Turn off the proxy",
		risk:    "Internal websites of your company may be unreachable until the proxy responds again.",
		working: "Deriba is turning off the proxy.",
		did:     "Deriba turned off the proxy.",
		done:    "Your Mac can reach websites again. Deriba will turn on the proxy as soon as it responds.",
		undone:  "Deriba turned the proxy on again.",
	},
	repair.RenewAddress: {
		cause:   diagnosis.CauseFirstHop,
		problem: "Your Mac cannot reach the router.",
		past:    "Your Mac could not reach the router.",
		byHand:  restartRouter,
		button:  "Request a new IP address",
		risk:    "Your Mac will be offline for a few seconds.",
		working: "Deriba is requesting a new IP address.",
		did:     "Deriba requested a new IP address.",
		done:    "Your internet connection is working again.",
	},
	repair.RestartWiFi: {
		cause:   diagnosis.CauseWiFi,
		problem: "Your Mac cannot reach the router over Wi-Fi.",
		past:    "Your Mac could not reach the router over Wi-Fi.",
		byHand:  restartRouter,
		button:  "Restart Wi-Fi",
		risk:    "Your Mac will be offline for about 10 seconds.",
		working: "Deriba is restarting Wi-Fi.",
		did:     "Deriba restarted Wi-Fi.",
		done:    "Your internet connection is working again.",
	},
	repair.DisconnectVPN: {
		cause:   diagnosis.CauseSlowVPN,
		problem: "Your Mac cannot reach the internet through the VPN.",
		past:    "Your Mac could not reach the internet through the VPN.",
		byHand:  openVPNApp,
		button:  "Disconnect the VPN",
		risk:    "Internal files and websites may be unreachable without the VPN. On public Wi-Fi, other people may see which websites you visit.",
		working: "Deriba is disconnecting the VPN.",
		did:     "Deriba disconnected the VPN.",
		done:    "Your internet connection is working without the VPN.",
		undone:  "Deriba is connecting the VPN again.",
	},
	repair.ClearNameCache: {
		cause:   diagnosis.CauseNameServer,
		problem: "Your Mac cannot reach websites because its DNS cache contains outdated addresses.",
		past:    "The DNS cache of your Mac contained outdated addresses.",
		byHand:  "Restart your Mac.",
		button:  "Clear the DNS cache",
		risk:    "The repair does not change any settings.",
		working: "Deriba is clearing the DNS cache.",
		did:     "Deriba cleared the DNS cache.",
		done:    "Your Mac can reach websites again.",
	},
	repair.ChangeNameServer: {
		cause:   diagnosis.CauseNameServer,
		problem: "Your Mac cannot reach websites because the DNS server is not responding.",
		past:    "The DNS server was not responding.",
		byHand:  restartRouter,
		button:  "Change the DNS server",
		risk:    "Until your DNS server responds again, Cloudflare or Quad9 receives the names of the websites that you open. Internal servers may be unreachable.",
		working: "Deriba is changing the DNS server.",
		did:     "Deriba changed the DNS server.",
		done:    "Your Mac can reach websites again. Deriba will restore your previous DNS server as soon as it responds.",
		undone:  "Deriba restored your previous DNS server.",
	},
	repair.TurnOffIPv6: {
		cause:   diagnosis.CauseIPv6,
		problem: "Websites load slowly because your IPv6 connection is not working.",
		past:    "IPv6 was not working.",
		byHand:  restartRouter,
		button:  "Turn off IPv6",
		risk:    "Services that require IPv6 will be unreachable. Deriba checks every hour whether it can turn IPv6 on again.",
		working: "Deriba is turning off IPv6.",
		did:     "Deriba turned off IPv6.",
		done:    "Websites load at normal speed again. Deriba checks every hour whether it can turn IPv6 on again.",
		undone:  "Deriba turned IPv6 on again.",
	},
}

// wordsOfReasons describes why a repair ended without a request of the user.
var wordsOfReasons = map[repair.Reason]string{
	repair.ReasonDidNotHelp:   "The repair did not solve the problem. " + settingsUnchanged,
	repair.ReasonFailed:       "macOS reported an error during the repair. " + settingsUnchanged,
	repair.ReasonInterrupted:  "The repair was interrupted. " + settingsUnchanged,
	repair.ReasonStays:        "The internet connection did not return within a minute.",
	repair.ReasonOldWayWorks:  "Deriba restored your previous setting, which is working again.",
	repair.ReasonOtherNetwork: "Deriba restored your previous setting when your Mac connected to another network.",
}
