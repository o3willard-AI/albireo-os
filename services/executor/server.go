package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The Unix-socket server. Only the action service's account may submit —
// verified per connection by the kernel's peer credentials (spec §1: the
// executor "receives an ApprovedAction... with peer-credential checking").
// Nothing else can ask this service to run anything.

// ServerConfig names the socket and the submitting account.
type ServerConfig struct {
	SocketPath string
	ActionUIDs []int
}

// Server is the running socket server.
type Server struct {
	config   ServerConfig
	service  *ExecutorService
	listener *net.UnixListener
	logger   *log.Logger
	mu       sync.Mutex
}

// NewServer wires a server to the executor service.
func NewServer(config ServerConfig, service *ExecutorService) *Server {
	return &Server{config: config, service: service, logger: log.New(os.Stderr, "albireo-executor: ", 0)}
}

// Listen creates the socket, refusing to replace a live one.
func (s *Server) Listen() error {
	path := s.config.SocketPath
	if _, err := os.Lstat(path); err == nil {
		connection, dialErr := net.DialTimeout("unix", path, 500*time.Millisecond)
		if dialErr == nil {
			connection.Close()
			return fmt.Errorf("another executor is already listening on %s", path)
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
	// Root-only socket: the action service's account is the sole caller.
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return fmt.Errorf("cannot set the permissions on %s: %w", path, err)
	}
	s.listener = listener
	s.logger.Printf("listening on %s for accounts %v", path, s.config.ActionUIDs)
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

// handle serves one connection: the peer account must be the action
// service's.
func (s *Server) handle(connection *net.UnixConn) {
	uid, err := peerUID(connection)
	if err != nil {
		s.logger.Printf("no caller identity: %v", err)
		connection.Close()
		return
	}
	if !contains(s.config.ActionUIDs, uid) {
		s.logger.Printf("uid %d cannot submit actions", uid)
		writeLine(connection, []byte(`{"schema":1,"status":"refused","message":"this account cannot submit actions"}`))
		connection.Close()
		return
	}
	defer connection.Close()
	reader := bufio.NewReader(connection)
	for {
		line, err := readLine(reader)
		if err != nil {
			return
		}
		request, decodeErr := decodeExecutorRequest(line)
		if decodeErr != nil {
			if err := writeLine(connection, mustMarshal(ExecutorResult{
				Schema: SchemaVersion, Status: StatusRefused,
				Code: "bad_request", Message: decodeErr.Error(),
			})); err != nil {
				return
			}
			continue
		}
		result := s.service.Execute(request)
		encoded, err := marshalResult(result)
		if err != nil {
			return
		}
		if err := writeLine(connection, encoded); err != nil {
			return
		}
	}
}

func contains(list []int, value int) bool {
	for _, candidate := range list {
		if candidate == value {
			return true
		}
	}
	return false
}

func mustMarshal(value any) []byte {
	line, err := json.Marshal(value)
	if err != nil {
		return []byte(`{"schema":1,"status":"refused","message":"cannot encode"}`)
	}
	return line
}

func writeLine(connection net.Conn, line []byte) error {
	if err := connection.SetWriteDeadline(time.Now().Add(60 * time.Second)); err != nil {
		return err
	}
	_, err := connection.Write(append(line, '\n'))
	return err
}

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
		return nil, err
	}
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

// splitUIDs parses a comma-separated account list.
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
