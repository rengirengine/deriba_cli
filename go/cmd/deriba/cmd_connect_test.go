package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"deriba/internal/company"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// testCompany is a server that stores the reports and returns prepared responses.
type testCompany struct {
	*httptest.Server
	mutex   sync.Mutex
	reports []company.Report
	reply   company.Reply
	isGone  bool
	// earlierTokens are the tokens that computers sent when they joined.
	earlierTokens []string
}

func startTestCompany(t *testing.T) *testCompany {
	t.Helper()
	oldDescribe, oldMachine, oldProfile, oldPlace := describeComputer, machineOf, readProfile, systemPlaceOfMac
	t.Cleanup(func() {
		describeComputer, machineOf, readProfile, systemPlaceOfMac = oldDescribe, oldMachine, oldProfile, oldPlace
	})
	describeComputer = func(context.Context, *repair.Engine) company.Computer { return company.Computer{Name: "Test"} }
	machineOf = func(context.Context, *repair.Engine) (string, error) { return strings.Repeat("ab", 16), nil }
	readProfile = profileWith("")
	systemPlaceOfMac = func() systemPlace { return systemPlace{recorderFile: filepath.Join(t.TempDir(), "missing")} }
	server := &testCompany{reply: company.Reply{Company: "Example", NextContactSeconds: 60, ServerRules: repair.ServerRules{Level: repair.LevelAlone}}}
	server.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		if request.URL.Path == "/mac/join" {
			var body struct{ Code, Token string }
			_ = json.NewDecoder(request.Body).Decode(&body)
			server.earlierTokens = append(server.earlierTokens, body.Token)
			if !strings.HasPrefix(body.Code, "GOOD-CODE") {
				writer.WriteHeader(http.StatusNotFound)
				_, _ = writer.Write([]byte(`{"detail": "This code does not work any more."}`))
				return
			}
			_, _ = fmt.Fprintf(writer, `{"token": "secret-token", "company": %q}`, server.reply.Company)
			return
		}
		if server.isGone || request.Header.Get("Authorization") != "Bearer secret-token" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		var report company.Report
		err := json.NewDecoder(request.Body).Decode(&report)
		if err != nil {
			t.Error(err)
		}
		server.reports = append(server.reports, report)
		_ = json.NewEncoder(writer).Encode(server.reply)
		server.reply.Commands = nil
	}))
	t.Cleanup(server.Close)
	return server
}

func profileWith(link string) func(context.Context, *repair.Engine) repair.CompanyRules {
	return func(context.Context, *repair.Engine) repair.CompanyRules {
		return repair.CompanyRules{IsManaged: link != "", Level: repair.LevelAlone, Link: link, IsLinkOfMac: link != ""}
	}
}

func (server *testCompany) last() company.Report { return server.reports[len(server.reports)-1] }

func contactOnce(t *testing.T, contact *companyContact) {
	t.Helper()
	_, err := contact.once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
}

