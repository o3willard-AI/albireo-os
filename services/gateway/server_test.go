package main

import (
	"bufio"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests drive the real socket: a caller connects, sends JSON, and reads
// the answer. Nothing here reaches into the gateway's internals, so a change
// that broke the wire contract would fail here.

type harness struct {
	socketPath string
	gateway    *Gateway
	captured   *[]capturedRequest
}

func localRegistry(baseURL string) string {
	return `{
	  "schema": 1,
	  "updated": "2026-12-28",
	  "models": [
	    {
	      "alias": "quick-cloud", "display_name": "A cloud model", "kind": "cloud",
	      "model": "openai/gpt-4o-mini", "provider": "OpenAI",
	      "context_tokens": 128000, "max_output_tokens": 1024,
	      "privacy": {"attested": "2026-12-28", "provider_only": true, "allow_fallbacks_false": true,
	                  "require_parameters": true, "data_collection": "deny", "zdr": true, "evidence": "checked"},
	      "quality": null
	    },
	    {
	      "alias": "local-small", "display_name": "A local model", "kind": "local",
	      "model": "local-model", "base_url": "` + baseURL + `",
	      "context_tokens": 32768, "max_output_tokens": 512,
	      "privacy": null, "quality": null
	    }
	  ]
	}`
}

func startHarness(t *testing.T, limit int64, answer string, allowedUIDs []int) *harness {
	t.Helper()
	provider, captured := fakeProvider(t, answer, http.StatusOK)

	directory, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatalf("cannot make a temporary directory: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	socketPath := filepath.Join(directory, "g.sock")
	statePath := filepath.Join(directory, "state.json")

	config := Config{
		APIKey:        "test-key",
		TokenLimit:    limit,
		LimitSet:      limit > 0,
		SocketPath:    socketPath,
		StatePath:     statePath,
		OpenRouterURL: provider.URL,
		AllowedUIDs:   allowedUIDs,
	}
	client := NewClient(config.APIKey, config.OpenRouterURL)
	logger := log.New(io.Discard, "", 0)

	gateway, err := newGatewayWith(config, []byte(localRegistry(provider.URL)), client, logger)
	if err != nil {
		t.Fatalf("the gateway must build: %v", err)
	}

	server := NewServer(config, gateway, logger)
	if err := server.Listen(); err != nil {
		t.Fatalf("the gateway must listen: %v", err)
	}
	go func() { _ = server.Serve(t.Context()) }()
	t.Cleanup(func() { server.listener.Close() })

	return &harness{socketPath: socketPath, gateway: gateway, captured: captured}
}

func send(t *testing.T, socketPath string, request string) LLMResponse {
	t.Helper()
	connection, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	if err != nil {
		t.Fatalf("cannot connect to the gateway: %v", err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte(request + "\n")); err != nil {
		t.Fatalf("cannot send the request: %v", err)
	}
	reader := bufio.NewReader(connection)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("cannot read the answer: %v", err)
	}
	var response LLMResponse
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("the answer must be JSON (%q): %v", line, err)
	}
	return response
}

func cloudRequest(origin Origin) string {
	return `{"schema":1,"request":"llm-1","chat":"chat-7","alias":"quick-cloud","origin":"` + string(origin) +
		`","system":"You are the twin.","max_output_tokens":64,"messages":[{"role":"user","content":"Hello there."}]}`
}

func TestARequestOverTheSocketIsAnsweredAndCounted(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})

	response := send(t, harness.socketPath, cloudRequest(OriginUser))
	if response.Status != "ok" {
		t.Fatalf("the request must succeed, got %+v", response)
	}
	if response.Text != "Hello." || response.Provider != "OpenAI" || response.Alias != "quick-cloud" {
		t.Fatalf("the answer must carry the text and the pair that served it, got %+v", response)
	}
	if response.Usage == nil || response.Usage.PromptTokens != 42 || response.Usage.CompletionTokens != 3 {
		t.Fatalf("the answer must carry the provider's usage, got %+v", response.Usage)
	}
	if response.Counters.SessionTokens != 45 {
		t.Fatalf("the session counter must include this exchange, got %d", response.Counters.SessionTokens)
	}
	if response.Counters.TokensLeft != 100000-45 {
		t.Fatalf("the countdown must have moved by the provider's figure, got %d", response.Counters.TokensLeft)
	}
}

