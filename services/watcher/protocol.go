package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The wake-request contract (technical specification section 3, "Service
// contracts"). One JSON object per wake, carrying schema 1. Unknown fields
// are refused — a "reason" is prose for Hermes, and a wake request has no
// place for an action: this struct is the entire outbound vocabulary, and
// there is intentionally no verb. That is the spec's "no tools" limit,
// enforced by the type: a hostile page tricking the watcher can buy at
// most an unnecessary wake-up, never an actuation.

const SchemaVersion = 1

// EventType classifies what fired and decides how the wake-up limits treat
// it: reminders and security events are exempt from the six-per-hour cap
// (the spec counts only those two kinds against it).
type EventType string

const (
	EventServiceFailure    EventType = "service_failure"
	EventLowDisk           EventType = "low_disk"
	EventDownloadCompleted EventType = "download_completed"
	EventReminderDue       EventType = "reminder_due"
	EventSecurity          EventType = "security"
)

// WakeRequest is what the watcher sends to the Hermes adapter.
type WakeRequest struct {
	Schema       int       `json:"schema"`
	EventID      string    `json:"event_id"`
	Reason       string    `json:"reason"`
	Type         EventType `json:"type"`
	Time         time.Time `json:"time"`
	RelatedWin   string    `json:"related_window,omitempty"`
	SuppressNote string    `json:"suppress_note,omitempty"`
	// countsAgainstCap=false for kinds the spec exempts from the six-per-hour
	// cap: reminders and security events.
	CountsAgainstCap bool `json:"-"`
}

// IngestEvent is one pushed event from the twin/system event stream. The
// watcher consumes summaries the twin already pushed; it never reads
// hidden windows itself (no window-query code exists in this package),
// and an event beyond the twin's push scope is refused by construction —
// the watcher can only act on what arrives on this socket.
type IngestEvent struct {
	Type    EventType `json:"type"`
	Service string    `json:"service,omitempty"` // for service_failure
	FreeGB  float64   `json:"free_gb,omitempty"` // for low_disk
	Path    string    `json:"path,omitempty"`    // for download_completed
	What    string    `json:"what,omitempty"`    // for reminder_due
	Window  string    `json:"window,omitempty"`  // related window (twin-supplied summary only)
	Hidden  bool      `json:"hidden,omitempty"`  // twin-marked hidden: never acted on
}

// Reason is the human-readable why, per the spec's wake-request fields.
func (e IngestEvent) Reason() string {
	switch e.Type {
	case EventServiceFailure:
		return fmt.Sprintf("service %s failed", e.Service)
	case EventLowDisk:
		return fmt.Sprintf("disk is low: %.1f GiB free", e.FreeGB)
	case EventDownloadCompleted:
		return fmt.Sprintf("download finished: %s", e.Path)
	case EventReminderDue:
		return fmt.Sprintf("reminder due: %s", e.What)
	case EventSecurity:
		return "security event needs the operator's attention"
	}
	return "unknown event"
}

// makeWake builds a validated wake request for a firing rule. Every rule
// funnels through here, so the schema check and the cap-bucketing have one
// owner.
func (e IngestEvent) makeWake(eventID string, at time.Time) WakeRequest {
	w := WakeRequest{
		Schema:           SchemaVersion,
		EventID:          eventID,
		Reason:           e.Reason(),
		Type:             e.Type,
		Time:             at.UTC(),
		RelatedWin:       e.Window,
		CountsAgainstCap: e.Type != EventReminderDue && e.Type != EventSecurity,
	}
	if e.Hidden {
		// The watcher never reads hidden windows: an event the twin marks
		// hidden is by definition out of reach, not just unimportant.
		w.SuppressNote = "hidden window: not read, not acted on"
	}
	return w
}

// parseWake validates a wake request at the boundary (defense in depth for
// the in-daemon caller path): schema version is pinned, and the required
// prose fields must be present.
func parseWake(raw []byte) (WakeRequest, error) {
	var w WakeRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return w, fmt.Errorf("wake request refused (unknown/malformed fields): %w", err)
	}
	if w.Schema != SchemaVersion {
		return w, fmt.Errorf("wake request refused: schema %d (want %d)", w.Schema, SchemaVersion)
	}
	if w.EventID == "" || w.Reason == "" {
		return w, fmt.Errorf("wake request refused: event_id and reason are required")
	}
	return w, nil
}