func TestACompanyRepairsAMac(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	requireContains(t, runCLI(t, home, "connect", server.URL+"/join/WRONG").stderr, "This code does not work any more.")
	requireContains(t, runCLI(t, home, "connect").stdout, "is not connected to a company")
	requireNoDocument(t, runCLI(t, home, "connect", "--json", server.URL+"/join/GOOD-CODE"), exitUsage,
		"--json prints the current connection and cannot be combined with a LINK")
	requireContains(t, runWithInput(home, "\n", "connect", "-").stderr, "the command did not receive any text through the standard input")
	connected := runWithInput(home, server.URL+"/join/GOOD-CODE\n", "connect", "-")
	requireSuccess(t, connected)
	requireContains(t, connected.stdout, "is now connected to Example")
	requireContains(t, runCLI(t, home, "llm").stdout, "connect one of them with `deriba llm connect`.")
	if strings.Contains(connected.stdout+connected.stderr, "secret-token") {
		t.Error("the command shows the token")
	}

	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	server.reply.Commands = []company.Command{
		{ID: "1", Kind: company.KindRepair, Repair: repair.ChangeNameServer},
		{ID: "2", Kind: company.KindRepair, Repair: "run_a_program"},
		{ID: "3", Kind: "script", Repair: repair.ChangeNameServer},
	}
	contactOnce(t, contact)
	if problem := server.last().Problem; problem == nil || problem.Repair != repair.ChangeNameServer || problem.Cause != "name_server" {
		t.Errorf("the company hears about %+v", problem)
	}
	server.reply.Service = "chatgpt"
	contactOnce(t, contact)
	status := runCLI(t, home, "llm")
	requireContains(t, status.stdout, "Deriba first sends your questions to ChatGPT through the server of Example.")
	requireContains(t, runCLI(t, home, "llm", "--json").stdout, `"service": ""`, `"company_service": "chatgpt"`)
	if strings.Contains(status.stdout, "llm connect") {
		t.Errorf("an employee does not need a key: %s", status.stdout)
	}
	results := server.last().Results
	if len(results) != 3 || results[0].State != "done" || results[1].State != company.StateRefused || results[2].State != company.StateRefused {
		t.Fatalf("%+v", results)
	}
	repairs := server.last().Repairs
	if server.last().Problem != nil || len(repairs) != 1 || repairs[0].Origin != repair.OriginCompany || repairs[0].Record != results[0].Record {
		t.Errorf("%+v", server.last())
	}
	requireContains(t, runCLI(t, home, "log").stdout, "your company")

	server.reply.Commands = []company.Command{{ID: "4", Kind: company.KindUndo, Record: results[0].Record}}
	contactOnce(t, contact)
	contactOnce(t, contact)
	if results = server.last().Results; len(results) != 1 || results[0].State != "undone" {
		t.Errorf("%+v", results)
	}
	requireContains(t, runCLI(t, home, "log").stdout, "You or your company undid the repair.")
}

func TestACompanyTakesBackOnlyItsOwnRepairs(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	requireSuccess(t, runCLI(t, home, "fix"))
	desk := openTestDesk(t, home)
	records, err := desk.crew.Records()
	if err != nil || len(records) != 1 {
		t.Fatalf("%+v, %v", records, err)
	}
	contact := newCompanyContact(desk, func(err error) { t.Error(err) })
	server.reply.Commands = []company.Command{{ID: "1", Kind: company.KindUndo, Record: records[0].ID}}
	contactOnce(t, contact)
	contactOnce(t, contact)
	if results := server.last().Results; len(results) != 1 || results[0].State != company.StateRefused || len(mac.TypedNameServers) == 0 {
		t.Errorf("the company took back a repair of the user: %+v", results)
	}
}

func TestAServerCannotKeepAComputerBusy(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	reasons := map[string]int{}
	server.reply.Commands = []company.Command{{ID: "x", Kind: "nonsense"}}
	wait, err := contact.once(t.Context())
	if err != nil || wait < shortestContactTime {
		t.Errorf("after an order that does nothing, the next contact comes after %v (%v)", wait, err)
	}
	contact.results, contact.commands.times = nil, nil
	for range 6 {
		for range 100 {
			server.reply.Commands = append(server.reply.Commands, company.Command{ID: "x", Kind: company.KindRepair, Repair: repair.ChangeNameServer})
		}
		wait, err := contact.once(t.Context())
		if err != nil || wait < time.Second {
			t.Fatalf("the next contact comes after %v (%v)", wait, err)
		}
		for _, result := range server.last().Results {
			reasons[result.Reason]++
		}
	}
	if reasons["not_needed"] != mostCommandsPerHour || reasons["too_many"] != 25-mostCommandsPerHour {
		t.Errorf("the results are %v", reasons)
	}
}

func TestAMacProvesThatItIsTheSame(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	link := server.URL + "/join/GOOD-CODE"
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireSuccess(t, runCLI(t, home, "disconnect"))
	if len(server.reports) != 1 || server.last().Sign != "stop" {
		t.Errorf("the server does not hear that the computer left: %+v", server.reports)
	}
	other := startTestCompany(t)
	requireSuccess(t, runCLI(t, home, "connect", link))
	requireSuccess(t, runCLI(t, home, "connect", other.URL+"/join/GOOD-CODE"))
	if want := []string{"", "secret-token", ""}; !slices.Equal(server.earlierTokens, want) {
		t.Errorf("the server got the tokens %q, want %q", server.earlierTokens, want)
	}
	if want := []string{""}; !slices.Equal(other.earlierTokens, want) {
		t.Error("another server got the token of the first one")
	}
}

