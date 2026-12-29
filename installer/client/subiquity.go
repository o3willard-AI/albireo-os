package main

// The subiquity side of the thin client.
//
// subiquity serves its API over the Unix socket /run/subiquity/socket
// (subiquity/common/api/server.py: make_server_at_path). The path names below are
// the Python attribute names of the annotated class tree in
// subiquity/common/apidef.py - subiquity does NOT convert underscores to dashes
// (subiquity/common/api/defs.py: api() uses the attribute name verbatim), so the
// wire path is /meta/mark_configured, /storage/v2/reformat_disk, and so on.
//
// Two conventions matter and both come from the same place:
//
//   - an argument annotated Payload[...] travels as the request body, and it is
//     the bare value (no wrapper object): POST /storage sends the config list
//     itself;
//   - every other argument travels as a query parameter whose value is
//     JSON-encoded (defs.py sets serialize_query_args=True, and client.py calls
//     serializer.to_json for each one), so a string arg is sent with its quotes
//     and a bool as true/false.
//
// Responses carry an `x-status: ok` header; on failure subiquity answers with a
// non-200 status, `x-status: error`, `x-error-type` and `x-error-msg` (a
// JSON-quoted string) plus a traceback in the body. This client surfaces all of
// that as one error so a caller never sees a silent failure.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Subiquity talks to one installer socket.
type Subiquity struct {
	socket string
	http   *http.Client
}

// APIError is a refusal from subiquity. Message is subiquity's own x-error-msg
// (the reason it refused), and Body keeps the traceback for the log.
type APIError struct {
	Path    string
	Status  int
	Type    string
	Message string
	Body    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Path, e.Message, e.Type)
	}
	return fmt.Sprintf("%s: HTTP %d", e.Path, e.Status)
}

// TransportError means the socket could not be reached at all - the installer is
// not running (yet), which is a different problem from a refused request.
type TransportError struct {
	Socket string
	Err    error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("cannot reach subiquity on %s: %v", e.Socket, e.Err)
}

func (e *TransportError) Unwrap() error { return e.Err }

func NewSubiquity(socketPath string) *Subiquity {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		// The installer is a local Unix socket: no proxies, no keep-alive
		// surprises worth inheriting from the environment.
		Proxy:               nil,
		DisableKeepAlives:   false,
		MaxIdleConnsPerHost: 4,
	}
	return &Subiquity{
		socket: socketPath,
		http:   &http.Client{Transport: transport, Timeout: 6 * time.Minute},
	}
}

func (s *Subiquity) Socket() string { return s.socket }

// Reachable reports whether the installer socket answers at all.
func (s *Subiquity) Reachable(ctx context.Context) error {
	_, err := s.Status(ctx)
	return err
}

// jsonQuery encodes query values the way subiquity expects them (JSON-encoded,
// so strings keep their quotes).
func jsonQuery(pairs map[string]any) url.Values {
	values := url.Values{}
	for key, value := range pairs {
		encoded, err := json.Marshal(value)
		if err != nil {
			continue
		}
		values.Set(key, string(encoded))
	}
	return values
}

func (s *Subiquity) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode %s: %w", path, err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if len(query) > 0 {
		request.URL.RawQuery = query.Encode()
	}
	response, err := s.http.Do(request)
	if err != nil {
		return &TransportError{Socket: s.socket, Err: err}
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%s: read response: %w", path, err)
	}
	if status := response.Header.Get("x-status"); status != "" && status != "ok" {
		message := response.Header.Get("x-error-msg")
		var unquoted string
		if json.Unmarshal([]byte(message), &unquoted) == nil {
			message = unquoted
		}
		return &APIError{
			Path:    path,
			Status:  response.StatusCode,
			Type:    response.Header.Get("x-error-type"),
			Message: message,
			Body:    strings.TrimSpace(string(payload)),
		}
	}
	if response.StatusCode/100 != 2 {
		return &APIError{Path: path, Status: response.StatusCode, Message: strings.TrimSpace(string(payload))}
	}
	if out == nil || len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("%s: decode response: %w", path, err)
	}
	return nil
}

