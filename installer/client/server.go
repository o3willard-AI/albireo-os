package main

// The client's own HTTP surface: a localhost server that serves one page and a
// small JSON API behind it. The browser never talks to subiquity or provd - it
// talks to this process, which is the point of a thin client: the installer
// socket stays in the installer's own privilege domain, and the page cannot ask
// for anything the client does not offer.
//
// Three guards, because this page can erase a disk:
//
//   - it binds 127.0.0.1 only (flag -listen defaults to that), so it is not on
//     any network;
//   - it checks the Host header, so a DNS name that resolves to 127.0.0.1
//     (DNS-rebinding) cannot reach it;
//   - every /api call must carry the per-run token that only the served page
//     knows, so another page in the same browser cannot drive it (CSRF).
//
// All state-changing calls are POST with a JSON body; GETs only read.

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
)

//go:embed web
var webAssets embed.FS

type Server struct {
	installer *Installer
	firstBoot *FirstBoot
	subiquity *Subiquity
	provd     *Provd
	log       *EventLog
	token     string
	listen    string
}

func NewServer(listen string, token string, sub *Subiquity, provd *Provd, gw *Gateway, log *EventLog) *Server {
	return &Server{
		installer: NewInstaller(sub, log),
		firstBoot: NewFirstBoot(provd, gw, log),
		subiquity: sub,
		provd:     provd,
		log:       log,
		token:     token,
		listen:    listen,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handlePage)
	mux.HandleFunc("/app.js", s.handleAsset("web/app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("/style.css", s.handleAsset("web/style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("/api/health", s.guard(s.handleHealth))
	mux.HandleFunc("/api/state", s.guard(s.handleState))
	mux.HandleFunc("/api/log", s.guard(s.handleLog))
	mux.HandleFunc("/api/install/", s.guard(s.handleInstallStep))
	mux.HandleFunc("/api/firstboot/", s.guard(s.handleFirstBootStep))
	return mux
}

// hostAllowed rejects a request whose Host is not the loopback name this server
// was started with.
func (s *Server) hostAllowed(request *http.Request) bool {
	host, _, err := net.SplitHostPort(request.Host)
	if err != nil {
		host = request.Host
	}
	switch host {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	}
	return false
}

func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if !s.hostAllowed(request) {
			writeError(writer, http.StatusForbidden, "this client answers to localhost only")
			return
		}
		if request.Header.Get("X-Albireo-Client") != s.token {
			writeError(writer, http.StatusForbidden, "missing or stale client token (reload the page)")
			return
		}
		next(writer, request)
	}
}

func (s *Server) handlePage(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path != "/" && request.URL.Path != "/index.html" {
		http.NotFound(writer, request)
		return
	}
	if !s.hostAllowed(request) {
		writeError(writer, http.StatusForbidden, "this client answers to localhost only")
		return
	}
	page, err := webAssets.ReadFile("web/index.html")
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	body := strings.ReplaceAll(string(page), "__ALBIREO_TOKEN__", s.token)
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(writer, body)
}

func (s *Server) handleAsset(path, contentType string) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		body, err := webAssets.ReadFile(path)
		if err != nil {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", contentType)
		writer.Header().Set("Cache-Control", "no-store")
		_, _ = writer.Write(body)
	}
}

func (s *Server) handleHealth(writer http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	health := map[string]any{
		"subiquity": map[string]any{"socket": s.subiquity.Socket()},
		"provd":     map[string]any{"socket": s.provd.Socket()},
	}
	if err := s.subiquity.Reachable(ctx); err != nil {
		health["subiquity"].(map[string]any)["reachable"] = false
		health["subiquity"].(map[string]any)["error"] = err.Error()
	} else {
		health["subiquity"].(map[string]any)["reachable"] = true
	}
	if err := s.provd.Reachable(ctx); err != nil {
		health["provd"].(map[string]any)["reachable"] = false
		health["provd"].(map[string]any)["error"] = err.Error()
	} else {
		health["provd"].(map[string]any)["reachable"] = true
	}
	writeJSON(writer, http.StatusOK, health)
}

func (s *Server) handleState(writer http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	state := map[string]any{"install": []any{}, "firstboot": []any{}}
	if steps, err := s.installer.View(ctx); err != nil {
		state["install_error"] = err.Error()
	} else {
		state["install"] = steps
	}
	firstBootSteps, reachable := s.firstBoot.View(ctx)
	state["firstboot"] = firstBootSteps
	state["firstboot_reachable"] = reachable
	if status, err := s.subiquity.Status(ctx); err == nil {
		state["installer_state"] = status.State
	}
	writeJSON(writer, http.StatusOK, state)
}

func (s *Server) handleLog(writer http.ResponseWriter, request *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]any{"entries": s.log.Entries()})
}

func (s *Server) handleInstallStep(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writeError(writer, http.StatusMethodNotAllowed, "POST only")
		return
	}
	step := strings.TrimPrefix(request.URL.Path, "/api/install/")
	fields, err := decodeFields(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.installer.Apply(request.Context(), step, fields); err != nil {
		status := http.StatusConflict
		var apiErr *APIError
		var transport *TransportError
		if asAPIError(err, &apiErr) || asTransportError(err, &transport) {
			status = http.StatusBadGateway
		}
		writeError(writer, status, err.Error())
		return
	}
	s.respondWithState(writer, request, "install."+step)
}

func (s *Server) handleFirstBootStep(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writeError(writer, http.StatusMethodNotAllowed, "POST only")
		return
	}
	step := strings.TrimPrefix(request.URL.Path, "/api/firstboot/")
	fields, err := decodeFields(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.firstBoot.ApplyFirstBoot(request.Context(), step, fields); err != nil {
		writeError(writer, http.StatusConflict, err.Error())
		return
	}
	s.respondWithState(writer, request, "firstboot."+step)
}

func (s *Server) respondWithState(writer http.ResponseWriter, request *http.Request, action string) {
	state := map[string]any{"ok": true, "action": action}
	if steps, err := s.installer.View(request.Context()); err == nil {
		state["install"] = steps
	}
	firstBootSteps, reachable := s.firstBoot.View(request.Context())
	state["firstboot"] = firstBootSteps
	state["firstboot_reachable"] = reachable
	if status, err := s.subiquity.Status(request.Context()); err == nil {
		state["installer_state"] = status.State
	}
	writeJSON(writer, http.StatusOK, state)
}

func decodeFields(request *http.Request) (map[string]any, error) {
	if contentType := request.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		return nil, fmt.Errorf("expected a JSON body, got %q", contentType)
	}
	fields := map[string]any{}
	body, err := io.ReadAll(io.LimitReader(request.Body, 1<<16))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return fields, nil
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("bad JSON body: %w", err)
	}
	return fields, nil
}

func writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func writeError(writer http.ResponseWriter, status int, message string) {
	writeJSON(writer, status, map[string]any{"error": message})
}

// asAPIError / asTransportError are errors.As without the import noise at every
// call site.
func asAPIError(err error, target **APIError) bool {
	for err != nil {
		if typed, ok := err.(*APIError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

func asTransportError(err error, target **TransportError) bool {
	for err != nil {
		if typed, ok := err.(*TransportError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// Serve runs the client until the context ends.
func (s *Server) Serve(ctx context.Context) error {
	server := &http.Server{Addr: s.listen, Handler: s.Handler()}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("albireo installer client listening on http://%s", s.listen)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
