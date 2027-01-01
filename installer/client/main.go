// Command albireo-installer-client is Albireo OS's install and first-boot
// configurator: a localhost web client that drives subiquity (the disk install)
// and provd (the first boot) over their own APIs, replacing Flutter as the
// frontend without forking either backend.
//
// Usage:
//
//	albireo-installer-client [-listen 127.0.0.1:8077] [-subiquity-socket PATH]
//	                         [-provd-socket PATH] [-check]
//
// It is meant to run inside the live installer (where subiquity owns
// /run/subiquity/socket) and again on the installed system's first boot (where
// provd owns its socket and subiquity is gone). Both stages are in the same
// binary and the same page; whichever backend is present decides which steps are
// live.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	defaultListen          = "127.0.0.1:8077"
	defaultSubiquitySocket = "/run/subiquity/socket"
	// provd/internal/consts: DefaultSocketPath.
	defaultProvdSocket   = "/run/gdm3/home/gnome-initial-setup/desktop-provision/init.socket"
	defaultGatewaySocket = "/run/albireo/gateway.sock"
	shutdownGrace        = 5 * time.Second
)

func main() {
	listen := flag.String("listen", defaultListen, "address to serve the configurator on (loopback only)")
	subiquitySocket := flag.String("subiquity-socket", defaultSubiquitySocket, "subiquity's Unix socket")
	provdSocket := flag.String("provd-socket", defaultProvdSocket, "provd's Unix socket")
	gatewaySocket := flag.String("gateway-socket", defaultGatewaySocket, "the LLM gateway's Unix socket (the verification gate talks to models only through it)")
	check := flag.Bool("check", false, "verify the configuration and the backends, then exit")
	verifyAlias := flag.String("verify-alias", "", "run the 5-check verification gate against this registry alias and print the report, then exit")
	flag.Parse()

	// The gate runner (wi-desktop-12): the honest operator surface for
	// "run the 5-check gate against a candidate" — the same VerifyLLM the
	// first-boot verify step runs, printable without subiquity.
	if *verifyAlias != "" {
		gw := newGateway(*gatewaySocket)
		report := VerifyLLM(context.Background(), gw, *verifyAlias)
		encoded, err := json.Marshal(report)
		if err != nil {
			fmt.Fprintf(os.Stderr, "albireo-installer-client: cannot encode the report: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(encoded))
		if !report.Passed {
			fmt.Fprintln(os.Stderr, "albireo-installer-client: the gate FAILED this candidate — recorded truthfully, verified stays false")
		}
		return
	}

	if err := run(*listen, *subiquitySocket, *provdSocket, *gatewaySocket, *check); err != nil {
		fmt.Fprintf(os.Stderr, "albireo-installer-client: %v\n", err)
		os.Exit(1)
	}
}

func run(listen, subiquitySocket, provdSocket, gatewaySocket string, check bool) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	events := NewEventLog(500)
	subiquity := NewSubiquity(subiquitySocket)
	provd := NewProvd(provdSocket)
	defer provd.Close()

	// The gateway socket is optional at startup (first-boot also runs
	// on machines where the model is chosen later), but the llm and
	// verify steps stay unavailable until it exists.
	var gateway *Gateway
	if info, err := os.Stat(gatewaySocket); err == nil && info.Mode()&os.ModeSocket != 0 {
		gateway = newGateway(gatewaySocket)
	}

	if check {
		return checkOnce(subiquity, provd, listen, events)
	}

	server := NewServer(listen, token, subiquity, provd, gateway, events)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	events.Add("client.start", fmt.Sprintf("listen=%s subiquity=%s provd=%s gateway=%s", listen, subiquitySocket, provdSocket, gatewaySocket))
	return server.Serve(ctx)
}

// checkOnce is the -check path: report the backends' state and fail when the
// listen address is not loopback (the client erases disks; it must not be
// reachable off the machine).
func checkOnce(subiquity *Subiquity, provd *Provd, listen string, events *EventLog) error {
	if err := loopbackOnly(listen); err != nil {
		return err
	}
	fmt.Printf("listen: %s (loopback)\n", listen)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := subiquity.Reachable(ctx); err != nil {
		fmt.Printf("subiquity: not reachable - %v\n", err)
	} else {
		status, err := subiquity.Status(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("subiquity: reachable, installer state %s\n", status.State)
	}
	if err := provd.Reachable(ctx); err != nil {
		fmt.Printf("provd: not reachable - %v\n", err)
	} else {
		locale, _ := provd.Locale(ctx)
		timezone, _ := provd.Timezone(ctx)
		fmt.Printf("provd: reachable, locale %q timezone %q\n", locale, timezone)
	}
	events.Add("client.check", "configuration checked")
	return nil
}

func randomToken() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}
