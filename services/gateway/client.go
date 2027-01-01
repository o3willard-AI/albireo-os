package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The OpenRouter client, and the only place the privacy fields are built.
//
// Technical specification section 5 lists five fields that must be on every
// request. They are assembled here from the registry's attested pair, so there
// is no argument, flag or request field that can produce a weaker set: the
// caller asks for an alias, and the alias already decided the provider.

// providerBlock is the privacy block, field for field.
type providerBlock struct {
	Only              []string `json:"only"`
	AllowFallbacks    bool     `json:"allow_fallbacks"`
	RequireParameters bool     `json:"require_parameters"`
	DataCollection    string   `json:"data_collection"`
	ZDR               bool     `json:"zdr"`
}

// privacyFor builds the block for a verified pair. This is the only constructor,
// and it always sets the strictest values the specification allows.
func privacyFor(pair ModelPair) *providerBlock {
	return &providerBlock{
		Only:              []string{pair.Provider},
		AllowFallbacks:    false,
		RequireParameters: true,
		DataCollection:    "deny",
		ZDR:               true,
	}
}

type usageRequest struct {
	Include bool `json:"include"`
}

type wireMessage struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

type chatRequest struct {
	Model     string          `json:"model"`
	Messages  []wireMessage   `json:"messages"`
	Tools     json.RawMessage `json:"tools,omitempty"`
	MaxTokens int             `json:"max_tokens,omitempty"`
	Usage     *usageRequest   `json:"usage,omitempty"`
	Provider  *providerBlock  `json:"provider,omitempty"`
}

