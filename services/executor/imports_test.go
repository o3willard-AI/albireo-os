package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The executor's power is that it is the ONLY thing in the AI's world that
// starts processes. These tripwires keep that shape: os/exec lives only in
// runner.go (the launcher seam), the network is only the local resolver, and
// nothing ever dials out.

func TestExecAndNetworkLiveOnlyInTheLauncherSeam(t *testing.T) {
	forbiddenAnywhere := map[string]string{
		"net/http":   "the executor never speaks HTTP",
		"crypto/tls": "the executor never opens a TLS connection",
	}
	execAllowedOnlyIn := map[string]bool{"runner.go": false}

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
			if reason, bad := forbiddenAnywhere[importPath]; bad {
				t.Errorf("%s imports %q — %s", name, importPath, reason)
			}
			if importPath == "os/exec" && name != "runner.go" {
				t.Errorf("%s imports os/exec — the launcher seam (runner.go) is the only starter of processes", name)
			}
			if importPath == "os/exec" {
				execAllowedOnlyIn[name] = true
			}
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("cannot read %s: %v", path, err)
		}
		text := string(source)
		for needle, reason := range map[string]string{
			`Dial("tcp`: "the executor dials Unix sockets and the local resolver only",
			`Dial("udp`: "the resolver seam goes through net.LookupHost; raw UDP never appears",
			"os.Getenv": "the executor takes no configuration from the environment",
		} {
			if strings.Contains(text, needle) {
				t.Errorf("%s contains %q — %s", name, needle, reason)
			}
		}
	}
	if !execAllowedOnlyIn["runner.go"] {
		t.Error("runner.go lost its os/exec import — the launcher seam must exist")
	}
}
