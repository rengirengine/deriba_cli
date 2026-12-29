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

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const fine = `{"answer":"Fine.","action":"none","repair":"none","until":""}`

func responseWith(status string, items ...string) string {
	return `{"id":"resp_1","object":"response","status":"` + status + `","error":null,"output":[` + strings.Join(items, ",") +
		`],"usage":{"input_tokens":12000,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000},"output_tokens":500}}`
}

func outputText(text string) string {
	quoted, _ := json.Marshal(text)
	return `{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":` + string(quoted) + `,"annotations":[]}]}`
}

const callOfWebsite = `{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"check_website","arguments":"{\"host\":\"[VPN 1]\"}"}`

func newFakeChatGPT(t *testing.T, limitDollars float64, answers ...string) (*ChatGPT, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{answers: answers}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	chatGPT := NewChatGPT("sk-proj-key-of-the-test", Ledger{Directory: t.TempDir(), LimitDollars: limitDollars})
	chatGPT.address = server.URL
	return chatGPT, api
}

func TestChatGPTGetsNoNamesAndTheAnswerContainsThem(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "key-of-another-program")
	chatGPT, api := newFakeChatGPT(t, 5, responseWith("completed",
		outputText("I look at it."), outputText(`{"answer":"[VPN 1] is slow, your Wi-Fi is fine.","action":"none","repair":"none","until":""}`)))
	choice, err := chatGPT.Recommend(context.Background(), exampleRequest())
	if err != nil {
		t.Fatal(err)
	}
	if choice.Answer != "Acme Berlin is slow, your Wi-Fi is fine." || choice.Source != SourceChatGPT {
		t.Errorf("unexpected choice: %+v", choice)
	}
	for _, secret := range []string{"Acme", "acme", "192.168.7.1", "key-of-the-test"} {
		if strings.Contains(api.requests[0], secret) {
			t.Errorf("the request contains %q: %s", secret, api.requests[0])
		}
	}
	for _, expected := range []string{
		`"model":"gpt-6.2-sol"`, `"effort":"medium"`, `"store":false`, `"role":"developer"`, `"type":"json_schema"`, `"strict":true`, "[VPN 1] is slow", "[address 1]",
	} {
		if !strings.Contains(api.requests[0], expected) {
			t.Errorf("the request does not contain %q: %s", expected, api.requests[0])
		}
	}
	if api.headers[0].Get("Authorization") != "Bearer sk-proj-key-of-the-test" {
		t.Error("the request does not contain the key of the user")
	}
	// 1000 * 2 + 4000 * 0.1 + 7000 * 2.5 + 500 * 10 microdollars
	if dollars, err := chatGPT.ledger.Dollars(noon); err != nil || math.Abs(dollars-0.0249) > 1e-9 {
		t.Errorf("the request costs %f dollars, %v", dollars, err)
	}
}

// OpenAI does not store the conversation. It rejects a history in which its own items are changed.
func TestChatGPTMeasuresBeforeItAnswers(t *testing.T) {
	reasoning := `{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"secret-1"}`
	chatGPT, api := newFakeChatGPT(t, 5, responseWith("completed", reasoning, callOfWebsite), responseWith("completed", outputText(fine)))
	request := exampleRequest()
	var checked string
	request.Tools = []Tool{{
		Name: "check_website", Description: "Opens a website.", Fields: []Field{{"host", "The host"}},
		Run: func(_ context.Context, fields map[string]string) (string, error) {
			checked = fields["host"]
			return "10.1.2.3 is not responding", nil
		},
	}}
	choice, err := chatGPT.Recommend(context.Background(), request)
	if err != nil || choice.Answer != "Fine." || checked != "Acme Berlin" {
		t.Fatalf("%+v, %v, the tool got %q", choice, err, checked)
	}
	var first, second struct {
		Input []any `json:"input"`
		Tools []any `json:"tools"`
	}
	var expected []any
	err = errors.Join(json.Unmarshal([]byte(api.requests[0]), &first), json.Unmarshal([]byte(api.requests[1]), &second), json.Unmarshal([]byte(
		"["+reasoning+","+callOfWebsite+`,{"type":"function_call_output","call_id":"call_1","output":"[address 2] is not responding"}]`), &expected))
	if err != nil || !reflect.DeepEqual(second.Input, append(slices.Clone(first.Input), expected...)) {
		t.Errorf("the second request contains %+v, %v", second.Input, err)
	}
	if len(first.Tools) != 1 || !reflect.DeepEqual(first.Tools, second.Tools) {
		t.Errorf("the tools changed from %+v to %+v", first.Tools, second.Tools)
	}
}

