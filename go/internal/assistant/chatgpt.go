package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"
)

// ChatGPT sends requests to the Responses API of OpenAI, with the API key of the user or through the server
// of a company.
type ChatGPT struct {
	// address is the beginning of all URLs, such as https://api.openai.com/v1.
	address string
	key     string
	client  *http.Client
	// ledger is nil if a company pays, because its server records the costs.
	ledger *Ledger
}

const (
	// ModelOfChatGPT costs half as much as ModelOfClaude.
	ModelOfChatGPT   = "gpt-6.2-sol"
	addressOfChatGPT = "https://api.openai.com/v1"
	// mostTokensOfChatGPT limits the output of one request, including the thinking of the model.
	mostTokensOfChatGPT = 16_000
	// longestResponse is the size limit in bytes for a response.
	longestResponse = 4 << 20
	// timeBeforeRetry is the delay before the only repetition of a request.
	timeBeforeRetry = time.Second
)

// NewChatGPT returns an assistant that uses the API key of the user.
func NewChatGPT(key string, ledger Ledger) *ChatGPT {
	return &ChatGPT{address: addressOfChatGPT, key: key, client: &http.Client{}, ledger: &ledger}
}

// The types below contain the part of the Responses API that Deriba uses.

type requestToChatGPT struct {
	Model string `json:"model"`
	// Input is the complete conversation, because OpenAI does not store it.
	Input           []any               `json:"input"`
	Tools           []functionOfChatGPT `json:"tools,omitempty"`
	ToolChoice      string              `json:"tool_choice,omitempty"`
	Text            textOfChatGPT       `json:"text"`
	Reasoning       reasoningOfChatGPT  `json:"reasoning"`
	MaxOutputTokens int                 `json:"max_output_tokens"`
	Store           bool                `json:"store"`
}

type messageToChatGPT struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type functionOfChatGPT struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Strict      bool           `json:"strict"`
}

type textOfChatGPT struct {
	Format formatOfChatGPT `json:"format"`
}

type formatOfChatGPT struct {
	Type   string         `json:"type"`
	Name   string         `json:"name"`
	Schema map[string]any `json:"schema"`
	Strict bool           `json:"strict"`
}

type reasoningOfChatGPT struct {
	Effort string `json:"effort"`
}

type resultForChatGPT struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

type responseOfChatGPT struct {
	Status string `json:"status"`
	// Output contains the unchanged items, because the API requires them in the next request.
	Output []json.RawMessage `json:"output"`
	Usage  usageOfChatGPT    `json:"usage"`
}

type itemOfChatGPT struct {
	Type string `json:"type"`
	// These fields belong to the type function_call.
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	// Content belongs to the type message.
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type usageOfChatGPT struct {
	// InputTokens includes the tokens of InputDetails.
	InputTokens  int64 `json:"input_tokens"`
	InputDetails struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens int64 `json:"output_tokens"`
}

// Prices of the model in microdollars per token.
const (
	priceOfInputOfChatGPT      = 2.0
	priceOfOutputOfChatGPT     = 10.0
	priceOfCacheReadOfChatGPT  = 0.1
	priceOfCacheWriteOfChatGPT = 2.5
)

// cost returns the cost of a request in microdollars.
func (usage usageOfChatGPT) cost() int64 {
	read, written := usage.InputDetails.CachedTokens, usage.InputDetails.CacheWriteTokens
	return int64(priceOfInputOfChatGPT*float64(usage.InputTokens-read-written) + priceOfOutputOfChatGPT*float64(usage.OutputTokens) +
		priceOfCacheReadOfChatGPT*float64(read) + priceOfCacheWriteOfChatGPT*float64(written))
}

// Check returns an error if the API key is not valid. The request is free of charge.
func (chatGPT *ChatGPT) Check(ctx context.Context) error {
	_, err := chatGPT.send(ctx, http.MethodGet, "/models/"+ModelOfChatGPT, nil, nil)
	return err
}

func (chatGPT *ChatGPT) Recommend(ctx context.Context, request Request) (Choice, error) {
	if chatGPT.ledger != nil {
		err := chatGPT.ledger.Check(request.Now)
		if err != nil {
			return Choice{}, err
		}
	}
	document, err := request.document()
	if err != nil {
		return Choice{}, err
	}
	question := requestToChatGPT{
		Model: ModelOfChatGPT,
		// The field "instructions" of the API would prevent the cache from storing the instructions.
		Input:           []any{messageToChatGPT{"developer", instructions}, messageToChatGPT{"user", document}},
		Tools:           toolsOfChatGPT(request.Tools),
		Text:            textOfChatGPT{formatOfChatGPT{Type: "json_schema", Name: "choice", Schema: schema(), Strict: true}},
		Reasoning:       reasoningOfChatGPT{"medium"},
		MaxOutputTokens: mostTokensOfChatGPT,
	}
	headers := http.Header{}
	if request.IsAutomatic {
		headers.Set("X-Deriba-Automatic", "1")
	}
	isSecondTry := false
	for turn := 1; turn <= mostTurns; turn++ {
		if turn == mostTurns && len(question.Tools) > 0 {
			question.ToolChoice = "none"
		}
		response, err := chatGPT.respond(ctx, question, headers)
		if err != nil {
			return Choice{}, err
		}
		// Send the header only once, because the company counts questions and not the requests for measurements.
		headers = nil
		if chatGPT.ledger != nil {
			err = chatGPT.ledger.Add(request.Now, response.Usage.cost())
			if err != nil {
				return Choice{}, err
			}
		}
		if response.Status != "completed" {
			return Choice{}, fmt.Errorf("%w: the answer has the status %q", ErrBroken, response.Status)
		}
		text, calls, err := response.read()
		if err != nil {
			return Choice{}, err
		}
		for _, item := range response.Output {
			question.Input = append(question.Input, item)
		}
		if len(calls) > 0 {
			for _, call := range calls {
				question.Input = append(question.Input, request.resultOf(ctx, call))
			}
			continue
		}
		choice, err := readChoice(text, request, SourceChatGPT)
		if err == nil || isSecondTry || turn == mostTurns {
			return choice, err
		}
		isSecondTry = true
		question.Input = append(question.Input, messageToChatGPT{"user", askAgain(err)})
	}
	return Choice{}, fmt.Errorf("%w: the model did not return a result after %d requests", ErrBroken, mostTurns)
}

func toolsOfChatGPT(tools []Tool) []functionOfChatGPT {
	functions := make([]functionOfChatGPT, 0, len(tools))
	for _, tool := range tools {
		properties, required := tool.parameters()
		functions = append(functions, functionOfChatGPT{
			Type: "function", Name: tool.Name, Description: tool.Description, Strict: true,
			Parameters: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false},
		})
	}
	return functions
}

