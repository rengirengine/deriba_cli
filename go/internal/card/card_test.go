package card

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/diagnosis"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// technicalWords may appear only in Card.Why. Terms from System Settings, such as DNS, are allowed.
var technicalWords = regexp.MustCompile(`(?i)\b(DHCP|TCP|ICMP|gateway|latency|packets?|resolver|hops?|pings?|SSID|interface|routes?|subnet|ms|dBm|lease|tunnel)\b`)

const mostWordsInASentence = 20

func checkText(t *testing.T, place string, text string) {
	t.Helper()
	if match := technicalWords.FindString(text); match != "" {
		t.Errorf("%s contains the technical word %q: %s", place, match, text)
	}
	for sentence := range strings.SplitSeq(strings.ReplaceAll(text, "? ", ". "), ". ") {
		if count := len(strings.Fields(sentence)); count > mostWordsInASentence {
			t.Errorf("%s has a sentence with %d words: %s", place, count, sentence)
		}
	}
	if text != "" && !strings.HasSuffix(text, ".") && !strings.HasSuffix(text, "?") {
		t.Errorf("%s does not end like a sentence: %s", place, text)
	}
}

func TestWords(t *testing.T) {
	for _, cause := range diagnosis.Causes {
		words, isKnown := wordsOfCauses[cause]
		if !isKnown || words.headline == "" {
			t.Errorf("the cause %s has no words", cause)
		}
		if words.advice == "" && cause != diagnosis.CauseNone {
			t.Errorf("the cause %s has no advice", cause)
		}
		checkText(t, string(cause), words.headline)
		checkText(t, string(cause), words.advice)
	}
	for _, entry := range repair.Table {
		words := wordsOfRepairs[entry.ID]
		values := reflect.ValueOf(words)
		for index := range values.NumField() {
			name, text := values.Type().Field(index).Name, values.Field(index).String()
			place := string(entry.ID) + "." + name
			if name == "cause" {
				if !slices.Contains(diagnosis.Causes, words.cause) {
					t.Errorf("%s is unknown: %s", place, text)
				}
				continue
			}
			if text == "" && (name != "undone" || entry.HasUndo) {
				t.Errorf("%s is empty", place)
			}
			if name == "button" {
				if len(strings.Fields(text)) > 5 || strings.HasSuffix(text, ".") {
					t.Errorf("%s is too long for a button: %s", place, text)
				}
				text += "."
			}
			checkText(t, place, text)
		}
	}
	for reason, text := range wordsOfReasons {
		checkText(t, string(reason), text)
	}
}

var noon = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func inputOf(t *testing.T, mac *fakemac.Mac) Input {
	t.Helper()
	isAllowed := false
	return Input{
		CanChangeRules: true,
		Situation:      (&repair.Engine{Runner: mac, Checker: mac}).Look(t.Context()),
		Diagnosis:      &analysis.DiagnoseDocument{Cause: diagnosis.CauseNone, Severity: diagnosis.SeverityOK, Location: diagnosis.LocationOK},
		Rules:          repair.Rules{HarmlessAlone: &isAllowed},
		Permission:     repair.PermissionOfRoot,
		Now:            noon,
	}
}

