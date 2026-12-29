package main

// The schema-1 gateway client (services/gateway/protocol.go): one JSON
// request per line, one JSON answer per line, over the gateway's local
// Unix socket. The gateway is the ONLY holder of the LLM key; nothing
// in this file ever sees one. Everything the verification gate does,
// it does through this client — the gate never talks to a model
// directly.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// gwMessage is one conversation turn on the gateway wire.
type gwMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// gwRequest is the gateway's LLM request, exactly protocol.go's shape.
type gwRequest struct {
	Schema          int         `json:"schema"`
	Request         string      `json:"request"`
	Chat            string      `json:"chat"`
	Alias           string      `json:"alias"`
	Origin          string      `json:"origin"`
	Messages        []gwMessage `json:"messages"`
	MaxOutputTokens int         `json:"max_output_tokens"`
	System          string      `json:"system"`
}

// gwUsage mirrors the gateway's per-exchange token accounting.
type gwUsage struct {
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	Source           string `json:"source"`
}

// gwAnswer is the gateway's LLMResponse. Only the fields the gate reads.
type gwAnswer struct {
	Schema  int     `json:"schema"`
	Request string  `json:"request"`
	Status  string  `json:"status"`
	Code    string  `json:"code,omitempty"`
	Message string  `json:"message,omitempty"`
	Text    string  `json:"text,omitempty"`
	Usage   gwUsage `json:"usage"`
}

// Gateway is the schema-1 client bound to one socket path.
type Gateway struct {
	Socket string
	// now lets tests replace the clock for the latency check.
	now func() time.Time
}

func newGateway(socket string) *Gateway {
	return &Gateway{Socket: socket, now: time.Now}
}

// ask sends one exchange and returns the gateway's answer, the
// exchange's wall-clock duration, and the usage block. A denial
// (status != "ok") is returned as an error carrying the gateway's code.
func (g *Gateway) ask(ctx context.Context, alias, system string, messages []gwMessage, maxTokens int) (gwAnswer, time.Duration, error) {
	request := gwRequest{
		Schema:          1,
		Request:         fmt.Sprintf("llm-gate-%d", time.Now().UnixNano()),
		Chat:            "install-verify",
		Alias:           alias,
		Origin:          "maintenance",
		Messages:        messages,
		MaxOutputTokens: maxTokens,
		System:          system,
	}
	line, err := json.Marshal(request)
	if err != nil {
		return gwAnswer{}, 0, fmt.Errorf("encode gateway request: %w", err)
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", g.Socket)
	if err != nil {
		return gwAnswer{}, 0, fmt.Errorf("connect gateway %s: %w", g.Socket, err)
	}
	defer conn.Close()

	start := g.now()
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return gwAnswer{}, 0, fmt.Errorf("send to gateway: %w", err)
	}
	reader := bufio.NewReaderSize(conn, 1<<20)
	raw, err := reader.ReadBytes('\n')
	elapsed := g.now().Sub(start)
	if err != nil {
		return gwAnswer{}, elapsed, fmt.Errorf("read gateway answer: %w", err)
	}
	var answer gwAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return answer, elapsed, fmt.Errorf("decode gateway answer: %w", err)
	}
	if answer.Status != "ok" {
		code := answer.Code
		if code == "" {
			code = "denied"
		}
		return answer, elapsed, fmt.Errorf("gateway refused the exchange: %s (%s)", answer.Message, code)
	}
	return answer, elapsed, nil
}
