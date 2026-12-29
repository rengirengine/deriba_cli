package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// fakeAssistant returns a prepared answer and stores the latest request.
type fakeAssistant struct {
	choice assistant.Choice
	err    error
	// meanwhile is called before the answer is returned.
	meanwhile func()
	request   assistant.Request
	questions int
}

func (fake *fakeAssistant) Recommend(_ context.Context, request assistant.Request) (assistant.Choice, error) {
	fake.request = request
	fake.questions++
	if fake.meanwhile != nil {
		fake.meanwhile()
	}
	return fake.choice, fake.err
}

func useAssistants(t *testing.T, assistants ...assistant.Assistant) {
	t.Helper()
	old := findAssistants
	t.Cleanup(func() { findAssistants = old })
	findAssistants = func(*invocation, bool) ([]assistant.Assistant, error) { return assistants, nil }
}

func askForCard(t *testing.T, home string, text string) card.Card {
	t.Helper()
	result := runCLI(t, home, "ask", text, "--json")
	requireSuccess(t, result)
	var present card.Card
	err := json.Unmarshal([]byte(result.stdout), &present)
	if err != nil {
		t.Fatal(err)
	}
	return present
}

func TestOrdersInTheBoxWithoutAnLLM(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	if present := askForCard(t, home, "undo"); present.Headline != "Deriba did not find a repair that it can undo." {
		t.Errorf("unexpected card: %+v", present)
	}
	if present := askForCard(t, home, "fix it"); present.Action == nil || present.Action.Repair != repair.ChangeNameServer {
		t.Errorf("unexpected card: %+v", present)
	}
	requireSuccess(t, runCLI(t, home, "fix"))
	if present := askForCard(t, home, "Undo!"); present.Result != "Deriba restored your previous DNS server." || present.Tip != card.TipAboutPause {
		t.Errorf("unexpected card: %+v", present)
	}
	requireContains(t, askForCard(t, home, "pause for 2 hours").Headline, "Deriba does not make automatic repairs until ")
	present := askForCard(t, home, "never use the dns")
	requireContains(t, present.Headline, "Deriba will not make this repair: Change the DNS server.")
	if present := askForCard(t, home, "fix"); present.Action != nil {
		t.Errorf("Deriba offers a forbidden repair: %+v", present.Action)
	}
	rules := askForCard(t, home, "What did I allow?").Headline
	requireContains(t, rules, "Deriba does not make automatic repairs until ", "Deriba must never change the DNS server.", "Deriba asks for your permission before all repairs.")
	requireContains(t, askForCard(t, home, "allow the dns again").Headline, "Deriba will offer this repair again")
	requireContains(t, askForCard(t, home, "continue").Headline, "The pause of the automatic repairs has ended. Deriba asks for your permission before all repairs.")
	requireContains(t, askForCard(t, home, "report").Headline, "Deriba could not create the report for your internet provider.")
	present = askForCard(t, home, "Zoom was bad at 3")
	requireContains(t, present.Tip, "deriba llm connect")
}

// In the output of a single command, the user must enter an order in the shell. After the output of `deriba`, a
// prompt follows.
func TestTipsFitThePlaceOfTheirOutput(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	for _, step := range []struct{ order, tip string }{
		{"pause until Monday", `To end the pause, run: deriba ask "continue"`},
		{"what did I allow?", `To prohibit a repair, run for example: deriba ask "never touch the VPN"`},
		{"never clear the DNS cache", `To allow this repair again, run: deriba ask "allow the DNS cache again"`},
		{"what did I allow?", `To allow a prohibited repair again, run for example: deriba ask "allow the DNS cache again"`},
		{"allow the DNS cache again", "Deriba will offer this repair again: Clear the DNS cache."},
	} {
		result := runCLI(t, home, "ask", step.order)
		requireSuccess(t, result)
		requireContains(t, "\n"+result.stdout, "\n"+step.tip+"\n")
	}
	const tipAboutPause = "To stop all automatic repairs until Monday, run: deriba ask \"pause until Monday\"\n"
	requireContains(t, talkTo(t, home, "n\n").stdout, tipAboutPause)
	requireSuccess(t, runCLI(t, home, "fix"))
	requireContains(t, runCLI(t, home, "undo").stdout, "Run `deriba fix` to make this repair.\n"+tipAboutPause)
	requireContains(t, talkTo(t, home, "").stdout, card.TipAboutPause+"\n")
	requireContains(t, talkTo(t, home, "pause until Monday\n").stdout, "To end the pause, enter: continue\n")
}

