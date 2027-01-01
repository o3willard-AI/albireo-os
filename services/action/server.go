package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The Unix-socket server. Who may call is decided per connection by
// account, from the kernel's peer credentials (spec §3: "The receiver
// checks which account is calling"): Hermes connections carry action
// requests, desktop connections carry the session and the decisions.
// Speech, chat text and web pages never arrive on this socket, and a
// connection cannot speak the other channel's messages.

// ServerConfig names the socket and the accounts each channel accepts.
type ServerConfig struct {
	SocketPath  string
	HermesUIDs  []int
	DesktopUIDs []int
}

// Server is the running socket server.
type Server struct {
	config   ServerConfig
	service  *Service
	listener *net.UnixListener
	logger   *log.Logger

	desktopMu sync.Mutex
	desktop   DesktopWriter
}

// NewServer wires a server to a service.
func NewServer(config ServerConfig, service *Service) *Server {
	return &Server{config: config, service: service, logger: log.New(os.Stderr, "action-service: ", 0)}
}

// Listen creates the socket, refusing to replace a live one.
func (s *Server) Listen() error {
	path := s.config.SocketPath
	if _, err := os.Lstat(path); err == nil {
		connection, dialErr := net.DialTimeout("unix", path, 500*time.Millisecond)
		if dialErr == nil {
			connection.Close()
			return fmt.Errorf("another action service is already listening on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("cannot replace the stale socket %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot inspect %s: %w", path, err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", path, err)
	}
	listener.SetUnlinkOnClose(true)
	// The socket is group-usable so the desktop can reach it; who may
	// actually call is decided per connection by account.
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return fmt.Errorf("cannot set the permissions on %s: %w", path, err)
	}
	s.listener = listener
	s.logger.Printf("listening on %s (hermes %v, desktop %v)", path, s.config.HermesUIDs, s.config.DesktopUIDs)
	return nil
}

// Serve accepts connections until the listener closes.
func (s *Server) Serve() {
	for {
		connection, err := s.listener.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.logger.Printf("accept failed: %v", err)
			continue
		}
		go s.handle(connection)
	}
}

// Close stops the server.
func (s *Server) Close() {
	if s.listener != nil {
		s.listener.Close()
	}
}

// handle routes one connection to its channel by the calling account.
func (s *Server) handle(connection *net.UnixConn) {
	uid, err := peerUID(connection)
	if err != nil {
		s.logger.Printf("no caller identity: %v", err)
		connection.Close()
		return
	}
	switch {
	case contains(s.config.DesktopUIDs, uid) && contains(s.config.HermesUIDs, uid):
		s.serveDual(connection)
	case contains(s.config.DesktopUIDs, uid):
		s.serveDesktop(connection)
	case contains(s.config.HermesUIDs, uid):
		s.serveRequests(connection)
	default:
		s.logger.Printf("uid %d is not a caller of this service", uid)
		writeLine(connection, []byte(`{"schema":1,"status":"error","message":"this account cannot call the action service"}`))
		connection.Close()
	}
}

// serveRequests is the Hermes channel: one action request per line, one
// result per line. A blocked permission flow holds only this connection.
func (s *Server) serveRequests(connection *net.UnixConn) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	for {
		line, err := readLine(reader)
		if err != nil {
			return
		}
		request, decodeErr := decodeActionRequest(line)
		if decodeErr != nil {
			writeLine(connection, mustMarshal(ActionResult{
				Schema: SchemaVersion, Status: StatusDenied,
				Code: CodeBadRequest, Message: decodeErr.Error(),
			}))
			continue
		}
		result := s.service.Handle(request)
		line, err = marshalResult(result)
		if err != nil {
			return
		}
		if err := writeLine(connection, line); err != nil {
			return
		}
	}
}