func TestCardOfEachProblem(t *testing.T) {
	tests := map[string]struct {
		mac      *fakemac.Mac
		headline string
		repair   repair.ID
		advice   string
	}{
		"works":           {&fakemac.Mac{}, "Your internet connection is working.", "", ""},
		"a hotel":         {&fakemac.Mac{NeedsSignIn: true}, "This network requires a sign-in before you can use the internet.", repair.OpenSignInPage, ""},
		"no Wi-Fi":        {&fakemac.Mac{WiFiIsOff: true}, "Your Mac is offline because Wi-Fi is turned off.", repair.TurnOnWiFi, ""},
		"a proxy":         {&fakemac.Mac{Proxy: "x"}, "Your Mac cannot reach websites because the proxy server is not responding.", repair.TurnOffProxy, ""},
		"a company proxy": {&fakemac.Mac{Proxy: "x", ProxyIsOfCompany: true}, "Your Mac cannot reach websites because the proxy server is not responding.", "", "Ask the person who set up this Mac to check its proxy settings."},
		"a stuck Wi-Fi":   {&fakemac.Mac{IsStuck: true, TypedAddress: true}, "Your Mac cannot reach the router over Wi-Fi.", repair.RestartWiFi, ""},
		"an old address":  {&fakemac.Mac{NeedsNewAddress: true}, "Your Mac cannot reach the router.", repair.RenewAddress, ""},
		"a VPN":           {&fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}, "Your Mac cannot reach the internet through the VPN.", repair.DisconnectVPN, ""},
		"a router":        {&fakemac.Mac{BrokenNameServer: true}, "Your Mac cannot reach websites because the DNS server is not responding.", repair.ChangeNameServer, ""},
		"a half":          {&fakemac.Mac{BrokenIPv6: true}, "Websites load slowly because your IPv6 connection is not working.", repair.TurnOffIPv6, ""},
		"old addresses":   {&fakemac.Mac{StuckNames: true}, "Your Mac cannot reach websites because its DNS cache contains outdated addresses.", repair.ClearNameCache, ""},
		"a provider":      {&fakemac.Mac{ProviderIsDown: true}, "Your internet provider has a problem.", "", "Your Mac and your router are working. " + callProvider},
		"a server of VPN": {&fakemac.Mac{VPNIsConnected: true}, "Your internet connection is working.", "", ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			card := New(inputOf(t, test.mac))
			if card.Headline != test.headline || card.Advice != test.advice {
				t.Errorf("got %q and %q, want %q and %q", card.Headline, card.Advice, test.headline, test.advice)
			}
			var got repair.ID
			if card.Action != nil {
				got = card.Action.Repair
			}
			if got != test.repair || (card.Risk != "") != (test.repair != "") {
				t.Errorf("got the repair %q with the risk %q, want %q", got, card.Risk, test.repair)
			}
			if card.IsBroken != (test.headline != "Your internet connection is working.") {
				t.Errorf("got is_broken = %v", card.IsBroken)
			}
			if card.IsBroken && len(card.Why) == 0 {
				t.Error("the card does not say why")
			}
		})
	}
}

func TestCardWithoutPermission(t *testing.T) {
	input := inputOf(t, &fakemac.Mac{StuckNames: true})
	input.Permission = repair.PermissionOfAdministrator
	card := New(input)
	if card.Action != nil || card.Advice != "Restart your Mac." {
		t.Errorf("got the action %+v and the advice %q, want only advice", card.Action, card.Advice)
	}
	input.CanInstallHelper = true
	card = New(input)
	if card.Action == nil || !card.Action.NeedsHelper || card.Action.Repair != repair.ClearNameCache {
		t.Errorf("got the action %+v, want one that needs the helper", card.Action)
	}
	input = inputOf(t, &fakemac.Mac{NeedsNewAddress: true})
	input.Permission, input.CanInstallHelper = repair.PermissionOfAdministrator, true
	card = New(input)
	if card.Action == nil || card.Action.NeedsHelper || card.Action.Repair != repair.RestartWiFi {
		t.Errorf("got the action %+v, want the restart that needs no helper", card.Action)
	}
	input.Rules.Never = []repair.ID{repair.RestartWiFi, repair.RenewAddress}
	card = New(input)
	if card.Action != nil || card.Headline != "Your Mac cannot reach the router." || card.Advice != restartRouter {
		t.Errorf("got %+v, want advice in place of a forbidden repair", card)
	}
}

func recordOf(id repair.ID, state repair.State, reason repair.Reason, secondsAgo int64) repair.Record {
	ended := noon.Unix() - secondsAgo
	return repair.Record{ID: "20261227T115000-" + string(id), Repair: id, State: state, Reason: reason, Origin: repair.OriginAsked, StartedUnixSeconds: ended - 14, EndedUnixSeconds: ended}
}