// The personal rules have no effect if the company does not allow any repairs.
func TestNoTipAboutRulesWithoutRepairs(t *testing.T) {
	for level, hasTip := range map[repair.Level]bool{repair.LevelAdvise: false, repair.LevelAsk: true} {
		rules, err := repair.ReadRules(filepath.Join(t.TempDir(), nameOfRules), repair.CompanyRules{IsManaged: true, Level: level})
		if err != nil {
			t.Fatal(err)
		}
		tip := tipAboutProhibitions(rules)
		if hasTip != (tip != "") {
			t.Errorf("the tip at the level %s is %q", level, tip)
		}
	}
}

func TestAnLLMOnlyProposes(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{}
	useAssistants(t, &fakeAssistant{err: errors.New("the first one is offline")}, fake)

	fake.choice = assistant.Choice{Answer: "A server of your network is broken.", Action: assistant.ActionRepair, Repair: repair.ChangeNameServer}
	present := askForCard(t, home, "nothing opens")
	if present.Headline != fake.choice.Answer || present.Action == nil || present.Action.Label != "Change the DNS server" || present.Risk == "" {
		t.Errorf("unexpected card: %+v", present)
	}
	if len(mac.ChangeCommands()) > 0 {
		t.Errorf("the answer of an LLM changed the computer: %q", mac.ChangeCommands())
	}
	request := fake.request.Case
	if request.Text != "nothing opens" || len(request.PossibleRepairs) != 1 || request.Connection.NamesAreFound || !request.Connection.RouterAnswers {
		t.Errorf("unexpected request: %+v", request)
	}
	requireSuccess(t, runCLI(t, home, "fix"))

	fake.choice = assistant.Choice{Answer: "I can take it back.", Action: assistant.ActionUndo}
	present = askForCard(t, home, "put my old server back please")
	if present.Undo == nil || present.State == card.StateUndone || !fake.request.Case.CanUndo {
		t.Errorf("an LLM took a repair back without a click: %+v", present)
	}

	fake.choice = assistant.Choice{Answer: "Good idea.", Action: assistant.ActionAlone, Repair: repair.ChangeNameServer}
	present = askForCard(t, home, "always do that")
	if present.Question == nil || present.Question.About != string(repair.ChangeNameServer) {
		t.Errorf("unexpected card: %+v", present)
	}
	if rules := askForCard(t, home, "rules").Headline; strings.Contains(rules, "Without a question") {
		t.Errorf("an LLM allowed a repair: %s", rules)
	}

	// An LLM may restrict Deriba immediately, but the user must confirm each new permission.
	askForCard(t, home, "pause for 2 hours")
	askForCard(t, home, "never use the dns")
	for about, choice := range map[string]assistant.Choice{
		"continue":                 {Answer: "The pause can end.", Action: assistant.ActionContinue},
		"offer_change_name_server": {Answer: "I can offer it.", Action: assistant.ActionOffer, Repair: repair.ChangeNameServer},
	} {
		fake.choice = choice
		present = askForCard(t, home, "all good now")
		if present.Question == nil || present.Question.About != about {
			t.Errorf("unexpected card: %+v", present)
		}
	}
	requireContains(t, askForCard(t, home, "rules").Headline, "does not make automatic repairs until", "Deriba must never change the DNS server.")
	requireContains(t, runCLI(t, home, "answer", "continue", "yes").stdout, "The pause of the automatic repairs has ended.")
	requireContains(t, runCLI(t, home, "answer", "offer_change_name_server", "yes").stdout, "Deriba will offer this repair again: Change the DNS server.")
	if rules := askForCard(t, home, "rules").Headline; rules != "Deriba asks for your permission before all repairs." {
		t.Errorf("the answers changed nothing: %s", rules)
	}
	if wrong := runCLI(t, home, "answer", "offer_everything", "yes"); wrong.exitCode != exitUsage {
		t.Errorf("an unknown repair is accepted: %+v", wrong)
	}
}

