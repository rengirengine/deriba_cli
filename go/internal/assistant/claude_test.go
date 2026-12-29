package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"deriba/internal/repair"
)

// fakeAPI imitates Anthropic and OpenAI. It returns the prepared answers in sequence and stores the requests.
type fakeAPI struct {
	answers  []string
	requests []string
	headers  []http.Header
}

func (api *fakeAPI) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	api.requests = append(api.requests, string(body))
	api.headers = append(api.headers, request.Header)
	writer.Header().Set("Content-Type", "application/json")
	answer := api.answers[min(len(api.requests), len(api.answers))-1]
	if strings.Contains(answer, `"error":{`) {
		writer.WriteHeader(http.StatusUnauthorized)
	}
	_, _ = io.WriteString(writer, answer)
}

func message(stopReason string, content string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","content":[` + content + `],"stop_reason":"` +
		stopReason + `","usage":{"input_tokens":1000,"output_tokens":500}}`
}

func textBlock(choice string) string {
	quoted, _ := json.Marshal(choice)
	return `{"type":"text","text":` + string(quoted) + `}`
}

func newFakeClaude(t *testing.T, limitDollars float64, answers ...string) (*Claude, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{answers: answers}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	ledger := Ledger{Directory: t.TempDir(), LimitDollars: limitDollars}
	return NewClaude("key-of-the-test", ledger, option.WithBaseURL(server.URL), option.WithMaxRetries(0)), api
}

var noon = time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)

func exampleRequest() Request {
	names := &Names{}
	names.Hide("VPN", "Acme Berlin")
	return Request{
		Case: Case{
			Text:            "acme berlin is slow",
			Card:            CardCase{Headline: "Your VPN is not responding.", Advice: "Open Acme Berlin.", Reasons: []string{"The router 192.168.7.1 responds."}},
			PossibleRepairs: []PossibleRepair{{Repair: repair.RestartWiFi, Does: "Turn Wi-Fi off and on"}},
		},
		Names: names,
		Now:   noon,
	}
}

func TestClaudeGetsNoNamesAndTheAnswerContainsThem(t *testing.T) {
	claude, api := newFakeClaude(t, 5, message("end_turn", textBlock(
		`{"answer":"[VPN 1] is slow, your Wi-Fi is fine.","action":"none","repair":"none","until":""}`)))
	choice, err := claude.Recommend(context.Background(), exampleRequest())
	if err != nil {
		t.Fatal(err)
	}
	if choice.Answer != "Acme Berlin is slow, your Wi-Fi is fine." || choice.Source != SourceClaude {
		t.Errorf("unexpected choice: %+v", choice)
	}
	for _, secret := range []string{"Acme", "acme", "192.168.7.1", "key-of-the-test"} {
		if strings.Contains(api.requests[0], secret) {
			t.Errorf("the request contains %q: %s", secret, api.requests[0])
		}
	}
	for _, expected := range []string{`"model":"claude-opus-5-6"`, `"effort":"medium"`, `"fallbacks":"default"`, `"cache_control":{"type":"ephemeral"}`, "[VPN 1] is slow", "[address 1]"} {
		if !strings.Contains(api.requests[0], expected) {
			t.Errorf("the request does not contain %q: %s", expected, api.requests[0])
		}
	}
	if api.headers[0].Get("Authorization") != "Bearer key-of-the-test" {
		t.Error("the request does not contain the key of the user")
	}
}

func TestTheEnvironmentDoesNotChangeTheKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "key-of-another-program")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "token-of-another-program")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	claude, api := newFakeClaude(t, 5, message("end_turn", textBlock(`{"answer":"Fine.","action":"none","repair":"none","until":""}`)))
	_, err := claude.Recommend(context.Background(), exampleRequest())
	if err != nil {
		t.Fatal(err)
	}
	if sent := api.headers[0].Get("Authorization"); sent != "Bearer key-of-the-test" {
		t.Errorf("the request uses the environment: %s", sent)
	}
}

