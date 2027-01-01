package main

import (
	"encoding/json"
	"strconv"
)

// The wire contract with the Hermes adapter (technical specification section 3:
// "Hermes -> LLM gateway: LLM request - must include: Chat ID, model alias").
//
// One request line, one response line, JSON, carrying schema 1. Unknown fields
// are refused. That is not fussiness: the caller must not be able to reach the
// provider settings, so a request that carries a "provider" block, a model name
// or a base URL is rejected outright instead of being quietly ignored. A caller
// cannot widen its own privacy by asking for something this struct does not
// have.

const SchemaVersion = 1

// Origin records who asked for the turn. It is the same vocabulary the action
// service uses for impetus, and it decides what a spent limit means: work the AI
// started itself pauses, while the user's own request is refused with a note
// that confirmation is needed.
type Origin string

const (
	OriginUser        Origin = "user"
	OriginMaintenance Origin = "maintenance"
	OriginSuggestion  Origin = "suggestion"
)

// Message is one turn of the conversation. The text is what M1 needed; the
// tool fields are model wire for the Wave-2 action path — an assistant
// message may carry the calls it made, and a tool message carries the
// result with the call id it answers. The gateway passes them through
// opaquely; the action service behind the tool stays the only tool source.
type Message struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// LLMRequest is what the Hermes adapter sends.
type LLMRequest struct {
	Schema          int             `json:"schema"`
	Request         string          `json:"request"`
	Chat            string          `json:"chat"`
	Alias           string          `json:"alias"`
	Origin          Origin          `json:"origin"`
	Messages        []Message       `json:"messages"`
	MaxOutputTokens int             `json:"max_output_tokens"`
	System          string          `json:"system"`
	Tools           json.RawMessage `json:"tools,omitempty"`
}

// Usage is the token accounting for one exchange.
type Usage struct {
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	Source           string `json:"source"`
}

// LLMResponse is what the gateway answers with. Status is "ok" or "denied"; a
// denied response always carries a code and a message the desktop can show.
type LLMResponse struct {
	Schema               int             `json:"schema"`
	Request              string          `json:"request"`
	Status               string          `json:"status"`
	Code                 string          `json:"code,omitempty"`
	Message              string          `json:"message,omitempty"`
	RequiresConfirmation bool            `json:"requires_confirmation,omitempty"`
	Text                 string          `json:"text,omitempty"`
	ToolCalls            json.RawMessage `json:"tool_calls,omitempty"`
	Model                string          `json:"model,omitempty"`
	Provider             string          `json:"provider,omitempty"`
	Alias                string          `json:"alias,omitempty"`
	Usage                *Usage          `json:"usage,omitempty"`
	CostUSD              float64         `json:"cost_usd,omitempty"`
	Counters             CounterSnapshot `json:"counters"`
}

// Denial codes. Each one names something the operator can act on.
const (
	CodeBadRequest         = "bad_request"
	CodeUnknownAlias       = "unknown_alias"
	CodeNoAPIKey           = "no_api_key"
	CodeLimitNotSet        = "limit_not_set"
	CodeLimitReached       = "limit_reached"
	CodePrivacyUnavailable = "privacy_unavailable"
	CodeLocalModelDown     = "local_model_unavailable"
	CodeProviderError      = "provider_error"
)

// Validate checks the parts of a request the gateway depends on.
func (r LLMRequest) Validate() error {
	if r.Schema != SchemaVersion {
		return &RequestError{Code: CodeBadRequest, Message: "request schema " + strconv.Itoa(r.Schema) + " is not supported (expected " + strconv.Itoa(SchemaVersion) + ")"}
	}
	if r.Chat == "" {
		return &RequestError{Code: CodeBadRequest, Message: "request must name the chat it belongs to"}
	}
	if r.Alias == "" {
		return &RequestError{Code: CodeBadRequest, Message: "request must name a model alias"}
	}
	if len(r.Messages) == 0 && r.System == "" {
		return &RequestError{Code: CodeBadRequest, Message: "request carries no messages"}
	}
	switch r.Origin {
	case OriginUser, OriginMaintenance, OriginSuggestion:
	default:
		return &RequestError{Code: CodeBadRequest, Message: "origin must be user, maintenance or suggestion"}
	}
	if r.MaxOutputTokens < 0 {
		return &RequestError{Code: CodeBadRequest, Message: "max_output_tokens cannot be negative"}
	}
	for _, message := range r.Messages {
		switch message.Role {
		case "system", "user", "assistant", "tool":
		default:
			return &RequestError{Code: CodeBadRequest, Message: "message role " + message.Role + " is not system, user, assistant or tool"}
		}
	}
	return nil
}

// RequestError is a refusal the caller caused.
type RequestError struct {
	Code    string
	Message string
}

func (e *RequestError) Error() string { return e.Message }
