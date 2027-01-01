package main

import (
	"encoding/json"
	"os"
	"sync"
)

// The mark registry: programs the AI writes are marked, so that when the
// user starts one later — through the desktop, which asks this executor to
// run marked programs — the run goes back through the same confinement
// (spec §1, rule 3: "Programs the AI writes are marked, and stay confined
// when run later").

// MarkRegistry records which paths the AI wrote or moved.
type MarkRegistry struct {
	mu     sync.Mutex
	marked map[string]bool
	sink   *os.File
}

// NewMarkRegistry builds an in-memory registry.
func NewMarkRegistry() *MarkRegistry {
	return &MarkRegistry{marked: map[string]bool{}}
}

// OpenMarkRegistry persists marks to a JSONL file as well.
func OpenMarkRegistry(path string) (*MarkRegistry, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &MarkRegistry{marked: map[string]bool{}, sink: file}, nil
}

// Note marks the paths an approved action wrote. Every file the AI writes is
// marked — the registry is append-only and never unmarks.
func (m *MarkRegistry) Note(request ExecutorRequest) {
	var paths []string
	switch request.Action {
	case "file.write":
		if request.Args["path"] != "" {
			paths = append(paths, request.Args["path"])
		}
	case "file.move":
		if request.Args["to"] != "" {
			paths = append(paths, request.Args["to"])
		}
	}
	if len(paths) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, path := range paths {
		m.marked[path] = true
		if m.sink != nil {
			line, err := json.Marshal(map[string]string{"path": path})
			if err == nil {
				m.sink.Write(append(line, '\n'))
			}
		}
	}
}

// Marked reports whether a path is an AI-written program.
func (m *MarkRegistry) Marked(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.marked[path]
}

// sinkClose closes the persistence file, if any.
func (m *MarkRegistry) sinkClose() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sink != nil {
		m.sink.Close()
	}
}
