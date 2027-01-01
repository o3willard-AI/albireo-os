package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The architectural limits that make this service safe live partly in its
// imports: it must have no path to the internet and no way to execute
// anything itself — the executor is a separate, confined process (T6).
// This is a static tripwire over the package's own source; runtime
// confinement is the executor's job and is judged by that slice's bypass
// tests.

func TestTheServiceHasNoInternetPathAndExecutesNothingItself(t *testing.T) {
	forbidden := map[string]string{
		"net/http":   "the action service cannot reach the internet (spec §1)",
		"crypto/tls": "the action service cannot reach the internet (spec §1)",
		"os/exec":    "the executor is a separate confined process (T6); this service never runs anything itself",
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("cannot read the package directory: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(".", name)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("cannot parse %s: %v", path, err)
		}
		for _, imported := range file.Imports {
			importPath := strings.Trim(imported.Path.Value, `"`)
			if reason, bad := forbidden[importPath]; bad {
				t.Errorf("%s imports %q — %s", name, importPath, reason)
			}
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("cannot read %s: %v", path, err)
		}
		text := string(source)
		for needle, reason := range map[string]string{
			`Dial("tcp`:   "the service may dial Unix sockets only — the internet is off (spec §1)",
			`Listen("tcp`: "the service listens on Unix sockets only",
			"os.Getenv":   "the service takes no configuration from the environment — no env var can widen a rule",
		} {
			if strings.Contains(text, needle) {
				t.Errorf("%s contains %q — %s", name, needle, reason)
			}
		}
	}
}
