package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os/signal"
	"syscall"
)

// The action service: it checks permission for every action the AI asks
// for, logs the reason before the action runs, and records what the
// executor (T6) will run confined. It holds no LLM key and has no path to
// the internet — it decides and logs, nothing else.

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	socket := flag.String("socket", "/run/albireo/action.sock",
		"the Unix socket to serve on")
	logPath := flag.String("log", "/var/lib/albireo/action-log.jsonl",
		"the append-only action log — protected core")
	twinStream := flag.String("twin-stream", "",
		"the twin service's stream socket, to track the live screen (empty disables screen tracking)")
	executorSocket := flag.String("executor-socket", "",
		"the executor's socket: approved actions are forwarded and run confined (empty keeps the stub record)")
	hermesUIDs := flag.String("hermes-uids", "",
		"comma-separated accounts allowed to send action requests (Hermes)")
	desktopUIDs := flag.String("desktop-uids", "",
		"comma-separated accounts allowed to send session state, decisions and withdrawals (the desktop)")
	flag.Parse()

	hermes := splitUIDs(*hermesUIDs)
	desktop := splitUIDs(*desktopUIDs)
	if len(hermes) == 0 {
		return fmt.Errorf("--hermes-uids is required: action requests are accepted only from named accounts")
	}
	if len(desktop) == 0 {
		return fmt.Errorf("--desktop-uids is required: approvals are accepted only from named accounts")
	}

	fileLog, err := OpenFileLog(*logPath)
	if err != nil {
		return err
	}
	defer fileLog.Close()

	service := newService(fileLog)
	if *executorSocket != "" {
		service.executor = NewSocketExecutorClient(*executorSocket)
	}
	if *twinStream != "" {
		screen, err := StartTwinScreen(*twinStream)
		if err != nil {
			return fmt.Errorf("cannot subscribe to the twin stream: %w", err)
		}
		defer screen.Close()
		service.screen = screen
	} else {
		log.Print("warning: no --twin-stream; screen staleness and app scoping are inactive until the twin is wired")
	}

	server := NewServer(ServerConfig{
		SocketPath:  *socket,
		HermesUIDs:  hermes,
		DesktopUIDs: desktop,
	}, service)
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
