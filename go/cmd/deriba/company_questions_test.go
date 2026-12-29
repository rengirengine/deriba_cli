package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/company"
	"deriba/internal/paths"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// companyWithLLM is a company server that records the requests of its Macs.
type companyWithLLM struct {
	*httptest.Server
	paths   []string
	headers []http.Header
	status  int
}

func (server *companyWithLLM) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	server.paths = append(server.paths, request.URL.Path)
	server.headers = append(server.headers, request.Header)
	if server.status != http.StatusOK {
		writer.Header().Set("X-Should-Retry", "false")
		writer.WriteHeader(server.status)
		return
	}
	choice, _ := json.Marshal(`{"answer":"Zoom itself had a problem.","action":"none","repair":"none","until":""}`)
	writer.Header().Set("Content-Type", "application/json")
	if request.URL.Path == pathToChatGPT {
		_, _ = io.WriteString(writer, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":`+
			string(choice)+`}]}],"usage":{"input_tokens":1000,"output_tokens":500}}`)
		return
	}
	_, _ = io.WriteString(writer, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","content":[{"type":"text","text":`+
		string(choice)+`}],"stop_reason":"end_turn","usage":{"input_tokens":1000,"output_tokens":500}}`)
}

// startRecorderOfCompany starts the recorder for all users of a Mac. The returned invocation belongs to a
// user who cannot read the token.
func startRecorderOfCompany(t *testing.T, isRefused *atomic.Bool) (*companyWithLLM, *companyQuestions, *invocation) {
	t.Helper()
	server := &companyWithLLM{status: http.StatusOK}
	server.Server = httptest.NewServer(server)
	t.Cleanup(server.Close)
	recorder := &invocation{paths: pathsOfRecorder(t)}
	employee := &invocation{environment: func(string) string { return "" }}
	employee.paths = paths.Resolve(employee.environment, t.TempDir(), "")
	employee.paths.StateDirectory = recorder.paths.StateDirectory
	membership := company.Membership{Server: server.URL, Token: "secret-token", Company: "Example", Salt: "salt"}
	state := company.State{Company: "Example", Service: "claude", WantsDetails: true, LastContactUnixSeconds: time.Now().Unix()}
	err := errors.Join(membership.Write(companyPath(recorder), nil), state.Write(companyStatePath(recorder), nil))
	if err != nil {
		t.Fatal(err)
	}
	questions := newCompanyQuestions(recorder)
	questions.peerOf = func(*net.UnixConn) (uint32, error) { return uint32(os.Getuid()), nil }
	questions.mayAsk = func(uint32) bool { return !isRefused.Load() }
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- questions.serve(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	requireSocket(t, recorder)
	return server, questions, employee
}

func requireSocket(t *testing.T, recorder *invocation) {
	t.Helper()
	for range 200 {
		if _, err := os.Stat(companySocketPath(recorder)); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the recorder has no socket for questions")
}

// pathsOfRecorder returns the paths of a recorder for all users of a Mac.
func pathsOfRecorder(t *testing.T) paths.Paths {
	t.Helper()
	// The path of a socket must be short, and that of t.TempDir can be too long.
	place, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	oldPlace := systemPlaceOfMac
	t.Cleanup(func() {
		systemPlaceOfMac = oldPlace
		_ = os.RemoveAll(place)
	})
	systemPlaceOfMac = func() systemPlace { return systemPlace{directory: place} }
	variables := paths.SystemEnvironment(place)
	return paths.Resolve(func(name string) string { return variables[name] }, place, "")
}

func TestAnEmployeeAsksTheLLMOfTheCompany(t *testing.T) {
	server, _, employee := startRecorderOfCompany(t, &atomic.Bool{})
	_, err := company.ReadMembership(companyPath(employee))
	if !errors.Is(err, company.ErrNoMember) {
		t.Fatalf("the employee can read the token: %v", err)
	}
	request := assistant.Request{Now: time.Now(), Names: &assistant.Names{}, Case: assistant.Case{Text: "Zoom was bad at 3"}, IsAutomatic: true}
	choice, err := consult(t.Context(), employee, request)
	if err != nil || choice.Answer != "Zoom itself had a problem." {
		t.Fatalf("%+v, %v", choice, err)
	}
	if want := []string{pathToClaude}; !slices.Equal(server.paths, want) {
		t.Errorf("the server got %q, want %q", server.paths, want)
	}
	// A user cannot pretend to be the recorder, because the recorder does not forward the header that marks
	// automatic questions.
	if header := server.headers[0]; header.Get("Authorization") != "Bearer secret-token" || header.Get("X-Deriba-Automatic") != "" {
		t.Errorf("the server got the headers %v", header)
	}
	// An employee does not have an API key, so the tips must not mention one.
	for status, want := range map[int]string{
		http.StatusPaymentRequired: "Your company has reached its monthly spending limit",
		http.StatusUnauthorized:    "Deriba did not receive a usable answer",
		http.StatusTooManyRequests: "Deriba did not receive a usable answer",
	} {
		server.status = status
		_, err = consult(t.Context(), employee, request)
		if tip := tipWithoutAssistant(err); !strings.HasPrefix(tip, want) {
			t.Errorf("after the status %d, the employee reads: %s", status, tip)
		}
	}
}

// The response of the server to the latest contact determines the service.
func TestAnEmployeeAsksChatGPTThroughTheCompany(t *testing.T) {
	server, questions, employee := startRecorderOfCompany(t, &atomic.Bool{})
	path := companyStatePath(questions.invocation)
	state := company.ReadState(path).Learn(company.Reply{Company: "Example", Service: "chatgpt"}, time.Now(), false)
	err := state.Write(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := assistant.Request{Now: time.Now(), Names: &assistant.Names{}, Case: assistant.Case{Text: "Zoom was bad at 3"}}
	choice, err := consult(t.Context(), employee, request)
	if err != nil || choice.Answer != "Zoom itself had a problem." || choice.Source != assistant.SourceChatGPT {
		t.Fatalf("%+v, %v", choice, err)
	}
	if want := []string{pathToChatGPT}; !slices.Equal(server.paths, want) || server.headers[0].Get("Authorization") != "Bearer secret-token" {
		t.Errorf("the server got %q with %v, want %q", server.paths, server.headers[0], want)
	}
	server.status = http.StatusPaymentRequired
	_, err = consult(t.Context(), employee, request)
	if !errors.Is(err, assistant.ErrCompanyLimit) {
		t.Errorf("a company without a budget gives %v", err)
	}
	err = state.Learn(company.Reply{Company: "Example"}, time.Now(), false).Write(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = consult(t.Context(), employee, request)
	if tipKindOf(err) != card.TipConnect || len(server.paths) != 2 {
		t.Errorf("a company without an API key gives %v after the questions %q", err, server.paths)
	}
}

// An automatic question contains the current problem and the times of the last days. At home, the company
// must not receive this information.
func TestDeribaTellsACompanyNothingByItselfAtHome(t *testing.T) {
	startTestCompany(t)
	server := &companyWithLLM{status: http.StatusOK}
	server.Server = httptest.NewServer(server)
	t.Cleanup(server.Close)
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfAdministrator)
	home := t.TempDir()
	desk := openTestDesk(t, home)
	err := company.Membership{Server: server.URL, Token: "secret-token", Company: "Example"}.Write(companyPath(desk.invocation), nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, test := range []struct {
		name  string
		state company.State
		want  int
	}{
		{"at home", company.State{Company: "Example", Service: "claude", LastContactUnixSeconds: now}, 0},
		{"on the way home", company.State{Company: "Example", Service: "claude", WantsDetails: true, LastContactUnixSeconds: now - 3600}, 0},
		{"in the office", company.State{Company: "Example", Service: "claude", WantsDetails: true, LastContactUnixSeconds: now}, 1},
	} {
		err = test.state.Write(companyStatePath(desk.invocation), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = desk.recommend(t.Context()); err != nil || len(server.paths) != test.want {
			t.Errorf("%s, the company got %d questions (%v), want %d", test.name, len(server.paths), err, test.want)
		}
	}
	if server.headers[0].Get("X-Deriba-Automatic") != "1" {
		t.Error("the company does not see that nobody asked")
	}
	atHome := company.State{Company: "Example", Service: "claude", LastContactUnixSeconds: now}
	if err = atHome.Write(companyStatePath(desk.invocation), nil); err != nil {
		t.Fatal(err)
	}
	if answer := askForCard(t, home, "Zoom was bad at 3"); len(server.paths) != 2 || answer.Headline != "Zoom itself had a problem." {
		t.Errorf("a person at home got the answer %+v", answer)
	}
}

func TestTheRecorderPassesOnlyQuestionsOn(t *testing.T) {
	var isRefused atomic.Bool
	server, questions, employee := startRecorderOfCompany(t, &isRefused)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", companySocketPath(employee))
	}}}
	send := func(method string, path string, body string) (int, error) {
		request, err := http.NewRequestWithContext(t.Context(), method, "http://recorder"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, err
		}
		answer, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if strings.Contains(string(answer), "secret-token") {
			t.Errorf("%s shows the token", path)
		}
		return response.StatusCode, nil
	}
	for path, method := range map[string]string{"/mac/contact": http.MethodPost, pathToClaude: http.MethodGet, pathToClaude + "/../../../contact": http.MethodPost} {
		if status, err := send(method, path, "{}"); err != nil || status < 300 {
			t.Errorf("%s %s has the status %d (%v)", method, path, status, err)
		}
	}
	if status, err := send(http.MethodPost, pathToClaude, strings.Repeat("x", longestQuestionBytes+1)); err != nil || status != http.StatusBadRequest {
		t.Errorf("a very long question has the status %d (%v)", status, err)
	}
	if len(server.paths) != 0 {
		t.Errorf("the server got %q", server.paths)
	}
	for number := range mostQuestionsPerHour + 1 {
		want := http.StatusOK
		if number == mostQuestionsPerHour {
			want = http.StatusTooManyRequests
		}
		if status, err := send(http.MethodPost, pathToClaude, "{}"); err != nil || status != want {
			t.Fatalf("the question %d has the status %d (%v), want %d", number+1, status, err, want)
		}
	}
	if !questions.questions.isNextAllowed(time.Now().Add(61*time.Minute), mostQuestionsPerHour) {
		t.Error("nobody can ask an hour later")
	}
	isRefused.Store(true)
	client.CloseIdleConnections()
	if status, err := send(http.MethodPost, pathToClaude, "{}"); err == nil {
		t.Errorf("another user gets the status %d", status)
	}
}

func TestTheRecorderOfAllUsersWaitsForQuestions(t *testing.T) {
	startTestCompany(t)
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfEveryone)
	desk := openTestDesk(t, t.TempDir())
	if worksForAllUsers(desk.invocation) {
		t.Error("the recorder of one user accepts questions of the others")
	}
	desk.invocation.paths = pathsOfRecorder(t)
	err := os.MkdirAll(desk.invocation.paths.StateDirectory.Path, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		newCompanyContact(desk, func(err error) { t.Error(err) }).runUntilEnd(ctx)
		close(ended)
	}()
	requireSocket(t, desk.invocation)
	stop()
	<-ended
}

func TestOnlyUsersOfTheHelperMayAsk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the recorder for all users is only for macOS")
	}
	place, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(place) }()
	listener, err := repair.ListenAsHelper(filepath.Join(place, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	client, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	connection, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	questions := newCompanyQuestions(&invocation{})
	userID, err := questions.peerOf(connection)
	if err != nil || int(userID) != os.Getuid() || questions.mayAsk(userID) != repair.MayAsk(userID) {
		t.Error("the recorder and the helper do not agree about this user")
	}
}

func TestTheSocketOfTheCompanyFitsIntoItsLimit(t *testing.T) {
	path := filepath.Join(paths.SystemDirectory, "state", "deriba", "company.sock")
	if len(path) > 103 {
		t.Errorf("%s has %d bytes", path, len(path))
	}
}