func TestANewLinkInTheProfileMovesTheMac(t *testing.T) {
	first := startTestCompany(t)
	second := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	readProfile = profileWith(first.URL + "/join/GOOD-CODE")
	contactOnce(t, contact)
	contactOnce(t, contact)
	if len(first.reports) != 2 || len(first.earlierTokens) != 1 {
		t.Fatalf("the same link gave %d reports and %d joins", len(first.reports), len(first.earlierTokens))
	}

	// The Mac remains in the old company until the new one accepts it.
	readProfile = profileWith(second.URL + "/join/WRONG")
	_, err := contact.once(t.Context())
	if err == nil || len(first.reports) != 3 || first.last().Sign != "" {
		t.Fatalf("a wrong link stopped the contact: %v", err)
	}

	// Users can install profiles for themselves, but such a profile must not move the Mac to another company.
	profile := repair.CompanyRules{IsManaged: true, Level: repair.LevelAlone, Link: second.URL + "/join/GOOD-CODE"}
	readProfile = func(context.Context, *repair.Engine) repair.CompanyRules { return profile }
	contactOnce(t, contact)
	if len(second.reports) != 0 {
		t.Fatal("the profile of a user moved the Mac")
	}

	profile.IsLinkOfMac = true
	contactOnce(t, contact)
	if first.last().Sign != "stop" || len(second.reports) != 1 || second.earlierTokens[len(second.earlierTokens)-1] != "" {
		t.Errorf("after the move, the first company heard %+v, and the second one %+v with the tokens %q",
			first.last(), second.reports, second.earlierTokens)
	}

	// The second company removes the Mac. Its profile must not move the Mac back from the company that it joins
	// afterwards.
	second.isGone = true
	contactOnce(t, contact)
	requireSuccess(t, runCLI(t, home, "connect", first.URL+"/join/GOOD-CODE"))
	second.isGone = false
	contactOnce(t, contact)
	if len(second.reports) != 1 {
		t.Error("the company got the Mac back that it had removed")
	}
}

// The goodbye uses the old token. A Mac must not send it to the company that has just given it a new one.
func TestANewLinkOfTheSameCompanyIsNoGoodbye(t *testing.T) {
	server := startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	contact := newCompanyContact(openTestDesk(t, t.TempDir()), func(err error) { t.Error(err) })
	readProfile = profileWith(server.URL + "/join/GOOD-CODE")
	contactOnce(t, contact)
	server.reply.Company = "Renamed"
	server.reply.Commands = []company.Command{{ID: "1", Kind: "nonsense"}}
	contactOnce(t, contact)

	readProfile = profileWith(server.URL + "/join/GOOD-CODE-2")
	contactOnce(t, contact)
	if want := []string{"", "secret-token"}; !slices.Equal(server.earlierTokens, want) {
		t.Fatalf("the server got the tokens %q, want %q", server.earlierTokens, want)
	}
	if len(server.reports) != 3 || server.last().Sign != "" || len(server.last().Results) != 1 {
		t.Errorf("after the new link, the company got %d reports, the last one is %+v", len(server.reports), server.last())
	}

	// Another company can use the same server.
	server.reply.Company = "Other"
	readProfile = profileWith(server.URL + "/join/GOOD-CODE-3")
	contactOnce(t, contact)
	if len(server.reports) != 5 || server.reports[3].Sign != "stop" {
		t.Errorf("the first company does not hear that the Mac left: %+v", server.reports)
	}
}

