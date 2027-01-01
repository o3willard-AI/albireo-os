package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// The privacy block, written out in full. The industry specification lists these
// five settings, so this test spells them, one by one, instead of comparing
// against the same struct the code builds.
const wantPrivacyBlock = `{
	"only": ["OpenAI"],
	"allow_fallbacks": false,
	"require_parameters": true,
	"data_collection": "deny",
	"zdr": true
}`

type capturedRequest struct {
	path    string
	headers http.Header
	body    map[string]any
	raw     []byte
}

// fakeProvider answers like a model provider and keeps what it was sent.
func fakeProvider(t *testing.T, response string, status int) (*httptest.Server, *[]capturedRequest) {
	t.Helper()
	captured := &[]capturedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		*captured = append(*captured, capturedRequest{path: request.URL.Path, headers: request.Header.Clone(), body: body, raw: raw})
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

const goodAnswer = `{
	"model": "openai/gpt-4o-mini",
	"provider": "OpenAI",
	"choices": [{"message": {"role": "assistant", "content": "Hello."}, "finish_reason": "stop"}],
	"usage": {"prompt_tokens": 42, "completion_tokens": 3, "total_tokens": 45, "cost": 0.0000123}
}`

func cloudPair() ModelPair {
	return ModelPair{
		Alias: "quick-cloud", Kind: "cloud", Model: "openai/gpt-4o-mini", Provider: "OpenAI",
		ContextTokens: 128000, MaxOutputTokens: 1024,
	}
}

func sampleRequest() LLMRequest {
	return LLMRequest{
		Schema: 1, Request: "llm-1", Chat: "chat-7", Alias: "quick-cloud", Origin: OriginUser,
		System: "You are the twin.", MaxOutputTokens: 256,
		Messages: []Message{{Role: "user", Content: "Hello there."}},
	}
}

func TestEveryCloudRequestCarriesThePrivacyFields(t *testing.T) {
	server, captured := fakeProvider(t, goodAnswer, http.StatusOK)
	client := NewClient("test-key", server.URL)

	if _, err := client.Complete(context.Background(), cloudPair(), sampleRequest(), 256); err != nil {
		t.Fatalf("the request should have succeeded: %v", err)
	}
	if len(*captured) != 1 {
		t.Fatalf("exactly one request must have been sent, got %d", len(*captured))
	}
	sent := (*captured)[0]

	// The whole privacy block, spelled out, on every request.
	privacy, present := sent.body["provider"].(map[string]any)
	if !present {
		t.Fatal("every cloud request must carry a provider block")
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(wantPrivacyBlock), &want); err != nil {
		t.Fatalf("the expected block must be readable: %v", err)
	}
	if !reflect.DeepEqual(privacy, want) {
		t.Fatalf("the privacy block must be exactly\n%s\ngot\n%v", wantPrivacyBlock, privacy)
	}
	// "only" must hold the verified pair and nothing else.
	only, _ := privacy["only"].([]any)
	if len(only) != 1 || only[0] != "OpenAI" {
		t.Fatalf("only must hold exactly the verified provider, got %v", privacy["only"])
	}
	// Cost reporting, so the token counter can be tied to real money.
	usage, present := sent.body["usage"].(map[string]any)
	if !present || usage["include"] != true {
		t.Fatalf("the request must ask for usage accounting, got %v", sent.body["usage"])
	}
	if sent.body["model"] != "openai/gpt-4o-mini" {
		t.Fatalf("the route is decided by the alias, got model %v", sent.body["model"])
	}
	if sent.path != "/chat/completions" {
		t.Fatalf("the path must be the chat completions endpoint, got %s", sent.path)
	}
	if !strings.HasPrefix(sent.headers.Get("Authorization"), "Bearer ") {
		t.Fatal("the cloud request must be authorized")
	}
}

func TestTheProvidersOwnUsageFiguresAreWhatTheGatewayReports(t *testing.T) {
	server, _ := fakeProvider(t, goodAnswer, http.StatusOK)
	client := NewClient("test-key", server.URL)

	completion, err := client.Complete(context.Background(), cloudPair(), sampleRequest(), 256)
	if err != nil {
		t.Fatalf("the request should have succeeded: %v", err)
	}
	if completion.PromptTokens != 42 || completion.CompletionTokens != 3 || completion.TotalTokens != 45 {
		t.Fatalf("the reported usage must be the provider's, got %+v", completion)
	}
	if completion.CostUSD != 0.0000123 {
		t.Fatalf("the reported cost must be the provider's, got %v", completion.CostUSD)
	}
	if completion.UsageSource != "provider" {
		t.Fatalf("the usage must be attributed to the provider, got %q", completion.UsageSource)
	}
	if completion.Provider != "OpenAI" || completion.Model != "openai/gpt-4o-mini" {
		t.Fatalf("the answer must name the pair that served it, got %+v", completion)
	}
}

func TestAProviderThatReportsNoUsageIsMarkedAsEstimated(t *testing.T) {
	server, _ := fakeProvider(t, `{"model":"local-model","choices":[{"message":{"content":"Hello."}}]}`, http.StatusOK)
	pair := ModelPair{Alias: "local-small", Kind: "local", Model: "local-model", BaseURL: server.URL, MaxOutputTokens: 512}

	completion, err := NewClient("", "http://127.0.0.1:1").Complete(context.Background(), pair, sampleRequest(), 256)
	if err != nil {
		t.Fatalf("the local request should have succeeded: %v", err)
	}
	if completion.UsageSource != "estimated" {
		t.Fatalf("usage nobody reported must be marked estimated, got %q", completion.UsageSource)
	}
	if completion.PromptTokens <= 0 || completion.CompletionTokens <= 0 {
		t.Fatalf("an estimate must still count something, got %+v", completion)
	}
}

func TestALocalRequestCarriesNoKeyAndNoProviderBlock(t *testing.T) {
	server, captured := fakeProvider(t, `{"model":"local-model","choices":[{"message":{"content":"Hi."}}],"usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11}}`, http.StatusOK)
	pair := ModelPair{Alias: "local-small", Kind: "local", Model: "local-model", BaseURL: server.URL, MaxOutputTokens: 512}

	if _, err := NewClient("test-key", "http://127.0.0.1:1").Complete(context.Background(), pair, sampleRequest(), 256); err != nil {
		t.Fatalf("the local request should have succeeded: %v", err)
	}
	sent := (*captured)[0]
	// The cloud key must not be shown to a local server, and a local server has no
	// routing to do, so it must not see OpenRouter's settings either.
	if sent.headers.Get("Authorization") != "" {
		t.Fatal("a local request must carry no authorization header")
	}
	if _, present := sent.body["provider"]; present {
		t.Fatal("a local request must not carry a provider block")
	}
	if sent.body["model"] != "local-model" {
		t.Fatalf("the local request must name the local model, got %v", sent.body["model"])
	}
	if !strings.HasSuffix(sent.path, "/chat/completions") {
		t.Fatalf("the local request must use its own base URL, got %s", sent.path)
	}
}

func TestWhenNoProviderMeetsThePrivacyConditionsTheRequestIsNotWeakened(t *testing.T) {
	server, captured := fakeProvider(t, `{"error":{"message":"No allowed providers are available under your privacy settings.","code":404}}`, http.StatusNotFound)
	client := NewClient("test-key", server.URL)

	_, err := client.Complete(context.Background(), cloudPair(), sampleRequest(), 256)
	var privacyError PrivacyError
	if !errors.As(err, &privacyError) {
		t.Fatalf("a privacy refusal must be reported as one, got %v", err)
	}
	if len(*captured) != 1 {
		t.Fatalf("the gateway must not retry with weaker settings, got %d requests", len(*captured))
	}
	if privacy, _ := (*captured)[0].body["provider"].(map[string]any); privacy["data_collection"] != "deny" || privacy["zdr"] != true {
		t.Fatal("the retried request must not have relaxed the privacy fields")
	}
}

func TestAProviderFailureIsReportedWithItsStatus(t *testing.T) {
	server, _ := fakeProvider(t, `{"error":{"message":"rate limited","code":429}}`, http.StatusTooManyRequests)
	_, err := NewClient("test-key", server.URL).Complete(context.Background(), cloudPair(), sampleRequest(), 256)
	var providerError ProviderError
	if !errors.As(err, &providerError) {
		t.Fatalf("a provider failure must be reported as one, got %v", err)
	}
	if providerError.Status != http.StatusTooManyRequests {
		t.Fatalf("the status must survive, got %d", providerError.Status)
	}
	if !strings.Contains(providerError.Error(), "rate limited") {
		t.Fatalf("the provider's own words must reach the operator, got %v", providerError)
	}
}

func TestACloudRequestWithoutAKeyIsRefusedBeforeItIsSent(t *testing.T) {
	server, captured := fakeProvider(t, goodAnswer, http.StatusOK)
	_, err := NewClient("", server.URL).Complete(context.Background(), cloudPair(), sampleRequest(), 256)
	var providerError ProviderError
	if !errors.As(err, &providerError) || !providerError.MissingKey {
		t.Fatalf("a cloud request without a key must be refused, got %v", err)
	}
	if len(*captured) != 0 {
		t.Fatal("nothing may be sent without a key")
	}
}

func TestTheSystemPromptAndMessagesKeepTheirOrder(t *testing.T) {
	server, captured := fakeProvider(t, goodAnswer, http.StatusOK)
	request := sampleRequest()
	request.Messages = []Message{{Role: "user", Content: "one"}, {Role: "assistant", Content: "two"}, {Role: "user", Content: "three"}}
	if _, err := NewClient("test-key", server.URL).Complete(context.Background(), cloudPair(), request, 256); err != nil {
		t.Fatalf("the request should have succeeded: %v", err)
	}
	messages, _ := (*captured)[0].body["messages"].([]any)
	if len(messages) != 4 {
		t.Fatalf("the system prompt plus three turns are expected, got %d", len(messages))
	}
	first, _ := messages[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "You are the twin." {
		t.Fatalf("the system prompt must come first, got %v", first)
	}
	last, _ := messages[3].(map[string]any)
	if last["role"] != "user" || last["content"] != "three" {
		t.Fatalf("the turns must keep their order, got %v", last)
	}
}

// Tools are model wire: the definitions must reach the provider and any
// tool calls must come back — the gateway stays opaque to their meaning
// (the action service is the only tool source; the gateway only carries).

const toolsWire = `[{"type":"function","function":{"name":"mcp_act","description":"run an approved action","parameters":{"type":"object","properties":{"action":{"type":"string"}}}}}]`

const toolCallAnswer = `{
	"model": "openai/gpt-4o-mini",
	"provider": "OpenAI",
	"choices": [{"message": {"role": "assistant", "content": "", "tool_calls": [{"id": "call-1", "type": "function", "function": {"name": "mcp_act", "arguments": "{\"action\":\"command.run\"}"}}]}, "finish_reason": "tool_calls"}],
	"usage": {"prompt_tokens": 42, "completion_tokens": 7, "total_tokens": 49, "cost": 0.0000123}
}`

func TestToolDefinitionsReachTheProviderVerbatim(t *testing.T) {
	server, captured := fakeProvider(t, goodAnswer, 200)
	client := NewClient("key", server.URL)
	request := sampleRequest()
	request.Tools = json.RawMessage(toolsWire)
	_, err := client.Complete(context.Background(), cloudPair(), request, 256)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	sent := (*captured)[0].body["tools"]
	if sent == nil {
		t.Fatal("the tool definitions never reached the provider")
	}
	encoded, _ := json.Marshal(sent)
	var sentTools []any
	if json.Unmarshal(encoded, &sentTools) != nil || len(sentTools) == 0 {
		t.Fatalf("tools did not pass through as a list: %s", encoded)
	}
	if !strings.Contains(string(encoded), "mcp_act") {
		t.Errorf("the tool definitions were altered on the way: %s", encoded)
	}
	// A request WITHOUT tools must not invent an empty tools field.
	request.Tools = nil
	_, err = client.Complete(context.Background(), cloudPair(), request, 256)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, present := (*captured)[1].body["tools"]; present {
		t.Error("an empty tools field was sent anyway")
	}
}

func TestToolCallsComeBackUnchanged(t *testing.T) {
	server, captured := fakeProvider(t, toolCallAnswer, 200)
	client := NewClient("key", server.URL)
	request := sampleRequest()
	request.Tools = json.RawMessage(toolsWire)
	completion, err := client.Complete(context.Background(), cloudPair(), request, 256)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !strings.Contains(string(completion.ToolCalls), `"call-1"`) {
		t.Fatalf("the tool calls did not come back: %q", completion.ToolCalls)
	}
	if !strings.Contains(string(completion.ToolCalls), "command.run") {
		t.Errorf("the tool call arguments were altered: %s", completion.ToolCalls)
	}
	_ = captured
}

// Tool results are model wire too: after a tool call the conversation
// carries an assistant message with tool_calls and a tool message with the
// result and its call id — the provider needs all of it to answer.
func TestToolResultsAndCallIdsCrossToTheProvider(t *testing.T) {
	server, captured := fakeProvider(t, goodAnswer, 200)
	client := NewClient("key", server.URL)
	request := sampleRequest()
	request.Tools = json.RawMessage(toolsWire)
	request.Messages = append(request.Messages,
		Message{Role: "assistant", Content: "",
			ToolCalls: json.RawMessage(`[{"id":"call-1","type":"function","function":{"name":"mcp__albireo_action__act"}}]`)},
		Message{Role: "tool", Content: "action done", ToolCallID: "call-1"},
	)
	if err := request.Validate(); err != nil {
		t.Fatalf("a tool result message must be valid: %v", err)
	}
	_, err := client.Complete(context.Background(), cloudPair(), request, 256)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	body := (*captured)[0].body
	marshalled, _ := json.Marshal(body["messages"])
	if !strings.Contains(string(marshalled), `"tool_calls"`) {
		t.Errorf("the assistant's tool_calls never reached the provider: %s", marshalled)
	}
	if !strings.Contains(string(marshalled), `"tool_call_id":"call-1"`) {
		t.Errorf("the tool result lost its call id: %s", marshalled)
	}
	if !strings.Contains(string(marshalled), `"role":"tool"`) {
		t.Errorf("the tool result role vanished: %s", marshalled)
	}
}