func TestClaudeMeasuresBeforeItAnswers(t *testing.T) {
	claude, api := newFakeClaude(
		t, 5,
		message("tool_use", `{"type":"tool_use","id":"use_1","name":"check_website","input":{"host":"[VPN 1]"}}`),
		message("end_turn", textBlock(`{"answer":"It is down for everybody.","action":"none","repair":"none","until":""}`)),
	)
	request := exampleRequest()
	var checked string
	request.Tools = []Tool{{
		Name: "check_website", Fields: []Field{{Name: "host"}},
		Run: func(_ context.Context, fields map[string]string) (string, error) {
			checked = fields["host"]
			return "10.1.2.3 is not responding", nil
		},
	}}
	choice, err := claude.Recommend(context.Background(), request)
	if err != nil || choice.Answer != "It is down for everybody." {
		t.Fatalf("%+v, %v", choice, err)
	}
	if checked != "Acme Berlin" {
		t.Errorf("the tool got %q instead of the real name", checked)
	}
	if !strings.Contains(api.requests[1], "[address 2] is not responding") {
		t.Errorf("the result is missing or contains an address: %s", api.requests[1])
	}
	first := strings.TrimSuffix(api.requests[0][strings.Index(api.requests[0], `"messages":[`):], "}")
	if !strings.Contains(api.requests[1], first[:strings.Index(first, `}],"role":"user"`)]) {
		t.Error("the second request changed the history")
	}
	dollars, err := claude.ledger.Dollars(noon)
	if err != nil || dollars < 0.0279 || dollars > 0.0281 {
		t.Errorf("two requests cost %f dollars, %v", dollars, err)
	}
}

func TestClaudeStopsAfterTheLastTurn(t *testing.T) {
	claude, api := newFakeClaude(t, 5, message("tool_use", `{"type":"tool_use","id":"use_1","name":"unknown","input":{}}`))
	_, err := claude.Recommend(context.Background(), exampleRequest())
	if !errors.Is(err, ErrBroken) || len(api.requests) != mostTurns {
		t.Errorf("%d requests, %v", len(api.requests), err)
	}
}

func TestAnUnusableAnswerIsAnError(t *testing.T) {
	const good = `{"answer":"Fine.","action":"none","repair":"none","until":""}`
	answers := map[string]string{
		"refusal":                 message("refusal", ""),
		"schema failure":          message("schema_enforcement_failed", textBlock(good)),
		"cut off":                 message("max_tokens", textBlock(good)),
		"no JSON":                 message("end_turn", textBlock("Restart your router.")),
		"unknown action":          message("end_turn", textBlock(`{"answer":"Done.","action":"run","repair":"none","until":""}`)),
		"repair that cannot help": message("end_turn", textBlock(`{"answer":"Try this.","action":"repair","repair":"disconnect_vpn","until":""}`)),
		"unknown repair":          message("end_turn", textBlock(`{"answer":"Try this.","action":"repair","repair":"rm -rf /","until":""}`)),
		"VPN alone":               message("end_turn", textBlock(`{"answer":"OK.","action":"alone","repair":"disconnect_vpn","until":""}`)),
		"pause in the past":       message("end_turn", textBlock(`{"answer":"OK.","action":"pause","repair":"none","until":"2026-12-26T08:00"}`)),
		"endless pause":           message("end_turn", textBlock(`{"answer":"OK.","action":"pause","repair":"none","until":"2099-01-01T08:00"}`)),
		"empty answer":            message("end_turn", textBlock(`{"answer":" ","action":"none","repair":"none","until":""}`)),
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			claude, api := newFakeClaude(t, 5, answer)
			choice, err := claude.Recommend(context.Background(), exampleRequest())
			if !errors.Is(err, ErrBroken) || len(api.requests) > 2 {
				t.Errorf("%+v, %v, %d requests", choice, err, len(api.requests))
			}
		})
	}
}

func TestClaudeGetsASecondTry(t *testing.T) {
	good := message("end_turn", textBlock(`{"answer":"Deriba always asks before this.","action":"none","repair":"none","until":""}`))
	refused := message("end_turn", textBlock(`{"answer":"OK.","action":"alone","repair":"turn_on_wifi","until":""}`))
	claude, api := newFakeClaude(t, 5, refused, good)
	choice, err := claude.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Deriba always asks before this." || len(api.requests) != 2 {
		t.Fatalf("%+v, %v, %d requests", choice, err, len(api.requests))
	}
	for _, expected := range []string{`\"action\":\"alone\"`, "Deriba cannot use this answer: the action alone is not possible for the repair", "Answer again."} {
		if !strings.Contains(api.requests[1], expected) {
			t.Errorf("the second request does not contain %q: %s", expected, api.requests[1])
		}
	}

	claude, api = newFakeClaude(t, 5, message("schema_enforcement_failed", textBlock(`{"answer":"Fi`)), good)
	choice, err = claude.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Deriba always asks before this." || len(api.requests) != 2 {
		t.Fatalf("%+v, %v, %d requests", choice, err, len(api.requests))
	}
	if api.requests[0] != api.requests[1] {
		t.Errorf("the second request contains the answer that did not fit to the schema: %s", api.requests[1])
	}
}