func TestCardAfterARepair(t *testing.T) {
	works := inputOf(t, &fakemac.Mac{})
	works.Records = []repair.Record{recordOf(repair.RestartWiFi, repair.StateDone, "", 20)}
	card := New(works)
	if card.State != StateDone || card.Result != "Your internet connection is working again." || card.Undo != nil || card.IsBroken {
		t.Errorf("got %+v, want the result", card)
	}
	if len(card.RepairedToday) != 0 {
		t.Errorf("got the list %+v, want the repair of the card only once", card.RepairedToday)
	}
	works.Records = []repair.Record{recordOf(repair.RestartWiFi, repair.StateDone, "", 1200)}
	card = New(works)
	want := []Repaired{{Text: "Deriba restarted Wi-Fi. The connection returned after 14 seconds.", UnixSeconds: noon.Unix() - 1214}}
	if !reflect.DeepEqual(card.RepairedToday, want) {
		t.Errorf("got the list %+v, want %+v", card.RepairedToday, want)
	}
	for reason, count := range map[repair.Reason]int{repair.ReasonOldWayWorks: 1, repair.ReasonOtherNetwork: 1, repair.ReasonAsked: 0} {
		works.Records = []repair.Record{recordOf(repair.ChangeNameServer, repair.StateUndone, reason, 1200)}
		if card = New(works); len(card.RepairedToday) != count {
			t.Errorf("got the list %+v for a repair that ended with %q, want %d repairs", card.RepairedToday, reason, count)
		}
	}
	works.Records = []repair.Record{recordOf(repair.ChangeNameServer, repair.StateDone, "", 20)}
	card = New(works)
	if card.Undo == nil || card.Undo.RecordID != works.Records[0].ID || card.Question != nil {
		t.Errorf("got %+v, want an undo and no question", card)
	}
	works.Rules.Agreed = map[repair.ID]int{repair.ChangeNameServer: 3}
	card = New(works)
	if card.Question != nil {
		t.Errorf("got the question %+v without a company rule that allows it", card.Question)
	}
	works.Records[0].EndedUnixSeconds = noon.Unix() - 3600
	if card = New(works); card.State != StateQuiet || card.Undo != nil {
		t.Errorf("got the state %s an hour later, want a quiet card", card.State)
	}

	works.Records = []repair.Record{recordOf(repair.ChangeNameServer, repair.StateUndone, repair.ReasonAsked, 20)}
	if card = New(works); card.Tip != TipAboutPause {
		t.Errorf("got the tip %q after an undo, want the one about the pause", card.Tip)
	}
	works.Records[0].Origin = repair.OriginCompany
	if card = New(works); card.State != StateUndone || card.Tip != "" {
		t.Errorf("got the tip %q, although the company requested the repair", card.Tip)
	}
	works.Records[0].Origin = repair.OriginAsked
	works.Permission = repair.PermissionOfEveryone
	if card = New(works); card.State != StateUndone || card.Tip != "" {
		t.Errorf("got the tip %q, although Deriba cannot make automatic repairs", card.Tip)
	}

	// The user selected a network after the repair.
	online := inputOf(t, &fakemac.Mac{})
	online.Records = []repair.Record{recordOf(repair.TurnOnWiFi, repair.StateDone, repair.ReasonStays, 60)}
	if card = New(online); card.State != StateDone || card.Result != wordsOfRepairs[repair.TurnOnWiFi].done {
		t.Errorf("got the state %s and the result %q for a connection that works", card.State, card.Result)
	}

	stuck := inputOf(t, &fakemac.Mac{IsStuck: true})
	stuck.Records = []repair.Record{recordOf(repair.RenewAddress, repair.StateNotDone, repair.ReasonDidNotHelp, 20)}
	card = New(stuck)
	if card.State != StateOpen || card.Action == nil || card.Action.Repair != repair.RestartWiFi || !strings.HasPrefix(card.Result, "The repair did not solve the problem.") {
		t.Errorf("got %+v, want the next repair and the result of the last one", card)
	}
	stuck.Records = append(stuck.Records, recordOf(repair.RestartWiFi, repair.StateNotDone, repair.ReasonDidNotHelp, 90))
	if card = New(stuck); card.Action != nil || card.Advice != restartRouter {
		t.Errorf("got %+v, want advice after both repairs failed", card)
	}
	stuck.Records[0].State = repair.StateWorking
	if card = New(stuck); card.State != StateWorking || card.Headline != "Deriba is requesting a new IP address." || card.Action != nil {
		t.Errorf("got %+v, want the repair that is running", card)
	}
}

