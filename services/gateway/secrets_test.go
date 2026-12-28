package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// "No LLM key appears anywhere but the gateway's environment handling."
//
// Two things could go wrong: a key could be committed, or the one copy the
// gateway holds could leak out through an error, a log line or a response.
// Both are checked here.

// The patterns are assembled from pieces so that this file does not itself
// contain the strings it searches for, and no exclusion list is needed.
func keyPatterns() []string {
	return []string{
		"sk" + "-or-",
		"ghp" + "_",
		"sk" + "-proj-",
		"-----BEGIN" + " OPENSSH PRIVATE KEY",
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	directory, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot read the working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, ".git")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Skip("no repository above this package; nothing to scan")
		}
		directory = parent
	}
}

func TestNoKeyLikeStringIsCommittedInTheRepository(t *testing.T) {
	root := repoRoot(t)
	patterns := keyPatterns()
	found := []string{}
	scanned := 0

	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > 2<<20 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(raw, 0) >= 0 {
			return nil
		}
		scanned++
		for _, pattern := range patterns {
			if strings.Contains(string(raw), pattern) {
				relative, _ := filepath.Rel(root, path)
				found = append(found, relative+" contains a key-like string")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the repository could not be scanned: %v", err)
	}
	if scanned < 5 {
		t.Fatalf("the scan must actually look at files, only saw %d", scanned)
	}
	if len(found) > 0 {
		t.Fatalf("a key-like string is committed:\n%s", strings.Join(found, "\n"))
	}

	// The live key, if this machine has one, must not be in the tree either.
	if live := os.Getenv(EnvAPIKey); live != "" {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			if strings.Contains(string(raw), live) {
				relative, _ := filepath.Rel(root, path)
				found = append(found, relative+" contains the configured key")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("the repository could not be scanned: %v", err)
		}
		if len(found) > 0 {
			t.Fatalf("the configured key appears in the tree: %v", found)
		}
	}
}

func TestTheGatewayReadsTheKeyInOnePlaceOnly(t *testing.T) {
	directory, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot read the working directory: %v", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("cannot list the package: %v", err)
	}
	readers := map[string]bool{}
	keyReferences := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		// Tests may read the environment to decide what to run; they are not a
		// path a request can take, so they are judged separately below.
		if strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatalf("cannot read %s: %v", entry.Name(), err)
		}
		text := string(raw)
		if strings.Contains(text, "os.Getenv") || strings.Contains(text, "os.Environ") {
			readers[entry.Name()] = true
		}
		if strings.Contains(text, EnvAPIKey) {
			keyReferences[entry.Name()] = true
		}
	}
	// main hands over the environment function; config.go is where the key is
	// read. Anywhere else reading the environment is a second copy waiting to
	// happen, and the key belongs in exactly one place.
	for name := range readers {
		if name != "config.go" && name != "main.go" {
			t.Fatalf("%s reads the environment; the key must be read only in config.go", name)
		}
	}
	if len(readers) == 0 {
		t.Fatal("something must read the environment; the key lives in it")
	}
	for name := range keyReferences {
		if name != "config.go" {
			t.Fatalf("%s names the key's environment variable; only config.go may read it", name)
		}
	}
	if len(keyReferences) == 0 {
		t.Fatal("config.go must name the key's environment variable")
	}
}

func TestAResponseCannotCarryTheKey(t *testing.T) {
	responseType := reflect.TypeOf(LLMResponse{})
	for index := 0; index < responseType.NumField(); index++ {
		name := strings.ToLower(responseType.Field(index).Name)
		jsonName := strings.ToLower(responseType.Field(index).Tag.Get("json"))
		if strings.Contains(name, "key") || strings.Contains(jsonName, "key") {
			t.Fatalf("a response must have no key-shaped field, found %s/%s", name, jsonName)
		}
	}
	usageType := reflect.TypeOf(Usage{})
	for index := 0; index < usageType.NumField(); index++ {
		if strings.Contains(strings.ToLower(usageType.Field(index).Name), "key") {
			t.Fatalf("the usage block must have no key-shaped field")
		}
	}
}

func TestTheKeyNeverReachesAResponseOrALogLine(t *testing.T) {
	const sentinel = "SENTINEL-KEY-abcdefghijklmnopqrstuvwxyz"
	// A provider that echoes the whole request back, headers included: the worst
	// case for a gateway that is careless about what it prints.
	provider, _ := fakeProvider(t, `{"error":{"message":"rejected: the header value Bearer `+sentinel+` is not valid","code":401}}`, http.StatusUnauthorized)

	directory := t.TempDir()
	config := Config{
		APIKey: sentinel, TokenLimit: 100000, LimitSet: true,
		SocketPath: filepath.Join(directory, "g.sock"), StatePath: filepath.Join(directory, "state.json"),
		OpenRouterURL: provider.URL, AllowedUIDs: []int{os.Geteuid()},
	}
	var logged bytes.Buffer
	logger := log.New(&logged, "", 0)
	gateway, err := newGatewayWith(config, []byte(localRegistry(provider.URL)), NewClient(config.APIKey, provider.URL), logger)
	if err != nil {
		t.Fatalf("the gateway must build: %v", err)
	}
	if err := gateway.counters.Reserve(true, 1); err != nil {
		t.Fatalf("the reservation must be taken: %v", err)
	}
	gateway.counters.Release(true, 1)

	response := gateway.Handle(t.Context(), LLMRequest{
		Schema: 1, Request: "llm-1", Chat: "chat-7", Alias: "quick-cloud", Origin: OriginUser,
		Messages: []Message{{Role: "user", Content: "Hello."}},
	})
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("the response must encode: %v", err)
	}
	if strings.Contains(string(encoded), sentinel) {
		t.Fatal("the key must never appear in a response")
	}
	if strings.Contains(logged.String(), sentinel) {
		t.Fatalf("the key must never appear in a log line: %s", logged.String())
	}
	// The provider's own message still reaches the operator, without the key.
	if !strings.Contains(response.Message, "is not valid") {
		t.Fatalf("the provider's message must be passed on, got %q", response.Message)
	}
	if strings.Contains(response.Message, sentinel) {
		t.Fatalf("the provider's echo must be redacted, got %q", response.Message)
	}
}

func TestTheStartupLogNamesTheRoutesWithoutNamingTheKey(t *testing.T) {
	const sentinel = "SENTINEL-KEY2-abcdefghijklmnopqrstuvwxyz"
	var logged bytes.Buffer
	config := Config{
		APIKey: sentinel, TokenLimit: 500, LimitSet: true,
		SocketPath: filepath.Join(t.TempDir(), "g.sock"), StatePath: filepath.Join(t.TempDir(), "state.json"),
		OpenRouterURL: "http://127.0.0.1:1", AllowedUIDs: []int{os.Geteuid()},
	}
	if _, err := NewGateway(config, log.New(&logged, "", 0)); err != nil {
		t.Fatalf("the gateway must build: %v", err)
	}
	if strings.Contains(logged.String(), sentinel) {
		t.Fatal("the startup log must not carry the key")
	}
	if !strings.Contains(logged.String(), "quick-cloud") {
		t.Fatalf("the startup log should name the routes it offers: %s", logged.String())
	}
}