func TestClaudeCannotMeasureForever(t *testing.T) {
	claude, api := newFakeClaude(t, 5, message("tool_use", `{"type":"tool_use","id":"use_1","name":"check_website","input":{"host":"github.com"}}`))
	_, err := claude.Recommend(context.Background(), exampleRequest())
	if !errors.Is(err, ErrBroken) || len(api.requests) != mostTurns {
		t.Errorf("%v after %d requests", err, len(api.requests))
	}
	const last = "You cannot measure again. Answer now."
	if strings.Contains(api.requests[mostTurns-2], last) || !strings.Contains(api.requests[mostTurns-1], last) {
		t.Error("the model does not learn which request is the last one")
	}
}

// The API rejects a history whose blocks differ from the original ones, including empty blocks.
func TestTheHistoryKeepsTheThinkingOfTheModel(t *testing.T) {
	blocks := []string{
		`{"type":"thinking","thinking":"","signature":"signature-1"}`,
		`{"type":"fallback","from":{"model":"claude-opus-5-6"},"to":{"model":"claude-opus-4-8"}}`,
		`{"type":"thinking","thinking":"","signature":"signature-2"}`,
		`{"type":"tool_use","id":"use_1","name":"check_website","input":{"host":"github.com"}}`,
	}
	claude, api := newFakeClaude(t, 5, message("tool_use", strings.Join(blocks, ",")),
		message("end_turn", textBlock("I look at it.")+","+textBlock(`{"answer":"Fine.","action":"none","repair":"none","until":""}`)))
	choice, err := claude.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Fine." {
		t.Fatalf("%+v, %v", choice, err)
	}
	var second struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []any  `json:"content"`
		} `json:"messages"`
	}
	var sent []any
	err = errors.Join(json.Unmarshal([]byte(api.requests[1]), &second), json.Unmarshal([]byte("["+strings.Join(blocks, ",")+"]"), &sent))
	if err != nil || len(second.Messages) != 3 || !reflect.DeepEqual(second.Messages[1].Content, sent) {
		t.Errorf("the history contains %+v, %v", second.Messages, err)
	}
}

func TestTheCostsOfAllModelsCount(t *testing.T) {
	const usage = `"usage":{"input_tokens":412,"output_tokens":264,"iterations":[` +
		`{"type":"message","model":"claude-opus-5-6","input_tokens":3000,"output_tokens":1500,"cache_read_input_tokens":10000,"cache_creation_input_tokens":1000},` +
		`{"type":"fallback_message","model":"claude-opus-4-8","input_tokens":412,"output_tokens":264}]}`
	answer := message("end_turn", textBlock(`{"answer":"Fine.","action":"none","repair":"none","until":""}`))
	claude, _ := newFakeClaude(t, 5, strings.Replace(answer, `"usage":{"input_tokens":1000,"output_tokens":500}`, usage, 1))
	_, err := claude.Recommend(context.Background(), exampleRequest())
	if err != nil {
		t.Fatal(err)
	}
	// (3412 * 4 + 1764 * 20 + 10000 * 0.2 + 1000 * 5) microdollars
	if dollars, err := claude.ledger.Dollars(noon); err != nil || math.Abs(dollars-0.055928) > 1e-9 {
		t.Errorf("the request costs %f dollars, %v", dollars, err)
	}
}

func TestTheInstructionsNameTheRepairsThatAlwaysAsk(t *testing.T) {
	_, sentence, _ := strings.Cut(instructions, "This is not possible for ")
	sentence, _, isFound := strings.Cut(sentence, ".")
	if !isFound {
		t.Fatal("the instructions do not have this sentence")
	}
	for _, entry := range repair.Table {
		if strings.Contains(sentence, string(entry.ID)) == entry.MayRunAlone {
			t.Errorf("the sentence about %s is wrong: %s", entry.ID, sentence)
		}
	}
}

