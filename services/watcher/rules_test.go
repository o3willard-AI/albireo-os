package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

// Each fixed rule produces a correctly-shaped wake request when its
// condition fires: schema 1, event id, reason, type, time, related
// window, and the right cap-bucket. Removing a rule or breaking the
// wake shape fails its test.

func testWatcher(t *testing.T) (*Watcher, chan WakeRequest) {
	t.Helper()
	cfg := config{capPerHour: 6, diskLowGB: 2.0}
	w := NewWatcher(cfg)
	w.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	sent := make(chan WakeRequest, 16)
	w.SetSink(func(wr WakeRequest) { sent <- wr })
	return w, sent
}

func nextWake(t *testing.T, sent chan WakeRequest) WakeRequest {
	t.Helper()
	select {
	case w := <-sent:
		return w
	default:
		t.Fatal("no wake produced")
		return WakeRequest{}
	}
}

func TestFailedServiceRule(t *testing.T) {
	w, sent := testWatcher(t)
	if !w.Observe(IngestEvent{Type: EventServiceFailure, Service: "vr-screen", Window: "desktop"}) {
		t.Fatal("failed service produced no wake")
	}
	wr := nextWake(t, sent)
	if wr.Schema != SchemaVersion || wr.EventID == "" || wr.Reason == "" {
		t.Fatalf("wake not shaped per contract: %+v", wr)
	}
	if wr.Type != EventServiceFailure || wr.RelatedWin != "desktop" {
		t.Fatalf("wake fields wrong: %+v", wr)
	}
	if !wr.CountsAgainstCap {
		t.Fatal("service failure must count against the hourly cap")
	}
	// reason names the service for Hermes.
	if wr.Reason != "service vr-screen failed" {
		t.Fatalf("reason = %q", wr.Reason)
	}

	// A failed-service event that names no service is not a firing case.
	if w.Observe(IngestEvent{Type: EventServiceFailure}) {
		t.Fatal("service failure without a service name fired")
	}
}

func TestLowDiskRule(t *testing.T) {
	w, sent := testWatcher(t)
	if !w.Observe(IngestEvent{Type: EventLowDisk, FreeGB: 1.4}) {
		t.Fatal("low disk produced no wake")
	}
	wr := nextWake(t, sent)
	if wr.Type != EventLowDisk || wr.Reason == "" {
		t.Fatalf("low-disk wake malformed: %+v", wr)
	}

	// Above the floor: no fire. Exactly at the floor fires (at or below).
	if w.Observe(IngestEvent{Type: EventLowDisk, FreeGB: 9.0}) {
		t.Fatal("disk above the floor fired")
	}
	if !w.Observe(IngestEvent{Type: EventLowDisk, FreeGB: 2.0}) {
		t.Fatal("disk exactly at the floor did not fire")
	}
}

func TestDownloadCompletedRule(t *testing.T) {
	w, sent := testWatcher(t)
	if !w.Observe(IngestEvent{Type: EventDownloadCompleted, Path: "/home/albireo/Downloads/firmware.iso"}) {
		t.Fatal("finished download produced no wake")
	}
	wr := nextWake(t, sent)
	if wr.Type != EventDownloadCompleted || wr.Reason == "" {
		t.Fatalf("download wake malformed: %+v", wr)
	}
}

func TestReminderDueRule(t *testing.T) {
	cfg := config{
		capPerHour: 6,
		diskLowGB:  2.0,
		reminders: []reminder{
			{what: "call the county office", at: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)},
			{what: "not yet", at: time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)},
		},
	}
	w := NewWatcher(cfg)
	w.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	sent := make(chan WakeRequest, 16)
	w.SetSink(func(wr WakeRequest) { sent <- wr })

	tickReminders(w, w.now())
	wr := nextWake(t, sent)
	if wr.Type != EventReminderDue || wr.CountsAgainstCap {
		t.Fatalf("reminder wake wrong: type=%v counts=%v", wr.Type, wr.CountsAgainstCap)
	}
	if len(sent) != 0 {
		t.Fatal("not-yet-due reminder fired")
	}
}

