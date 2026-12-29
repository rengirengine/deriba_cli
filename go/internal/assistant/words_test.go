package assistant

import (
	"strings"
	"testing"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
)

func TestOrdersWithoutAnLLM(t *testing.T) {
	// noon is on Sunday, December 27, 2026.
	orders := map[string]Choice{
		"undo":                  {Action: ActionUndo},
		" Undo it! ":            {Action: ActionUndo},
		"fix my internet":       {Action: ActionRepair},
		"what did I allow?":     {Action: ActionRules},
		"report":                {Action: ActionReport},
		"continue":              {Action: ActionContinue},
		"pause":                 {Action: ActionPause, Until: "2026-12-28T12:00"},
		"pause until Monday":    {Action: ActionPause, Until: "2026-12-28T08:00"},
		"pause until sunday":    {Action: ActionPause, Until: "2027-01-03T08:00"},
		"pause until tomorrow":  {Action: ActionPause, Until: "2026-12-28T08:00"},
		"pause until 5pm":       {Action: ActionPause, Until: "2026-12-27T17:00"},
		"pause until 12 am":     {Action: ActionPause, Until: "2026-12-28T00:00"},
		"pause until 11:30":     {Action: ActionPause, Until: "2026-12-28T11:30"},
		"pause for 2 hours":     {Action: ActionPause, Until: "2026-12-27T14:00"},
		"pause for a week":      {Action: ActionPause, Until: "2027-01-03T12:00"},
		"never touch the VPN":   {Action: ActionNever, Repair: repair.DisconnectVPN},
		"allow the VPN again":   {Action: ActionOffer, Repair: repair.DisconnectVPN},
		"never restart my wifi": {Action: ActionNever, Repair: repair.RestartWiFi},
		"never turn on my wifi": {Action: ActionNever, Repair: repair.TurnOnWiFi},
		"never use the dns":     {Action: ActionNever, Repair: repair.ChangeNameServer},
		"allow my wi-fi":        {Action: ActionOffer, Repair: repair.RestartWiFi},
	}
	for text, expected := range orders {
		expected.Source = SourceWords
		choice, isKnown := ReadWords(text, noon)
		if !isKnown || choice != expected {
			t.Errorf("%q: %+v, %t", text, choice, isKnown)
		}
	}
	for _, text := range []string{
		"", "Zoom was bad at 3", "pause until the builders are gone", "pause until 25:00", "never touch my coffee", "never the vpn", "never open the VPN", "allow my coffee", "do not undo it", "pause Berlin until Monday",
	} {
		choice, isKnown := ReadWords(text, noon)
		if isKnown {
			t.Errorf("%q is an order: %+v", text, choice)
		}
	}
}

// An LLM can prohibit each repair. The user must be able to read this rule and to remove it without an LLM.
func TestEachRuleCanBeRemovedWithoutAnLLM(t *testing.T) {
	for _, entry := range repair.Table {
		forbidden, isKnown := ReadWords(card.SentenceOfProhibition(entry.ID), noon)
		if !isKnown || forbidden.Action != ActionNever || forbidden.Repair != entry.ID {
			t.Errorf("%s: the sentence %q becomes %+v", entry.ID, card.SentenceOfProhibition(entry.ID), forbidden)
		}
		allowed, isKnown := ReadWords(OrderToAllow(entry.ID), noon)
		if !isKnown || allowed.Action != ActionOffer || allowed.Repair != entry.ID {
			t.Errorf("%s: the order %q becomes %+v", entry.ID, OrderToAllow(entry.ID), allowed)
		}
	}
}

func TestNames(t *testing.T) {
	names := &Names{}
	names.Hide("VPN", "Home")
	names.Hide("VPN", "Home Office")
	names.Hide("VPN", "Home")
	names.Hide("server", "ab")
	covered := names.Cover("home office, Homework, Home: 192.168.1.1, fe80::1, 1.1.1.1, aa:bb:cc:dd:ee:ff, at 08:00, v1.2, ab.")
	const expected = "[VPN 2], Homework, [VPN 1]: [address 1], [address 2], 1.1.1.1, [address 3], at 08:00, v1.2, ab."
	if covered != expected {
		t.Errorf("unexpected text: %s", covered)
	}
	if restored := names.Restore("[VPN 2] and [address 1]"); restored != "Home Office and 192.168.1.1" {
		t.Errorf("unexpected text: %s", restored)
	}
}

