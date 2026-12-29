package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Service is a language model on the internet that requires an API key.
type Service string

const (
	ServiceClaude  Service = "claude"
	ServiceChatGPT Service = "chatgpt"
)

// ServiceOf returns the service that issued an API key, or an empty string for other texts. The keys of
// Anthropic begin with sk-ant-, and those of OpenAI for example with sk-proj-.
func ServiceOf(key string) Service {
	switch {
	case strings.HasPrefix(key, "sk-ant-"):
		return ServiceClaude
	case strings.HasPrefix(key, "sk-"):
		return ServiceChatGPT
	}
	return ""
}

// Name returns the name that people know.
func (service Service) Name() string {
	if service == ServiceChatGPT {
		return "ChatGPT"
	}
	return "Claude"
}

// Operator returns the company that receives the questions and charges for the answers.
func (service Service) Operator() string {
	if service == ServiceChatGPT {
		return "OpenAI"
	}
	return "Anthropic"
}

// Model returns the name of the model that answers.
func (service Service) Model() string {
	if service == ServiceChatGPT {
		return ModelOfChatGPT
	}
	return ModelOfClaude
}

// Online is an assistant that uses an API key.
type Online interface {
	Assistant
	// Check returns an error if the API key is not valid. The request is free of charge.
	Check(ctx context.Context) error
}

// New returns the assistant that belongs to the API key of the user.
func New(key string, ledger Ledger) Online {
	if ServiceOf(key) == ServiceChatGPT {
		return NewChatGPT(key, ledger)
	}
	return NewClaude(key, ledger)
}

var (
	// ErrCompanyLimit is returned if the company has reached its spending limit.
	ErrCompanyLimit = errors.New("your company has reached its monthly spending limit for questions to Claude and ChatGPT")
	// ErrKey is returned if the service rejects the API key.
	ErrKey = errors.New("Anthropic or OpenAI rejected your API key. Check whether you copied the whole key, or create a new key in your Anthropic or OpenAI account")

	// errRefusedByCompany is returned if the administrator has removed this Mac from the company.
	errRefusedByCompany = errors.New("the server of your company does not recognize this Mac")
)

// AccountError is returned if the account of the user at the service does not have credit or has reached a
// limit. The API key is valid in this case.
type AccountError struct{ Service Service }

func (err AccountError) Error() string {
	return err.Service.Name() + " did not answer the question, because your " + err.Service.Operator() + " account does not have credit or has reached a spending or usage limit"
}

// codesOfAccount are the error codes of Anthropic and OpenAI for missing credit and for limits of the account.
// The status is 429, as for too many requests, but another attempt does not help. The server has the same list
// (CODES_OF_THE_ACCOUNT in server/fleet/llm.py).
var codesOfAccount = []string{
	"enforced_spend_limit_reached",
	"credit_balance_exhausted", "organization_spend_limit_exceeded", "project_spend_limit_exceeded",
	"api_key_spend_limit_exceeded", "organization_usage_limit_exceeded",
}

// isAboutAccount returns true if a response means that the account does not have credit or has reached a limit.
func isAboutAccount(status int, content []byte) bool {
	if status != http.StatusTooManyRequests {
		return status == http.StatusPaymentRequired
	}
	var failure struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Details struct {
				Code string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(content, &failure)
	return failure.Error.Type == "insufficient_quota" ||
		slices.Contains(codesOfAccount, failure.Error.Code) || slices.Contains(codesOfAccount, failure.Error.Details.Code)
}