func TestAnotherLinkIsAGoodbyeForTheFormerCompany(t *testing.T) {
	first, second := startTestCompany(t), startTestCompany(t)
	second.reply.Company = "Second"
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", first.URL+"/join/GOOD-CODE"))
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	first.reply.Commands = []company.Command{{ID: "1", Kind: company.KindRepair, Repair: repair.ChangeNameServer}}
	contactOnce(t, contact)
	requireSuccess(t, runCLI(t, home, "connect", first.URL+"/join/GOOD-CODE-2"))
	if len(first.reports) != 1 {
		t.Errorf("a new link of the same company gave the reports %+v", first.reports)
	}
	records, err := contact.desk.crew.Records()
	if err != nil || len(records) != 1 || !contact.desk.isOfCompany(records[0].ID) {
		t.Fatalf("after a new link, the company cannot undo its repair: %+v, %v", records, err)
	}

	requireSuccess(t, runCLI(t, home, "connect", second.URL+"/join/GOOD-CODE"))
	if len(first.reports) != 2 || first.last().Sign != "stop" {
		t.Errorf("the first company does not hear that the Mac left: %+v", first.reports)
	}
	// The repair and the new connection can have the same second in this test.
	path := companyStatePath(contact.desk.invocation)
	state := company.ReadState(path)
	state.JoinedUnixSeconds++
	err = state.Write(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	second.reply.Commands = []company.Command{{ID: "2", Kind: company.KindUndo, Record: records[0].ID}}
	contactOnce(t, contact)
	if report := second.last(); len(report.Results) != 0 || len(report.Repairs) != 0 {
		t.Errorf("the second company hears about the repairs of the first one: %+v", report)
	}
	contactOnce(t, contact)
	if results := second.last().Results; len(results) != 1 || results[0].State != company.StateRefused {
		t.Errorf("the second company undid a repair of the first one: %+v", results)
	}
}

// strictCompany replaces the token at every join, as the real server does. The old token then becomes
// invalid.
type strictCompany struct {
	*httptest.Server
	token       string
	joins       int
	reports     int
	losesAnswer bool
	// isWaiting is true during the 10 minutes in which the server rejects a computer without the current token.
	isWaiting bool
}

func startStrictCompany(t *testing.T) *strictCompany {
	t.Helper()
	startTestCompany(t)
	server := &strictCompany{token: "token-0"}
	server.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/mac/join" {
			if request.Header.Get("Authorization") != "Bearer "+server.token {
				writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			server.reports++
			_, _ = writer.Write([]byte(`{"company": "Example", "level": "alone", "next_contact_seconds": 60}`))
			return
		}
		var body struct{ Token string }
		_ = json.NewDecoder(request.Body).Decode(&body)
		server.joins++
		if body.Token != server.token && server.isWaiting {
			writer.WriteHeader(http.StatusConflict)
			return
		}
		server.token = fmt.Sprintf("token-%d", server.joins)
		if server.losesAnswer {
			panic(http.ErrAbortHandler)
		}
		_, _ = fmt.Fprintf(writer, `{"token": %q, "company": "Example"}`, server.token)
	}))
	t.Cleanup(server.Close)
	return server
}

// memberOf stores the membership of a computer that previously joined with this link.
func (server *strictCompany) memberOf(t *testing.T, home string, link string) *companyContact {
	t.Helper()
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	membership := company.Membership{Server: server.URL, Token: server.token, Company: "Example", Salt: "salt", Link: company.DigestOfLink(link)}
	invocation := contact.desk.invocation
	err := errors.Join(membership.Write(companyPath(invocation), nil), company.State{Company: "Example"}.Write(companyStatePath(invocation), nil))
	if err != nil {
		t.Fatal(err)
	}
	return contact
}

