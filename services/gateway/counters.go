package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// The two taskbar counters (product specification: "Clock and token counters")
// and the rule that protects them (technical specification section 5):
//
//   - session tokens: input plus output tokens for every LLM call, local and
//     cloud, since the gateway started. Memory only: a restart ends a session.
//   - tokens left: the user's limit minus cloud tokens used. Persisted, because
//     it "carries over between sessions until the user resets it".
//
// The gateway reserves the maximum possible size of a cloud request before it
// sends it, so one large request cannot overshoot the limit. Only cloud work
// spends the limit; a local model costs money nowhere and only counts toward
// the session counter.

// WarningFraction is the point at which the desktop is told to warn the user
// ("A warning appears when 20% is left").
const WarningFraction = 5

// LimitNotSetError means no token limit has been configured, so cloud requests
// cannot be bounded. Local models still work.
type LimitNotSetError struct{}

func (LimitNotSetError) Error() string {
	return "no token limit is configured (" + EnvTokenLimit + "), so cloud requests are refused"
}

// LimitReachedError reports how much room was left when a reservation failed.
type LimitReachedError struct {
	Requested int64
	Available int64
}

func (e LimitReachedError) Error() string {
	return fmt.Sprintf("the token limit leaves %d tokens, but this request reserves %d", e.Available, e.Requested)
}

// CounterSnapshot is what the desktop draws and what the AI cannot change.
type CounterSnapshot struct {
	SessionTokens int64 `json:"session_tokens"`
	TokensLeft    int64 `json:"tokens_left"`
	Limit         int64 `json:"limit"`
	LimitSet      bool  `json:"limit_set"`
	CloudUsed     int64 `json:"cloud_tokens_used"`
	Warning       bool  `json:"warning"`
}

type persistedState struct {
	Schema    int   `json:"schema"`
	CloudUsed int64 `json:"cloud_tokens_used"`
}

// Counters holds the counters and the reservation. It is safe for concurrent
// use: the socket server handles several chats at once.
type Counters struct {
	mu        sync.Mutex
	statePath string
	limit     int64
	limitSet  bool
	cloudUsed int64
	session   int64
	reserved  int64
}

// OpenCounters loads the persisted cloud spend. The limit itself is never read
// from the file: it belongs to the installer and the protected core, so it comes
// from configuration only, and a stale file cannot raise it.
func OpenCounters(statePath string, limit int64, limitSet bool) (*Counters, error) {
	counters := &Counters{statePath: statePath, limit: limit, limitSet: limitSet}
	if err := counters.load(); err != nil {
		return nil, err
	}
	return counters, nil
}

func (c *Counters) load() error {
	info, err := os.Lstat(c.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot read the counter state: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("counter state %s is not a regular file", c.statePath)
	}
	// The countdown is part of the protected core. A file another account can
	// write would let someone reset it or raise the limit behind the user's back,
	// so a loose mode is a refusal to start, not a warning.
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("counter state %s is readable or writable by others (mode %04o); expected 0600", c.statePath, info.Mode().Perm())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("counter state %s belongs to user %d, but this gateway runs as %d", c.statePath, stat.Uid, os.Geteuid())
	}

	raw, err := os.ReadFile(c.statePath)
	if err != nil {
		return fmt.Errorf("cannot read the counter state: %w", err)
	}
	var state persistedState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("counter state %s is not readable: %w", c.statePath, err)
	}
	if state.Schema != 1 {
		return fmt.Errorf("counter state schema %d is not supported", state.Schema)
	}
	if state.CloudUsed < 0 {
		return fmt.Errorf("counter state %s records a negative cloud spend", c.statePath)
	}
	c.cloudUsed = state.CloudUsed
	return nil
}

// persist writes the spend atomically: a reader either sees the old file or the
// new one, never a half-written one.
func (c *Counters) persist() error {
	state := persistedState{Schema: 1, CloudUsed: c.cloudUsed}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	temp, err := os.CreateTemp(filepath.Dir(c.statePath), ".gateway-state-*")
	if err != nil {
		return fmt.Errorf("cannot write the counter state: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return fmt.Errorf("cannot write the counter state: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, c.statePath); err != nil {
		return fmt.Errorf("cannot replace the counter state: %w", err)
	}
	return nil
}

// Snapshot reports both counters as the desktop draws them.
func (c *Counters) Snapshot() CounterSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *Counters) snapshotLocked() CounterSnapshot {
	left := int64(0)
	if c.limitSet {
		left = c.limit - c.cloudUsed - c.reserved
		if left < 0 {
			left = 0
		}
	}
	return CounterSnapshot{
		SessionTokens: c.session,
		TokensLeft:    left,
		Limit:         c.limit,
		LimitSet:      c.limitSet,
		CloudUsed:     c.cloudUsed,
		Warning:       c.limitSet && left <= c.limit/WarningFraction,
	}
}

// Reserve holds budget for a request about to be sent. It takes no budget for a
// local model, and refuses a cloud request that does not fit rather than letting
// it run and overshoot.
func (c *Counters) Reserve(cloud bool, tokens int64) error {
	if !cloud {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.limitSet {
		return LimitNotSetError{}
	}
	available := c.limit - c.cloudUsed - c.reserved
	if tokens > available {
		return LimitReachedError{Requested: tokens, Available: available}
	}
	c.reserved += tokens
	return nil
}

// Release drops a reservation whose request never completed.
func (c *Counters) Release(cloud bool, tokens int64) {
	if !cloud {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reserved -= tokens
	if c.reserved < 0 {
		c.reserved = 0
	}
}

// Commit records what the request actually used and releases the reservation.
//
// The provider's own figures win over the estimate, so on the rare occasion the
// actual usage exceeds the pessimistic reservation the counter records the truth
// and the overshoot is reported; it is never silently clamped. Later requests
// are then refused until the user raises or resets the limit.
func (c *Counters) Commit(cloud bool, promptTokens, completionTokens int64) error {
	if promptTokens < 0 || completionTokens < 0 {
		return fmt.Errorf("usage figures cannot be negative")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.session += promptTokens + completionTokens
	if !cloud {
		return nil
	}
	c.cloudUsed += promptTokens + completionTokens
	return c.persist()
}

// ResetCloudTokens is the user's own reset ("Only the user can reset the
// countdown"). It is deliberately not reachable from the LLM request path: the
// socket carries LLM requests, and nothing an AI can send may move this number.
func (c *Counters) ResetCloudTokens() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.limitSet {
		return LimitNotSetError{}
	}
	c.cloudUsed = 0
	return c.persist()
}
