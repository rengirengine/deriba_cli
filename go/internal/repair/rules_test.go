package repair

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func mustFind(t *testing.T, id ID) Repair {
	t.Helper()
	repair, isKnown := Find(id)
	if !isKnown {
		t.Fatalf("%s is not in the table", id)
	}
	return repair
}

func TestRulesOfAnEmptyComputer(t *testing.T) {
	now := time.Now()
	rules, err := ReadRules(filepath.Join(t.TempDir(), "repairs.json"), CompanyRules{Level: LevelAlone})
	if err != nil || !rules.AsksAboutHarmless() {
		t.Fatalf("got the error %v and the question %v, want the question of the first start", err, rules.AsksAboutHarmless())
	}
	for _, repair := range Table {
		if rules.AllowsAlone(repair, now) {
			t.Errorf("%s may run alone before the user answered", repair.ID)
		}
		if !rules.Offers(repair.ID) {
			t.Errorf("%s is not offered", repair.ID)
		}
	}
	isAllowed := true
	rules.HarmlessAlone = &isAllowed
	for _, repair := range Table {
		if rules.AllowsAlone(repair, now) != repair.IsHarmless {
			t.Errorf("%s: only the harmless repairs may run alone after the first yes", repair.ID)
		}
	}
	rules.PausedUntilUnixSeconds = now.Add(time.Hour).Unix()
	if rules.AllowsAlone(mustFind(t, RestartWiFi), now) {
		t.Error("a repair may run alone during a pause")
	}
}

func TestQuestionAfterTheThirdYes(t *testing.T) {
	now := time.Now()
	rules := Rules{company: CompanyRules{Level: LevelAlone}}
	repair := mustFind(t, ChangeNameServer)
	for number := 1; number <= 3; number++ {
		if rules.AsksAboutAlone(repair, now) {
			t.Fatalf("the question came before the answer number %d", number)
		}
		rules.Agree(repair.ID)
	}
	if !rules.AsksAboutAlone(repair, now) {
		t.Fatal("the question did not come after the third yes")
	}
	refused := rules
	refused.DecideAlone(repair.ID, false)
	if refused.AsksAboutAlone(repair, now) || refused.AllowsAlone(repair, now) {
		t.Error("the user said no, but Deriba asks again or acts alone")
	}
	rules.DecideAlone(repair.ID, true)
	if rules.AsksAboutAlone(repair, now) || !rules.AllowsAlone(repair, now) {
		t.Error("the user said yes, but Deriba asks again or does not act alone")
	}
	vpn := mustFind(t, DisconnectVPN)
	for range 5 {
		rules.Agree(vpn.ID)
	}
	rules.Alone = append(rules.Alone, vpn.ID)
	if rules.AsksAboutAlone(vpn, now) || rules.AllowsAlone(vpn, now) {
		t.Error("Deriba must never disconnect a VPN alone, whatever the file contains")
	}
}

func TestCompanyRulesWin(t *testing.T) {
	now := time.Now()
	isAllowed := true
	mine := Rules{HarmlessAlone: &isAllowed, Alone: []ID{ChangeNameServer}}
	restart, change := mustFind(t, RestartWiFi), mustFind(t, ChangeNameServer)
	tests := map[string]struct {
		profile                      string
		offers, restarts, changesDNS bool
	}{
		"alone":          {`{"RepairLevel":"alone"}`, true, true, true},
		"ask":            {`{"RepairLevel":"ask"}`, true, false, false},
		"no level":       {`{}`, true, false, false},
		"advise":         {`{"RepairLevel":"advise"}`, false, false, false},
		"a wrong level":  {`{"RepairLevel":"everything"}`, false, false, false},
		"a damaged file": {`{`, false, false, false},
		"a wrong name":   {`{"RepairLevel":"alone","RepairsNever":["restart_wlan"]}`, false, false, false},
		"one forbidden":  {`{"RepairLevel":"alone","RepairsNever":["restart_wifi"]}`, false, false, true},
	}
	for name, test := range tests {
		rules := mine
		rules.company = parseCompanyRules([]byte(test.profile))
		if rules.Offers(restart.ID) != test.offers || rules.AllowsAlone(restart, now) != test.restarts || rules.AllowsAlone(change, now) != test.changesDNS {
			t.Errorf("%s: got %v, %v and %v", name, rules.Offers(restart.ID), rules.AllowsAlone(restart, now), rules.AllowsAlone(change, now))
		}
	}
	employee := Rules{company: parseCompanyRules([]byte(`{"RepairLevel":"alone"}`))}
	if employee.AsksAboutHarmless() || !employee.AllowsAlone(restart, now) {
		t.Error("a company that allows it must not need a click of the employee")
	}
}

func TestWriteRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deriba", "repairs.json")
	isAllowed := false
	company := CompanyRules{Level: LevelAlone}
	rules := Rules{HarmlessAlone: &isAllowed, Alone: []ID{TurnOffIPv6}, Agreed: map[ID]int{TurnOffIPv6: 3}, PausedUntilUnixSeconds: 7, company: company}
	err := rules.Write(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadRules(path, company)
	if err != nil || !reflect.DeepEqual(got, rules) {
		t.Errorf("got %+v and the error %v, want %+v", got, err, rules)
	}
	err = os.WriteFile(path, []byte("{"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	got, err = ReadRules(path, company)
	if err == nil || got.AllowsAlone(mustFind(t, RestartWiFi), time.Now()) {
		t.Error("a damaged file must cause an error and allow nothing alone")
	}
}

func TestAnUpdateKeepsTheChangesOfOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deriba", "repairs.json")
	company := CompanyRules{IsManaged: true, Level: LevelAlone}
	// Each goroutine starts with empty rules, like a command that read them before the file existed.
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			rules := Rules{company: company}
			err := rules.Update(path, func(rules *Rules) { rules.Agree(RestartWiFi) })
			if err != nil || !rules.IsManaged() {
				t.Errorf("got %+v and the error %v", rules, err)
			}
		})
	}
	group.Wait()
	rules, err := ReadRules(path, company)
	if err != nil || rules.Agreed[RestartWiFi] != 20 {
		t.Errorf("got %d confirmed repairs and the error %v, want 20", rules.Agreed[RestartWiFi], err)
	}
	err = os.WriteFile(path, []byte("{"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = rules.Update(path, func(rules *Rules) { rules.Forbid(RestartWiFi) })
	content, readErr := os.ReadFile(path)
	if err == nil || readErr != nil || string(content) != "{" {
		t.Errorf("a damaged file was replaced by %q (%v)", content, errors.Join(err, readErr))
	}
}

func TestTheServerCannotAllowMoreThanTheProfile(t *testing.T) {
	now := time.Now()
	change := mustFind(t, ChangeNameServer)
	everything := ServerRules{Level: LevelAlone, Alone: []ID{ChangeNameServer}}
	for _, test := range []struct {
		name    string
		profile CompanyRules
		server  ServerRules
		offers  bool
		alone   bool
	}{
		{"no profile", CompanyRules{Level: LevelAlone}, everything, true, true},
		{"a profile that only asks", CompanyRules{IsManaged: true, Level: LevelAsk}, everything, true, false},
		{"a profile that only advises", CompanyRules{IsManaged: true, Level: LevelAdvise}, everything, false, false},
		{"a profile that forbids it", CompanyRules{IsManaged: true, Level: LevelAlone, Never: []ID{ChangeNameServer}}, everything, false, false},
		{"a server that forbids it", CompanyRules{Level: LevelAlone}, ServerRules{Level: LevelAlone, Never: []ID{ChangeNameServer}}, false, false},
		{"an unknown level", CompanyRules{Level: LevelAlone}, ServerRules{Level: "root"}, false, false},
		{"an empty answer", CompanyRules{Level: LevelAlone}, ServerRules{}, false, false},
	} {
		rules := Rules{company: test.profile.With(test.server)}
		if rules.Offers(change.ID) != test.offers || rules.AllowsAlone(change, now) != test.alone {
			t.Errorf("%s: offers %v and alone %v", test.name, rules.Offers(change.ID), rules.AllowsAlone(change, now))
		}
	}
	paused := everything
	paused.PausedUntilUnixSeconds = now.Add(time.Hour).Unix()
	rules := Rules{company: CompanyRules{Level: LevelAlone}.With(paused)}
	if rules.AllowsAlone(change, now) || !rules.WithoutPause().AllowsAlone(change, now) {
		t.Error("the pause of the company does not work")
	}
}

// preferences replaces plutil and returns the content of the file, which is already JSON in these tests.
type preferences struct{}

func (preferences) Run(_ context.Context, _ string, arguments ...string) (string, error) {
	content, err := os.ReadFile(arguments[len(arguments)-1])
	return string(content), err
}

func TestAProfileOfAUserAlsoCounts(t *testing.T) {
	old := managedPreferences
	t.Cleanup(func() { managedPreferences = old })
	managedPreferences = t.TempDir()
	if rules := ReadCompanyRules(t.Context(), preferences{}); rules.IsManaged || rules.Level != LevelAlone {
		t.Fatalf("a computer without a profile has the rules %+v", rules)
	}
	store := func(content string, names ...string) {
		path := filepath.Join(append([]string{managedPreferences}, names...)...)
		err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600))
		if err != nil {
			t.Fatal(err)
		}
	}
	store(`{"RepairLevel": "ask", "RepairsNever": ["disconnect_vpn"], "CompanyLink": "https://deriba.example/join/A", "AgentTasks": "change", "AgentFolder": "/"}`,
		"lena", nameOfSettings)
	rules := ReadCompanyRules(t.Context(), preferences{})
	if rules.AgentTasks != "" || rules.AgentFolder != "" || rules.IsLinkOfMac {
		t.Errorf("a user decided for the others with their own profile: %+v", rules)
	}
	if !rules.IsManaged || rules.Level != LevelAsk || !slices.Equal(rules.Never, []ID{DisconnectVPN}) || rules.Link == "" {
		t.Errorf("the profile of a user gives %+v", rules)
	}
	store(`{"RepairLevel": "alone", "CompanyLink": "https://deriba.example/join/B", "AgentTasks": "look", "AgentFolder": "~/Projects"}`, nameOfSettings)
	rules = ReadCompanyRules(t.Context(), preferences{})
	if rules.AgentTasks != "look" || rules.AgentFolder != "~/Projects" || !rules.IsLinkOfMac {
		t.Errorf("the profile of the Mac does not count for the tasks: %+v", rules)
	}
	if rules.Level != LevelAsk || rules.Link != "https://deriba.example/join/B" {
		t.Errorf("both profiles give %+v", rules)
	}
	store(`{"RepairLevel": "everything"}`, "tom", nameOfSettings)
	if rules = ReadCompanyRules(t.Context(), preferences{}); rules.Level != LevelAdvise {
		t.Errorf("a broken profile gives %+v", rules)
	}
}