func TestAnInterruptedMoveIsNoRemoval(t *testing.T) {
	for name, interrupt := range map[string]func(t *testing.T, server *strictCompany, directory string) (repair func()){
		"the answer gets lost": func(_ *testing.T, server *strictCompany, _ string) func() {
			server.losesAnswer = true
			return func() { server.losesAnswer = false }
		},
		"the disk is full": func(t *testing.T, _ *strictCompany, directory string) func() {
			if os.Getuid() == 0 {
				t.Skip("root can write everywhere")
			}
			if err := os.Chmod(directory, 0o500); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Chmod(directory, 0o700) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := startStrictCompany(t)
			useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
			contact := server.memberOf(t, t.TempDir(), server.URL+"/join/CODE")
			invocation := contact.desk.invocation
			readProfile = profileWith(server.URL + "/join/NEW-CODE")
			end := interrupt(t, server, filepath.Dir(companyPath(invocation)))
			_, err := contact.once(t.Context())
			end()
			server.isWaiting = true
			_, waitingErr := contact.once(t.Context())
			if err == nil || waitingErr == nil || company.ReadState(companyStatePath(invocation)).RefusedLink != "" {
				t.Fatalf("the computer believes that the company removed it: %v, %v", err, waitingErr)
			}
			server.isWaiting = false
			contactOnce(t, contact)
			if membership, err := company.ReadMembership(companyPath(invocation)); err != nil || membership.Token != server.token || server.reports != 1 {
				t.Errorf("after 10 minutes, the computer has %+v (%v)", membership, err)
			}
		})
	}
}

// The server stores one row per name, so a different name would count the repair twice.
func TestARepairKeepsItsNameAfterANewConnection(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	ended := time.Now().Add(-6 * time.Hour)
	record := repair.Record{
		ID: ended.UTC().Format("20060102T150405") + "-restart_wifi", Repair: repair.RestartWiFi, State: repair.StateDone, Origin: repair.OriginAlone,
		StartedUnixSeconds: ended.Unix() - 20, EndedUnixSeconds: ended.Unix() - 10,
	}
	content, err := json.Marshal(record)
	directory := filepath.Join(home, ".local", "state", "deriba", "repairs")
	err = errors.Join(err, os.MkdirAll(directory, 0o700), os.WriteFile(filepath.Join(directory, record.ID+".json"), content, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for range 2 {
		requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
		contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
		contactOnce(t, contact)
		contactOnce(t, contact)
	}
	for _, report := range server.reports {
		for _, sent := range report.Repairs {
			names[sent.Record] = true
		}
	}
	if len(names) != 1 {
		t.Errorf("one repair has the names %v", names)
	}
}

// A third of the pings is lost for 5 minutes, followed by 4 minutes without loss, repeatedly. Many reports
// begin during such a pause.
func TestALossWithPausesIsOneProblem(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	start := time.Now().Truncate(time.Minute).Add(-6 * time.Hour)
	losing := func(ping testPing) testPing {
		for from := 65.0; from < 185; from += 9 {
			ping = ping.losingIn(minutesAfter(start, from, from+5), 3)
		}
		return ping
	}
	computer := testComputer{start: start, end: start.Add(4 * time.Hour), targets: []testTarget{
		{identifier: "Local.Router", host: "_gateway", address: "192.168.1.1", ping: losing(answersAfter(3))},
		{identifier: "Internet.A", host: "1.1.1.1", ping: losing(answersAfter(12))},
		{identifier: "Internet.B", host: "8.8.8.8", ping: losing(answersAfter(14))},
	}}
	desk := openTestDesk(t, computer.install(t))
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		t.Fatal(err)
	}
	inOffice := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Unix()}
	keys := map[string]bool{}
	for end := start.Add(60 * time.Minute); end.Before(start.Add(200 * time.Minute)); end = end.Add(7 * time.Minute) {
		problems, err := desk.pastProblems(company.Membership{Salt: "salt"}, inOffice, configuration, timeWindow{start: end.Add(-17 * time.Minute), end: end})
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range problems {
			keys[problem.Key] = true
		}
	}
	if len(keys) != 1 {
		t.Errorf("one problem has %d names", len(keys))
	}
}

