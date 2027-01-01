package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"
)

// The server, judged over a real Unix socket: the action service's account
// submits, nobody else, and a submitted action flows through the confinement
// seam and back with its result.

func startExecutorServer(t *testing.T, config ServerConfig, launcher Launcher) (*Server, *ExecutorService, string) {
	t.Helper()
	service := newExecutorService()
	service.launcher = launcher
	service.resolver = func(string) []string { return nil }
	server := NewServer(config, service)
	if err := server.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go server.Serve()
	t.Cleanup(server.Close)
	return server, service, config.SocketPath
}

func dialExecutor(t *testing.T, socket string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial %s: %v", socket, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn, bufio.NewReader(conn)
}

func executorRoundTrip(t *testing.T, conn net.Conn, reader *bufio.Reader, line string) map[string]any {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("write deadline: %v", err)
	}
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("read deadline: %v", err)
	}
	received, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(received), &message); err != nil {
		t.Fatalf("the answer is not JSON: %q", received)
	}
	return message
}

func TestServerRoundTripRunsTheApprovedCommand(t *testing.T) {
	socket := t.TempDir() + "/executor.sock"
	_, service, socket := startExecutorServer(t,
		ServerConfig{SocketPath: socket, ActionUIDs: []int{os.Getuid()}},
		recordingLauncher{output: "Filesystem Size\n", exit: 0})

	conn, reader := dialExecutor(t, socket)
	result := executorRoundTrip(t, conn, reader, `{"schema":1,"request":"r-118","chat":"c-7","user":"alex","action":"command.run","args":{"command":"df -h"},"impetus":{"kind":"user","turn":"t-52","why":"User asked for disk usage"},"permission":"free","undo":"u-90"}`)
	if result["status"] != "done" || result["exit"] != float64(0) || result["output"] != "Filesystem Size\n" {
		t.Fatalf("round trip: %+v", result)
	}
	if service.launches != 1 {
		t.Errorf("launched %d times", service.launches)
	}
	if service.lastSpec == nil || !containsString(service.lastSpec.Properties, "ProtectSystem=strict") {
		t.Error("the launched spec lost its confinement")
	}
}

func TestServerFailClosedOverTheWire(t *testing.T) {
	socket := t.TempDir() + "/executor.sock"
	_, service, socket := startExecutorServer(t,
		ServerConfig{SocketPath: socket, ActionUIDs: []int{os.Getuid()}},
		failingLauncher{})

	conn, reader := dialExecutor(t, socket)
	result := executorRoundTrip(t, conn, reader, `{"schema":1,"request":"r-1","chat":"c-7","user":"alex","action":"command.run","args":{"command":"x"},"impetus":{"kind":"user","turn":"t-1","why":"why"},"permission":"free"}`)
	if result["status"] != "failed" || result["code"] != "scope_unavailable" {
		t.Fatalf("fail-closed over the wire: %+v", result)
	}
	if service.launches != 1 {
		t.Errorf("the launcher ran %d times", service.launches)
	}
}

func TestServerRefusesBadMessagesAndUnknownCallers(t *testing.T) {
	socket := t.TempDir() + "/executor.sock"
	_, _, socket = startExecutorServer(t,
		ServerConfig{SocketPath: socket, ActionUIDs: []int{os.Getuid()}},
		recordingLauncher{})

	conn, reader := dialExecutor(t, socket)
	// A smuggled field is refused.
	result := executorRoundTrip(t, conn, reader, `{"schema":1,"request":"r-1","chat":"c-7","user":"alex","action":"command.run","args":{"command":"x"},"impetus":{"kind":"user","turn":"t-1","why":"why"},"permission":"free","paths":["/etc"]}`)
	if result["status"] != "refused" || result["code"] != "bad_request" {
		t.Fatalf("a smuggled grant passed: %+v", result)
	}
	// A desktop-shaped action is recorded, not run.
	result = executorRoundTrip(t, conn, reader, `{"schema":1,"request":"r-2","chat":"c-7","user":"alex","action":"ui.click","impetus":{"kind":"user","turn":"t-1","why":"why"},"permission":"free"}`)
	if result["status"] != "recorded" {
		t.Fatalf("a desktop action: %+v", result)
	}

	// An account that is not the action service cannot submit at all.
	otherSocket := t.TempDir() + "/executor2.sock"
	_, _, _ = startExecutorServer(t,
		ServerConfig{SocketPath: otherSocket, ActionUIDs: []int{os.Getuid() + 40000}},
		recordingLauncher{})
	conn2, reader2 := dialExecutor(t, otherSocket)
	result = executorRoundTrip(t, conn2, reader2, `{"schema":1,"request":"r-3","chat":"c-7","user":"alex","action":"command.run","args":{"command":"x"},"impetus":{"kind":"user","turn":"t-1","why":"why"},"permission":"free"}`)
	if result["status"] != "refused" {
		t.Fatalf("an unknown account submitted: %+v", result)
	}
}