type chatResponse struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Choices  []struct {
		Message struct {
			Content   string          `json:"content"`
			ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64   `json:"prompt_tokens"`
		CompletionTokens int64   `json:"completion_tokens"`
		TotalTokens      int64   `json:"total_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
	Error *struct {
		Message  string `json:"message"`
		Code     int    `json:"code"`
		Metadata struct {
			AvailableProviders []string `json:"available_providers"`
			RequestedProviders []string `json:"requested_providers"`
		} `json:"metadata"`
	} `json:"error"`
}

// Completion is what one exchange produced.
type Completion struct {
	Text             string
	ToolCalls        json.RawMessage
	Model            string
	Provider         string
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	CostUSD          float64
	// UsageSource is "provider" when the server reported its own figures and
	// "estimated" when the gateway had to fall back to its pessimistic local
	// estimate, as a local model without usage reporting requires.
	UsageSource string
}

// PrivacyError means the provider could not be used under the required privacy
// conditions. It is never retried with weaker settings.
type PrivacyError struct{ Message string }

func (e PrivacyError) Error() string { return e.Message }

// ProviderError means the request reached the provider and failed there.
type ProviderError struct {
	Status     int
	Message    string
	MissingKey bool
}

func (e ProviderError) Error() string { return e.Message }

// Client speaks to OpenRouter and to a local OpenAI-compatible server.
type Client struct {
	http      *http.Client
	apiKey    string
	baseURL   string
	userAgent string
	title     string
}

// NewClient builds a client. The key stays inside this struct and is only ever
// written into the Authorization header.
func NewClient(apiKey, baseURL string) *Client {
	return &Client{
		http:      &http.Client{Timeout: 120 * time.Second},
		apiKey:    apiKey,
		baseURL:   strings.TrimSuffix(baseURL, "/"),
		userAgent: "albireo-os-gateway/0.1 (+https://github.com/o3willard-AI/albireo-os)",
		title:     "Albireo OS",
	}
}

// Complete sends one exchange for a verified pair.
func (c *Client) Complete(ctx context.Context, pair ModelPair, request LLMRequest, maxOutputTokens int) (Completion, error) {
	messages := make([]wireMessage, 0, len(request.Messages)+1)
	if request.System != "" {
		messages = append(messages, wireMessage{Role: "system", Content: request.System})
	}
	for _, message := range request.Messages {
		messages = append(messages, wireMessage{
			Role: message.Role, Content: message.Content,
			ToolCalls: message.ToolCalls, ToolCallID: message.ToolCallID,
		})
	}

	body := chatRequest{Model: pair.Model, Messages: messages, Tools: request.Tools, MaxTokens: maxOutputTokens}
	endpoint := c.baseURL
	if pair.IsCloud() {
		// The privacy block and usage accounting are OpenRouter settings. A local
		// server has nothing to route and must not see them.
		body.Provider = privacyFor(pair)
		body.Usage = &usageRequest{Include: true}
		endpoint = c.baseURL + "/chat/completions"
	} else {
		endpoint = strings.TrimSuffix(pair.BaseURL, "/") + "/chat/completions"
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return Completion{}, fmt.Errorf("cannot encode the request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return Completion{}, fmt.Errorf("cannot build the request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("User-Agent", c.userAgent)
	if pair.IsCloud() {
		if c.apiKey == "" {
			return Completion{}, ProviderError{Status: http.StatusUnauthorized, Message: "no OpenRouter key is configured for the gateway", MissingKey: true}
		}
		httpRequest.Header.Set("Authorization", "Bearer "+c.apiKey)
		// Attribution OpenRouter uses to identify the caller; carries nothing private.
		httpRequest.Header.Set("HTTP-Referer", "https://github.com/o3willard-AI/albireo-os")
		httpRequest.Header.Set("X-Title", c.title)
	}

	response, err := c.http.Do(httpRequest)
	if err != nil {
		return Completion{}, ProviderError{Status: 0, Message: "cannot reach the model provider: " + err.Error()}
	}
	defer response.Body.Close()
	// Bounded read: a hostile or broken provider must not be able to exhaust memory.
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return Completion{}, ProviderError{Status: response.StatusCode, Message: "the provider's response ended early: " + err.Error()}
	}

	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		// The body may quote the request back; it never contains the key, so a
		// truncated copy is safe to show an operator.
		return Completion{}, ProviderError{Status: response.StatusCode, Message: fmt.Sprintf("the provider's response was not readable (HTTP %d): %s", response.StatusCode, c.redact(truncate(string(raw), 300)))}
	}
	if parsed.Error != nil {
		message := c.redact(parsed.Error.Message)
		if isPrivacyRefusal(message) {
			return Completion{}, PrivacyError{Message: message}
		}
		return Completion{}, ProviderError{Status: response.StatusCode, Message: fmt.Sprintf("the provider refused the request (HTTP %d): %s", response.StatusCode, message)}
	}
	if response.StatusCode != http.StatusOK {
		return Completion{}, ProviderError{Status: response.StatusCode, Message: fmt.Sprintf("the provider answered HTTP %d", response.StatusCode)}
	}
	if len(parsed.Choices) == 0 {
		return Completion{}, ProviderError{Status: response.StatusCode, Message: "the provider returned no choices"}
	}

	completion := Completion{
		Text:      parsed.Choices[0].Message.Content,
		ToolCalls: parsed.Choices[0].Message.ToolCalls,
		Model:     parsed.Model,
		Provider:  parsed.Provider,
	}
	if completion.Model == "" {
		completion.Model = pair.Model
	}
	if completion.Provider == "" {
		completion.Provider = pair.Provider
	}
	if parsed.Usage != nil && (parsed.Usage.PromptTokens > 0 || parsed.Usage.CompletionTokens > 0) {
		completion.PromptTokens = parsed.Usage.PromptTokens
		completion.CompletionTokens = parsed.Usage.CompletionTokens
		completion.TotalTokens = parsed.Usage.TotalTokens
		if completion.TotalTokens == 0 {
			completion.TotalTokens = completion.PromptTokens + completion.CompletionTokens
		}
		completion.CostUSD = parsed.Usage.Cost
		completion.UsageSource = "provider"
		return completion, nil
	}
	// No usage from the server: estimate, and say so rather than pretending.
	completion.PromptTokens = EstimatePromptTokens(rolesOf(request, messages), contentsOf(messages))
	completion.CompletionTokens = estimateTextTokens(completion.Text)
	if len(completion.ToolCalls) > 0 {
		completion.CompletionTokens += estimateTextTokens(string(completion.ToolCalls))
	}
	completion.TotalTokens = completion.PromptTokens + completion.CompletionTokens
	completion.UsageSource = "estimated"
	return completion, nil
}

func rolesOf(request LLMRequest, messages []wireMessage) []string {
	roles := make([]string, 0, len(messages))
	for _, message := range messages {
		roles = append(roles, message.Role)
	}
	return roles
}

func contentsOf(messages []wireMessage) []string {
	contents := make([]string, 0, len(messages))
	for _, message := range messages {
		contents = append(contents, message.Content)
	}
	return contents
}

func estimateTextTokens(text string) int64 {
	if text == "" {
		return 0
	}
	return int64(len(text))/bytesPerTokenEstimate + 1
}

// isPrivacyRefusal recognises the answer OpenRouter gives when no provider meets
// the conditions. The gateway reports this as a privacy failure so nobody is
// tempted to retry it with weaker settings.
func isPrivacyRefusal(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "no allowed providers") ||
		strings.Contains(lower, "no endpoints found") ||
		strings.Contains(lower, "no provider") && strings.Contains(lower, "privacy") ||
		strings.Contains(lower, "zero data retention")
}

// bearerPattern finds anything that looks like a bearer token. A provider that
// echoes the request back must not be able to put the key in a log line.
var bearerPattern = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9\-_.=]{6,}`)

// redact removes credentials from a message before it is shown or logged.
func (c *Client) redact(message string) string {
	redacted := message
	if c.apiKey != "" {
		redacted = strings.ReplaceAll(redacted, c.apiKey, "[key]")
	}
	return bearerPattern.ReplaceAllString(redacted, "Bearer [key]")
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}
