package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The gate this task is measured by: "the token count it reports matches
// OpenRouter's own usage figures for a real response - verify against one live
// call with the QA key."
//
// It is skipped unless ALBIREO_LIVE_TEST=1 and a key are both present in the
// environment, so an ordinary `go test` and any CI run make no network calls and
// spend nothing. The key is read from the environment only, never from a file in
// the repository.

const livePrompt = "In one short sentence, what is a gateway for?"

func TestLiveTokenCountsMatchTheProvidersOwnFigures(t *testing.T) {
	if os.Getenv("ALBIREO_LIVE_TEST") != "1" {
		t.Skip("set ALBIREO_LIVE_TEST=1 and " + EnvAPIKey + " to make one real OpenRouter request")
	}
	key := strings.TrimSpace(os.Getenv(EnvAPIKey))
	if key == "" {
		t.Skipf("%s must hold the team's QA key for a live check", EnvAPIKey)
	}
	baseURL := strings.TrimSpace(os.Getenv(EnvOpenRouterURL))
	if baseURL == "" {
		baseURL = DefaultOpenRouterURL
	}
	baseURL = strings.TrimSuffix(baseURL, "/")

	messages := []Message{{Role: "user", Content: livePrompt}}

	// First, the provider's own accounting for this exact prompt, asked for by
	// this test directly - not through the gateway's client - so the figure is an
	// independent one.
	direct := liveCall(t, baseURL, key, messages)
	t.Logf("the provider reports: prompt_tokens=%d completion_tokens=%d total_tokens=%d cost=%v served_by=%q",
		direct.PromptTokens, direct.CompletionTokens, direct.TotalTokens, direct.CostUSD, direct.Provider)

	// Then the same prompt through the gateway's real request path.
	directory := t.TempDir()
	config := Config{
		APIKey: key, TokenLimit: 100000, LimitSet: true,
		SocketPath: filepath.Join(directory, "g.sock"), StatePath: filepath.Join(directory, "state.json"),
		OpenRouterURL: baseURL, AllowedUIDs: []int{os.Geteuid()},
	}
	var logged bytes.Buffer
	gateway, err := NewGateway(config, log.New(&logged, "", 0))
	if err != nil {
		t.Fatalf("the gateway must build: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	response := gateway.Handle(ctx, LLMRequest{
		Schema: SchemaVersion, Request: "live-1", Chat: "live", Alias: "quick-cloud", Origin: OriginUser,
		Messages: messages, MaxOutputTokens: 64,
	})
	if response.Status != "ok" {
		t.Fatalf("the live request must succeed, got %+v", response)
	}
	if response.Usage == nil {
		t.Fatal("the live answer must carry usage")
	}
	t.Logf("the gateway reports: prompt_tokens=%d completion_tokens=%d total_tokens=%d cost=%v source=%q served_by=%q",
		response.Usage.PromptTokens, response.Usage.CompletionTokens, response.Usage.TotalTokens, response.CostUSD, response.Usage.Source, response.Provider)

	// The count the gateway hands the token counters must be the provider's, and
	// the prompt half of it must agree with the provider's own figure for the very
	// same prompt. A disagreement here means the counters are being fed an
	// estimate, which is the failure this check exists to catch.
	if response.Usage.Source != "provider" {
		t.Fatalf("a live answer's usage must come from the provider, got %q", response.Usage.Source)
	}
	if response.Usage.PromptTokens != direct.PromptTokens {
		t.Fatalf("the gateway counted %d prompt tokens, the provider counted %d for the same prompt",
			response.Usage.PromptTokens, direct.PromptTokens)
	}
	if response.Usage.CompletionTokens <= 0 {
		t.Fatalf("the reply must have cost something, got %d", response.Usage.CompletionTokens)
	}
	if response.Usage.TotalTokens != response.Usage.PromptTokens+response.Usage.CompletionTokens {
		t.Fatalf("the total must be input plus output, got %+v", response.Usage)
	}
	if response.CostUSD <= 0 {
		t.Fatalf("a live cloud answer must report what it cost, got %v", response.CostUSD)
	}
	// The attested provider is the one that answered: proof the only list held.
	if response.Provider != "OpenAI" {
		t.Fatalf("the answer must come from the attested provider OpenAI, got %q", response.Provider)
	}

	// And the counters must have moved by exactly the reported figure.
	if response.Counters.SessionTokens != response.Usage.TotalTokens {
		t.Fatalf("session tokens must equal this exchange, got %d for %d", response.Counters.SessionTokens, response.Usage.TotalTokens)
	}
	if response.Counters.CloudUsed != response.Usage.TotalTokens {
		t.Fatalf("cloud spend must equal this exchange, got %d for %d", response.Counters.CloudUsed, response.Usage.TotalTokens)
	}
	if want := config.TokenLimit - response.Usage.TotalTokens; response.Counters.TokensLeft != want {
		t.Fatalf("the countdown must be the limit minus the spend (%d), got %d", want, response.Counters.TokensLeft)
	}
	// The key must not have leaked into the gateway's own log while it worked.
	if strings.Contains(logged.String(), key) {
		t.Fatal("the key must never appear in a log line")
	}
}

// liveCall asks the provider directly, spelling out the same five privacy
// settings the gateway is required to send, so this test checks the gateway
// against something it did not build.
func liveCall(t *testing.T, baseURL, key string, messages []Message) Completion {
	t.Helper()
	wireMessages := make([]map[string]string, 0, len(messages))
	for _, message := range messages {
		wireMessages = append(wireMessages, map[string]string{"role": message.Role, "content": message.Content})
	}
	body := map[string]any{
		"model":       "openai/gpt-4o-mini",
		"messages":    wireMessages,
		"max_tokens":  64,
		"usage":       map[string]any{"include": true},
		"temperature": 0,
		"provider": map[string]any{
			"only":               []string{"OpenAI"},
			"allow_fallbacks":    false,
			"require_parameters": true,
			"data_collection":    "deny",
			"zdr":                true,
		},
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("the direct request must encode: %v", err)
	}
	request, err := http.NewRequest(http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("the direct request must build: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)

	client := &http.Client{Timeout: 120 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("the direct request failed: %v", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatalf("the direct answer could not be read: %v", err)
	}
	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("the direct answer was not JSON: %v", err)
	}
	if parsed.Error != nil {
		t.Fatalf("the provider refused the direct request: %s", parsed.Error.Message)
	}
	if parsed.Usage == nil {
		t.Fatalf("the provider reported no usage for the direct request: %s", string(raw))
	}
	completion := Completion{
		Model: parsed.Model, Provider: parsed.Provider,
		PromptTokens: parsed.Usage.PromptTokens, CompletionTokens: parsed.Usage.CompletionTokens,
		TotalTokens: parsed.Usage.TotalTokens, CostUSD: parsed.Usage.Cost, UsageSource: "provider",
	}
	if completion.TotalTokens == 0 {
		completion.TotalTokens = completion.PromptTokens + completion.CompletionTokens
	}
	return completion
}