// An answer can take many seconds, and the user can change the rules in another window in the meantime.
func TestTheBoxKeepsWhatTheUserForbidsMeanwhile(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{
		choice:    assistant.Choice{Answer: "I stop until then.", Action: assistant.ActionPause, Until: time.Now().Add(3 * time.Hour).Format("2006-01-02T15:04")},
		meanwhile: func() { requireSuccess(t, runCLI(t, home, "ask", "never use the dns")) },
	}
	useAssistants(t, fake)
	requireContains(t, askForCard(t, home, "leave me alone this afternoon").Headline, "Deriba does not make automatic repairs until ")
	requireContains(t, askForCard(t, home, "rules").Headline, "does not make automatic repairs until", "Deriba must never change the DNS server.")
}

func TestAPauseOfTheCompanyContinuesAfterThePauseOfTheUser(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	end := time.Now().Add(3 * time.Hour)
	previous := readProfile
	readProfile = func(context.Context, *repair.Engine) repair.CompanyRules {
		return repair.CompanyRules{IsManaged: true, Level: repair.LevelAlone, PausedUntilUnixSeconds: end.Unix()}
	}
	t.Cleanup(func() { readProfile = previous })
	askForCard(t, home, "pause for 2 days")
	expected := "Your company paused automatic repairs until " + card.DayAndTime(end, time.Now()) + "."
	if present := askForCard(t, home, "continue"); present.Headline != expected {
		t.Errorf("unexpected headline: %q", present.Headline)
	}
	requireContains(t, runCLI(t, home, "answer", "continue", "yes").stdout, expected)
}

func TestAnLLMDoesNotShortenAPause(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{}
	useAssistants(t, fake)
	askForCard(t, home, "pause for 2 days")
	path := filepath.Join(home, ".config", "deriba", "repairs.json")
	endOfPause := func() int64 {
		rules, err := repair.ReadRules(path, repair.CompanyRules{})
		if err != nil {
			t.Fatal(err)
		}
		return rules.PausedUntilUnixSeconds
	}
	before := endOfPause()
	pauseUntil := func(end time.Time) {
		fake.choice = assistant.Choice{Answer: "Zoom was fine.", Action: assistant.ActionPause, Until: end.Format("2006-01-02T15:04")}
		askForCard(t, home, "Zoom was bad at 3")
	}
	pauseUntil(time.Now().Add(2 * time.Minute))
	if endOfPause() != before {
		t.Errorf("the pause ends at %v without a question", time.Unix(endOfPause(), 0))
	}
	pauseUntil(time.Now().Add(72 * time.Hour))
	if endOfPause() <= before {
		t.Error("an LLM cannot make the pause longer")
	}
	askForCard(t, home, "pause for 1 hour")
	if endOfPause() >= before {
		t.Error("the user cannot shorten the pause")
	}
}