// A long outage appears in several reports, and most of their time windows begin after its start. It must
// still be one problem.
func TestALongOutageIsOneProblem(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	start := startOfMeasurements()
	computer := computerAtHome(start)
	computer.loseInternet(300, 3000)
	desk := openTestDesk(t, computer.install(t))
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		t.Fatal(err)
	}
	outageStart := start.Add(5 * time.Minute)
	membership := company.Membership{Salt: "salt"}
	inOffice := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Unix()}
	for _, minutes := range []int{10, 30, 45, 55} {
		end := start.Add(time.Duration(minutes) * time.Minute)
		problems, err := desk.pastProblems(membership, inOffice, configuration, timeWindow{start: end.Add(-15 * time.Minute), end: end})
		if err != nil || len(problems) != 1 || problems[0].StartedUnixSeconds != outageStart.Unix() || problems[0].Key != membership.KeyOf(outageStart) {
			t.Errorf("after %d minutes, the company hears about %+v (%v)", minutes, problems, err)
		}
	}
	// The computer arrived at the office during the outage, which began at home.
	arrived := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Add(20 * time.Minute).Unix()}
	problems, err := desk.pastProblems(membership, arrived, configuration, timeWindow{start: start.Add(20 * time.Minute), end: start.Add(55 * time.Minute)})
	if err != nil || len(problems) != 1 || !problems[0].IsPrivate || problems[0].EndedUnixSeconds != 0 || problems[0].StartedUnixSeconds != dayOf(outageStart).Unix() {
		t.Errorf("the company learns when somebody had a problem at home: %+v (%v)", problems, err)
	}
}

// Two reports contain a repair that was made shortly before the computer arrived at the office.
func TestARepairKeepsItsNameBetweenHomeAndOffice(t *testing.T) {
	start := time.Unix(1_798_300_020, 0)
	recordAt := func(second int64, origin repair.Origin) repair.Record {
		moment := start.Unix() + second
		id := time.Unix(moment, 0).UTC().Format("20060102T150405") + "-restart_wifi"
		return repair.Record{ID: id, Repair: repair.RestartWiFi, Origin: origin, State: repair.StateDone, StartedUnixSeconds: moment, EndedUnixSeconds: moment + 5}
	}
	records := []repair.Record{recordAt(0, repair.OriginAsked), recordAt(20, repair.OriginAlone), recordAt(40, repair.OriginCompany)}
	membership := company.Membership{Salt: "salt"}
	atHome := company.State{}
	inOffice := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Unix()}
	private := repairsBetween(membership, atHome, records, start, start.Add(time.Hour))
	open := repairsBetween(membership, inOffice, records, start, start.Add(time.Hour))
	if len(private) != 3 || len(open) != 3 || !private[0].IsPrivate || open[0].IsPrivate {
		t.Fatalf("%+v, %+v", private, open)
	}
	for index := range records {
		if private[index].Record != open[index].Record {
			t.Errorf("the server gets the repair %d as %q and as %q", index, private[index].Record, open[index].Record)
		}
	}
	if private[0].Record == private[1].Record || strings.Contains(private[0].Record, "T") {
		t.Errorf("the names are %q and %q", private[0].Record, private[1].Record)
	}
	if open[2].Record != records[2].ID {
		t.Errorf("the company cannot take back its repair %q", open[2].Record)
	}
}

// The server counts a temporary repair as successful only if it receives the reason why the repair ended.
func TestTheServerHearsWhyARepairEnded(t *testing.T) {
	start := time.Unix(1_798_300_020, 0)
	record := repair.Record{
		ID: "20261226T160700-change_name_server", Repair: repair.ChangeNameServer, Origin: repair.OriginAlone, State: repair.StateUndone,
		Reason: repair.ReasonOldWayWorks, StartedUnixSeconds: start.Unix(), EndedUnixSeconds: start.Unix() + 600,
	}
	reported := repairsBetween(company.Membership{Salt: "salt"}, company.State{}, []repair.Record{record}, start, start.Add(time.Hour))
	content, err := json.Marshal(reported)
	if err != nil || !strings.Contains(string(content), `"state":"undone","reason":"old_way_works"`) {
		t.Errorf("the server hears %s (%v)", content, err)
	}
	inOffice := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Unix() - 60}
	open := repairsBetween(company.Membership{Salt: "salt"}, inOffice, []repair.Record{record}, start, start.Add(time.Hour))
	if reported[0].Seconds != 0 || open[0].Seconds != 600 {
		t.Errorf("at home, the server hears that a detour lasted %d seconds, and in the office %d", reported[0].Seconds, open[0].Seconds)
	}
}

