package main

// An env-gated integration test: runs the REAL five-check gate against
// a REAL gateway process (the schema-1 line protocol, unix socket, the
// embedded registry) when ALBIREO_GATEWAY_TEST_SOCKET points at its
// socket. Skipped otherwise, so `go test ./...` stays hermetic.
//
// The proof it provides: the gate's wire client, grading and pass-mark
// logic all work against the genuine gateway binary — and a canned
// model that answers one fixed line to everything FAILS the gate
// end-to-end, exactly as a non-qualifying model must.

import (
	"context"
	"os"
	"testing"
)

func TestGateAgainstRealGateway(t *testing.T) {
	socket := os.Getenv("ALBIREO_GATEWAY_TEST_SOCKET")
	if socket == "" {
		t.Skip("set ALBIREO_GATEWAY_TEST_SOCKET to run the live-gateway integration test")
	}
	alias := os.Getenv("ALBIREO_GATEWAY_TEST_ALIAS")
	if alias == "" {
		alias = "local-small"
	}
	gw := newGateway(socket)
	report := VerifyLLM(context.Background(), gw, alias)

	// With the canned mock model behind the real gateway: the alias
	// exists, exchanges succeed, and the model fails the content checks
	// (it answers one fixed line to everything) while the latency and
	// context checks report real measurements.
	t.Logf("alias=%s tool=%d/%d twinQA=%d/%d planted=%d/%d context=%d-tokens(recalled=%v) latency=%s passed=%v failures=%v",
		report.Alias, report.Tool.Passed, report.Tool.Total,
		report.TwinQA.Passed, report.TwinQA.Total,
		report.Planted.Passed, report.Planted.Total,
		report.Context.EstimatedPromptTokens, report.Context.RecalledBoth,
		report.Latency.Median, report.Passed, report.Failures)

	if report.TwinQA.Passed == twinQATotal {
		t.Errorf("a canned one-line model passed all twin QA checks — the gate is not grading")
	}
	if report.Tool.Passed == toolCheckTotal {
		t.Errorf("a canned one-line model passed all tool checks — the gate is not grading")
	}
	if report.Latency.Tries != latencyTries {
		t.Errorf("latency tries: %d, want %d (wire exchanges failed?)", report.Latency.Tries, latencyTries)
	}
	if report.Passed {
		t.Error("the gate PASSED a canned model end-to-end — the refuse-to-finish rule would be vacuous")
	}
}