// The cap: six counted wakes per rolling hour; a seventh is refused (and
// counted as capped, not silently dropped). Reminders + security exempt.
func TestSixPerHourCapEnforced(t *testing.T) {
	w, _ := testWatcher(t)
	now := w.now()
	for i := 0; i < 6; i++ {
		if !w.Observe(IngestEvent{Type: EventServiceFailure, Service: "s"}) {
			t.Fatalf("wake %d refused before the cap", i+1)
		}
	}
	if w.Observe(IngestEvent{Type: EventServiceFailure, Service: "s"}) {
		t.Fatal("seventh counted wake allowed — cap is gone")
	}
	wakes, _, _, capped, _ := w.stats.snapshot()
	if capped != 1 || wakes != 6 {
		t.Fatalf("stats: wakes=%d capped=%d, want 6/1", wakes, capped)
	}

	// Exempt kinds still pass with the budget spent.
	if !w.Observe(IngestEvent{Type: EventReminderDue, What: "standup"}) {
		t.Fatal("reminder refused — spec exempts reminders from the cap")
	}
	if !w.Observe(IngestEvent{Type: EventSecurity}) {
		t.Fatal("security event refused — spec exempts security from the cap")
	}

	// The window rolls: after an hour, budgeted wakes are allowed again.
	w.now = func() time.Time { return now.Add(time.Hour + time.Second) }
	if !w.Observe(IngestEvent{Type: EventServiceFailure, Service: "s"}) {
		t.Fatal("wake refused after the window rolled")
	}
}

// Hidden windows: an event the twin marks hidden is dropped before any
// rule runs — no wake, counted as hidden, nothing saved.
func TestHiddenWindowsNeverRead(t *testing.T) {
	w, sent := testWatcher(t)
	if w.Observe(IngestEvent{
		Type: EventServiceFailure, Service: "bank", Window: "hidden/private-ledger", Hidden: true,
	}) {
		t.Fatal("hidden-window event produced a wake")
	}
	if len(sent) != 0 {
		t.Fatal("hidden-window event reached the wake sink")
	}
	wakes, _, hidden, _, _ := w.stats.snapshot()
	if wakes != 0 || hidden != 1 {
		t.Fatalf("stats wakes=%d hidden=%d, want 0/1", wakes, hidden)
	}
}

// No tools: the wire shape has no action/command field, even for the
// events a hostile page could fabricate. parseWake refuses anything
// trying to widen it.
func TestWakeShapeHasNoTools(t *testing.T) {
	raw := []byte(`{"schema":1,"event_id":"e1","reason":"r","type":"service_failure","time":"2026-12-07T12:00:00Z","action":"run_command","command":"rm -rf /"}`)
	if _, err := parseWake(raw); err == nil {
		t.Fatal("wake request with an action field was accepted — the no-tools shape is broken")
	}
	// And the marshaled real wake carries no action key.
	w, sent := testWatcher(t)
	w.Observe(IngestEvent{Type: EventServiceFailure, Service: "s"})
	wr := nextWake(t, sent)
	blob, _ := json.Marshal(wr)
	if bytes.Contains(blob, []byte(`"action"`)) || bytes.Contains(blob, []byte(`"command"`)) {
		t.Fatalf("serialized wake leaks an action field: %s", blob)
	}
}

// Stats save only the events that wake Hermes: ignored events are
// counted, never retained.
func TestStatsSaveOnlyWakes(t *testing.T) {
	w, _ := testWatcher(t)
	w.Observe(IngestEvent{Type: EventLowDisk, FreeGB: 9.0}) // ignored
	w.Observe(IngestEvent{Type: EventLowDisk, FreeGB: 1.0}) // wakes
	wakes, ignored, _, _, _ := w.stats.snapshot()
	if wakes != 1 || ignored != 1 {
		t.Fatalf("stats: wakes=%d ignored=%d, want 1/1", wakes, ignored)
	}
	if len(w.stats.wakes) != wakes {
		t.Fatalf("retained records = %d, must equal wakes (%d) — ignored events must not be saved", len(w.stats.wakes), wakes)
	}
}