// serveDual handles an account trusted on both channels (the development
// and test setup, where one account runs everything): each line is routed
// by its shape — an action request is never treated as a session message
// and a session message is never treated as a request — with the same
// strict decoding per shape either way.
func (s *Server) serveDual(connection *net.UnixConn) {
	defer connection.Close()
	// The desktop destination is armed only when this connection actually
	// speaks a desktop message — a connection that only sends requests
	// never becomes the destination, so two dual-role connections do not
	// steal the desktop role from each other.
	var writer *desktopWriter
	defer func() {
		if writer != nil {
			s.service.ClearDesktop(writer)
		}
	}()

	reader := bufio.NewReader(connection)
	for {
		line, err := readLine(reader)
		if err != nil {
			return
		}
		var shape struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(line, &shape)
		if shape.Action != "" {
			request, decodeErr := decodeActionRequest(line)
			if decodeErr != nil {
				if err := writeLine(connection, mustMarshal(ActionResult{
					Schema: SchemaVersion, Status: StatusDenied,
					Code: CodeBadRequest, Message: decodeErr.Error(),
				})); err != nil {
					return
				}
				continue
			}
			result := s.service.Handle(request)
			encoded, err := marshalResult(result)
			if err != nil {
				return
			}
			if err := writeLine(connection, encoded); err != nil {
				return
			}
			continue
		}
		if writer == nil {
			writer = &desktopWriter{conn: connection}
			s.service.SetDesktop(writer)
		}
		ack, err := s.applyDesktopLine(line)
		if err != nil {
			ack = mustMarshal(errorAck(err))
		}
		if err := writeLine(connection, ack); err != nil {
			return
		}
	}
}

// serveDesktop is the desktop channel: session state, decisions and
// cancellations. The connection also becomes the destination for
// permission requests until it closes.
func (s *Server) serveDesktop(connection *net.UnixConn) {
	defer connection.Close()
	writer := &desktopWriter{conn: connection}
	s.service.SetDesktop(writer)
	defer s.service.ClearDesktop(writer)

	reader := bufio.NewReader(connection)
	for {
		line, err := readLine(reader)
		if err != nil {
			return
		}
		ack, err := s.applyDesktopLine(line)
		if err != nil {
			ack = mustMarshal(errorAck(err))
		}
		if err := writeLine(connection, ack); err != nil {
			return
		}
	}
}

// applyDesktopLine decodes one desktop-channel message and applies it.
func (s *Server) applyDesktopLine(line []byte) ([]byte, error) {
	var shape struct {
		Kind     string `json:"kind"`
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(line, &shape); err != nil {
		return nil, fmt.Errorf("the message is not JSON")
	}
	switch {
	case shape.Decision != "":
		decision, err := decodeDecision(line)
		if err != nil {
			return nil, err
		}
		s.service.Decide(decision)
		return mustMarshal(okAck()), nil
	case shape.Kind == "cancel":
		var cancel Cancel
		if err := strictDecode(line, &cancel); err != nil {
			return nil, err
		}
		if cancel.Schema != SchemaVersion {
			return nil, fmt.Errorf("schema %d is not %d", cancel.Schema, SchemaVersion)
		}
		s.service.CancelPending(cancel.Request)
		return mustMarshal(okAck()), nil
	case shape.Kind != "":
		message, err := decodeSessionMessage(line)
		if err != nil {
			return nil, err
		}
		if err := s.service.ApplySessionMessage(message); err != nil {
			return nil, err
		}
		return mustMarshal(okAck()), nil
	}
	return nil, fmt.Errorf("the message is neither a decision, a cancel nor a session message")
}

// ApplySessionMessage routes one desktop session message to the state it
// changes. Every branch is reachable only from the desktop channel.
func (s *Service) ApplySessionMessage(message SessionMessage) error {
	switch message.Kind {
	case KindSession:
		if message.User == "" {
			return fmt.Errorf("a session names its user")
		}
		s.RegisterSession(message)
	case KindEnd:
		s.EndSession()
	case KindTurn:
		if message.Chat == "" || message.Turn == "" {
			return fmt.Errorf("a turn names its chat and its id")
		}
		s.NoteTurn(message.Chat, message.Turn)
	case KindEvent:
		if message.Event == "" {
			return fmt.Errorf("an event names its id")
		}
		s.NoteEvent(message.Event)
	case KindYolo:
		if message.User == "" {
			return fmt.Errorf("YOLO mode names the user who authorized it")
		}
		s.SetYolo(message.User, message.On)
	case KindWithdraw:
		s.Withdraw(message)
	case KindApp:
		if message.App == "" {
			return fmt.Errorf("an app registration names the app")
		}
		if message.AppKind != AppLocal && message.AppKind != AppWebsite {
			return fmt.Errorf("an app is registered as local or website")
		}
		s.RegisterApp(message.App, message.AppKind, message.Domain)
	default:
		return fmt.Errorf("unknown session message kind %q", message.Kind)
	}
	return nil
}

// SetDesktop registers the destination for permission requests.
func (s *Service) SetDesktop(writer DesktopWriter) {
	s.desktopMu.Lock()
	defer s.desktopMu.Unlock()
	s.desktop = writer
}

// ClearDesktop drops the desktop destination if it is still this writer.
// Both sides are pointers, so the interface comparison is safe.
func (s *Service) ClearDesktop(writer DesktopWriter) {
	s.desktopMu.Lock()
	defer s.desktopMu.Unlock()
	if s.desktop == writer {
		s.desktop = nil
	}
}

// CurrentDesktop returns the destination for permission requests, if any.
func (s *Service) CurrentDesktop() DesktopWriter {
	s.desktopMu.Lock()
	defer s.desktopMu.Unlock()
	return s.desktop
}

// desktopWriter writes permission requests to the desktop connection.
type desktopWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *desktopWriter) WritePermissionRequest(request PermissionRequest) error {
	line, err := marshalPermissionRequest(request)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, err = w.conn.Write(append(line, '\n'))
	return err
}