func (s *Subiquity) get(ctx context.Context, path string, query url.Values, out any) error {
	return s.do(ctx, http.MethodGet, path, query, nil, out)
}

func (s *Subiquity) post(ctx context.Context, path string, query url.Values, body, out any) error {
	return s.do(ctx, http.MethodPost, path, query, body, out)
}

// ---- installer state -------------------------------------------------------

// Status is GET /meta/status (ApplicationStatus in subiquity/common/types).
type Status struct {
	State              string `json:"state"`
	ConfirmingTTY      string `json:"confirming_tty"`
	CloudInitOK        *bool  `json:"cloud_init_ok"`
	Interactive        *bool  `json:"interactive"`
	Error              any    `json:"error"`
	NonreportableError any    `json:"nonreportable_error"`
}

// Terminal reports whether the installer has finished.
func (s Status) Terminal() bool {
	switch s.State {
	case "DONE", "UU_RUNNING", "UU_DONE", "REBOOTING", "EXITED", "ERROR", "UU_FAILED":
		return true
	}
	return false
}

func (s *Subiquity) Status(ctx context.Context) (Status, error) {
	var out Status
	err := s.get(ctx, "/meta/status", nil, &out)
	return out, err
}

// ---- installer answers -----------------------------------------------------

// Locale is a simple endpoint: GET returns a JSON string, POST takes one.
func (s *Subiquity) Locale(ctx context.Context) (string, error) {
	var out string
	err := s.get(ctx, "/locale", nil, &out)
	return out, err
}

func (s *Subiquity) SetLocale(ctx context.Context, locale string) error {
	return s.post(ctx, "/locale", nil, locale, nil)
}

func (s *Subiquity) Keyboard(ctx context.Context) (KeyboardSetup, error) {
	var out KeyboardSetup
	err := s.get(ctx, "/keyboard", nil, &out)
	return out, err
}

func (s *Subiquity) SetKeyboard(ctx context.Context, setting KeyboardSetting) error {
	return s.post(ctx, "/keyboard", nil, setting, nil)
}

// KeyboardNeedsToggle is GET /keyboard/needs_toggle?layout_code=..&variant_code=..
func (s *Subiquity) KeyboardNeedsToggle(ctx context.Context, layout, variant string) (bool, error) {
	var out bool
	err := s.get(ctx, "/keyboard/needs_toggle", jsonQuery(map[string]any{
		"layout_code":  layout,
		"variant_code": variant,
	}), &out)
	return out, err
}

func (s *Subiquity) Network(ctx context.Context) (NetworkStatus, error) {
	var out NetworkStatus
	err := s.get(ctx, "/network", nil, &out)
	return out, err
}

// ApplyNetwork is POST /network (no arguments - it commits the current network
// model, which is what the DHCP-only path needs).
func (s *Subiquity) ApplyNetwork(ctx context.Context) error {
	return s.post(ctx, "/network", nil, nil, nil)
}

func (s *Subiquity) Source(ctx context.Context) (SourceSelectionAndSetting, error) {
	var out SourceSelectionAndSetting
	err := s.get(ctx, "/source", nil, &out)
	return out, err
}

func (s *Subiquity) SetSource(ctx context.Context, sourceID string, searchDrivers bool) error {
	return s.post(ctx, "/source", jsonQuery(map[string]any{
		"source_id":      sourceID,
		"search_drivers": searchDrivers,
	}), nil, nil)
}

func (s *Subiquity) TimeZone(ctx context.Context) (TimeZoneInfo, error) {
	var out TimeZoneInfo
	err := s.get(ctx, "/timezone", nil, &out)
	return out, err
}

func (s *Subiquity) SetTimeZone(ctx context.Context, tz string) error {
	return s.post(ctx, "/timezone", jsonQuery(map[string]any{"tz": tz}), nil, nil)
}

