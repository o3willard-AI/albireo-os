package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"time"
)

// Sockets: the watcher listens for pushed twin/system events on the ingest
// socket and emits wake requests to the Hermes adapter on the wake socket.
// One JSON object per line, exactly like services/gateway.

// run wires the sockets: an ingest listener, and a wake emitter that
// dials the Hermes adapter per wake (a wake is a rare, fully-formed
// packet — a persistent connection would idle for hours).
func run(cfg config, w *Watcher, logger *log.Logger) (<-chan struct{}, error) {
	ingestPath := cfg.ingestSocket
	os.Remove(ingestPath)
	ing, err := net.ListenUnix("unix", &net.UnixAddr{Name: ingestPath, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", ingestPath, err)
	}
	if err := os.Chmod(ingestPath, 0o660); err != nil {
		ing.Close()
		return nil, err
	}

	wakes := make(chan WakeRequest, 16)
	w.SetSink(func(wake WakeRequest) { wakes <- wake })

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ing.AcceptUnix()
			if err != nil {
				return
			}
			go handleIngest(conn, w, logger)
		}
	}()

	go emitWakes(cfg.wakeSocket, wakes, logger)
	return done, nil
}

func handleIngest(conn *net.UnixConn, w *Watcher, logger *log.Logger) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e IngestEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			logger.Printf("ingest: dropping malformed event: %v", err)
			continue
		}
		w.Observe(e)
	}
}

// emitWakes dials the Hermes adapter per wake and writes one JSON line.
// A failed dial logs and drops the wake: the watcher must never block the
// ingest path on the adapter (and a later wake still gets through).
func emitWakes(socketPath string, wakes <-chan WakeRequest, logger *log.Logger) {
	for wake := range wakes {
		raw, err := json.Marshal(wake)
		if err != nil {
			logger.Printf("wake: marshal failed: %v", err)
			continue // never happens for this struct; kept honest
		}
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socketPath, Net: "unix"})
		if err != nil {
			logger.Printf("wake %s dropped: dial %s: %v", wake.EventID, socketPath, err)
			continue
		}
		_, _ = conn.Write(append(raw, '\n'))
		conn.Close()
	}
}

// tickReminders wakes Hermes for every reminder whose due time has
// arrived; the watcher replaces Hermes scheduled jobs, so timed work
// shares the same logging and permissions as everything else.
func tickReminders(w *Watcher, now time.Time) {
	for _, r := range w.cfg.reminders {
		if !r.at.After(now) {
			e := IngestEvent{Type: EventReminderDue, What: r.what}
			w.Observe(e)
		}
	}
}

// backgroundTicker wakes for due reminders on a minute cadence, driven by
// the service clock (tests call tickReminders directly).
func backgroundTicker(ctx context.Context, w *Watcher) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			tickReminders(w, now)
		}
	}
}
