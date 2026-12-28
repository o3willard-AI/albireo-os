package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestTheDefaultsAreUsableWithoutAnyConfiguration(t *testing.T) {
	config, err := ConfigFromEnv(environment(nil))
	if err != nil {
		t.Fatalf("an empty environment must still produce a configuration: %v", err)
	}
	if config.SocketPath != "/run/albireo/gateway.sock" {
		t.Fatalf("unexpected socket default %q", config.SocketPath)
	}
	if config.StatePath != "/var/lib/albireo/gateway-state.json" {
		t.Fatalf("unexpected state default %q", config.StatePath)
	}
	if config.OpenRouterURL != DefaultOpenRouterURL {
		t.Fatalf("unexpected provider default %q", config.OpenRouterURL)
	}
	if config.LimitSet || config.TokenLimit != 0 {
		t.Fatalf("no limit must mean no limit, got %+v", config)
	}
	if config.HasKey() {
		t.Fatal("an empty environment has no key")
	}
	if len(config.AllowedUIDs) != 1 || config.AllowedUIDs[0] != os.Geteuid() {
		t.Fatalf("by default only the gateway's own account may call it, got %v", config.AllowedUIDs)
	}
}

func TestABadLimitIsRefusedRatherThanTreatedAsUnlimited(t *testing.T) {
	for _, bad := range []string{"abc", "0", "-5", "1.5"} {
		_, err := ConfigFromEnv(environment(map[string]string{EnvTokenLimit: bad}))
		if err == nil {
			t.Fatalf("a limit of %q must be refused", bad)
		}
		if !strings.Contains(err.Error(), EnvTokenLimit) {
			t.Fatalf("the refusal should name the variable, got %v", err)
		}
	}
}

func TestABadAccountListIsRefused(t *testing.T) {
	for _, bad := range []string{"root", "1,,2x", "-1"} {
		if _, err := ConfigFromEnv(environment(map[string]string{EnvAllowedUIDs: bad})); err == nil {
			t.Fatalf("an account list of %q must be refused", bad)
		}
	}
	config, err := ConfigFromEnv(environment(map[string]string{EnvAllowedUIDs: "0, 1000"}))
	if err != nil {
		t.Fatalf("a good account list must load: %v", err)
	}
	if len(config.AllowedUIDs) != 2 || config.AllowedUIDs[0] != 0 || config.AllowedUIDs[1] != 1000 {
		t.Fatalf("unexpected account list %v", config.AllowedUIDs)
	}
}

func TestTheProviderURLIsNormalisedOnce(t *testing.T) {
	config, err := ConfigFromEnv(environment(map[string]string{EnvOpenRouterURL: "https://example.test/api/v1/"}))
	if err != nil {
		t.Fatalf("a mirror URL must load: %v", err)
	}
	if config.OpenRouterURL != "https://example.test/api/v1" {
		t.Fatalf("a trailing slash must not survive, got %q", config.OpenRouterURL)
	}
}

func TestTheDirectoriesArePreparedFromTheFinalPaths(t *testing.T) {
	// The bug this covers: the socket directory used to be created from the
	// default before a -socket flag could redirect it, so running with a socket
	// somewhere else still needed /run/albireo.
	base := t.TempDir()
	config := Config{
		SocketPath: filepath.Join(base, "sockets", "g.sock"),
		StatePath:  filepath.Join(base, "state", "state.json"),
	}
	if err := config.PrepareDirectories(); err != nil {
		t.Fatalf("preparing the directories failed: %v", err)
	}
	for _, path := range []string{filepath.Dir(config.SocketPath), filepath.Dir(config.StatePath)} {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s must exist: %v", path, err)
		}
	}
	stateDirectory, err := os.Stat(filepath.Dir(config.StatePath))
	if err != nil {
		t.Fatalf("the state directory must exist: %v", err)
	}
	if stateDirectory.Mode().Perm() != 0o700 {
		t.Fatalf("the countdown's directory must be owner-only, got %04o", stateDirectory.Mode().Perm())
	}
}