func (s *Subiquity) Identity(ctx context.Context) (IdentityData, error) {
	var out IdentityData
	err := s.get(ctx, "/identity", nil, &out)
	return out, err
}

func (s *Subiquity) SetIdentity(ctx context.Context, data IdentityData) error {
	return s.post(ctx, "/identity", nil, data, nil)
}

func (s *Subiquity) ValidateUsername(ctx context.Context, username string) (string, error) {
	var out string
	err := s.get(ctx, "/identity/validate_username", jsonQuery(map[string]any{"username": username}), &out)
	return out, err
}

func (s *Subiquity) SSH(ctx context.Context) (SSHData, error) {
	var out SSHData
	err := s.get(ctx, "/ssh", nil, &out)
	return out, err
}

func (s *Subiquity) SetSSH(ctx context.Context, data SSHData) error {
	return s.post(ctx, "/ssh", nil, data, nil)
}

func (s *Subiquity) Mirror(ctx context.Context) (MirrorGet, error) {
	var out MirrorGet
	err := s.get(ctx, "/mirror", nil, &out)
	return out, err
}

// StartMirrorCheck is POST /mirror/check_mirror/start.
func (s *Subiquity) StartMirrorCheck(ctx context.Context) error {
	return s.post(ctx, "/mirror/check_mirror/start", jsonQuery(map[string]any{"cancel_ongoing": false}), nil, nil)
}

// MirrorCheckProgress is GET /mirror/check_mirror/progress; it returns null until
// a check has produced a result.
func (s *Subiquity) MirrorCheckProgress(ctx context.Context) (*MirrorCheckResponse, error) {
	var out *MirrorCheckResponse
	err := s.get(ctx, "/mirror/check_mirror/progress", nil, &out)
	return out, err
}

// ---- storage ---------------------------------------------------------------

// StorageProbe is GET /storage/v2?wait=false: it answers immediately, with
// PROBING while the installer is still looking at the disks. The interactive
// installer only starts examining systems once the source is known
// (subiquity/server/controllers/storage.py, _maybe_start_systems_probe), so a
// client that waits here before the source is set waits forever.
func (s *Subiquity) StorageProbe(ctx context.Context) (StorageResponseV2, error) {
	var out StorageResponseV2
	err := s.get(ctx, "/storage/v2", jsonQuery(map[string]any{"wait": false}), &out)
	return out, err
}

// MirrorPost is the payload of POST /mirror. The installer's own docs describe
// what happens for each field (subiquity/server/controllers/mirror.py, POST): a
// null payload asks it to find and elect the best candidate itself, `staged`
// stages a specific URI, and `candidates` replaces the list it chooses from.
type MirrorPost struct {
	Elected               *string  `json:"elected,omitempty"`
	Candidates            []string `json:"candidates,omitempty"`
	Staged                *string  `json:"staged,omitempty"`
	UseDuringInstallation *bool    `json:"use_during_installation,omitempty"`
}

// ElectMirror is POST /mirror with a null payload: the installer picks the best
// mirror it can reach and stages it. It answers "ok", or "no-usable-mirror" when
// nothing is reachable.
//
// The mirror has to be staged before its check can run: check_mirror/start reads
// the staged primary and fails inside subiquity with
//
//	'NoneType' object has no attribute 'uri' (AttributeError)
//
// when nothing is staged - which is how the first run against a live installer
// found that this step was missing.
func (s *Subiquity) ElectMirror(ctx context.Context) (string, error) {
	var response string
	if err := s.post(ctx, "/mirror", nil, (*MirrorPost)(nil), &response); err != nil {
		return "", err
	}
	// subiquity serializes a Python enum by *name* on the wire, so
	// MirrorPostResponse.OK ("ok") arrives as "OK" and NO_USABLE_MIRROR as
	// "NO_USABLE_MIRROR". Comparing case-insensitively keeps the client right
	// whichever of the two subiquity sends; the first run against a live
	// installer answered OK and this client called it a failure.
	if !strings.EqualFold(response, "OK") {
		return response, fmt.Errorf("the installer found no usable mirror: %s", response)
	}
	return response, nil
}