func TestQuestions(t *testing.T) {
	input := inputOf(t, &fakemac.Mac{})
	rules, err := repair.ReadRules(t.TempDir()+"/repairs.json", repair.CompanyRules{Level: repair.LevelAlone})
	if err != nil {
		t.Fatal(err)
	}
	input.Rules = rules
	card := New(input)
	if card.Question == nil || card.Question.About != AboutHarmless {
		t.Errorf("got the question %+v, want the one of the first start", card.Question)
	}
	checkText(t, "the first question", card.Question.Text)
	input.Permission = repair.PermissionOfAdministrator
	if card = New(input); card.Question == nil {
		t.Error("got no question, although an administrator may restart the Wi-Fi")
	}
	input.Permission = repair.PermissionOfEveryone
	if card = New(input); card.Question != nil {
		t.Errorf("got the question %+v about repairs that Deriba can never do", card.Question)
	}
	input.Permission = repair.PermissionOfRoot
	input.RecorderIsOff = true
	card = New(input)
	if card.Question == nil || card.Question.About != AboutRecorder {
		t.Errorf("got the question %+v, want the one about the recorder first", card.Question)
	}
	checkText(t, "the question about the recorder", card.Question.Text)
	input.RecorderIsOff = false
	for range 3 {
		rules.Agree(repair.ChangeNameServer)
	}
	input.Rules = rules
	input.Records = []repair.Record{recordOf(repair.ChangeNameServer, repair.StateDone, "", 5)}
	card = New(input)
	if card.Question == nil || card.Question.About != string(repair.ChangeNameServer) {
		t.Errorf("got the question %+v, want the one after the third yes", card.Question)
	}
	input = inputOf(t, &fakemac.Mac{IsStuck: true})
	input.Rules = rules
	if card = New(input); card.Question != nil {
		t.Errorf("got the question %+v during a problem, want only the button", card.Question)
	}
}

func TestRecordedProblems(t *testing.T) {
	for _, cause := range diagnosis.Causes {
		if cause == diagnosis.CauseNotMeasured || cause == diagnosis.CausePingsBlocked {
			// The severity of these causes is always unknown.
			continue
		}
		input := inputOf(t, &fakemac.Mac{})
		input.Diagnosis = &analysis.DiagnoseDocument{Cause: cause, Severity: diagnosis.SeverityDegraded, Location: diagnosis.LocationProvider, Explanation: []string{"A reason."}}
		card := New(input)
		if card.Headline != wordsOfCauses[cause].headline || card.Why[0] != "A reason." {
			t.Errorf("%s: got %+v", cause, card)
		}
		if card.IsBroken != (cause != diagnosis.CauseTarget) {
			t.Errorf("%s: got is_broken = %v", cause, card.IsBroken)
		}
		input.Diagnosis.Severity = diagnosis.SeverityDown
		if card = New(input); card.State != StateQuiet {
			t.Errorf("%s: got the state %s for a problem that is over", cause, card.State)
		}
	}
}