func TestARequestWithFieldsTheContractDoesNotHaveIsRefused(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})

	// This is the attack the strict decoding exists for: a caller trying to choose
	// its own provider settings, or its own model.
	smuggled := `{"schema":1,"request":"llm-1","chat":"chat-7","alias":"quick-cloud","origin":"user","messages":[{"role":"user","content":"hi"}],"provider":{"only":["SomeCheapProvider"],"zdr":false},"model":"openai/gpt-4o-mini-2024-07-18"}`
	response := send(t, harness.socketPath, smuggled)
	if response.Status != "denied" || response.Code != CodeBadRequest {
		t.Fatalf("a request carrying its own provider settings must be refused, got %+v", response)
	}
	if len(*harness.captured) != 0 {
		t.Fatal("nothing may reach a provider when the request is refused")
	}
}

func TestAnUnknownAliasIsRefusedAndNamesTheKnownOnes(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	response := send(t, harness.socketPath, strings.Replace(cloudRequest(OriginUser), "quick-cloud", "fast-cloud", 1))
	if response.Status != "denied" || response.Code != CodeUnknownAlias {
		t.Fatalf("an unknown alias must be refused, got %+v", response)
	}
	if !strings.Contains(response.Message, "quick-cloud") {
		t.Fatalf("the refusal must name the aliases that exist, got %q", response.Message)
	}
	if len(*harness.captured) != 0 {
		t.Fatal("an unknown alias must not reach a provider")
	}
}

func TestASpentLimitStopsTheAIsOwnWorkAndAsksAboutTheUsers(t *testing.T) {
	harness := startHarness(t, 10, goodAnswer, []int{os.Geteuid()})

	// "At zero, work the AI started itself pauses."
	paused := send(t, harness.socketPath, cloudRequest(OriginMaintenance))
	if paused.Status != "denied" || paused.Code != CodeLimitReached {
		t.Fatalf("maintenance work must pause at the limit, got %+v", paused)
	}
	if paused.RequiresConfirmation {
		t.Fatal("paused work must not ask the user anything")
	}

	// "The user is asked before their own requests continue."
	asked := send(t, harness.socketPath, cloudRequest(OriginUser))
	if asked.Status != "denied" || asked.Code != CodeLimitReached {
		t.Fatalf("a user request must be refused at the limit, got %+v", asked)
	}
	if !asked.RequiresConfirmation {
		t.Fatal("the user's own request must be reported as needing confirmation")
	}
	if len(*harness.captured) != 0 {
		t.Fatal("a request past the limit must never reach a provider")
	}
}

func TestACloudAliasWithoutAKeyIsRefusedByTheGatewayItself(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	// Nothing is configured here: the gateway's own check must stop the request,
	// name the alias, and leave the provider untouched.
	harness.gateway.config.APIKey = ""
	harness.gateway.client = NewClient("", harness.gateway.config.OpenRouterURL)

	response := send(t, harness.socketPath, cloudRequest(OriginUser))
	if response.Status != "denied" || response.Code != CodeNoAPIKey {
		t.Fatalf("a keyless gateway must refuse a cloud alias, got %+v", response)
	}
	if !strings.Contains(response.Message, "quick-cloud") {
		t.Fatalf("the refusal must name the alias the user asked for, got %q", response.Message)
	}
	if len(*harness.captured) != 0 {
		t.Fatal("a keyless gateway must not send anything")
	}
}

func TestWithoutALimitCloudWorkIsRefusedButTheLocalModelRuns(t *testing.T) {
	harness := startHarness(t, 0, `{"model":"local-model","choices":[{"message":{"content":"Hi."}}],"usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11}}`, []int{os.Geteuid()})

	cloud := send(t, harness.socketPath, cloudRequest(OriginUser))
	if cloud.Code != CodeLimitNotSet {
		t.Fatalf("cloud work without a limit must be refused, got %+v", cloud)
	}

	local := send(t, harness.socketPath, strings.Replace(cloudRequest(OriginUser), "quick-cloud", "local-small", 1))
	if local.Status != "ok" {
		t.Fatalf("the local model must still answer, got %+v", local)
	}
	if local.Counters.SessionTokens != 11 {
		t.Fatalf("a local exchange still counts as session tokens, got %d", local.Counters.SessionTokens)
	}
	if local.Counters.TokensLeft != 0 || local.Counters.CloudUsed != 0 {
		t.Fatalf("a local exchange must not spend the cloud countdown, got %+v", local.Counters)
	}
	sent := (*harness.captured)[0]
	if _, present := sent.body["provider"]; present {
		t.Fatal("the local model must not be given OpenRouter's privacy block")
	}
}