func TestTheTimeOfAnUndoAtHomeIsPrivate(t *testing.T) {
	start := time.Unix(1_798_300_020, 0)
	inOffice := company.State{WantsDetails: true, OfficeSinceUnixSeconds: start.Unix() - 60}
	for _, test := range []struct {
		state   repair.State
		reason  repair.Reason
		seconds int64
		private int64
	}{
		{repair.StateDone, "", 14, 14},
		{repair.StateUndone, repair.ReasonAsked, 5 * 3600, 0},
	} {
		record := repair.Record{
			ID: "20261226T160700-turn_on_wifi", Repair: repair.TurnOnWiFi, Origin: repair.OriginAsked, State: test.state, Reason: test.reason,
			StartedUnixSeconds: start.Unix(), EndedUnixSeconds: start.Unix() + test.seconds,
		}
		end := start.Add(6 * time.Hour)
		private := repairsBetween(company.Membership{Salt: "salt"}, company.State{}, []repair.Record{record}, start, end)
		open := repairsBetween(company.Membership{Salt: "salt"}, inOffice, []repair.Record{record}, start, end)
		if private[0].Seconds != test.private || open[0].Seconds != test.seconds {
			t.Errorf("%s: the server receives %d seconds from home and %d from the office", test.state, private[0].Seconds, open[0].Seconds)
		}
	}
}

// An administrator waits for the result, even if the recorder stops immediately after the repair. The last
// message must therefore contain it.
func TestTheGoodbyeContainsTheLastResults(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	server.reply.Commands = []company.Command{{ID: "1", Kind: company.KindRepair, Repair: repair.ChangeNameServer}}
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	contactOnce(t, contact)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	contact.runUntilEnd(ctx)
	last := server.last()
	if last.Sign != "stop" || len(last.Results) != 1 || last.Results[0].Command != "1" || last.Results[0].State != string(repair.StateDone) {
		t.Errorf("the goodbye is %+v", last)
	}
}

func TestTheRulesOfTheServerApplyToEverybody(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	server.reply.Never = []repair.ID{repair.ChangeNameServer}
	server.reply.Commands = []company.Command{{ID: "1", Kind: company.KindRepair, Repair: repair.ChangeNameServer}}
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	contactOnce(t, contact)
	contactOnce(t, contact)
	if results := server.last().Results; len(results) != 1 || results[0].State != company.StateRefused {
		t.Errorf("%+v", results)
	}
	if fixed := runCLI(t, home, "fix", "change_name_server"); fixed.exitCode == exitSuccess {
		t.Error("a user goes past the rule of the company")
	}
}

func TestADamagedStateOfTheCompanyAllowsNothing(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	path := companyStatePath(openTestDesk(t, home).invocation)
	err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("{"), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{{"connect"}, {"connect", "--json"}} {
		requireNoDocument(t, runCLI(t, home, arguments...), exitFailure, "Deriba cannot determine the connection to your company, because the file "+path+" is damaged.")
	}
	result := runCLI(t, home, "fix", "restart_wifi")
	if result.exitCode == exitSuccess || len(mac.ChangeCommands()) > 0 {
		t.Errorf("got %+v and the commands %q, although nobody knows the rules of the company", result, mac.ChangeCommands())
	}
	requireSuccess(t, runCLI(t, home, "disconnect"))
	requireSuccess(t, runCLI(t, home, "fix", "restart_wifi"))
}