func TestMissingMeasurements(t *testing.T) {
	const observation = "This computer blocked the pings to Internet.A."
	outside := []analysis.DiagnoseTargetDocument{{TargetIdentifier: "Internet.A", Layer: diagnosis.LayerInternet, State: diagnosis.StateUnknown}}
	here := []analysis.DiagnoseTargetDocument{{TargetIdentifier: "Local.Server", Layer: diagnosis.LayerThisComputer, State: diagnosis.StateOK}}
	tests := []struct {
		cause         diagnosis.Cause
		targets       []analysis.DiagnoseTargetDocument
		recorderIsOff bool
		state         State
		headline      string
		advice        string
	}{
		{diagnosis.CauseNotMeasured, outside, false, StateQuiet, "Your internet connection is working.", "Deriba has to measure the connection for a few more minutes before it can detect lost data."},
		{diagnosis.CauseNotMeasured, here, false, StateQuiet, "Your internet connection is working.", ""},
		{diagnosis.CauseNotMeasured, nil, false, StateQuiet, "Your internet connection is working.", ""},
		{diagnosis.CauseNotMeasured, outside, true, StateQuiet, "Your internet connection is working.", ""},
		{diagnosis.CausePingsBlocked, outside, false, StateOpen, "Deriba cannot measure your internet connection because this Mac blocks the measurements.", "Allow Deriba to access the network in the settings of your firewall."},
	}
	for _, test := range tests {
		input := inputOf(t, &fakemac.Mac{})
		input.RecorderIsOff = test.recorderIsOff
		input.Diagnosis = &analysis.DiagnoseDocument{
			Cause: test.cause, Severity: diagnosis.SeverityUnknown, Location: diagnosis.LocationNotMeasured, Targets: test.targets, Observations: []string{observation},
		}
		card := New(input)
		if card.State != test.state || card.IsBroken || card.Headline != test.headline || card.Advice != test.advice {
			t.Errorf("%s: got the state %s, %q and %q, want %s, %q and %q", test.cause, card.State, card.Headline, card.Advice, test.state, test.headline, test.advice)
		}
		if !slices.Contains(card.Why, observation) {
			t.Errorf("%s: got the reasons %q", test.cause, card.Why)
		}
	}
	input := inputOf(t, &fakemac.Mac{})
	input.Diagnosis = &analysis.DiagnoseDocument{Cause: diagnosis.CauseNotMeasured, Severity: diagnosis.SeverityUnknown, Location: diagnosis.LocationNotMeasured, Targets: outside}
	input.Records = []repair.Record{recordOf(repair.ChangeNameServer, repair.StateDone, "", 20)}
	if card := New(input); card.State != StateDone || card.Advice != "" {
		t.Errorf("got the state %s and the advice %q after a repair", card.State, card.Advice)
	}
}

// The connection is working in these cases, so the card shows the result of the repair and its Undo button.
func TestBlockedPingsDoNotHideTheResultOfARepair(t *testing.T) {
	for state, reason := range map[repair.State]repair.Reason{
		repair.StateDone: "", repair.StateUndone: repair.ReasonAsked, repair.StateNotDone: repair.ReasonDidNotHelp,
	} {
		cards := map[diagnosis.Cause]Card{}
		for _, cause := range []diagnosis.Cause{diagnosis.CauseNone, diagnosis.CausePingsBlocked} {
			input := inputOf(t, &fakemac.Mac{})
			input.Diagnosis = &analysis.DiagnoseDocument{Cause: cause, Severity: diagnosis.SeverityUnknown, Location: diagnosis.LocationNotMeasured}
			input.Records = []repair.Record{recordOf(repair.ChangeNameServer, state, reason, 20)}
			cards[cause] = New(input)
		}
		usual, blocked := cards[diagnosis.CauseNone], cards[diagnosis.CausePingsBlocked]
		if state == repair.StateNotDone {
			if blocked.Headline != wordsOfCauses[diagnosis.CausePingsBlocked].headline || blocked.Result != "" {
				t.Errorf("%s: got %+v", state, blocked)
			}
			continue
		}
		if !reflect.DeepEqual(blocked, usual) {
			t.Errorf("%s: got\n%+v\nwant\n%+v", state, blocked, usual)
		}
	}
}