func TestASingleConnectionCanCarrySeveralRequests(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	connection, err := net.DialTimeout("unix", harness.socketPath, 2*time.Second)
	if err != nil {
		t.Fatalf("cannot connect: %v", err)
	}
	defer connection.Close()
	reader := bufio.NewReader(connection)
	for round := 1; round <= 3; round++ {
		if _, err := connection.Write([]byte(cloudRequest(OriginUser) + "\n")); err != nil {
			t.Fatalf("round %d could not be sent: %v", round, err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("round %d could not be read: %v", round, err)
		}
		var response LLMResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("round %d was not JSON: %v", round, err)
		}
		if response.Status != "ok" {
			t.Fatalf("round %d must succeed, got %+v", round, response)
		}
		if response.Counters.SessionTokens != int64(45*round) {
			t.Fatalf("round %d must accumulate the session counter, got %d", round, response.Counters.SessionTokens)
		}
	}
}

func TestAnAccountThatMayNotCallIsToldSo(t *testing.T) {
	// A foreign account stands in for the account this test cannot become.
	harness := startHarness(t, 100000, goodAnswer, []int{4242})
	response := send(t, harness.socketPath, cloudRequest(OriginUser))
	if response.Status != "denied" || response.Code != CodePeerRefused {
		t.Fatalf("a caller running as another account must be refused, got %+v", response)
	}
	if len(*harness.captured) != 0 {
		t.Fatal("a refused caller must not reach a provider")
	}
}

// TestARefusedWriteThenReadClientAlwaysReadsTheDenial pins the EPIPE race
// (wi-desktop-14): a refused caller writes its request line BEFORE reading
// the answer — the act MCP adapter's discipline — so the server closing the
// socket right after the denial can beat the caller's write and turn it
// into an EPIPE that hides the denial. Fifty fresh connections in one
// test: every single one must read `peer_refused` back.
func TestARefusedWriteThenReadClientAlwaysReadsTheDenial(t *testing.T) {
	// A foreign account stands in for the account this test cannot become.
	harness := startHarness(t, 100000, goodAnswer, []int{4242})
	for attempt := 0; attempt < 50; attempt++ {
		connection, err := net.DialTimeout("unix", harness.socketPath, 2*time.Second)
		if err != nil {
			t.Fatalf("attempt %d: cannot connect: %v", attempt, err)
		}
		// Write first, exactly like the adapter does, then read.
		if _, err := connection.Write([]byte(cloudRequest(OriginUser) + "\n")); err != nil {
			t.Fatalf("attempt %d: a write-then-read client got %v — its write raced the server's close", attempt, err)
		}
		reader := bufio.NewReader(connection)
		connection.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := reader.ReadString('\n')
		connection.Close()
		if err != nil {
			t.Fatalf("attempt %d: the denial was lost: %v", attempt, err)
		}
		var response LLMResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("attempt %d: the answer must be JSON (%q): %v", attempt, line, err)
		}
		if response.Status != "denied" || response.Code != CodePeerRefused {
			t.Fatalf("attempt %d: must be refused, got %+v", attempt, response)
		}
	}
}

func TestTheSocketIsNotWorldAccessible(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	info, err := os.Stat(harness.socketPath)
	if err != nil {
		t.Fatalf("the socket must exist: %v", err)
	}
	if info.Mode().Perm()&0o007 != 0 {
		t.Fatalf("the socket must not be open to everyone, got %04o", info.Mode().Perm())
	}
}

func TestASecondGatewayWillNotShareASocketThatIsInUse(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	config := harness.gateway.config
	config.SocketPath = harness.socketPath
	second := NewServer(config, harness.gateway, log.New(io.Discard, "", 0))
	if err := second.Listen(); err == nil {
		t.Fatal("two gateways on one socket would mean two countdowns")
	}
}

func TestAnOversizedRequestIsCutOffRatherThanBuffered(t *testing.T) {
	harness := startHarness(t, 100000, goodAnswer, []int{os.Geteuid()})
	connection, err := net.DialTimeout("unix", harness.socketPath, 2*time.Second)
	if err != nil {
		t.Fatalf("cannot connect: %v", err)
	}
	defer connection.Close()
	payload := `{"schema":1,"request":"llm-1","chat":"c","alias":"quick-cloud","origin":"user","messages":[{"role":"user","content":"` +
		strings.Repeat("x", maxRequestBytes+1024) + `"}]}`
	_, _ = connection.Write([]byte(payload + "\n"))
	_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(connection)
	if _, err := reader.ReadString('\n'); err == nil {
		t.Fatal("a request past the buffer limit must be cut off without an answer")
	}
}