func TestAHomeKeepsItsTimes(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	mac := &fakemac.Mac{ProviderIsDown: true}
	useFakeMac(t, mac, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	contactOnce(t, contact)
	if server.last().Problem != nil {
		t.Errorf("the company hears about %+v, although it can do nothing", server.last().Problem)
	}
	server.reply.WantsDetails = true
	contactOnce(t, contact)
	contactOnce(t, contact)
	if problem := server.last().Problem; problem == nil || problem.Cause != "provider" || problem.Repair != "" {
		t.Errorf("an office does not hear about its provider: %+v", problem)
	}
}

// Without an internet connection at home, the contacts before and after the stay both come from an office.
func TestATimeAtHomeWithoutAContactIsPrivate(t *testing.T) {
	const gap = 3 * time.Hour
	for _, c := range []struct {
		what       string
		isPortable bool
		event      string
		// eventAgo is the time since the event.
		eventAgo  time.Duration
		isPrivate bool
	}{
		{"a MacBook that slept", true, "computer_woke", time.Hour, true},
		{"a MacBook in another network", true, "network_changed", time.Hour, true},
		{"a MacBook that was turned off", true, "daemon_started", time.Hour, true},
		{"a MacBook that slept before its last contact", true, "computer_woke", gap + time.Hour, false},
		{"a MacBook that stayed in the office during an outage", true, "note", time.Hour, false},
		{"a Mac that nobody carries", false, "computer_woke", time.Hour, false},
	} {
		server := startTestCompany(t)
		describeComputer = func(context.Context, *repair.Engine) company.Computer {
			return company.Computer{Name: "Test", IsPortable: c.isPortable}
		}
		home := t.TempDir()
		useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
		requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
		contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
		server.reply.WantsDetails = true
		now := time.Now()
		path := companyStatePath(contact.desk.invocation)
		state := company.ReadState(path)
		state.WantsDetails, state.OfficeSinceUnixSeconds = true, now.Add(-2*gap).Unix()
		state.LastContactUnixSeconds = now.Add(-gap).Unix()
		err := state.Write(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		writeEvents(t, home, map[string]any{
			"event_number": 1, "event_kind": c.event, "occurred_at_unix_seconds": now.Add(-c.eventAgo).Unix(),
		})
		contactOnce(t, contact)
		if company.ReadState(path).IsPrivate(now.Add(-time.Hour)) != c.isPrivate {
			t.Errorf("%s: the time without a contact is private: %v, want %v", c.what, !c.isPrivate, c.isPrivate)
		}
	}
}

func TestARemovedMacForgetsTheCompany(t *testing.T) {
	server := startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	link := server.URL + "/join/GOOD-CODE"
	readProfile = profileWith(link)
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	contactOnce(t, contact)
	if len(server.reports) != 1 {
		t.Fatal("the profile did not connect the computer")
	}
	requireContains(t, runCLI(t, home, "disconnect").stderr, "only the administrators of your company can disconnect this Mac")
	server.reply.Never = []repair.ID{repair.ChangeNameServer}
	server.reply.Alone = []repair.ID{repair.TurnOffIPv6}
	contactOnce(t, contact)
	server.isGone = true
	contactOnce(t, contact)
	requireContains(t, runCLI(t, home, "ask", "rules").stdout, "Deriba must never change the DNS server.")
	server.isGone = false
	contactOnce(t, contact)
	if len(server.reports) != 2 {
		t.Error("the computer came back, although the company removed it")
	}
	requireContains(t, runCLI(t, home, "connect").stdout, "is not connected to a company")
	readProfile = profileWith("")
	if rules := runCLI(t, home, "ask", "rules").stdout; strings.Contains(rules, "Never") {
		t.Errorf("the rules of the company stay without its profile: %s", rules)
	}
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	requireSuccess(t, runCLI(t, home, "disconnect"))
	_, err := os.Stat(filepath.Join(home, ".config/deriba/company.json"))
	if !os.IsNotExist(err) {
		t.Errorf("the token is still there: %v", err)
	}
}

// TestAgainstTheRealServer is the client part of server/fleet/tests/test_whole.py in the repository
// deriba_cloud. It uses a simulated Mac, so it does not repair anything on this computer.
func TestAgainstTheRealServer(t *testing.T) {
	link, end := os.Getenv("DERIBA_TEST_LINK"), os.Getenv("DERIBA_TEST_END")
	if link == "" {
		t.Skip("only the test of the server starts this")
	}
	startTestCompany(t)
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfRoot)
	requireSuccess(t, runCLI(t, home, "connect", link))
	contact := newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
	for range 600 {
		contactOnce(t, contact)
		_, err := os.Stat(end)
		if err == nil {
			t.Log(runCLI(t, home, "log").stdout)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("the test of the server did not end")
}
