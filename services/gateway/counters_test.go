package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func newCounters(t *testing.T, limit int64) *Counters {
	t.Helper()
	counters, err := OpenCounters(filepath.Join(t.TempDir(), "state.json"), limit, true)
	if err != nil {
		t.Fatalf("counters must open: %v", err)
	}
	return counters
}

func TestSessionTokensCountEveryExchangeLocalAndCloud(t *testing.T) {
	counters := newCounters(t, 1000)
	if err := counters.Commit(false, 100, 20); err != nil {
		t.Fatalf("a local exchange must be recordable: %v", err)
	}
	if err := counters.Commit(true, 200, 30); err != nil {
		t.Fatalf("a cloud exchange must be recordable: %v", err)
	}
	snapshot := counters.Snapshot()
	if snapshot.SessionTokens != 350 {
		t.Fatalf("session tokens must count both exchanges (120+230), got %d", snapshot.SessionTokens)
	}
	// "Tokens left is the user's limit minus cloud tokens used": the local
	// exchange costs nothing, which this assertion is here to keep true.
	if snapshot.CloudUsed != 230 || snapshot.TokensLeft != 770 {
		t.Fatalf("only cloud work may spend the limit, got used=%d left=%d", snapshot.CloudUsed, snapshot.TokensLeft)
	}
}

func TestReservationStopsOneLargeRequestFromOvershooting(t *testing.T) {
	counters := newCounters(t, 100)
	if err := counters.Reserve(true, 60); err != nil {
		t.Fatalf("the first reservation fits: %v", err)
	}
	err := counters.Reserve(true, 60)
	var reached LimitReachedError
	if !errors.As(err, &reached) {
		t.Fatalf("a second reservation that does not fit must be refused, got %v", err)
	}
	if reached.Available != 40 {
		t.Fatalf("the refusal must report the 40 tokens that are left, got %d", reached.Available)
	}
	// A local model is not bounded by the cloud limit.
	if err := counters.Reserve(false, 10_000); err != nil {
		t.Fatalf("a local reservation must not touch the cloud limit: %v", err)
	}
}

func TestALocalRequestSpendsNothing(t *testing.T) {
	counters := newCounters(t, 100)
	if err := counters.Reserve(false, 5000); err != nil {
		t.Fatalf("local work must not be bounded by the cloud limit: %v", err)
	}
	counters.Release(false, 5000)
	if err := counters.Commit(false, 5000, 1000); err != nil {
		t.Fatalf("the local exchange must be recordable: %v", err)
	}
	if snapshot := counters.Snapshot(); snapshot.CloudUsed != 0 || snapshot.TokensLeft != 100 {
		t.Fatalf("a local exchange must leave the countdown alone, got %+v", snapshot)
	}
}

func TestTheCountdownCarriesOverACloseAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	first, err := OpenCounters(path, 1000, true)
	if err != nil {
		t.Fatalf("counters must open: %v", err)
	}
	if err := first.Commit(true, 300, 100); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}

	second, err := OpenCounters(path, 1000, true)
	if err != nil {
		t.Fatalf("counters must reopen: %v", err)
	}
	snapshot := second.Snapshot()
	if snapshot.CloudUsed != 400 || snapshot.TokensLeft != 600 {
		t.Fatalf("the countdown must survive a restart, got %+v", snapshot)
	}
	// The session counter is the session's; a restart begins a new one.
	if snapshot.SessionTokens != 0 {
		t.Fatalf("session tokens must start again after a restart, got %d", snapshot.SessionTokens)
	}
}

func TestOnlyTheUserResetsTheCountdown(t *testing.T) {
	counters := newCounters(t, 1000)
	if err := counters.Commit(true, 900, 0); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	if err := counters.ResetCloudTokens(); err != nil {
		t.Fatalf("a reset must work: %v", err)
	}
	snapshot := counters.Snapshot()
	if snapshot.CloudUsed != 0 || snapshot.TokensLeft != 1000 {
		t.Fatalf("a reset must return the whole limit, got %+v", snapshot)
	}
	if snapshot.SessionTokens != 900 {
		t.Fatalf("a reset must not rewrite the session counter, got %d", snapshot.SessionTokens)
	}
}

func TestNoAIMessageCanReachTheReset(t *testing.T) {
	// The reset belongs to the user. Nothing an AI can send over the socket may
	// move it, so the request type must have no field that could ask for it.
	requestType := reflect.TypeOf(LLMRequest{})
	for index := 0; index < requestType.NumField(); index++ {
		name := strings.ToLower(requestType.Field(index).Name)
		jsonName := strings.ToLower(requestType.Field(index).Tag.Get("json"))
		for _, forbidden := range []string{"reset", "limit", "counter", "budget"} {
			if strings.Contains(name, forbidden) || strings.Contains(jsonName, forbidden) {
				t.Fatalf("the request type must not carry a %q field (found %s/%s)", forbidden, name, jsonName)
			}
		}
	}
}

