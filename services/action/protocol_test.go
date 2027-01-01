package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// The specification's own samples are the fixtures (technical specification
// §3, "Action request and result"). The request must decode field for field,
// and the result must marshal with the exact field names the sample shows.

const specRequestSample = `{"schema":1, "request":"r-118", "chat":"c-7", "user":"alex",
 "action":"ui.set_value",
 "target":{"id":"e41","rev":4183},
 "args":{"value":"16 Mar"},
 "impetus":{"kind":"user","turn":"t-52","why":"User asked for a later date"}}`

const specResultSample = `{"schema":1, "request":"r-118", "status":"done",
 "permission":"website", "undo":"u-90", "log":"l-3021",
 "twin":"@delta 1 base=4183 rev=4184 scope=app:w3\n~ e41 value=\"16 Mar\""}`

func TestSpecRequestSampleDecodesFieldForField(t *testing.T) {
	request, err := decodeActionRequest([]byte(specRequestSample))
	if err != nil {
		t.Fatalf("the spec's own sample must decode: %v", err)
	}
	if request.Schema != 1 || request.Request != "r-118" || request.Chat != "c-7" || request.User != "alex" {
		t.Errorf("header fields wrong: %+v", request)
	}
	if request.Action != "ui.set_value" {
		t.Errorf("action = %q", request.Action)
	}
	if request.Target == nil || request.Target.ID != "e41" || request.Target.Rev != 4183 {
		t.Errorf("target = %+v", request.Target)
	}
	if request.Args["value"] != "16 Mar" {
		t.Errorf("args = %+v", request.Args)
	}
	if request.Impetus.Kind != "user" || request.Impetus.Turn != "t-52" ||
		request.Impetus.Why != "User asked for a later date" {
		t.Errorf("impetus = %+v", request.Impetus)
	}
}

func TestUnknownFieldsAreRefused(t *testing.T) {
	tampered := strings.Replace(specRequestSample, `"user":"alex",`, `"user":"alex", "provider":"evil",`, 1)
	if _, err := decodeActionRequest([]byte(tampered)); err == nil {
		t.Fatal("a smuggled unknown field was accepted — the caller must not widen the contract")
	}
	if _, err := decodeActionRequest([]byte(`{"schema":1,"request":"r-1","chat":"c-7","user":"alex","action":"x","impetus":{"kind":"user","why":"w"},"extra":1}`)); err == nil {
		t.Fatal("an unknown top-level field was accepted")
	}
}

func TestWrongSchemaIsRefused(t *testing.T) {
	wrong := strings.Replace(specRequestSample, `"schema":1`, `"schema":2`, 1)
	if _, err := decodeActionRequest([]byte(wrong)); err == nil {
		t.Fatal("schema 2 was accepted")
	}
}

func TestResultMarshalsWithTheSpecFieldNames(t *testing.T) {
	result := ActionResult{
		Schema:     1,
		Request:    "r-118",
		Status:     StatusDone,
		Permission: "website",
		Undo:       "u-90",
		Log:        "l-3021",
		Twin:       "@delta 1 base=4183 rev=4184 scope=app:w3\n~ e41 value=\"16 Mar\"",
	}
	line, err := marshalResult(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	for _, field := range []string{"schema", "request", "status", "permission", "undo", "log", "twin"} {
		if _, ok := got[field]; !ok {
			t.Errorf("field %q missing from the marshaled result: %s", field, line)
		}
	}
	if got["permission"] != "website" || got["log"] != "l-3021" {
		t.Errorf("values wrong: %s", line)
	}
	var reparsed ActionResult
	if err := json.Unmarshal(line, &reparsed); err != nil {
		t.Fatalf("the result does not re-parse: %v", err)
	}
	if reparsed != result {
		t.Errorf("result did not round-trip: %+v vs %+v", reparsed, result)
	}
}

func TestDecisionDecodesStrictly(t *testing.T) {
	decision, err := decodeDecision([]byte(`{"schema":1,"request":"r-1","user":"alex","decision":"allow","via":"click"}`))
	if err != nil {
		t.Fatalf("valid decision rejected: %v", err)
	}
	if decision.Request != "r-1" || decision.User != "alex" || decision.Decision != "allow" || decision.Via != "click" {
		t.Errorf("decision decoded wrong: %+v", decision)
	}
	if _, err := decodeDecision([]byte(`{"schema":1,"request":"r-1","user":"alex","decision":"allow","via":"click","impetus":"forged"}`)); err == nil {
		t.Fatal("an unknown field on the decision was accepted")
	}
}
