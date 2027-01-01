package main

import (
	"strings"
	"testing"
)

// The contract fixtures: one approved command.run, and the strictness rules
// that keep the executor's behavior unsteerable.

const sampleRequest = `{"schema":1, "request":"r-118", "chat":"c-7", "user":"alex",
 "action":"command.run",
 "args":{"command":"df -h"},
 "impetus":{"kind":"user","turn":"t-52","why":"User asked for disk usage"},
 "permission":"free", "undo":"u-90"}`

func TestSampleRequestDecodesFieldForField(t *testing.T) {
	request, err := decodeExecutorRequest([]byte(sampleRequest))
	if err != nil {
		t.Fatalf("the sample must decode: %v", err)
	}
	if request.Schema != 1 || request.Request != "r-118" || request.Chat != "c-7" || request.User != "alex" {
		t.Errorf("header wrong: %+v", request)
	}
	if request.Action != "command.run" || request.Args["command"] != "df -h" {
		t.Errorf("action wrong: %+v", request)
	}
	if request.Permission != "free" || request.Undo != "u-90" {
		t.Errorf("permission/undo wrong: %q %q", request.Permission, request.Undo)
	}
	if request.Impetus.Why != "User asked for disk usage" {
		t.Errorf("impetus wrong: %+v", request.Impetus)
	}
}

func TestUnknownFieldsAreRefused(t *testing.T) {
	tampered := strings.Replace(sampleRequest, `"permission":"free",`,
		`"permission":"free", "paths":["/etc"],`, 1)
	if _, err := decodeExecutorRequest([]byte(tampered)); err == nil {
		t.Fatal("a smuggled writable-paths grant was accepted — the caller never grants paths")
	}
	tampered = strings.Replace(sampleRequest, `"permission":"free",`,
		`"permission":"free", "properties":["ProtectSystem=no"],`, 1)
	if _, err := decodeExecutorRequest([]byte(tampered)); err == nil {
		t.Fatal("a smuggled sandbox property was accepted")
	}
}

func TestWrongSchemaAndMissingFieldsAreRefused(t *testing.T) {
	wrong := strings.Replace(sampleRequest, `"schema":1`, `"schema":2`, 1)
	if _, err := decodeExecutorRequest([]byte(wrong)); err == nil {
		t.Fatal("schema 2 accepted")
	}
	for _, missing := range []string{`"request"`, `"user"`, `"action"`, `"permission"`, `"impetus"`} {
		broken := strings.Replace(sampleRequest, missing+`:`, `"`+missing+`-gone":`, 1)
		if _, err := decodeExecutorRequest([]byte(broken)); err == nil {
			t.Errorf("request missing %s was accepted", missing)
		}
	}
}

func TestPermissionVocabularyIsClosed(t *testing.T) {
	forged := strings.Replace(sampleRequest, `"permission":"free"`, `"permission":"root"`, 1)
	if _, err := decodeExecutorRequest([]byte(forged)); err == nil {
		t.Fatal("an unknown permission was accepted — the executor maps permissions to sandbox policy")
	}
}

func TestResultMarshalsRoundTrip(t *testing.T) {
	result := ExecutorResult{
		Schema: 1, Request: "r-118", Status: StatusDone,
		Exit: 0, Output: "Filesystem  Size\n", Undo: "u-90",
	}
	line, err := marshalResult(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var reparsed ExecutorResult
	if err := strictDecode(line, &reparsed); err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if reparsed != result {
		t.Errorf("round trip: %+v vs %+v", reparsed, result)
	}
}