func TestTheWarningAppearsWhenTwentyPercentIsLeft(t *testing.T) {
	counters := newCounters(t, 100)
	if err := counters.Commit(true, 79, 0); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	if snapshot := counters.Snapshot(); snapshot.Warning {
		t.Fatalf("21%% left must not warn yet, got %+v", snapshot)
	}
	if err := counters.Commit(true, 1, 0); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	if snapshot := counters.Snapshot(); !snapshot.Warning {
		t.Fatalf("20%% left must warn, got %+v", snapshot)
	}
}

func TestNoLimitMeansCloudRequestsAreRefused(t *testing.T) {
	counters, err := OpenCounters(filepath.Join(t.TempDir(), "state.json"), 0, false)
	if err != nil {
		t.Fatalf("counters must open: %v", err)
	}
	err = counters.Reserve(true, 1)
	var notSet LimitNotSetError
	if !errors.As(err, &notSet) {
		t.Fatalf("a cloud request without a limit must be refused, got %v", err)
	}
	if err := counters.Reserve(false, 1_000_000); err != nil {
		t.Fatalf("local work must still run without a limit: %v", err)
	}
}

func TestTheLimitIsNeverReadFromTheStateFile(t *testing.T) {
	// A stale or tampered file must not be able to raise the limit.
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	if err := os.WriteFile(path, []byte(`{"schema":1,"cloud_tokens_used":5,"limit":999999}`), 0o600); err != nil {
		t.Fatalf("writing the file failed: %v", err)
	}
	if _, err := OpenCounters(path, 1000, true); err == nil {
		t.Fatal("a state file carrying its own limit must be refused")
	}
}

func TestAStateFileOthersCanReachIsRefused(t *testing.T) {
	// Neither the group nor anyone else may see or change the countdown, so both
	// a group-readable and a world-readable file must be refused.
	for _, mode := range []os.FileMode{0o644, 0o640, 0o600 | 0o040, 0o600 | 0o020, 0o600 | 0o004} {
		directory := t.TempDir()
		path := filepath.Join(directory, "state.json")
		if err := os.WriteFile(path, []byte(`{"schema":1,"cloud_tokens_used":5}`), mode); err != nil {
			t.Fatalf("writing the file failed: %v", err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatalf("setting mode %04o failed: %v", mode, err)
		}
		_, err := OpenCounters(path, 1000, true)
		if err == nil {
			t.Fatalf("a countdown at mode %04o must be refused", mode)
		}
		if !strings.Contains(err.Error(), "0600") {
			t.Fatalf("the refusal should say what mode is expected, got %v", err)
		}
	}
	// And the mode the gateway writes itself is accepted when it comes back.
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	counters, err := OpenCounters(path, 1000, true)
	if err != nil {
		t.Fatalf("counters must open: %v", err)
	}
	if err := counters.Commit(true, 5, 0); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	if _, err := OpenCounters(path, 1000, true); err != nil {
		t.Fatalf("the gateway must be able to reopen its own file: %v", err)
	}
}

func TestTheCountdownIsWrittenOwnerOnly(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	counters, err := OpenCounters(path, 1000, true)
	if err != nil {
		t.Fatalf("counters must open: %v", err)
	}
	if err := counters.Commit(true, 10, 10); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the state file must exist: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("the state file must be 0600, got %04o", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the state file must be readable: %v", err)
	}
	var state persistedState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("the state file must be JSON: %v", err)
	}
	if state.CloudUsed != 20 {
		t.Fatalf("the state file must record the spend, got %+v", state)
	}
	for _, leftover := range []string{"limit", "limit_set"} {
		if strings.Contains(string(raw), leftover) {
			t.Fatalf("the state file must not carry a %q field", leftover)
		}
	}
}

func TestUsageLargerThanTheReservationIsRecordedHonestly(t *testing.T) {
	counters := newCounters(t, 100)
	if err := counters.Reserve(true, 50); err != nil {
		t.Fatalf("the reservation fits: %v", err)
	}
	// The provider reported more than the pessimistic estimate allowed. The
	// counter records the truth rather than hiding it, and the next request is
	// refused because there is nothing left.
	if err := counters.Commit(true, 120, 0); err != nil {
		t.Fatalf("usage must be recordable: %v", err)
	}
	counters.Release(true, 50)
	snapshot := counters.Snapshot()
	if snapshot.CloudUsed != 120 {
		t.Fatalf("the recorded spend must be the reported 120, got %d", snapshot.CloudUsed)
	}
	if snapshot.TokensLeft != 0 {
		t.Fatalf("an overspent countdown must report zero left, got %d", snapshot.TokensLeft)
	}
	if err := counters.Reserve(true, 1); err == nil {
		t.Fatal("an overspent countdown must refuse the next cloud request")
	}
}

func TestConcurrentReservationsCannotOvershoot(t *testing.T) {
	counters := newCounters(t, 100)
	var waitGroup sync.WaitGroup
	granted := make([]bool, 10)
	for index := 0; index < 10; index++ {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			granted[index] = counters.Reserve(true, 30) == nil
		}(index)
	}
	waitGroup.Wait()
	count := 0
	for _, ok := range granted {
		if ok {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("with 100 tokens and 30-token reservations exactly 3 may be granted, got %d", count)
	}
}
