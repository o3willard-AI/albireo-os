package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

// The socket the rest of the system talks to (technical specification section 3:
// services speak JSON over local Unix sockets). One JSON request per line, one
// JSON answer per line, on a connection the caller may keep open.
//
// The gateway checks who is calling, because the socket hands out the privacy
// route and spends the user's token limit. Only the accounts named in
// ALBIREO_GATEWAY_ALLOWED_UIDS may use it; by default that is the account the
// gateway itself runs as.

const (
	maxRequestBytes = 4 << 20
	requestDeadline = 5 * time.Minute

	// refusalDrainWait bounds how long a refused caller may take to finish
	// writing the request it already started before the refusal is sent.
	refusalDrainWait = 500 * time.Millisecond
)

// CodePeerRefused is the answer a caller gets when it may not use this socket.
const CodePeerRefused = "peer_refused"

type Server struct {
	gateway  *Gateway
	config   Config
	logger   *log.Logger
	listener *net.UnixListener
	wg       sync.WaitGroup
}

func NewServer(config Config, gateway *Gateway, logger *log.Logger) *Server {
	return &Server{gateway: gateway, config: config, logger: logger}
}

// Listen creates the socket. A stale socket file is replaced, but a live gateway
// is not: a second gateway on the same path would mean two token counters.
func (s *Server) Listen() error {
	path := s.config.SocketPath
	if _, err := os.Lstat(path); err == nil {
		connection, dialErr := net.DialTimeout("unix", path, 500*time.Millisecond)
		if dialErr == nil {
			connection.Close()
			return fmt.Errorf("another gateway is already listening on %s", path)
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
	// The socket is group-usable so the desktop can reach it; who may actually
	// call is still decided per connection by account.
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return fmt.Errorf("cannot set the permissions on %s: %w", path, err)
	}
	s.listener = listener
	s.logger.Printf("listening on %s for accounts %v", path, s.config.AllowedUIDs)
	return nil
}

// Serve accepts connections until the context is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	if s.listener == nil {
		return fmt.Errorf("the socket has not been created")
	}
	go func() {
		<-ctx.Done()
		s.listener.Close()
	}()
	for {
		connection, err := s.listener.AcceptUnix()
		if err != nil {
			select {
			case <-ctx.Done():
				s.wg.Wait()
				return nil
			default:
			}
			var netError net.Error
			if errors.As(err, &netError) && netError.Timeout() {
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConnection(ctx, connection)
		}()
	}
}

func (s *Server) handleConnection(ctx context.Context, connection *net.UnixConn) {
	defer connection.Close()

	uid, err := peerUID(connection)
	if err != nil {
		s.logger.Printf("could not identify a caller: %v", err)
		return
	}
	if !s.allows(uid) {
		s.logger.Printf("refused a caller running as user %d", uid)
		// Refused callers usually write their request before reading the
		// answer — the write-then-read discipline of the act MCP adapter.
		// Read that line first (bounded), so closing the socket can never
		// race the caller's write into an EPIPE that hides the denial;
		// then half-close the write side so the caller always drains the
		// refusal it was sent (wi-desktop-14).
		s.readPendingRequestLine(connection)
		if err := s.write(connection, LLMResponse{
			Schema:   SchemaVersion,
			Status:   "denied",
			Code:     CodePeerRefused,
			Message:  fmt.Sprintf("this socket may only be used by accounts %v, not by user %d", s.config.AllowedUIDs, uid),
			Counters: s.gateway.counters.Snapshot(),
		}); err != nil {
			s.logger.Printf("a refusal could not be delivered: %v", err)
		}
		if err := connection.CloseWrite(); err != nil {
			// A peer that already went away; the refusal was sent.
			s.logger.Printf("the refused caller's side could not be half-closed: %v", err)
		}
		return
	}

	reader := bufio.NewReaderSize(connection, 64<<10)
	for {
		line, err := readLine(reader, maxRequestBytes)
		if err != nil {
			if !errors.Is(err, os.ErrClosed) && err != io.EOF {
				s.logger.Printf("a caller's request could not be read: %v", err)
			}
			return
		}
		if len(line) == 0 {
			continue
		}

		var request LLMRequest
		decoder := json.NewDecoder(bytes.NewReader(line))
		// Unknown fields are refused: the caller must not be able to reach the
		// provider settings, and a typo must not quietly become a default.
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			s.write(connection, LLMResponse{
				Schema:   SchemaVersion,
				Status:   "denied",
				Code:     CodeBadRequest,
				Message:  "the request is not readable: " + err.Error(),
				Counters: s.gateway.counters.Snapshot(),
			})
			continue
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			s.write(connection, LLMResponse{
				Schema:   SchemaVersion,
				Request:  request.Request,
				Status:   "denied",
				Code:     CodeBadRequest,
				Message:  "the request must be a single JSON object",
				Counters: s.gateway.counters.Snapshot(),
			})
			continue
		}

		requestCtx, cancel := context.WithTimeout(ctx, requestDeadline)
		response := s.gateway.Handle(requestCtx, request)
		cancel()
		if err := s.write(connection, response); err != nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func (s *Server) allows(uid int) bool {
	for _, allowed := range s.config.AllowedUIDs {
		if allowed == uid {
			return true
		}
	}
	return false
}

func (s *Server) write(connection *net.UnixConn, response LLMResponse) error {
	raw, err := json.Marshal(response)
	if err != nil {
		s.logger.Printf("a response could not be encoded: %v", err)
		return err
	}
	raw = append(raw, '\n')
	if _, err := connection.Write(raw); err != nil {
		s.logger.Printf("a response could not be delivered: %v", err)
		return err
	}
	return nil
}

// peerUID reads the caller's account from the connection itself, so a caller
// cannot claim an identity it does not have.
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

// readLine reads one request, refusing one that is longer than the gateway is
// willing to buffer rather than growing without limit.
// readPendingRequestLine reads and discards one request line from a
// refused caller, bounded by the refusal drain deadline, so the caller's
// in-flight write cannot meet a closed socket. A caller that says nothing
// costs the deadline; a caller that already wrote (the common case) is
// drained immediately.
func (s *Server) readPendingRequestLine(connection *net.UnixConn) {
	if err := connection.SetReadDeadline(time.Now().Add(refusalDrainWait)); err != nil {
		return
	}
	defer func() { _ = connection.SetReadDeadline(time.Time{}) }()
	reader := bufio.NewReaderSize(connection, 64<<10)
	_, _ = readLine(reader, maxRequestBytes)
}

func readLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var buffer []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		buffer = append(buffer, chunk...)
		if len(buffer) > limit {
			return nil, fmt.Errorf("a request longer than %d bytes was refused", limit)
		}
		if err == nil {
			return trimNewline(buffer), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buffer) > 0 {
			return trimNewline(buffer), nil
		}
		return nil, err
	}
}

func trimNewline(line []byte) []byte {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line
}
