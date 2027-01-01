package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// The append-only action log. Every field the product specification's
// "Action log" table names is recorded: time and action, impetus, chat,
// permission used, result, undo point. The log belongs to the protected
// core: the service appends and never edits or deletes.
//
// The hard invariant (spec §3): if the log entry cannot be written, the
// action does not run. That is checked at the engine, not here — but every
// Append returns an error so the engine can enforce it.

// LogEntry is one line of the log.
type LogEntry struct {
	Schema     int       `json:"schema"`
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Request    string    `json:"request"`
	User       string    `json:"user"`
	Chat       string    `json:"chat"`
	Action     string    `json:"action"`
	Impetus    Impetus   `json:"impetus"`
	Permission string    `json:"permission"`
	Result     string    `json:"result"`
	UndoPoint  string    `json:"undo_point,omitempty"`
}

// LogSink is where log lines go. The production sink is a file the action
// service owns; the tests inject memory or failing sinks.
type LogSink interface {
	Append(entry LogEntry) error
}

// FileLog appends JSON lines to a file the service owns.
type FileLog struct {
	path string
	mu   sync.Mutex
	file *os.File
}

// OpenFileLog opens (creating if needed) the log file, mode 0600: the log
// is protected core, writable by the service alone.
func OpenFileLog(path string) (*FileLog, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the action log %s: %w", path, err)
	}
	return &FileLog{path: path, file: file}, nil
}

// Append writes one entry as a JSON line.
func (l *FileLog) Append(entry LogEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	line, err := marshalLogEntry(entry)
	if err != nil {
		return err
	}
	writer := bufio.NewWriter(l.file)
	if _, err := writer.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("cannot write to the action log: %w", err)
	}
	return writer.Flush()
}

// Close closes the file.
func (l *FileLog) Close() error {
	return l.file.Close()
}

// MemoryLog records entries in memory for tests and for log.read.
type MemoryLog struct {
	mu      sync.Mutex
	entries []LogEntry
	fail    bool
}

// Append records the entry, or fails when the sink is set to fail — the
// engine's log-first invariant is judged against this.
func (m *MemoryLog) Append(entry LogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return fmt.Errorf("the log is not writable")
	}
	m.entries = append(m.entries, entry)
	return nil
}

// Entries returns a copy of everything logged so far.
func (m *MemoryLog) Entries() []LogEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := make([]LogEntry, len(m.entries))
	copy(entries, m.entries)
	return entries
}

// Fail makes the sink refuse writes, to judge the log-first invariant.
func (m *MemoryLog) Fail() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = true
}

// Restore makes the sink writable again.
func (m *MemoryLog) Restore() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = false
}

// marshalLogEntry encodes one entry.
func marshalLogEntry(entry LogEntry) ([]byte, error) {
	line, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the log entry: %w", err)
	}
	return line, nil
}
