package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Environment variables the gateway reads. This file is the only place in the
// gateway that reads the LLM key: it is copied into Config and handed to the
// HTTP client, and nothing else — no log line, no error message, no request
// struct — ever holds it.
const (
	EnvAPIKey        = "ALBIREO_OPENROUTER_API_KEY"
	EnvTokenLimit    = "ALBIREO_TOKEN_LIMIT"
	EnvSocketPath    = "ALBIREO_GATEWAY_SOCKET"
	EnvStatePath     = "ALBIREO_GATEWAY_STATE"
	EnvOpenRouterURL = "ALBIREO_OPENROUTER_URL"
	EnvAllowedUIDs   = "ALBIREO_GATEWAY_ALLOWED_UIDS"
)

// DefaultOpenRouterURL is the only cloud endpoint the gateway talks to.
const DefaultOpenRouterURL = "https://openrouter.ai/api/v1"

// Config is everything the gateway needs to start. A missing key is not fatal:
// a machine that only runs a local model needs no key, and a cloud request
// without one is refused with a clear message instead of being sent unkeyed.
type Config struct {
	APIKey        string
	TokenLimit    int64
	LimitSet      bool
	SocketPath    string
	StatePath     string
	OpenRouterURL string
	AllowedUIDs   []int
}

// ConfigFromEnv builds the configuration. getenv is injected so tests can drive
// the whole loader — including the paths that must reject bad input.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	config := Config{
		APIKey:        strings.TrimSpace(getenv(EnvAPIKey)),
		SocketPath:    getenv(EnvSocketPath),
		StatePath:     getenv(EnvStatePath),
		OpenRouterURL: strings.TrimSpace(getenv(EnvOpenRouterURL)),
	}
	if config.SocketPath == "" {
		config.SocketPath = "/run/albireo/gateway.sock"
	}
	if config.StatePath == "" {
		config.StatePath = "/var/lib/albireo/gateway-state.json"
	}
	if config.OpenRouterURL == "" {
		config.OpenRouterURL = DefaultOpenRouterURL
	}
	config.OpenRouterURL = strings.TrimSuffix(config.OpenRouterURL, "/")

	if raw := strings.TrimSpace(getenv(EnvTokenLimit)); raw != "" {
		limit, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || limit <= 0 {
			return Config{}, fmt.Errorf("%s must be a positive whole number of tokens, got %q", EnvTokenLimit, raw)
		}
		config.TokenLimit = limit
		config.LimitSet = true
	}

	if raw := strings.TrimSpace(getenv(EnvAllowedUIDs)); raw != "" {
		for _, field := range strings.Split(raw, ",") {
			uid, err := strconv.Atoi(strings.TrimSpace(field))
			if err != nil || uid < 0 {
				return Config{}, fmt.Errorf("%s must be a comma-separated list of user IDs, got %q", EnvAllowedUIDs, raw)
			}
			config.AllowedUIDs = append(config.AllowedUIDs, uid)
		}
	}
	if len(config.AllowedUIDs) == 0 {
		// By default only the account the gateway itself runs as may use it.
		config.AllowedUIDs = []int{os.Geteuid()}
	}

	return config, nil
}

// PrepareDirectories creates the directories the socket and the countdown live
// in. It runs after the command line has had its say: creating them earlier
// would make `-socket /somewhere/else` still need /run/albireo.
func (c Config) PrepareDirectories() error {
	if err := os.MkdirAll(filepath.Dir(c.SocketPath), 0o755); err != nil {
		return fmt.Errorf("cannot create the socket directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.StatePath), 0o700); err != nil {
		return fmt.Errorf("cannot create the state directory: %w", err)
	}
	return nil
}

// HasKey reports whether a cloud request can be attempted at all.
func (c Config) HasKey() bool { return c.APIKey != "" }
