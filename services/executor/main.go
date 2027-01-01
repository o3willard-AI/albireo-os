package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os/signal"
	"syscall"
)

// The executor service: it receives approved, already-logged actions from
// the action service, runs the process-shaped ones inside a transient
// systemd unit carrying the full confinement set from docs/confinement.md
// §4, and reports what happened. It runs nothing the action service did not
// approve, and it fails closed: no scope, no run.

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	socket := flag.String("socket", "/run/albireo/executor.sock",
		"the Unix socket to serve on")
	actionUIDs := flag.String("action-uids", "",
		"comma-separated accounts allowed to submit actions (the action service)")
	accountUID := flag.Int("account-uid", 900,
		"the dedicated, unprivileged account approved actions run as — never root")
	marksPath := flag.String("marks", "/var/lib/albireo/executor/marked.jsonl",
		"the append-only registry of AI-written programs")
	flag.Parse()

	allowed := splitUIDs(*actionUIDs)
	if len(allowed) == 0 {
		return fmt.Errorf("--action-uids is required: only the action service's account may submit")
	}
	ActionAccountUID = *accountUID

	marks, err := OpenMarkRegistry(*marksPath)
	if err != nil {
		return fmt.Errorf("cannot open the marks registry: %w", err)
	}
	defer marks.sinkClose()

	service := newExecutorService()
	service.marks = marks

	server := NewServer(ServerConfig{SocketPath: *socket, ActionUIDs: allowed}, service)
	if err := server.Listen(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go server.Serve()
	<-ctx.Done()
	server.Close()
	return nil
}
