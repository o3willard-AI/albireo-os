// Command watcher is the Albireo OS local service that keeps the AI present
// between requests without sending every screen change to a cloud LLM
// (technical specification section 3, "Staying present between requests").
//
// Three steps, per the spec:
//
//  1. Fixed rules (rules.go) handle clear cases with no model: a failed
//     service, low disk space, a finished download, a due reminder. Each
//     rule watches a signal and produces a wake request when it fires.
//  2. A small local model (optional, not this prototype) judges unclear
//     cases with only ignore / note / wake.
//  3. Hermes wakes with the event and its reason, and works in the OS chat
//     under the normal permission rules (action service, not the watcher).
//
// The watcher has no tools: a wake request is pure data (an event id, a
// reason, a type, a time, a related window) — a hostile page that tricks
// it can cause at most an unnecessary wake-up, never an action. It never
// reads hidden windows (it consumes only the twin's pushed event summaries,
// never querying window contents itself), saves only the events that wake
// Hermes, and nothing leaves the computer unless Hermes wakes.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"
	"time"
)

// defaults mirror the spec's limits verbatim.
const (
	defaultIngestSocket = "/run/albireo/watcher-ingest.sock"
	defaultWakeSocket   = "/run/albireo/hermes-adapter.sock"
)

// wakeSocketPath is where wake requests go: the Hermes adapter the watcher
// wakes (a Unix socket, JSON, one request per line — the house protocol of
// services/gateway).
type config struct {
	ingestSocket string
	wakeSocket   string
	capPerHour   int // spec: six an hour, reminders + security exempt
	diskLowGB    float64
	reminders    []reminder
}

// reminder is a due check in the rules set: the watcher replaces Hermes
// scheduled jobs, so timed work carries the same logging and permissions.
type reminder struct {
	what string
	at   time.Time
}

func parseFlags() config {
	cfg := config{
		capPerHour:   6,
		diskLowGB:    2.0,
		ingestSocket: defaultIngestSocket,
		wakeSocket:   defaultWakeSocket,
	}
	flag.StringVar(&cfg.ingestSocket, "ingest", defaultIngestSocket,
		"Unix socket the twin/system event stream pushes events into")
	flag.StringVar(&cfg.wakeSocket, "wake", defaultWakeSocket,
		"Unix socket of the Hermes adapter to send wake requests to")
	flag.IntVar(&cfg.capPerHour, "cap", 6, "wake-ups allowed per rolling hour (reminders + security events exempt)")
	flag.Float64Var(&cfg.diskLowGB, "disk-low-gb", 2.0, "free space at or below which the low-disk rule fires")
	flag.Parse()
	if dir := filepath.Dir(cfg.ingestSocket); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("watcher: mkdir %s: %v", dir, err)
		}
	}
	return cfg
}

func main() {
	cfg := parseFlags()
	logger := log.New(os.Stderr, "watcher: ", log.LstdFlags)

	w := NewWatcher(cfg)
	done, err := run(cfg, w, logger)
	if err != nil {
		log.Fatalf("watcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go backgroundTicker(ctx, w)
	logger.Printf("watcher up: ingest=%s wake=%s cap=%d/h (reminders+security exempt)",
		cfg.ingestSocket, cfg.wakeSocket, cfg.capPerHour)
	<-done
}