// read returns the calls of tools and the last text, because the model can write other text before the
// answer.
func (response responseOfChatGPT) read() (string, []itemOfChatGPT, error) {
	var text string
	var calls []itemOfChatGPT
	for _, content := range response.Output {
		var item itemOfChatGPT
		err := json.Unmarshal(content, &item)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %w", ErrBroken, err)
		}
		if item.Type == "function_call" {
			calls = append(calls, item)
		}
		for _, part := range item.Content {
			switch part.Type {
			case "output_text":
				text = part.Text
			case "refusal":
				return "", nil, fmt.Errorf("%w: the model refused to answer", ErrBroken)
			}
		}
	}
	return text, calls, nil
}

// resultOf runs the measurement that the model requested.
func (request Request) resultOf(ctx context.Context, call itemOfChatGPT) resultForChatGPT {
	result, err := request.runTool(ctx, call.Name, call.Arguments)
	if err != nil {
		result = "Error: " + err.Error()
	}
	return resultForChatGPT{Type: "function_call_output", CallID: call.CallID, Output: request.Names.Cover(result)}
}

func (chatGPT *ChatGPT) respond(ctx context.Context, question requestToChatGPT, headers http.Header) (responseOfChatGPT, error) {
	body, err := json.Marshal(question)
	if err != nil {
		return responseOfChatGPT{}, err
	}
	content, err := chatGPT.send(ctx, http.MethodPost, "/responses", body, headers)
	if err != nil {
		return responseOfChatGPT{}, err
	}
	var response responseOfChatGPT
	err = json.Unmarshal(content, &response)
	if err != nil {
		return responseOfChatGPT{}, fmt.Errorf("%w: %w", ErrBroken, err)
	}
	return response, nil
}

// send returns the body of a successful response. It repeats the request once after a temporary failure.
func (chatGPT *ChatGPT) send(ctx context.Context, method string, path string, body []byte, headers http.Header) ([]byte, error) {
	for isRepeated := false; ; isRepeated = true {
		content, status, mayRepeat, err := chatGPT.sendOnce(ctx, method, path, body, headers)
		if err == nil && status == http.StatusOK {
			return content, nil
		}
		if mayRepeat && !isRepeated && wait(ctx, timeBeforeRetry) == nil {
			continue
		}
		if err != nil {
			return nil, err
		}
		return nil, chatGPT.explain(status, content)
	}
}

func wait(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

func (chatGPT *ChatGPT) sendOnce(ctx context.Context, method string, path string, body []byte, headers http.Header) (content []byte, status int, mayRepeat bool, err error) {
	request, err := http.NewRequestWithContext(ctx, method, chatGPT.address+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, false, err
	}
	maps.Copy(request.Header, headers)
	request.Header.Set("Authorization", "Bearer "+chatGPT.key)
	request.Header.Set("Content-Type", "application/json")
	response, err := chatGPT.client.Do(request)
	if err != nil {
		return nil, 0, true, err
	}
	defer response.Body.Close()
	content, err = io.ReadAll(io.LimitReader(response.Body, longestResponse))
	if err != nil {
		// OpenAI has already charged for this answer, and another one would cost the same again.
		return nil, 0, false, err
	}
	isTemporary := slices.Contains([]int{http.StatusRequestTimeout, http.StatusTooManyRequests}, response.StatusCode) || response.StatusCode >= http.StatusInternalServerError
	mayRepeat = isTemporary && response.Header.Get("X-Should-Retry") != "false" && !isAboutAccount(response.StatusCode, content)
	return content, response.StatusCode, mayRepeat, nil
}

// explain omits the message of OpenAI about a wrong key, because the message contains a part of the key.
func (chatGPT *ChatGPT) explain(status int, content []byte) error {
	if chatGPT.ledger == nil {
		err := refusalOfCompany(status)
		if err != nil {
			return err
		}
	}
	// Unlike Anthropic, OpenAI uses the status 403 for countries in which its service is not available.
	if status == http.StatusUnauthorized {
		return ErrKey
	}
	if isAboutAccount(status, content) {
		return AccountError{ServiceChatGPT}
	}
	var failure struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(content, &failure)
	return fmt.Errorf("the server of OpenAI responded with the HTTP status %d: %s", status, failure.Error.Message)
}