func TestChatGPTCannotMeasureForever(t *testing.T) {
	chatGPT, api := newFakeChatGPT(t, 5, responseWith("completed", callOfWebsite))
	request := exampleRequest()
	request.Tools = []Tool{{Name: "check_website", Fields: []Field{{Name: "host"}}, Run: func(context.Context, map[string]string) (string, error) { return "", errors.New("it failed") }}}
	_, err := chatGPT.Recommend(context.Background(), request)
	if !errors.Is(err, ErrBroken) || len(api.requests) != mostTurns {
		t.Fatalf("%v after %d requests", err, len(api.requests))
	}
	const last = `"tool_choice":"none"`
	if strings.Contains(api.requests[mostTurns-2], last) || !strings.Contains(api.requests[mostTurns-1], last) || !strings.Contains(api.requests[1], "Error: it failed") {
		t.Errorf("the last request can still measure, or the model does not learn the failure: %s", api.requests[mostTurns-1])
	}
}

func TestAnUnusableAnswerOfChatGPTIsAnError(t *testing.T) {
	const refusal = `{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"No."}]}`
	for name, test := range map[string]struct {
		answer   string
		requests int
	}{
		"refusal":        {responseWith("completed", refusal), 1},
		"cut off":        {responseWith("incomplete", outputText(fine)), 1},
		"failed":         {responseWith("failed"), 1},
		"no JSON":        {responseWith("completed", outputText("Restart your router.")), 2},
		"no answer":      {responseWith("completed"), 2},
		"no document":    {`<html>`, 1},
		"unknown repair": {responseWith("completed", outputText(`{"answer":"Try this.","action":"repair","repair":"rm -rf /","until":""}`)), 2},
	} {
		t.Run(name, func(t *testing.T) {
			chatGPT, api := newFakeChatGPT(t, 5, test.answer)
			choice, err := chatGPT.Recommend(context.Background(), exampleRequest())
			if !errors.Is(err, ErrBroken) || len(api.requests) != test.requests {
				t.Errorf("%+v, %v, %d requests", choice, err, len(api.requests))
			}
		})
	}
}

func TestChatGPTGetsASecondTry(t *testing.T) {
	refused := outputText(`{"answer":"OK.","action":"alone","repair":"turn_on_wifi","until":""}`)
	chatGPT, api := newFakeChatGPT(t, 5, responseWith("completed", refused), responseWith("completed", outputText(fine)))
	choice, err := chatGPT.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Fine." || len(api.requests) != 2 || !strings.Contains(api.requests[1], "Deriba cannot use this answer") {
		t.Fatalf("%+v, %v, %d requests", choice, err, len(api.requests))
	}
}

func TestAWrongKeyOfOpenAIIsNamedWithoutItsValue(t *testing.T) {
	chatGPT, api := newFakeChatGPT(t, 5, `{"error":{"message":"Incorrect API key provided: sk-proj-key-of-the-test","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`)
	for _, err := range []error{chatGPT.Check(context.Background()), second(chatGPT.Recommend(context.Background(), exampleRequest()))} {
		if !errors.Is(err, ErrKey) || strings.Contains(err.Error(), "key-of-the-test") {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if len(api.requests) != 2 {
		t.Errorf("a wrong key was sent %d times", len(api.requests))
	}
}

// The API key is valid in these cases, and another attempt does not help.
func TestAnAccountWithoutCreditIsNamed(t *testing.T) {
	status, body, requests := 0, "", 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests++
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, body)
	}))
	t.Cleanup(server.Close)
	ledger := Ledger{Directory: t.TempDir(), LimitDollars: 5}
	chatGPT := NewChatGPT("sk-key-of-the-test", ledger)
	chatGPT.address = server.URL
	claude := NewClaude("sk-ant-key-of-the-test", ledger, option.WithBaseURL(server.URL), option.WithMaxRetries(0))
	for _, test := range []struct {
		present Assistant
		status  int
		body    string
		want    Service
	}{
		{chatGPT, 429, `{"error":{"message":"No credit.","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`, ServiceChatGPT},
		{chatGPT, 429, `{"error":{"message":"No credit.","type":null,"param":null,"code":"credit_balance_exhausted"}}`, ServiceChatGPT},
		{claude, 402, `{"type":"error","error":{"type":"billing_error","message":"No credit."}}`, ServiceClaude},
		{claude, 429, `{"type":"error","error":{"type":"rate_limit_error","message":"No credit.","details":{"error_code":"enforced_spend_limit_reached"}}}`, ServiceClaude},
		{claude, 429, `{"type":"error","error":{"type":"rate_limit_error","message":"Too fast."}}`, ""},
	} {
		status, body, requests = test.status, test.body, 0
		err := second(test.present.Recommend(context.Background(), exampleRequest()))
		var accountError AccountError
		_ = errors.As(err, &accountError)
		if err == nil || requests != 1 || accountError.Service != test.want {
			t.Errorf("status %d with %s: %v after %d requests, want an error about the account at %q", test.status, test.body, err, requests, test.want)
		}
	}
}

