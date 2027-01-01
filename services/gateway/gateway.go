package main

import (
	"context"
	"errors"
	"fmt"
	"log"
)

// Gateway is the core: alias in, counted answer out, with the privacy route and
// the token limit enforced on the way. Both the socket server and the tests call
// Handle, so nothing can reach a provider without passing the same checks.
type Gateway struct {
	config   Config
	registry *Registry
	counters *Counters
	client   *Client
	logger   *log.Logger
}

// NewGateway loads the embedded registry, the counters and the client.
func NewGateway(config Config, logger *log.Logger) (*Gateway, error) {
	if logger == nil {
		logger = log.Default()
	}
	return newGatewayWith(config, embeddedRegistry, NewClient(config.APIKey, config.OpenRouterURL), logger)
}

// newGatewayWith assembles a gateway from an explicit registry and client, so a
// test can drive the real checks against its own pair table and its own server
// without a second copy of the request path existing anywhere.
func newGatewayWith(config Config, registryRaw []byte, client *Client, logger *log.Logger) (*Gateway, error) {
	if logger == nil {
		logger = log.Default()
	}
	registry, err := LoadRegistry(registryRaw)
	if err != nil {
		return nil, err
	}
	counters, err := OpenCounters(config.StatePath, config.TokenLimit, config.LimitSet)
	if err != nil {
		return nil, err
	}
	gateway := &Gateway{
		config:   config,
		registry: registry,
		counters: counters,
		client:   client,
		logger:   logger,
	}
	for _, pair := range registry.Pairs {
		if !pair.IsCloud() {
			logger.Printf("model alias %q -> local %s at %s", pair.Alias, pair.Model, pair.BaseURL)
			continue
		}
		quality := "not yet through the section 5 model verification"
		if pair.Quality != nil && pair.Quality.Verified {
			quality = "verified " + pair.Quality.Checked
		}
		logger.Printf("model alias %q -> %s via %s (privacy attested %s; quality: %s)", pair.Alias, pair.Model, pair.Provider, pair.Privacy.Attested, quality)
	}
	if !config.LimitSet {
		logger.Printf("no %s is set: local models still work, cloud requests are refused", EnvTokenLimit)
	}
	return gateway, nil
}

// Handle answers one LLM request. Every refusal carries a code, a message the
// desktop can show, and the counters, so the taskbar stays truthful even when
// nothing was generated.
func (g *Gateway) Handle(ctx context.Context, request LLMRequest) LLMResponse {
	deny := func(code, message string, needsConfirmation bool) LLMResponse {
		return LLMResponse{
			Schema:               SchemaVersion,
			Request:              request.Request,
			Status:               "denied",
			Code:                 code,
			Message:              message,
			RequiresConfirmation: needsConfirmation,
			Counters:             g.counters.Snapshot(),
		}
	}

	if err := request.Validate(); err != nil {
		var requestError *RequestError
		if errors.As(err, &requestError) {
			return deny(requestError.Code, requestError.Message, false)
		}
		return deny(CodeBadRequest, err.Error(), false)
	}

	pair, err := g.registry.Resolve(request.Alias)
	if err != nil {
		return deny(CodeUnknownAlias, err.Error(), false)
	}
	cloud := pair.IsCloud()
	if cloud && !g.config.HasKey() {
		return deny(CodeNoAPIKey, "this gateway has no OpenRouter key, so it cannot serve "+pair.Alias+" ("+EnvAPIKey+" is empty)", false)
	}

	maxOutput := pair.MaxOutputTokens
	if request.MaxOutputTokens > 0 && request.MaxOutputTokens < maxOutput {
		maxOutput = request.MaxOutputTokens
	}
	roles, contents := request.promptShape()
	promptTokens := EstimatePromptTokens(roles, contents)
	if pair.ContextTokens > 0 && promptTokens > int64(pair.ContextTokens) {
		return deny(CodeBadRequest, fmt.Sprintf("this conversation is about %d tokens, past the %d-token window of %s, so it must be trimmed or shortened first", promptTokens, pair.ContextTokens, pair.Alias), false)
	}

	// Reserve before sending: one large request must not be able to overshoot.
	reservation := ReservationTokens(promptTokens, int64(maxOutput))
	if err := g.counters.Reserve(cloud, reservation); err != nil {
		var notSet LimitNotSetError
		var reached LimitReachedError
		switch {
		case errors.As(err, &notSet):
			return deny(CodeLimitNotSet, notSet.Error(), false)
		case errors.As(err, &reached):
			if request.Origin == OriginUser {
				return deny(CodeLimitReached, fmt.Sprintf("the token limit is used up: %d tokens are left and this reply could use %d. Ask the user before continuing.", reached.Available, reached.Requested), true)
			}
			return deny(CodeLimitReached, fmt.Sprintf("the token limit is used up: %d tokens are left and this reply could use %d. Work the AI started itself is paused until the user resets the countdown.", reached.Available, reached.Requested), false)
		default:
			return deny(CodeLimitReached, err.Error(), false)
		}
	}

	completion, err := g.client.Complete(ctx, pair, request, maxOutput)
	g.counters.Release(cloud, reservation)
	if err != nil {
		var privacyError PrivacyError
		if errors.As(err, &privacyError) {
			return deny(CodePrivacyUnavailable, "no provider would take this request under the required privacy conditions, so it was not sent: "+privacyError.Message, false)
		}
		var providerError ProviderError
		if errors.As(err, &providerError) {
			code := CodeProviderError
			if providerError.MissingKey {
				code = CodeNoAPIKey
			}
			return deny(code, providerError.Message, false)
		}
		return deny(CodeProviderError, err.Error(), false)
	}

	if err := g.counters.Commit(cloud, completion.PromptTokens, completion.CompletionTokens); err != nil {
		// The answer is still good; the countdown is not, and that must be visible.
		g.logger.Printf("could not record token usage for request %s: %v", request.Request, err)
	}

	response := LLMResponse{
		Schema:    SchemaVersion,
		Request:   request.Request,
		Status:    "ok",
		Text:      completion.Text,
		ToolCalls: completion.ToolCalls,
		Model:     completion.Model,
		Provider:  completion.Provider,
		Alias:     pair.Alias,
		Usage: &Usage{
			PromptTokens:     completion.PromptTokens,
			CompletionTokens: completion.CompletionTokens,
			TotalTokens:      completion.TotalTokens,
			Source:           completion.UsageSource,
		},
		CostUSD:  completion.CostUSD,
		Counters: g.counters.Snapshot(),
	}
	return response
}

// PromptShape exposes the conversation text the reservation estimate works on.
func (r LLMRequest) promptShape() ([]string, []string) {
	roles := make([]string, 0, len(r.Messages)+1)
	contents := make([]string, 0, len(r.Messages)+1)
	if r.System != "" {
		roles = append(roles, "system")
		contents = append(contents, r.System)
	}
	for _, message := range r.Messages {
		roles = append(roles, message.Role)
		contents = append(contents, message.Content)
	}
	return roles, contents
}