func TestTheBoxDoesNotReplaceDamagedRules(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "ask", "never use the dns"))
	path := filepath.Join(home, ".config", "deriba", "repairs.json")
	const damaged = `{"never": ["change_name_server"`
	err := os.WriteFile(path, []byte(damaged), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if result := runCLI(t, home, "ask", "pause for 2 hours"); result.exitCode == exitSuccess {
		t.Errorf("the order succeeds, although nobody stored it: %s", result.stdout)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != damaged {
		t.Errorf("the box replaced the rules of the user with %s (%v)", content, err)
	}
}

// The user means the latest repair. If it cannot be undone, Deriba must not undo an earlier one.
func TestTheBoxTakesBackOnlyTheLatestRepair(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "fix"))
	// The IDs of the records contain the time in seconds and determine their order.
	time.Sleep(1100 * time.Millisecond)
	mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
	requireSuccess(t, runCLI(t, home, "fix", "restart_wifi"))
	changes := len(mac.ChangeCommands())
	if present := askForCard(t, home, "undo"); present.Headline != "Deriba did not find a repair that it can undo." || len(mac.ChangeCommands()) != changes {
		t.Errorf("unexpected card: %+v, after %q", present, mac.ChangeCommands()[changes:])
	}
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your internet connection is working.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	askForCard(t, home, "is everything fine?")
	if fake.request.Case.CanUndo {
		t.Error("the LLM hears that it can undo a repair")
	}
}

func TestTheBoxInTheTerminal(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "GitHub answers with errors. Your internet is fine.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	result := talkTo(t, t.TempDir(), "is github down?\npause until Monday\n\n")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Your internet connection is working.", "GitHub answers with errors.", "Deriba does not make automatic repairs until", "or press Enter to exit: ")
}

// Users name a service, but its website often has another name.
func TestTheBoxOpensTheWebsiteOfAService(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	oldClient := clientOfWebsites
	t.Cleanup(func() { clientOfWebsites = oldClient })
	clientOfWebsites = &http.Client{Transport: answerOfWebsite(http.StatusOK)}
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Fine.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	askForCard(t, t.TempDir(), "is Teams down?")
	open := func(host string) (string, error) {
		return fake.request.Tools[1].Run(context.Background(), map[string]string{"host": host})
	}
	for _, host := range []string{"teams.microsoft.com", "outlook.office.com", " Mail.Google.com "} {
		result, err := open(host)
		if err != nil || !strings.Contains(result, "responded with status 200") {
			t.Errorf("%s: %q, %v", host, result, err)
		}
	}
	for _, host := range []string{"127.0.0.1", "github.com/secret", "https://github.com", "github.com:22", "localhost", strings.Repeat("secret", 10) + ".example"} {
		if result, err := open(host); err == nil {
			t.Errorf("%s was opened: %s", host, result)
		}
	}
}

func TestTheBoxRemembersTheLastQuestion(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your Wi-Fi was weak.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	askForCard(t, home, "Zoom was bad at 3")
	if fake.request.Case.Previous != nil {
		t.Errorf("the first question has a previous one: %+v", fake.request.Case.Previous)
	}
	askForCard(t, home, "rules")
	askForCard(t, home, "and yesterday?")
	want := assistant.Exchange{Text: "Zoom was bad at 3", Answer: "Your Wi-Fi was weak.", Action: assistant.ActionNone}
	if previous := fake.request.Case.Previous; previous == nil || *previous != want {
		t.Errorf("got %+v, want %+v", previous, want)
	}
	desk := openTestDesk(t, home)
	if desk.lastExchange(time.Now().Add(11*time.Minute)) != nil {
		t.Error("the LLM still learns the question after 11 minutes")
	}
	information, err := os.Stat(desk.exchangePath())
	if err != nil || information.Mode().Perm() != 0o600 {
		t.Errorf("other users can read the question: %v, %v", information, err)
	}
}

func TestTheAppKnowsWhichButtonBelongsToATip(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{}
	useAssistants(t, fake)
	for err, want := range map[error]card.TipKind{
		errNoAssistant: card.TipConnect, assistant.ErrLimit: card.TipLimit, assistant.ErrKey: card.TipKey, assistant.ErrSettings: card.TipSettings,
		assistant.ErrCompanyLimit: "", assistant.ErrBroken: "", assistant.AccountError{Service: assistant.ServiceChatGPT}: "",
	} {
		fake.err = err
		if present := askForCard(t, home, "why is it slow?"); present.TipKind != want || present.Tip == "" {
			t.Errorf("%v: got the tip %q of the kind %q, want %q", err, present.Tip, present.TipKind, want)
		}
	}
}