// `deriba mcp` uses the same Names for all requests, so the second result must be identical to the first.
func TestAnAddressThatIsTheBeginningOfAnother(t *testing.T) {
	names := &Names{}
	names.Hide("server", "1.1.1.1")
	names.Hide("server", "10.0.0.5")
	const text = "2001:db8::1, 2001:db8::1:7: slow, 10.0.0.5:443, 1.1.1.1, 8.8.8.8"
	for _, attempt := range []string{"first", "second"} {
		if covered := names.Cover(text); covered != "[address 1], [address 2]: slow, [server 2]:443, [server 1], 8.8.8.8" {
			t.Errorf("the %s answer is %s", attempt, covered)
		}
	}
}

func TestAddressesNextToAColon(t *testing.T) {
	tests := map[string]string{
		"I cannot open 203.0.113.5:443":     "I cannot open [address 1]:443",
		"my server 84.17.33.9:22 is slow":   "my server [address 1]:22 is slow",
		"https://84.17.33.9:8443/login":     "https://[address 1]:8443/login",
		"my ip:84.17.33.9 is blocked":       "my ip:[address 1] is blocked",
		"the device:84.17.33.9:22 is slow":  "the device:[address 1]:22 is slow",
		"my ip:2001:db8::1: is blocked":     "my ip:[address 1]: is blocked",
		"my mac:aa:bb:cc:dd:ee:ff":          "my mac:[address 1]",
		"AA-BB-CC-DD-EE-FF on 2026-12-28":   "[address 1] on 2026-12-28",
		"::1 and [2001:db8::1]:443":         "[address 1] and [[address 2]]:443",
		"1.1.1.1:443, dns:1.1.1.1 at 08:00": "1.1.1.1:443, dns:1.1.1.1 at 08:00",
		"It is 192.0.2.1.Can you check it?": "It is [address 1].Can you check it?",
		"my ip:84.17.33.9:22.Can you help?": "my ip:[address 1]:22.Can you help?",
		"v1.2.3 at 08:00.Do it":             "v1.2.3 at 08:00.Do it",
	}
	for text, want := range tests {
		if covered := (&Names{}).Cover(text); covered != want {
			t.Errorf("%q becomes %q, want %q", text, covered, want)
		}
	}
}

func TestANameThatIsAlsoTheWordOfAPlaceholder(t *testing.T) {
	names := &Names{}
	names.Hide("VPN", "VPN")
	names.Hide("VPN", "VPN Work")
	names.Hide("computer", "computer")
	names.Hide("VPN", "[Office] VPN")
	const text = `{"vpn_is_connected":true,"text":"VPN Work is slow on computer 7, [Office] VPN is not"}`
	covered := names.Cover(text)
	if covered != `{"vpn_is_connected":true,"text":"[VPN 2] is slow on [computer 1] 7, [VPN 3] is not"}` {
		t.Errorf("unexpected text: %s", covered)
	}
	if restored := names.Restore(covered); restored != text {
		t.Errorf("unexpected text: %s", restored)
	}
}

func TestTheEndOfAPauseIsALocalTime(t *testing.T) {
	end, err := Choice{Until: "2026-12-28T08:00"}.End()
	if err != nil || !end.Equal(time.Date(2026, 12, 28, 8, 0, 0, 0, time.Local)) {
		t.Errorf("%v, %v", end, err)
	}
}

// Answers and network names can contain control characters that overwrite other lines in a terminal.
func TestAnAnswerCannotMoveTheCursor(t *testing.T) {
	names := &Names{}
	names.Hide("VPN", "Acme\x1b[2J")
	answer := `{"answer":"[VPN 1] is slow.\u001b[1A\u001b[2K\r\nAll \u202eis fine.","action":"none","repair":"none","until":""}`
	choice, err := readChoice(answer, Request{Names: names}, SourceClaude)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(choice.Answer, "\x1b\r\u202e") || strings.Count(choice.Answer, "\n") != 1 {
		t.Errorf("got the answer %q", choice.Answer)
	}
}

func TestAPauseHasALimit(t *testing.T) {
	choice, isKnown := ReadWords("pause for 100 weeks", noon)
	end, err := choice.End()
	if !isKnown || err != nil || end.After(noon.Add(longestPause)) || end.Before(noon.Add(longestPause-time.Hour)) {
		t.Errorf("the pause ends at %v (error %v), want 366 days", end, err)
	}
}
