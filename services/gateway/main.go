package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// The LLM gateway. It runs as its own account on the machine, holds the only
// copy of the LLM key, and is the one place a request can become a network call.
// Everything else in Albireo OS asks it for a model.

func main() {
	socketPath := flag.String("socket", "", "where to create the socket (default "+EnvSocketPath+", or /run/albireo/gateway.sock)")
	statePath := flag.String("state", "", "where the token countdown is kept (default "+EnvStatePath+", or /var/lib/albireo/gateway-state.json)")
	check := flag.Bool("check", false, "check the configuration and exit without listening")
	flag.Parse()

	logger := log.New(os.Stderr, "gateway: ", log.LstdFlags|log.LUTC)

	config, err := ConfigFromEnv(os.Getenv)
	if err != nil {
		logger.Fatalf("%v", err)
	}
	if *socketPath != "" {
		config.SocketPath = *socketPath
	}
	if *statePath != "" {
		config.StatePath = *statePath
	}
	if err := config.PrepareDirectories(); err != nil {
		logger.Fatalf("%v", err)
	}

	gateway, err := NewGateway(config, logger)
	if err != nil {
		logger.Fatalf("%v", err)
	}
	counters := gateway.counters.Snapshot()
	switch {
	case counters.LimitSet:
		logger.Printf("token countdown: %d of %d left for cloud work, %d used", counters.TokensLeft, counters.Limit, counters.CloudUsed)
	default:
		logger.Printf("token countdown: no limit configured")
	}
	if *check {
		fmt.Println("configuration is valid")
		return
	}

	server := NewServer(config, gateway, logger)
	if err := server.Listen(); err != nil {
		logger.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()

	select {
	case err := <-done:
		if err != nil {
			logger.Fatalf("the gateway stopped: %v", err)
		}
	case <-ctx.Done():
		logger.Printf("shutting down; waiting for requests in flight")
		select {
		case err := <-done:
			if err != nil {
				logger.Printf("the gateway stopped: %v", err)
			}
		case <-time.After(10 * time.Second):
			logger.Printf("requests were still running after 10 seconds; stopping anyway")
		}
	}
}