func TestTheQuestionBeforeHasNoNamesEither(t *testing.T) {
	claude, api := newFakeClaude(t, 5, message("end_turn", textBlock(`{"answer":"Fine.","action":"none","repair":"none","until":""}`)))
	request := exampleRequest()
	request.Case.Previous = &Exchange{Text: "why is acme berlin slow?", Answer: "Acme Berlin has a problem.", Action: ActionNone}
	_, err := claude.Recommend(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(api.requests[0], "[VPN 1] has a problem.") || strings.Contains(strings.ToLower(api.requests[0]), "acme") {
		t.Errorf("unexpected request: %s", api.requests[0])
	}
	if request.Case.Previous.Answer != "Acme Berlin has a problem." {
		t.Error("the request changed the case")
	}
}

func TestAWebsiteCannotCarryANameToAStranger(t *testing.T) {
	names := &Names{}
	names.Hide("computer", "marias-mac")
	if host := names.valueOf("[computer 1].example.com"); host != "[computer 1].example.com" {
		t.Errorf("a tool gets %q", host)
	}
}

func TestAWrongKeyIsNamedWithoutItsValue(t *testing.T) {
	claude, _ := newFakeClaude(t, 5, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	for _, err := range []error{claude.Check(context.Background()), second(claude.Recommend(context.Background(), exampleRequest()))} {
		if !errors.Is(err, ErrKey) || strings.Contains(err.Error(), "key-of-the-test") {
			t.Errorf("unexpected error: %v", err)
		}
	}
}

func second(_ Choice, err error) error { return err }

func TestTheLimitOfTheMonthStopsTheQuestions(t *testing.T) {
	claude, api := newFakeClaude(t, 0.01, message("end_turn", textBlock(`{"answer":"Fine.","action":"none","repair":"none","until":""}`)))
	first := second(claude.Recommend(context.Background(), exampleRequest()))
	again := second(claude.Recommend(context.Background(), exampleRequest()))
	if first != nil || !errors.Is(again, ErrLimit) || len(api.requests) != 1 {
		t.Errorf("%v, %v, %d requests", first, again, len(api.requests))
	}
	request := exampleRequest()
	request.Now = noon.AddDate(0, 0, 7)
	if err := second(claude.Recommend(context.Background(), request)); err != nil {
		t.Errorf("the limit is still reached in the next month: %v", err)
	}
}

func TestACompanyPaysThroughItsServer(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "key-of-the-environment")
	var paths, automatic []string
	hasBudget := true
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		paths = append(paths, request.URL.Path)
		automatic = append(automatic, request.Header.Get("X-Deriba-Automatic"))
		if key := request.Header.Get("Authorization"); key != "Bearer token-of-the-mac" || request.Header.Get("X-Api-Key") == "key-of-the-environment" {
			t.Errorf("the server gets the key %q", key)
		}
		writer.Header().Set("Content-Type", "application/json")
		if !hasBudget {
			writer.Header().Set("X-Should-Retry", "false")
			writer.WriteHeader(http.StatusPaymentRequired)
			_, _ = io.WriteString(writer, `{"type":"error","error":{"type":"billing_error","message":"The limit is reached."}}`)
			return
		}
		_, _ = io.WriteString(writer, message("end_turn", textBlock(`{"answer":"Everything works.","action":"none","repair":"none","until":""}`)))
	}))
	t.Cleanup(server.Close)
	claude := NewCompany(ServiceClaude, server.URL, "token-of-the-mac", server.Client())
	request := exampleRequest()
	request.IsAutomatic = true
	choice, err := claude.Recommend(context.Background(), request)
	if err != nil || choice.Answer != "Everything works." {
		t.Fatalf("%+v, %v", choice, err)
	}
	request.IsAutomatic, hasBudget = false, false
	_, err = claude.Recommend(context.Background(), request)
	if !errors.Is(err, ErrCompanyLimit) {
		t.Errorf("a company without a budget gives %v", err)
	}
	if !slices.Equal(paths, []string{"/mac/claude/v1/messages", "/mac/claude/v1/messages"}) || !slices.Equal(automatic, []string{"1", ""}) {
		t.Errorf("%v, %v", paths, automatic)
	}
}
