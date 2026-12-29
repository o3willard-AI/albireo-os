package main

// The client's own log, so the machine's operator can see what the configurator
// did and why. It is a change stream, not telemetry: it stays in this process's
// memory (bounded), goes to stderr, and is never sent anywhere. Passwords are
// never logged - the fields are summarised by summarize() in install.go, which
// replaces them.

import (
	"fmt"
	"os"
	"sync"
	"time"
)

type LogEntry struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"`
	Reason string    `json:"reason"`
}

type EventLog struct {
	mu      sync.Mutex
	entries []LogEntry
	limit   int
}

func NewEventLog(limit int) *EventLog { return &EventLog{limit: limit} }

func (l *EventLog) Add(action, reason string) {
	entry := LogEntry{Time: time.Now().UTC(), Action: action, Reason: reason}
	l.mu.Lock()
	l.entries = append(l.entries, entry)
	if len(l.entries) > l.limit {
		l.entries = l.entries[len(l.entries)-l.limit:]
	}
	l.mu.Unlock()
	fmt.Fprintf(os.Stderr, "albireo-client: %s %s\n", action, reason)
}

func (l *EventLog) Entries() []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LogEntry, len(l.entries))
	copy(out, l.entries)
	return out
}