func TestAWebsiteHasItsNameAndTime(t *testing.T) {
	website := func(identifier string, state diagnosis.State) analysis.DiagnoseTargetDocument {
		return analysis.DiagnoseTargetDocument{TargetIdentifier: identifier, Layer: diagnosis.LayerInternet, State: state}
	}
	router := analysis.DiagnoseTargetDocument{TargetIdentifier: "Local.Router", Layer: diagnosis.LayerRouter, State: diagnosis.StateLossy}
	storage := analysis.DiagnoseTargetDocument{TargetIdentifier: "Local.Storage", Layer: diagnosis.LayerLocalNetwork, State: diagnosis.StateDown}
	const later = "The operator of the website has to solve this problem. Try again later."
	const allLater = "The cause is probably outside of your network. Try again later."
	tests := []struct {
		targets  []analysis.DiagnoseTargetDocument
		since    time.Time
		headline string
		advice   string
	}{
		{nil, noon, "Your internet connection is working, but one website is not responding.", later},
		{
			[]analysis.DiagnoseTargetDocument{router, website("Internet.Google", diagnosis.StateOK), website("Web.GitHub", diagnosis.StateDown)},
			time.Date(2026, 12, 27, 11, 2, 0, 0, time.Local), "Your internet connection is working, but GitHub has not responded since 11:02.", later,
		},
		{
			[]analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateDown)},
			time.Date(2026, 12, 25, 11, 2, 0, 0, time.Local), "Your internet connection is working, but GitHub has not responded since December 25, 11:02.", later,
		},
		{[]analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateDown)}, time.Time{}, "Your internet connection is working, but GitHub is not responding.", later},
		{
			[]analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateDown), website("Web.Example", diagnosis.StateDown)}, time.Time{},
			"Your internet connection is working, but GitHub and Example are not responding.", allLater,
		},
		{[]analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateSlow)}, time.Time{}, "Your internet connection is working, but GitHub is slow or unreliable.", later},
		{
			slices.Repeat([]analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateDown)}, 4), time.Time{},
			"Your internet connection is working, but 4 websites are not responding.", allLater,
		},
		{[]analysis.DiagnoseTargetDocument{storage}, time.Time{}, "Your internet connection is working, but Storage is not responding.", "Check whether the device is turned on."},
		{
			slices.Repeat([]analysis.DiagnoseTargetDocument{storage}, 2), time.Time{},
			"Your internet connection is working, but Storage and Storage are not responding.", "Check whether the devices are turned on.",
		},
		{
			slices.Repeat([]analysis.DiagnoseTargetDocument{storage}, 4), time.Time{},
			"Your internet connection is working, but 4 devices are not responding.", "Check whether the devices are turned on.",
		},
	}
	for _, test := range tests {
		input := inputOf(t, &fakemac.Mac{})
		input.Now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
		input.SilentSince = test.since
		input.Diagnosis = &analysis.DiagnoseDocument{Cause: diagnosis.CauseTarget, Severity: diagnosis.SeverityDegraded, Location: diagnosis.LocationDestination, Targets: test.targets}
		card := New(input)
		if card.Headline != test.headline || card.Advice != test.advice || card.IsBroken {
			t.Errorf("got %q and %q, want %q and %q", card.Headline, card.Advice, test.headline, test.advice)
		}
		checkText(t, "the headline", card.Headline)
		checkText(t, "the advice", card.Advice)
	}
	// The advice of the LLM belongs to the headline without the time.
	input := inputOf(t, &fakemac.Mac{})
	input.Diagnosis = &analysis.DiagnoseDocument{
		Cause: diagnosis.CauseTarget, Severity: diagnosis.SeverityDegraded, Targets: []analysis.DiagnoseTargetDocument{website("Web.GitHub", diagnosis.StateDown)},
	}
	const advice = "Look at the status page of GitHub."
	input.Recommendations = map[string]Recommendation{New(input).Headline: {Text: advice}}
	input.SilentSince = noon.Add(-time.Hour)
	if card := New(input); card.Advice != advice {
		t.Errorf("got the advice %q, want the one of the LLM", card.Advice)
	}
}