func TestTheLimitOfTheMonthCountsBothServices(t *testing.T) {
	chatGPT, api := newFakeChatGPT(t, 0.02, responseWith("completed", outputText(fine)))
	claude, apiOfClaude := newFakeClaude(t, 0.02, message("end_turn", textBlock(fine)))
	claude.ledger = chatGPT.ledger
	first := second(chatGPT.Recommend(context.Background(), exampleRequest()))
	again := second(chatGPT.Recommend(context.Background(), exampleRequest()))
	other := second(claude.Recommend(context.Background(), exampleRequest()))
	if first != nil || !errors.Is(again, ErrLimit) || !errors.Is(other, ErrLimit) || len(api.requests) != 1 || len(apiOfClaude.requests) != 0 {
		t.Errorf("%v, %v, %v, %d requests", first, again, other, len(api.requests))
	}
}

func TestATemporaryFailureIsRepeatedOnce(t *testing.T) {
	for _, test := range []struct {
		status int
		header string
		want   int
	}{
		{http.StatusServiceUnavailable, "", 2}, {http.StatusTooManyRequests, "", 2}, {http.StatusTooManyRequests, "false", 1},
		{http.StatusForbidden, "", 1}, {http.StatusBadRequest, "", 1},
	} {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			requests++
			if body, _ := io.ReadAll(request.Body); !strings.Contains(string(body), "developer") {
				t.Errorf("request %d has the body %q", requests, body)
			}
			writer.Header().Set("X-Should-Retry", test.header)
			writer.WriteHeader(test.status)
			_, _ = io.WriteString(writer, `{"error":{"message":"Not now."}}`)
		}))
		chatGPT := NewChatGPT("sk-key-of-the-test", Ledger{Directory: t.TempDir(), LimitDollars: 5})
		chatGPT.address = server.URL
		_, err := chatGPT.Recommend(context.Background(), exampleRequest())
		server.Close()
		if err == nil || errors.Is(err, ErrKey) || !strings.Contains(err.Error(), "Not now.") || requests != test.want {
			t.Errorf("status %d: %v after %d requests, want %d", test.status, err, requests, test.want)
		}
	}
}

func TestAKeyDeterminesTheService(t *testing.T) {
	for key, want := range map[string]Service{
		"sk-ant-api03-x": ServiceClaude, "sk-proj-x": ServiceChatGPT, "sk-svcacct-x": ServiceChatGPT, "sk-x": ServiceChatGPT, "password": "", "": "",
	} {
		if service := ServiceOf(key); service != want {
			t.Errorf("%q belongs to %q, want %q", key, service, want)
		}
	}
	if _, isChatGPT := New("sk-proj-x", Ledger{}).(*ChatGPT); !isChatGPT {
		t.Error("a key from OpenAI does not connect ChatGPT")
	}
	if _, isClaude := New("sk-ant-x", Ledger{}).(*Claude); !isClaude {
		t.Error("a key from Anthropic does not connect Claude")
	}
}

func TestACompanyPaysForChatGPTThroughItsServer(t *testing.T) {
	var paths, automatic []string
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		paths = append(paths, request.URL.Path)
		automatic = append(automatic, request.Header.Get("X-Deriba-Automatic"))
		if key := request.Header.Get("Authorization"); key != "Bearer token-of-the-mac" {
			t.Errorf("the server gets the key %q", key)
		}
		writer.WriteHeader(status)
		answer := responseWith("completed", callOfWebsite)
		if len(paths) > 1 {
			answer = responseWith("completed", outputText(fine))
		}
		_, _ = io.WriteString(writer, answer)
	}))
	t.Cleanup(server.Close)
	present := NewCompany(ServiceChatGPT, server.URL, "token-of-the-mac", server.Client())
	request := exampleRequest()
	request.IsAutomatic = true
	choice, err := present.Recommend(context.Background(), request)
	if err != nil || choice.Answer != "Fine." {
		t.Fatalf("%+v, %v", choice, err)
	}
	// Only the first request of a question counts as automatic.
	if !slices.Equal(paths, []string{"/mac/chatgpt/v1/responses", "/mac/chatgpt/v1/responses"}) || !slices.Equal(automatic, []string{"1", ""}) {
		t.Errorf("%v, %v", paths, automatic)
	}
	for refusal, want := range map[int]error{http.StatusPaymentRequired: ErrCompanyLimit, http.StatusUnauthorized: errRefusedByCompany} {
		status = refusal
		if err := second(present.Recommend(context.Background(), request)); !errors.Is(err, want) {
			t.Errorf("status %d gives %v", refusal, err)
		}
	}
}