// Proxy reads the proxy the installer holds. subiquity's proxy endpoint is a
// bare JSON string, and an empty string means "no proxy".
func (s *Subiquity) Proxy(ctx context.Context) (string, error) {
	var proxy string
	if err := s.get(ctx, "/proxy", nil, &proxy); err != nil {
		return "", err
	}
	return proxy, nil
}

// SetProxy answers the proxy step. This is not optional: subiquity's mirror
// controller waits for ProxyController to be configured before it will elect a
// mirror (mirror.py, find_and_elect_candidate_mirror), so a client that never
// answers this one hangs the mirror step inside the installer.
func (s *Subiquity) SetProxy(ctx context.Context, proxy string) error {
	return s.post(ctx, "/proxy", nil, proxy, nil)
}

// ResetStorage is POST /storage/v2/reset: the installer drops the pending storage
// configuration and goes back to what it probed.
func (s *Subiquity) ResetStorage(ctx context.Context) (StorageResponseV2, error) {
	var out StorageResponseV2
	err := s.post(ctx, "/storage/v2/reset", nil, nil, &out)
	return out, err
}

// StorageV2 is GET /storage/v2?wait=true, used when the client is about to change
// the layout and needs the probe to be finished.
func (s *Subiquity) StorageV2(ctx context.Context) (StorageResponseV2, error) {
	var out StorageResponseV2
	err := s.get(ctx, "/storage/v2", jsonQuery(map[string]any{"wait": true}), &out)
	return out, err
}

// SetStorageConfig is POST /storage - the v1 endpoint, and the only one that
// takes a whole storage config at once: its `config` argument is annotated
// Payload[list], so the request body is the list itself. The v2 tree has no
// equivalent endpoint (it is guided/step-wise), which is why a client that must
// lay out a disk exactly uses v1.
func (s *Subiquity) SetStorageConfig(ctx context.Context, config []map[string]any) error {
	return s.post(ctx, "/storage", nil, config, nil)
}

// ---- control flow ----------------------------------------------------------

// MarkConfigured is POST /meta/mark_configured - subiquity refuses to confirm
// until the controllers whose screens the client answered are marked configured.
func (s *Subiquity) MarkConfigured(ctx context.Context, endpoints []string) error {
	sorted := append([]string(nil), endpoints...)
	sort.Strings(sorted)
	// mark_configured takes endpoint_names as a query argument, not a payload:
	// only `Payload`-annotated arguments travel in the body
	// (subiquity/common/api/server.py), and this one is not.
	return s.post(ctx, "/meta/mark_configured", jsonQuery(map[string]any{"endpoint_names": sorted}), nil, nil)
}

// ClientVariant is POST /meta/client_variant. This client is a server-install
// client: it drives the server variant, not the desktop one.
func (s *Subiquity) ClientVariant(ctx context.Context, variant string) error {
	return s.post(ctx, "/meta/client_variant", jsonQuery(map[string]any{"variant": variant}), nil, nil)
}

// Confirm is POST /meta/confirm?tty=... - the tty string only labels which
// terminal confirmed, so a client with no tty passes "".
func (s *Subiquity) Confirm(ctx context.Context, tty string) error {
	return s.post(ctx, "/meta/confirm", jsonQuery(map[string]any{"tty": tty}), nil, nil)
}

// Shutdown is POST /shutdown?mode=REBOOT|POWEROFF&immediate=false.
func (s *Subiquity) Shutdown(ctx context.Context, mode string, immediate bool) error {
	return s.post(ctx, "/shutdown", jsonQuery(map[string]any{"mode": mode, "immediate": immediate}), nil, nil)
}