func TestLines(t *testing.T) {
	ofCompany := recordOf(repair.DisconnectVPN, repair.StateUndone, repair.ReasonAsked, 0)
	ofCompany.Origin = repair.OriginCompany
	tests := map[string]repair.Record{
		"Deriba restarted Wi-Fi. The connection returned after 14 seconds.":                                                     recordOf(repair.RestartWiFi, repair.StateDone, "", 0),
		"Deriba tried to restart Wi-Fi. The repair did not solve the problem. The settings of your Mac are the same as before.": recordOf(repair.RestartWiFi, repair.StateNotDone, repair.ReasonDidNotHelp, 0),
		"Deriba disconnected the VPN. You undid the repair.":                                                                    recordOf(repair.DisconnectVPN, repair.StateUndone, repair.ReasonAsked, 0),
		"Deriba disconnected the VPN. You or your company undid the repair.":                                                    ofCompany,
		"Deriba changed the DNS server. Deriba restored your previous setting, which is working again.":                         recordOf(repair.ChangeNameServer, repair.StateUndone, repair.ReasonOldWayWorks, 0),
		"Deriba turned off IPv6. " + wordsOfRepairs[repair.TurnOffIPv6].done:                                                    recordOf(repair.TurnOffIPv6, repair.StateDone, "", 0),
		"Deriba turned on Wi-Fi. The internet connection did not return within a minute.":                                       recordOf(repair.TurnOnWiFi, repair.StateDone, repair.ReasonStays, 0),
		"Deriba turned on Wi-Fi. " + wordsOfRepairs[repair.TurnOnWiFi].done:                                                     recordOf(repair.TurnOnWiFi, repair.StateDone, repair.ReasonInterrupted, 0),
		"Deriba is restarting Wi-Fi.": recordOf(repair.RestartWiFi, repair.StateWorking, "", 0),
	}
	for want, record := range tests {
		if got := Line(record); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestSentencesOfRules(t *testing.T) {
	const asksAlways, asksOtherwise = "Deriba asks for your permission before all repairs.", "Deriba asks for your permission before all other repairs."
	var everyRepair []repair.ID
	var prohibitions []string
	for _, entry := range repair.Table {
		everyRepair = append(everyRepair, entry.ID)
		prohibitions = append(prohibitions, SentenceOfProhibition(entry.ID))
	}
	tests := map[string]struct {
		company repair.CompanyRules
		rules   repair.Rules
		want    []string
	}{
		"no decision":     {repair.CompanyRules{Level: repair.LevelAlone}, repair.Rules{}, []string{asksAlways}},
		"a prohibition":   {repair.CompanyRules{Level: repair.LevelAlone}, repair.Rules{Never: []repair.ID{repair.DisconnectVPN}}, []string{"Deriba must never disconnect the VPN.", asksAlways}},
		"a permission":    {repair.CompanyRules{Level: repair.LevelAlone}, repair.Rules{Alone: []repair.ID{repair.TurnOffIPv6}}, []string{"Deriba may turn off IPv6 automatically.", asksOtherwise}},
		"only advice":     {repair.CompanyRules{IsManaged: true, Level: repair.LevelAdvise}, repair.Rules{}, []string{"Your company does not allow Deriba to make repairs. Deriba explains how you can solve problems yourself."}},
		"no repairs left": {repair.CompanyRules{Level: repair.LevelAlone}, repair.Rules{Never: everyRepair}, prohibitions},
	}
	for name, test := range tests {
		path := t.TempDir() + "/repairs.json"
		err := test.rules.Write(path)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := repair.ReadRules(path, test.company)
		if err != nil {
			t.Fatal(err)
		}
		if got := SentencesOfRules(rules, noon); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}

func TestAFailedRepairDoesNotHideAWorkingConnection(t *testing.T) {
	works := inputOf(t, &fakemac.Mac{})
	works.Records = []repair.Record{recordOf(repair.RestartWiFi, repair.StateNotDone, repair.ReasonDidNotHelp, 120)}
	card := New(works)
	if card.State != StateQuiet || card.IsBroken || card.Headline != wordsOfCauses[diagnosis.CauseNone].headline {
		t.Errorf("got the state %s and the headline %q", card.State, card.Headline)
	}
}

func TestADateInAnotherYear(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	tests := map[string]time.Time{
		"January 14, 08:00":        time.Date(2027, 1, 14, 8, 0, 0, 0, time.Local),
		"November 26, 2027, 08:00": time.Date(2027, 11, 26, 8, 0, 0, 0, time.Local),
	}
	for want, moment := range tests {
		if got := DayAndTime(moment, now); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
