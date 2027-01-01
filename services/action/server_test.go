package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"
)

// The server, judged over a real Unix socket: peer-credential channel
// routing, the request round trip, the permission flow across two
// connections, and the refusal of channel-mismatched messages.

func startServer(t *testing.T, config ServerConfig) (*Server, string, *MemoryLog) {
	t.Helper()
	log := &MemoryLog{}
	service := newTestService()
	service.log = log
	service.askWait = 2 * time.Minute
	server := NewServer(config, service)
	socket := config.SocketPath
	if err := server.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go server.Serve()
	t.Cleanup(server.Close)
	return server, socket, log
}

func dial(t *testing.T, socket string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial %s: %v", socket, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn, bufio.NewReader(conn)
}

func send(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("write deadline: %v", err)
	}
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func receive(t *testing.T, conn net.Conn, reader *bufio.Reader) map[string]any {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("read deadline: %v", err)
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		t.Fatalf("the answer is not JSON: %q", line)
	}
	return message
}

// registerSession wires a live session over the desktop channel.
func registerSession(t *testing.T, conn net.Conn, reader *bufio.Reader) {
	send(t, conn, `{"schema":1,"kind":"session","user":"alex","chats":[{"id":"c-7","scope":"os"},{"id":"c-9","scope":"app:zenity"}]}`)
	receive(t, conn, reader)
	send(t, conn, `{"schema":1,"kind":"app","app":"zenity","app_kind":"local"}`)
	receive(t, conn, reader)
	send(t, conn, `{"schema":1,"kind":"turn","chat":"c-7","turn":"t-1"}`)
	receive(t, conn, reader)
}

func TestServerFreeRequestRoundTrip(t *testing.T) {
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, log := startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid}, DesktopUIDs: []int{uid},
	})

	desktopConn, desktopReader := dial(t, socket)
	registerSession(t, desktopConn, desktopReader)

	requestConn, requestReader := dial(t, socket)
	send(t, requestConn, `{"schema":1,"request":"r-1","chat":"c-7","user":"alex","action":"command.run","args":{"command":"df -h"},"impetus":{"kind":"user","turn":"t-1","why":"User asked for disk usage"}}`)
	result := receive(t, requestConn, requestReader)
	if result["status"] != "done" || result["permission"] != "free" {
		t.Fatalf("round trip: %+v", result)
	}
	if result["log"] == "" {
		t.Error("the result must reference its log entry")
	}
	if entries := log.Entries(); len(entries) != 2 {
		t.Errorf("%d log entries over the wire, want 2", len(entries))
	}
}

func TestServerRejectsUnknownFieldsOverTheWire(t *testing.T) {
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, _ = startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid}, DesktopUIDs: []int{uid},
	})
	desktopConn, desktopReader := dial(t, socket)
	registerSession(t, desktopConn, desktopReader)

	requestConn, requestReader := dial(t, socket)
	send(t, requestConn, `{"schema":1,"request":"r-2","chat":"c-7","user":"alex","action":"command.run","impetus":{"kind":"user","turn":"t-1","why":"why"},"impetus_kind":"forged"}`)
	result := receive(t, requestConn, requestReader)
	if result["status"] != "denied" || result["code"] != CodeBadRequest {
		t.Fatalf("a smuggled field reached the engine: %+v", result)
	}
	// A wrong schema is refused the same way.
	send(t, requestConn, `{"schema":9,"request":"r-3","chat":"c-7","user":"alex","action":"command.run","impetus":{"kind":"user","turn":"t-1","why":"why"}}`)
	result = receive(t, requestConn, requestReader)
	if result["status"] != "denied" || result["code"] != CodeBadRequest {
		t.Fatalf("schema 9 was accepted: %+v", result)
	}
}

func TestServerPermissionFlowAcrossConnections(t *testing.T) {
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, _ = startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid}, DesktopUIDs: []int{uid},
	})
	desktopConn, desktopReader := dial(t, socket)
	registerSession(t, desktopConn, desktopReader)

	requestConn, requestReader := dial(t, socket)
	send(t, requestConn, `{"schema":1,"request":"r-4","chat":"c-7","user":"alex","action":"net.open","args":{"url":"https://example.com"},"impetus":{"kind":"user","turn":"t-1","why":"User asked to open a page"}}`)

	// The desktop receives the permission request, drawn from the action
	// data, and answers with a click.
	shown := receive(t, desktopConn, desktopReader)
	if shown["kind"] != KindWebsite || shown["domain"] != "example.com" {
		t.Fatalf("the desktop was shown %+v", shown)
	}
	if shown["reason"] != "User asked to open a page" || shown["when_it_ends"] != "this session" {
		t.Errorf("the request must state what the spec requires: %+v", shown)
	}
	send(t, desktopConn, `{"schema":1,"request":"r-4","user":"alex","decision":"allow","via":"click"}`)

	result := receive(t, requestConn, requestReader)
	if result["status"] != "done" || result["permission"] != KindWebsite {
		t.Fatalf("approved over the wire: %+v", result)
	}
}

func TestServerRequestChannelCannotInjectDecisionsOrSessions(t *testing.T) {
	// This server treats the test process as a Hermes-only account: the
	// desktop list deliberately contains a different uid. A connection like
	// this must not be able to write session state or decisions.
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, _ = startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid}, DesktopUIDs: []int{uid + 40000},
	})
	requestConn, requestReader := dial(t, socket)

	// A session registration is not an action request.
	send(t, requestConn, `{"schema":1,"kind":"session","user":"alex","chats":[{"id":"c-7","scope":"os"}]}`)
	result := receive(t, requestConn, requestReader)
	if result["status"] != "denied" {
		t.Fatalf("the request channel accepted a session message: %+v", result)
	}

	// A decision is not an action request either.
	send(t, requestConn, `{"schema":1,"request":"r-1","user":"alex","decision":"allow","via":"click"}`)
	result = receive(t, requestConn, requestReader)
	if result["status"] != "denied" {
		t.Fatalf("the request channel accepted a decision: %+v", result)
	}
}

func TestServerDesktopChannelCannotSendActionRequests(t *testing.T) {
	// The mirror: this server treats the process as a desktop-only
	// account. An action request over that channel is refused.
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, _ = startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid + 40000}, DesktopUIDs: []int{uid},
	})
	desktopConn, desktopReader := dial(t, socket)
	send(t, desktopConn, `{"schema":1,"request":"r-1","chat":"c-7","user":"alex","action":"command.run","impetus":{"kind":"user","turn":"t-1","why":"why"}}`)
	result := receive(t, desktopConn, desktopReader)
	if result["status"] != "denied" {
		t.Fatalf("the desktop channel accepted an action request: %+v", result)
	}
}

func TestServerUnknownCallerIsRefused(t *testing.T) {
	uid := os.Getuid()
	socket := t.TempDir() + "/action.sock"
	_, _, _ = startServer(t, ServerConfig{
		SocketPath: socket, HermesUIDs: []int{uid + 40000}, DesktopUIDs: []int{uid + 40001},
	})
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("the unknown caller got no refusal: %v", err)
	}
	var refusal map[string]any
	if err := json.Unmarshal([]byte(line), &refusal); err != nil {
		t.Fatalf("the refusal is not JSON: %q", line)
	}
	if refusal["status"] != "error" {
		t.Errorf("the unknown caller was answered with something else: %q", line)
	}
}
