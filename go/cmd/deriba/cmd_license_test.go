package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/license"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// sellLicenses configures this build to check licenses and returns a valid key.
func sellLicenses(t *testing.T) (key string) {
	t.Helper()
	var vector struct {
		PublicKey string `json:"public_key_base64"`
		Key       string `json:"key"`
	}
	err := json.Unmarshal([]byte(readFile(t, filepath.Join("..", "..", "internal", "license", "testdata", "vector.json"))), &vector)
	if err != nil {
		t.Fatal(err)
	}
	oldKey, oldWebsite, oldProfile, oldPlace := licensePublicKey, website, readProfile, systemPlaceOfMac
	t.Cleanup(func() {
		licensePublicKey, website, readProfile, systemPlaceOfMac = oldKey, oldWebsite, oldProfile, oldPlace
	})
	licensePublicKey, website, readProfile = vector.PublicKey, "example.com", profileWith("")
	missing := filepath.Join(t.TempDir(), "missing")
	systemPlaceOfMac = func() systemPlace { return systemPlace{recorderFile: missing} }
	return vector.Key
}

func trialPath(home string) string {
	return filepath.Join(home, ".local", "state", "deriba", "trial.json")
}

// endTrial stores a trial that started 15 days ago.
func endTrial(t *testing.T, home string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(trialPath(home)), 0o700)
	if err == nil {
		content := fmt.Sprintf(`{"began_unix_seconds":[%d]}`, time.Now().AddDate(0, 0, -15).Unix())
		err = os.WriteFile(trialPath(home), []byte(content), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func licenseOf(t *testing.T, home string) licenseDocument {
	t.Helper()
	result := runCLI(t, home, "license", "--json")
	requireSuccess(t, result)
	requireDocumentedForm(t, result.stdout, "json.md", "`deriba license`", 0)
	var document licenseDocument
	decodeDocument(t, result, &document)
	return document
}

// The errors end with these sentences. The cards and `deriba license` add a period.
const whatToDo = "The full version costs $19.99 once at https://example.com/buy/. " +
	"After the payment, run `deriba license add KEY` with the license key that you receive by e-mail"

func TestTheStatesOfTheLicense(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	endTrial(t, home)
	if document := licenseOf(t, home); document.State != "unlimited" || len(document.Locked) > 0 {
		t.Errorf("a build without a key has limits: %+v", document)
	}
	requireContains(t, runCLI(t, home, "license").stdout, "This build of Deriba includes all features and does not require a license.")

	key := sellLicenses(t)
	website = ""
	if document := licenseOf(t, home); document.State != "unlimited" {
		t.Errorf("a build without a shop has limits: %+v", document)
	}
	website = "example.com"
	document := licenseOf(t, home)
	if document.State != "expired" || document.TrialEndsUnixSeconds > time.Now().Unix() || !slices.Equal(document.Locked, []string{"history", "report", "automatic", "box"}) {
		t.Errorf("got %+v after the trial", document)
	}
	requireContains(t, runCLI(t, home, "license").stdout, "Your trial ended on ", whatToDo+".\n")

	refused := runCLI(t, home, "license", "add", key+"x")
	if refused.exitCode != exitFailure || licenseOf(t, home).State != "expired" {
		t.Errorf("a wrong license was stored: %+v", refused)
	}
	requireContains(t, refused.stderr, "Deriba did not store the license: ", "Copy the whole key")
	const added = "You now have the full version of Deriba, which was purchased with the e-mail address anna@example.com."
	requireContains(t, runWithInput(home, key+"\n", "license", "add", "-").stdout, added)
	requireContains(t, runCLI(t, home, "license", "add", key[:40], key[40:]).stdout, added)
	document = licenseOf(t, home)
	if document.State != "licensed" || document.Email != "anna@example.com" || document.TrialEndsUnixSeconds != 0 || len(document.Locked) > 0 {
		t.Errorf("got %+v with a license", document)
	}
	requireContains(t, runCLI(t, home, "license").stdout, "You have the full version of Deriba, which was purchased with the e-mail address anna@example.com.")

	err := os.WriteFile(filepath.Join(home, ".config", "deriba", "license"), []byte("damaged"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	requireContains(t, runCLI(t, home, "license").stdout, "You can use all features, but Deriba cannot read the license")

	licensePublicKey = ""
	if result := runCLI(t, home, "license", "add", key); result.exitCode != exitFailure || !strings.Contains(result.stderr, "Deriba did not store the license, because this build includes all features") {
		t.Errorf("got %+v from a build without limits", result)
	}
}

// The trial must not start while all functions are available for another reason. Its 14 days would otherwise
// pass before the user needs them.
func TestNoTrialBeginsWhileEverythingWorks(t *testing.T) {
	server := startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	home := t.TempDir()
	starts := func(state license.State) {
		t.Helper()
		requireSuccess(t, runCLI(t, home, "tend"))
		if document := licenseOf(t, home); document.State != state {
			t.Errorf("got %+v, want the state %s", document, state)
		}
		if _, err := os.Stat(trialPath(home)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a trial began in the state %s (%v)", state, err)
		}
	}
	starts(license.StateUnlimited)
	key := sellLicenses(t)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	starts(license.StateCompany)
	requireSuccess(t, runCLI(t, home, "disconnect"))
	requireSuccess(t, runCLI(t, home, "license", "add", key))
	starts(license.StateLicensed)
}

func TestTheTrialBeginsWithTheRecorderOrTheApp(t *testing.T) {
	sellLicenses(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	for _, start := range [][]string{{"tend"}, {"license", "--json"}} {
		home := t.TempDir()
		for _, arguments := range [][]string{nil, {"log"}, {"tend", "--until-done"}, {"outages", "--report"}, {"ask", "why?"}} {
			result := runCLI(t, home, arguments...)
			if strings.Contains(result.stdout+result.stderr, "full version") {
				t.Errorf("deriba %q needs a license before the trial: %+v", arguments, result)
			}
		}
		if _, err := os.Stat(trialPath(home)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the trial began before the first start (%v)", err)
		}
		requireSuccess(t, runCLI(t, home, start...))
		began := readFile(t, trialPath(home))
		document := licenseOf(t, home)
		if left := time.Until(time.Unix(document.TrialEndsUnixSeconds, 0)); document.State != "trial" || len(document.Locked) > 0 || left > 14*24*time.Hour || left < 14*24*time.Hour-time.Minute {
			t.Errorf("deriba %q: got %+v, want a trial of 14 days", start, document)
		}
		if readFile(t, trialPath(home)) != began {
			t.Errorf("the trial began twice")
		}
	}
}

func TestAfterTheTrialDeribaAsksBeforeEachRepair(t *testing.T) {
	key := sellLicenses(t)
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "answer", "harmless", "yes"))
	restart, _ := repair.Find(repair.RestartWiFi)
	repairsAlone := func() bool { return openTestDesk(t, home).rules.AllowsAlone(restart, time.Now()) }
	if !repairsAlone() {
		t.Error("Deriba repairs nothing alone before the trial")
	}
	endTrial(t, home)
	if repairsAlone() {
		t.Error("Deriba repairs alone after the trial")
	}
	requireContains(t, runCLI(t, home).stdout, "Run `deriba fix` to make this repair.")
	requireContains(t, askForCard(t, home, "what did I allow?").Headline, "Deriba asks for your permission before all repairs.")
	// This command also writes the rules.
	requireSuccess(t, runCLI(t, home, "fix"))
	if len(mac.ChangeCommands()) == 0 {
		t.Error("the repair by click needs a license")
	}
	requireSuccess(t, runCLI(t, home, "license", "add", key))
	if !repairsAlone() {
		t.Error("the person has to answer again after the payment")
	}
}

func TestNobodyIsAskedForALockedRepair(t *testing.T) {
	sellLicenses(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	question := func() *card.Question {
		desk := openTestDesk(t, home)
		input, err := desk.look(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		input.RecorderIsOff = false
		return desk.newCard(input).Question
	}
	if asked := question(); asked == nil || asked.About != card.AboutHarmless {
		t.Errorf("got the question %+v during the trial, want the one of the first start", asked)
	}
	endTrial(t, home)
	if asked := question(); asked != nil {
		t.Errorf("got the question %q, although a yes changes nothing", asked.Text)
	}
	for _, question := range []string{"harmless", "restart_wifi"} {
		refused := runCLI(t, home, "answer", question, "yes")
		if refused.exitCode != exitFailure || !strings.Contains(refused.stderr, "automatic repairs require the full version of Deriba. "+whatToDo) {
			t.Errorf("%s: got %+v", question, refused)
		}
		requireSuccess(t, runCLI(t, home, "answer", question, "no"))
	}
	requireSuccess(t, runCLI(t, home, "answer", "continue", "yes"))
	requireSuccess(t, runCLI(t, home, "answer", card.AboutOffer+"restart_wifi", "yes"))
}

func TestTheBoxAfterTheTrial(t *testing.T) {
	key := sellLicenses(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your Wi-Fi was weak.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	endTrial(t, home)
	locked := askForCard(t, home, "why was it slow?")
	if fake.questions > 0 || locked.Headline != "Asking questions in your own words requires the full version of Deriba." || locked.Tip != whatToDo+"." || locked.TipKind != card.TipLicense {
		t.Errorf("%d questions and the card %+v", fake.questions, locked)
	}
	for _, order := range []string{"undo", "fix it", "pause until Monday", "continue", "never restart the wifi", "what did I allow?"} {
		if answer := askForCard(t, home, order); answer.TipKind != "" || strings.Contains(answer.Headline, "full version") {
			t.Errorf("the order %q needs a license: %+v", order, answer)
		}
	}
	requireSuccess(t, runCLI(t, home, "license", "add", key))
	if answer := askForCard(t, home, "why was it slow?"); answer.Headline != fake.choice.Answer || fake.questions != 1 {
		t.Errorf("%d questions and the card %+v with a license", fake.questions, answer)
	}
}

// The App Store sells the full version of its app, so its deriba does not check a license. The app reports that
// a purchase is missing, and the user must still be able to remove a rule.
func TestTheBoxOfTheAppStoreWithoutAPurchase(t *testing.T) {
	home := computerWithProblems().install(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your Wi-Fi was weak.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	ask := func(text string) card.Card {
		t.Helper()
		result := runCLI(t, home, "ask", "--json", "--unlicensed", "--", text)
		requireSuccess(t, result)
		var answer card.Card
		decodeDocument(t, result, &answer)
		return answer
	}
	for text, function := range map[string]string{
		"why was it slow?": "Asking questions in your own words", "report": "The report for your internet provider",
	} {
		// Apple does not permit a price or a reference to another shop here.
		if answer := ask(text); answer.Headline != function+" requires the full version of Deriba." || answer.Tip != "" || answer.TipKind != card.TipLicense || answer.Copy != nil || len(answer.Why) > 0 {
			t.Errorf("%q: got the card %+v", text, answer)
		}
	}
	if fake.questions > 0 {
		t.Errorf("an LLM received %d questions", fake.questions)
	}
	ask("never touch the VPN")
	if rules := openTestDesk(t, home).rules; rules.Offers(repair.DisconnectVPN) {
		t.Error("the rule was not stored")
	}
	if answer := ask("allow the VPN again"); answer.TipKind != "" || !openTestDesk(t, home).rules.Offers(repair.DisconnectVPN) {
		t.Errorf("the rule was not removed: %+v", answer)
	}
	if answer := askForCard(t, home, "why was it slow?"); answer.Headline != fake.choice.Answer {
		t.Errorf("got the card %+v with a purchase", answer)
	}
}

// The website sells the full version only for the Mac, and wiki/install.md states that Linux does not require
// a license.
func TestOnlyTheReleaseForTheMacChecksTheLicense(t *testing.T) {
	before, macos, found := strings.Cut(readFile(t, "../../../.github/workflows/release.yml"), "\n  macos:")
	if !found || strings.Contains(before, "DERIBA_LICENSE_PUBLIC_KEY") {
		t.Error("the archives for Linux get the key of the license, or the job macos is missing")
	}
	requireContains(t, macos, "DERIBA_LICENSE_PUBLIC_KEY: ${{ vars.", "DERIBA_WEBSITE: ${{ vars.")
}

// After the trial, `deriba license` refers to this help text.
func TestTheHelpNamesEverythingThatALicenseUnlocks(t *testing.T) {
	help := strings.Join(strings.Fields(runCLI(t, t.TempDir(), "help", "license").stdout), " ")
	requireContains(t, help, "questions in your own words", "automatic explanations of problems by Claude or ChatGPT", "automatic repairs",
		"the report for your internet provider", "measurements older than 24 hours")
}

func TestTheReportAfterTheTrial(t *testing.T) {
	key := sellLicenses(t)
	home := computerWithProblems().install(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	endTrial(t, home)
	locked := runCLI(t, home, "outages", "--report")
	if locked.exitCode != exitFailure || locked.stdout != "" || locked.stderr != "deriba: the report for your internet provider requires the full version of Deriba. "+whatToDo+"\n" {
		t.Errorf("got %+v", locked)
	}
	if answer := askForCard(t, home, "report"); answer.TipKind != card.TipLicense || answer.Copy != nil || answer.Headline != "The report for your internet provider requires the full version of Deriba." {
		t.Errorf("got the card %+v", answer)
	}
	text, _ := connectToMCP(t, home)("write_report", nil)
	requireContains(t, text, "requires the full version of Deriba. "+whatToDo)
	for _, arguments := range [][]string{{"outages"}, {"outages", "--json"}} {
		result := runCLI(t, home, arguments...)
		requireSuccess(t, result)
		if strings.Contains(result.stdout+result.stderr, "full version") {
			t.Errorf("deriba %q advertises: %+v", arguments, result)
		}
	}
	requireSuccess(t, runCLI(t, home, "license", "add", key))
	requireContains(t, runCLI(t, home, "outages", "--report").stdout, titleOfReport)
}

func TestTheAdviceAfterTheTrialCostsNothing(t *testing.T) {
	key := sellLicenses(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Call your provider.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	desk := openTestDesk(t, home)
	endTrial(t, home)
	for _, want := range []int{0, 1} {
		err := desk.recommend(context.Background())
		if err != nil || fake.questions != want {
			t.Errorf("Deriba asked %d questions, want %d (%v)", fake.questions, want, err)
		}
		requireSuccess(t, runCLI(t, home, "license", "add", key))
	}
}

func TestACompanyNeedsNoLicense(t *testing.T) {
	server := startTestCompany(t)
	sellLicenses(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your Wi-Fi was weak.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	endTrial(t, home)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	contactOnce(t, newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) }))
	server.Close()
	_, err := newCompanyContact(openTestDesk(t, home), func(error) {}).once(t.Context())
	if err == nil {
		t.Fatal("the server still answers")
	}
	if document := licenseOf(t, home); document.State != "company" || len(document.Locked) > 0 {
		t.Errorf("got %+v without an answer of the server", document)
	}
	requireContains(t, runCLI(t, home, "license").stdout, "You can use all features without a license while this computer is connected to your company.")
	restart, _ := repair.Find(repair.RestartWiFi)
	if !openTestDesk(t, home).rules.AllowsAlone(restart, time.Now()) {
		t.Error("Deriba repairs nothing alone in a company")
	}
	if askForCard(t, home, "why was it slow?"); fake.questions != 1 {
		t.Error("the box is locked in a company")
	}
	requireSuccess(t, runCLI(t, home, "disconnect"))
	if document := licenseOf(t, home); document.State != "expired" {
		t.Errorf("got %+v after the company", document)
	}
}