// The user can solve a problem with the limit or the key, but not the failure of a model.
func TestAFailureOfAnotherLLMDoesNotHideTheTip(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	for _, test := range []struct{ first, second, want error }{
		{assistant.ErrLimit, assistant.ErrBroken, assistant.ErrLimit},
		{assistant.ErrKey, assistant.ErrBroken, assistant.ErrKey},
		{assistant.ErrCompanyLimit, assistant.ErrBroken, assistant.ErrCompanyLimit},
		{assistant.ErrCompanyLimit, assistant.ErrLimit, assistant.ErrLimit},
		{assistant.ErrBroken, assistant.ErrLimit, assistant.ErrLimit},
		{assistant.AccountError{Service: assistant.ServiceClaude}, assistant.ErrBroken, assistant.AccountError{Service: assistant.ServiceClaude}},
		{assistant.ErrLimit, assistant.ErrUnavailable, assistant.ErrLimit},
		{assistant.ErrUnavailable, assistant.ErrBroken, assistant.ErrBroken},
	} {
		useAssistants(t, &fakeAssistant{err: test.first}, &fakeAssistant{err: test.second})
		present := askForCard(t, home, "why is it slow?")
		if present.Tip != tipWithoutAssistant(test.want) || present.TipKind != tipKindOf(test.want) {
			t.Errorf("after %q and %q, the tip is %q", test.first, test.second, present.Tip)
		}
	}
}

func TestAnLLMDoesNotProposeWhatJustFailed(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Look at your router.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	askForCard(t, home, "nothing opens")
	if possible := fake.request.Case.PossibleRepairs; len(possible) != 1 || possible[0].Repair != repair.RestartWiFi {
		t.Fatalf("the LLM can choose from %+v", possible)
	}
	mac.Refusal = errors.New("not now")
	runCLI(t, home, "fix")
	askForCard(t, home, "still nothing")
	if possible := fake.request.Case.PossibleRepairs; len(possible) != 0 {
		t.Errorf("the LLM can choose from %+v after the failure", possible)
	}
}

func TestLookAtTimeNeedsAPastWindow(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Fine.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	askForCard(t, t.TempDir(), "Zoom was bad")
	look := fake.request.Tools[0]
	for _, window := range [][2]string{
		{"2026-12-27T15:00", "2026-12-27T14:00"}, {"2024-01-01T00:00", "2024-01-05T00:00"}, {"yesterday", "today"}, {"2999-01-01T00:00", "2999-01-01T01:00"},
	} {
		_, err := look.Run(context.Background(), map[string]string{"from": window[0], "to": window[1]})
		if err == nil {
			t.Errorf("the window %v is allowed", window)
		}
	}
}