// ack is the desktop channel's reply to a session, decision or cancel
// message.
type ack struct {
	Schema  int    `json:"schema"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func okAck() ack { return ack{Schema: SchemaVersion, Status: "ok"} }
func errorAck(err error) ack {
	return ack{Schema: SchemaVersion, Status: StatusDenied, Message: err.Error()}
}

func mustMarshal(value any) []byte {
	line, err := json.Marshal(value)
	if err != nil {
		return []byte(`{"schema":1,"status":"error","message":"cannot encode"}`)
	}
	return line
}

func writeLine(connection net.Conn, line []byte) error {
	if err := connection.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, err := connection.Write(append(line, '\n'))
	return err
}

// readLine reads one message, refusing one longer than a megabyte.
func readLine(reader *bufio.Reader) ([]byte, error) {
	var buffer bytes.Buffer
	for {
		chunk, err := reader.ReadSlice('\n')
		buffer.Write(chunk)
		if buffer.Len() > 1024*1024 {
			return nil, fmt.Errorf("the message is too long")
		}
		if err == nil {
			return bytes.TrimSpace(buffer.Bytes()), nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF && buffer.Len() > 0 {
			return bytes.TrimSpace(buffer.Bytes()), nil
		}
		return nil, err
	}
}

// strictDecode decodes with unknown fields refused.
func strictDecode(line []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func contains(list []int, value int) bool {
	for _, candidate := range list {
		if candidate == value {
			return true
		}
	}
	return false
}

func splitUIDs(raw string) []int {
	uids := []int{}
	for _, field := range strings.Split(raw, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		var uid int
		if _, err := fmt.Sscanf(field, "%d", &uid); err == nil {
			uids = append(uids, uid)
		}
	}
	return uids
}

// peerUID reads the calling account from the kernel.
func peerUID(connection *net.UnixConn) (int, error) {
	raw, err := connection.SyscallConn()
	if err != nil {
		return -1, err
	}
	var uid int = -1
	var credentialError error
	if err := raw.Control(func(fd uintptr) {
		credential, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if err != nil {
			credentialError = err
			return
		}
		uid = int(credential.Uid)
	}); err != nil {
		return -1, err
	}
	if credentialError != nil {
		return -1, credentialError
	}
	if uid < 0 {
		return -1, fmt.Errorf("the kernel did not report a caller identity")
	}
	return uid, nil
}