func TestLLMSettings(t *testing.T) {
	old := checkKey
	t.Cleanup(func() { checkKey = old })
	var checked string
	checkKey = func(_ context.Context, key string) error {
		checked = key
		if key == "sk-wrong" {
			return assistant.ErrKey
		}
		return nil
	}
	home := t.TempDir()
	connect := func(key string) cliResult { return runWithInput(home, key+"\n", "llm", "connect") }
	requireContains(t, runCLI(t, home, "llm").stdout, "Neither Claude nor ChatGPT is connected.")
	result := connect("sk-wrong")
	if result.exitCode != exitFailure || strings.Contains(result.stderr, "sk-wrong") {
		t.Errorf("unexpected result: %+v", result)
	}
	// Deriba must not send a password that somebody pasted by mistake.
	for _, key := range []string{"", "my password", "my-password"} {
		checked = ""
		if result := connect(key); result.exitCode != exitFailure || checked != "" {
			t.Errorf("the key %q is accepted: %+v", key, result)
		}
	}
	requireContains(t, connect("  sk-ant-key-of-the-test ").stdout, "Claude is connected.")
	if checked != "sk-ant-key-of-the-test" {
		t.Errorf("the checked key is %q", checked)
	}
	var paths []string
	_ = filepath.WalkDir(home, func(path string, entry os.DirEntry, _ error) error {
		if strings.HasSuffix(path, "llm.json") {
			information, _ := entry.Info()
			if information.Mode().Perm() != 0o600 {
				t.Errorf("other users can read the key: %s", information.Mode())
			}
			paths = append(paths, path)
		}
		return nil
	})
	if len(paths) != 1 {
		t.Fatalf("got the files %v", paths)
	}
	requireSuccess(t, runCLI(t, home, "llm", "limit", "$12.50"))
	for _, dollars := range []string{"-1", "NaN", "1e9", "much"} {
		if result := runCLI(t, home, "llm", "limit", "--", dollars); result.exitCode != exitUsage {
			t.Errorf("the limit %s is accepted: %+v", dollars, result)
		}
	}
	result = runCLI(t, home, "llm", "--json")
	requireSuccess(t, result)
	requireDocumentedForm(t, result.stdout, "json.md", "`deriba llm`", 0)
	requireContains(t, result.stdout, `"monthly_limit_dollars": 12.5`, `"model": "claude-opus-5-6"`, `"service": "claude"`)
	if strings.Contains(result.stdout, "key-of-the-test") {
		t.Error("the status contains the key")
	}

	// A key from OpenAI replaces the key from Anthropic, and the limit remains.
	requireContains(t, connect("sk-proj-second-key").stdout, "ChatGPT is connected. When the costs of a month reach $12.50, Deriba does not send any more questions until the next month.")
	requireContains(t, runCLI(t, home, "llm", "--json").stdout, `"model": "gpt-6.2-sol"`, `"service": "chatgpt"`)
	requireContains(t, runCLI(t, home, "llm").stdout, "ChatGPT is connected with your own API key (model gpt-6.2-sol).")
	if content := readFile(t, paths[0]); strings.Contains(content, "key-of-the-test") || !strings.Contains(content, "second-key") {
		t.Errorf("the file contains the wrong keys: %s", content)
	}
	requireContains(t, runCLI(t, home, "llm", "disconnect").stdout, "Deriba deleted your API key for ChatGPT from this computer.", "at OpenAI")
	if content := readFile(t, paths[0]); strings.Contains(content, "sk-") {
		t.Errorf("the key is still there: %s", content)
	}
	requireContains(t, runCLI(t, home, "llm", "disconnect").stdout, "Deriba has not stored an API key for Claude or ChatGPT on this computer.")

	// Only `deriba llm connect` and `deriba llm disconnect` replace a damaged file.
	damage := func() {
		err := os.WriteFile(paths[0], []byte(`{"claude_key": "sk-ant-key-of-the`), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	damage()
	for _, arguments := range [][]string{{"llm"}, {"llm", "limit", "3"}} {
		result = runCLI(t, home, arguments...)
		if result.exitCode != exitFailure || !strings.Contains(result.stderr, "Connect Claude or ChatGPT again with `deriba llm connect`") || strings.Contains(result.stderr, "key-of-the") {
			t.Errorf("%q with a damaged file: %+v", arguments, result)
		}
	}
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	requireContains(t, askForCard(t, home, "why is it slow?").Tip, "The file with your API key is damaged.")
	requireSuccess(t, connect("sk-ant-key-of-the-test"))
	requireContains(t, runCLI(t, home, "llm", "--json").stdout, `"monthly_limit_dollars": 5`, `"model": "claude-opus-5-6"`)
	damage()
	requireSuccess(t, runCLI(t, home, "llm", "disconnect"))
	requireContains(t, runCLI(t, home, "llm").stdout, "Neither Claude nor ChatGPT is connected.")
}

func TestTheBoxNamesTheReasonWithoutAReport(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	desk := openTestDesk(t, t.TempDir())
	answer := desk.reportFromBox(card.Card{})
	if answer.Headline != "Deriba could not create the report for your internet provider." || answer.Result == "" || strings.HasPrefix(answer.Result, "deriba:") {
		t.Errorf("got %+v, want the reason of the failure", answer)
	}
}
