package main

// A stand-in subiquity: a second implementation of the installer's HTTP surface,
// written from the API definition in subiquity/common/apidef.py and the framing in
// subiquity/common/api/server.py, served on a Unix socket. It exists to catch the
// two classes of mistake a mock would happily accept:
//
//   - a request the installer would refuse (wrong path or method, a query
//     argument that is not JSON-serialised, a missing argument), and
//   - a request that is well-formed but says the wrong thing (a storage config
//     that is not the one this product installs, a plaintext password where a
//     crypted one belongs, mark_configured never called before confirm).
//
// What the real installer answers is recorded separately in
// docs/installer-client.md; this file is the regression net, not the evidence.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type standinSubiquity struct {
	t        *testing.T
	socket   string
	server   *http.Server
	listener net.Listener

	mu                 sync.Mutex
	requests           []recordedRequest
	state              string
	configured         []string
	confirmCalls       int
	markConfiguredHits int
	variant            string
	locale             string
	keyboard           KeyboardSetting
	sourceID           string
	identity           *IdentityData
	ssh                SSHData
	storage            []map[string]any
	disks              []map[string]any
	mirrorPolls        int
	mirrorStatus       string
	mirrorFinal        string
	mirrorElection     string
	mirrorStaged       bool
	proxy              string
	proxyConfigured    bool
	shutdown           string
	shutdownImmediate  bool
	rejectUsername     string
	sourceSet          bool
	// The installer's disk names its disks itself ("disk-sda"), and a config that
	// names the disk something new renames it in the model - after which a lookup
	// by the original id fails with "no such disk". That is what a live installer
	// did to the first version of this client, so the stand-in models it.
	pristineDiskID string
	diskID         string
	storagePosts   int
}

func newStandinSubiquity(t *testing.T) *standinSubiquity {
	t.Helper()
	socket := t.TempDir() + "/subiquity.socket"
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	standin := &standinSubiquity{
		t:              t,
		socket:         socket,
		listener:       listener,
		state:          "WAITING",
		locale:         "en_US.UTF-8",
		keyboard:       KeyboardSetting{Layout: "us"},
		sourceID:       "ubuntu-server",
		mirrorStatus:   "RUNNING",
		rejectUsername: "root",
		pristineDiskID: "disk-sda",
		diskID:         "disk-sda",
		disks: []map[string]any{
			{"id": "disk-sda", "label": "sda", "path": "/dev/sda", "size": 21_000_000_000,
				"model": "QEMU HARDDISK ", "can_be_boot_device": true, "partitions": []any{}},
			{"id": "disk-sdb", "label": "sdb", "path": "/dev/sdb", "size": 4_000_000_000,
				"model": "USB Stick ", "can_be_boot_device": false, "partitions": []any{}},
		},
	}
	standin.server = &http.Server{Handler: http.HandlerFunc(standin.handle)}
	go func() { _ = standin.server.Serve(listener) }()
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = standin.server.Shutdown(shutdownCtx)
	})
	return standin
}

func (s *standinSubiquity) record(request *http.Request, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, recordedRequest{
		Method: request.Method, Path: request.URL.Path, Query: request.URL.RawQuery, Body: string(body),
	})
}

func (s *standinSubiquity) requestsSnapshot() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The client is done before this is read; copy so callers cannot race with it.
	out := make([]recordedRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *standinSubiquity) paths() []string {
	out := []string{}
	for _, request := range s.requestsSnapshot() {
		out = append(out, request.Method+" "+request.Path)
	}
	return out
}

// finishInstall is what subiquity does when curtin returns: it goes back to
// WAITING and stays there until every postinstall-stage controller has been
// marked configured (models/subiquity.py, wait_postinstall). The controllers this
// client declines - drivers, snaplist, ubuntu_pro - are exactly the ones that
// never get marked if the client forgets, so the standin reproduces the gate
// instead of pretending a finished install means DONE.
func (s *standinSubiquity) finishInstall() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range declinedEndpoints {
		if !slices.Contains(s.configured, name) {
			s.state = "WAITING"
			return
		}
	}
	s.state = "DONE"
}

// setState is how a test moves the installer along (WAITING -> RUNNING -> DONE).
func (s *standinSubiquity) setState(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
}

// ok writes the installer's success envelope: HTTP 200 with x-status: ok.
func ok(writer http.ResponseWriter, payload any) {
	writer.Header().Set("x-status", "ok")
	if payload == nil {
		writer.WriteHeader(http.StatusOK)
		return
	}
	encoded, _ := json.Marshal(payload)
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(encoded)
}

// apiFail writes the installer's error envelope. subiquity answers HTTP 500 with
// the traceback in the body and the message in x-error-msg as a JSON string
// (subiquity/common/api/server.py).
func apiFail(writer http.ResponseWriter, errorType, message string) {
	writer.Header().Set("x-status", "error")
	writer.Header().Set("x-error-type", errorType)
	encoded, _ := json.Marshal(message)
	writer.Header().Set("x-error-msg", string(encoded))
	writer.WriteHeader(http.StatusInternalServerError)
	_, _ = writer.Write([]byte("Traceback (most recent call last):\n  File \"subiquity/server/...\", line 1, in handler\n" + message + "\n"))
}

// wrong is a request this installer would refuse; the test fails and the client
// sees the same error envelope the real one produces for a bad call.
func (s *standinSubiquity) wrong(writer http.ResponseWriter, request *http.Request, message string) {
	s.t.Errorf("stand-in subiquity: %s %s: %s", request.Method, request.URL.String(), message)
	apiFail(writer, "TypeError", message)
}

// queryArg decodes one argument the way subiquity does: json.loads on the raw
// value (subiquity/common/serialize.py, from_json). A caller that forgot the JSON
// quoting fails here, which is the whole point of having this stand-in.
func (s *standinSubiquity) queryArg(writer http.ResponseWriter, request *http.Request, name string, out any) bool {
	raw, present := request.URL.Query()[name]
	if !present {
		s.wrong(writer, request, fmt.Sprintf("missing query argument %q", name))
		return false
	}
	if err := json.Unmarshal([]byte(raw[0]), out); err != nil {
		s.wrong(writer, request, fmt.Sprintf("query argument %q is not JSON: %s", name, raw[0]))
		return false
	}
	return true
}

func (s *standinSubiquity) jsonBody(writer http.ResponseWriter, request *http.Request, body []byte, out any) bool {
	if len(strings.TrimSpace(string(body))) == 0 {
		s.wrong(writer, request, "expected a JSON body and got none")
		return false
	}
	if err := json.Unmarshal(body, out); err != nil {
		s.wrong(writer, request, fmt.Sprintf("body is not JSON: %v", err))
		return false
	}
	return true
}

func (s *standinSubiquity) handle(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(request.Body, 1<<20))
	s.record(request, body)

	switch {
	case request.URL.Path == "/meta/status" && request.Method == http.MethodGet:
		s.mu.Lock()
		state := s.state
		s.mu.Unlock()
		ok(writer, map[string]any{"state": state, "confirming_tty": "", "cloud_init_ok": true, "interactive": false})
		return

	case request.URL.Path == "/meta/mark_configured" && request.Method == http.MethodPost:
		names := []string{}
		if !s.queryArg(writer, request, "endpoint_names", &names) {
			return
		}
		s.mu.Lock()
		s.configured = append(s.configured, names...)
		s.markConfiguredHits++
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/meta/client_variant" && request.Method == http.MethodPost:
		variant := ""
		if !s.queryArg(writer, request, "variant", &variant) {
			return
		}
		s.mu.Lock()
		s.variant = variant
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/meta/confirm" && request.Method == http.MethodPost:
		tty := ""
		if !s.queryArg(writer, request, "tty", &tty) {
			return
		}
		s.mu.Lock()
		s.confirmCalls++
		s.state = "RUNNING"
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/locale" && request.Method == http.MethodGet:
		s.mu.Lock()
		locale := s.locale
		s.mu.Unlock()
		encoded, _ := json.Marshal(locale)
		writer.Header().Set("x-status", "ok")
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(encoded)
		return

	case request.URL.Path == "/locale" && request.Method == http.MethodPost:
		locale := ""
		if !s.jsonBody(writer, request, body, &locale) {
			return
		}
		s.mu.Lock()
		s.locale = locale
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/keyboard" && request.Method == http.MethodGet:
		s.mu.Lock()
		setting := s.keyboard
		s.mu.Unlock()
		ok(writer, map[string]any{
			"setting": setting,
			"layouts": []map[string]any{{"code": "us", "name": "English (US)", "variants": []any{}}},
			"user":    nil,
		})
		return

	case request.URL.Path == "/keyboard" && request.Method == http.MethodPost:
		setting := KeyboardSetting{}
		if !s.jsonBody(writer, request, body, &setting) {
			return
		}
		s.mu.Lock()
		s.keyboard = setting
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/keyboard/needs_toggle" && request.Method == http.MethodGet:
		layout, variant := "", ""
		if !s.queryArg(writer, request, "layout_code", &layout) || !s.queryArg(writer, request, "variant_code", &variant) {
			return
		}
		// "de" with the "nodeadkeys" variant has no toggle; "at" does. Only the
		// answer matters, and the client must ask before setting the layout.
		ok(writer, layout == "at")
		return

	case request.URL.Path == "/network" && request.Method == http.MethodGet:
		ok(writer, map[string]any{
			"devices": []map[string]any{{
				"name": "ens3", "type": "eth", "is_connected": true,
				"addresses": []string{"192.168.122.20/24"},
			}},
			"wlan_support_install_state": "SUPPORTED",
		})
		return

	case request.URL.Path == "/network" && request.Method == http.MethodPost:
		ok(writer, nil)
		return

	case request.URL.Path == "/proxy" && request.Method == http.MethodGet:
		s.mu.Lock()
		proxy := s.proxy
		s.mu.Unlock()
		ok(writer, proxy)
		return

	case request.URL.Path == "/proxy" && request.Method == http.MethodPost:
		// subiquity's proxy endpoint takes a bare JSON string, and an empty one
		// means "no proxy".
		proxy := ""
		if !s.jsonBody(writer, request, body, &proxy) {
			return
		}
		s.mu.Lock()
		s.proxy, s.proxyConfigured = proxy, true
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/source" && request.Method == http.MethodGet:
		s.mu.Lock()
		sourceID := s.sourceID
		s.mu.Unlock()
		ok(writer, map[string]any{
			"source_id": sourceID,
			"sources":   []map[string]any{{"id": "ubuntu-server", "name": "Ubuntu Server"}, {"id": "ubuntu-server-minimal", "name": "Minimal"}},
		})
		return

	case request.URL.Path == "/source" && request.Method == http.MethodPost:
		sourceID := ""
		searchDrivers := false
		if !s.queryArg(writer, request, "source_id", &sourceID) || !s.queryArg(writer, request, "search_drivers", &searchDrivers) {
			return
		}
		s.mu.Lock()
		s.sourceID = sourceID
		s.sourceSet = true
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/storage/v2" && request.Method == http.MethodGet:
		wait := false
		if !s.queryArg(writer, request, "wait", &wait) {
			return
		}
		s.mu.Lock()
		disks := append([]map[string]any(nil), s.disks...)
		storage := s.storage
		sourceSet := s.sourceSet
		s.mu.Unlock()
		// The real installer reports PROBING until the source is known
		// (storage.py, _maybe_start_systems_probe), and only then lists disks.
		if !sourceSet {
			ok(writer, map[string]any{"status": "PROBING", "disks": []any{}})
			return
		}
		// After a config has been posted the probe shows the partitions that
		// config asked for - that is what the client reads back.
		if storage != nil {
			disks = s.disksWithConfig(storage)
		}
		ok(writer, map[string]any{"status": "DONE", "disks": disks})
		return

	case request.URL.Path == "/storage" && request.Method == http.MethodPost:
		config := []map[string]any{}
		if !s.jsonBody(writer, request, body, &config) {
			return
		}
		// The installer's own model accepts a config like this and keeps it; it is
		// curtin that dies on it, at the partitioning stage, with sgdisk. Model
		// the death rather than the acceptance: a partition without a positive
		// byte size is what curtin cannot do, whether the size is negative or
		// missing.
		for _, action := range config {
			if action["type"] != "partition" {
				continue
			}
			size, ok := action["size"].(float64)
			if !ok {
				continue
			}
			if size <= 0 {
				apiFail(writer, "CurtinInstallError",
					"sgdisk --new N:start:end: Error encountered; not saving changes "+
						"(partition "+toText(action["id"])+" has size "+toText(action["size"])+")")
				return
			}
		}
		s.mu.Lock()
		s.storage = config
		s.storagePosts++
		for _, action := range config {
			if action["type"] != "disk" {
				continue
			}
			if id, _ := action["id"].(string); id != "" {
				s.diskID = id
			}
		}
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/storage/v2/reset" && request.Method == http.MethodPost:
		// Reset drops the pending configuration; the disk goes back to the name the
		// probe gave it.
		s.mu.Lock()
		s.storage = nil
		s.diskID = s.pristineDiskID
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/identity" && request.Method == http.MethodGet:
		s.mu.Lock()
		identity := s.identity
		s.mu.Unlock()
		if identity == nil {
			ok(writer, map[string]any{"realname": "", "username": "", "hostname": "", "crypted_password": ""})
			return
		}
		ok(writer, map[string]any{
			"realname": identity.RealName, "username": identity.UserName,
			"hostname": identity.HostName, "crypted_password": identity.CryptedPassword,
		})
		return

	case request.URL.Path == "/identity" && request.Method == http.MethodPost:
		identity := IdentityData{}
		if !s.jsonBody(writer, request, body, &identity) {
			return
		}
		// The installer requires a crypted password, not a plaintext one. Reject
		// anything that is not a crypt hash: this is the check that catches a
		// client that forwards the operator's password verbatim.
		if !strings.HasPrefix(identity.CryptedPassword, "$6$") {
			apiFail(writer, "IdentityError", "crypted_password must be a crypt(3) hash, got "+redactForTest(identity.CryptedPassword))
			return
		}
		if identity.UserName == "" || identity.HostName == "" {
			apiFail(writer, "IdentityError", "username and hostname are required")
			return
		}
		s.mu.Lock()
		s.identity = &identity
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/identity/validate_username" && request.Method == http.MethodGet:
		username := ""
		if !s.queryArg(writer, request, "username", &username) {
			return
		}
		s.mu.Lock()
		rejected := username == s.rejectUsername
		s.mu.Unlock()
		verdict := "OK"
		if rejected {
			verdict = "NOT_OK"
		}
		encoded, _ := json.Marshal(verdict)
		writer.Header().Set("x-status", "ok")
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(encoded)
		return

	case request.URL.Path == "/ssh" && request.Method == http.MethodGet:
		s.mu.Lock()
		ssh := s.ssh
		s.mu.Unlock()
		ok(writer, map[string]any{
			"install_server": ssh.InstallServer, "allow_pw": ssh.AllowPW,
			"authorized_keys": ssh.AuthorizedKeys, "pwauth": false,
		})
		return

	case request.URL.Path == "/ssh" && request.Method == http.MethodPost:
		ssh := SSHData{}
		if !s.jsonBody(writer, request, body, &ssh) {
			return
		}
		s.mu.Lock()
		s.ssh = ssh
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/mirror" && request.Method == http.MethodPost:
		// A null payload asks the installer to elect and stage a mirror itself
		// (mirror.py, POST(None)); a MirrorPost stages what it names.
		//
		// The real election first awaits the network and proxy controllers being
		// configured (mirror.py, find_and_elect_candidate_mirror) and hangs
		// forever if the proxy step was never answered. A stand-in cannot hang on
		// purpose without hanging the test run, so it says so instead - which is
		// the failure the client's own ordering has to prevent.
		s.mu.Lock()
		proxyConfigured := s.proxyConfigured
		s.mu.Unlock()
		if !proxyConfigured {
			apiFail(writer, "ProxyNotConfigured", "the installer is waiting for the proxy step before it will elect a mirror")
			return
		}
		staged := s.mirrorStaged
		if len(body) > 0 && string(body) != "null" {
			post := MirrorPost{}
			if !s.jsonBody(writer, request, body, &post) {
				return
			}
			staged = post.Staged != nil
		} else {
			staged = true
		}
		s.mu.Lock()
		s.mirrorStaged = staged
		answer := "OK"
		if s.mirrorElection != "" {
			answer = s.mirrorElection
		}
		s.mu.Unlock()
		// By name, as subiquity's serializer sends a Python enum: OK ("ok") or
		// NO_USABLE_MIRROR ("no-usable-mirror").
		ok(writer, answer)
		return

	case request.URL.Path == "/mirror/check_mirror/start" && request.Method == http.MethodPost:
		cancelOngoing := false
		if !s.queryArg(writer, request, "cancel_ongoing", &cancelOngoing) {
			return
		}
		s.mu.Lock()
		staged := s.mirrorStaged
		s.mu.Unlock()
		if !staged {
			// The real installer fails here with a Python AttributeError when
			// nothing is staged; that error is what the first run against a live
			// installer surfaced for this step.
			apiFail(writer, "AttributeError", "'NoneType' object has no attribute 'uri'")
			return
		}
		s.mu.Lock()
		s.mirrorPolls = 0
		s.mirrorStatus = "RUNNING"
		s.mu.Unlock()
		ok(writer, nil)
		return

	case request.URL.Path == "/mirror/check_mirror/progress" && request.Method == http.MethodGet:
		s.mu.Lock()
		// A test can pin the outcome; otherwise the check reports RUNNING twice
		// and then DONE, which is what a real mirror check looks like from here.
		if s.mirrorFinal != "" {
			status := s.mirrorFinal
			s.mu.Unlock()
			ok(writer, map[string]any{"status": status, "url": "http://archive.ubuntu.com/ubuntu", "message": ""})
			return
		}
		s.mirrorPolls++
		if s.mirrorPolls >= 3 && s.mirrorStatus == "RUNNING" {
			s.mirrorStatus = "OK"
		}
		status := s.mirrorStatus
		s.mu.Unlock()
		ok(writer, map[string]any{"status": status, "url": "http://archive.ubuntu.com/ubuntu", "message": ""})
		return

	case request.URL.Path == "/shutdown" && request.Method == http.MethodPost:
		mode := ""
		immediate := false
		if !s.queryArg(writer, request, "mode", &mode) || !s.queryArg(writer, request, "immediate", &immediate) {
			return
		}
		s.mu.Lock()
		s.shutdown, s.shutdownImmediate = mode, immediate
		s.mu.Unlock()
		ok(writer, nil)
		return
	}

	apiFail(writer, "NotFound", fmt.Sprintf("no handler for %s %s", request.Method, request.URL.Path))
}

// disksWithConfig derives the probe result from a posted curtin config: the
// partitions that exist are the mounts the config asked for.
func (s *standinSubiquity) disksWithConfig(config []map[string]any) []map[string]any {
	mounts := []any{}
	for _, action := range config {
		if action["type"] == "mount" {
			mounts = append(mounts, map[string]any{"mount": action["path"], "fstype": "btrfs", "size": 0})
		}
	}
	out := []map[string]any{}
	for _, disk := range s.disks {
		copied := map[string]any{}
		for key, value := range disk {
			copied[key] = value
		}
		// Only the disk the config named is renamed by it, and only that disk gets
		// the partitions the config asked for.
		if disk["id"] == s.pristineDiskID {
			copied["id"] = s.diskID
			if s.storage != nil {
				copied["partitions"] = mounts
			}
		}
		out = append(out, copied)
	}
	return out
}

// redactForTest keeps a rejected password out of the test log.
func toText(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprintf("%v", value)
}

func redactForTest(value string) string {
	if len(value) > 8 {
		return "<" + fmt.Sprint(len(value)) + " characters, not a hash>"
	}
	return "<not a hash>"
}

// ---- the tests -------------------------------------------------------------

// driveInstall runs the whole install stage the way the UI does, in order.
func driveInstall(t *testing.T, installer *Installer) {
	t.Helper()
	ctx := context.Background()
	steps := []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_GB.UTF-8"}},
		{"keyboard", map[string]any{"layout": "gb", "variant": ""}},
		{"network", map[string]any{}},
		{"proxy", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
		{"mirror", map[string]any{}},
		{"storage", map[string]any{"disk_id": "disk-sda"}},
		{"identity", map[string]any{"realname": "Albireo User", "username": "albireo", "hostname": "albireo-vm", "password": "correct horse battery staple"}},
		{"ssh", map[string]any{"install_server": true, "allow_pw": false}},
		{"confirm", map[string]any{}},
	}
	for _, step := range steps {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("step %s: %v", step.id, err)
		}
	}
}

func TestInstallStageDrivesTheInstaller(t *testing.T) {
	standin := newStandinSubiquity(t)
	subiquity := NewSubiquity(standin.socket)
	installer := NewInstaller(subiquity, NewEventLog(50))

	driveInstall(t, installer)

	// The order of the requests that change the installer's state is the
	// contract: they are the installer's own step order, and the confirm triple
	// comes last, after every answer.
	want := []string{
		"POST /locale",
		"POST /keyboard",
		"POST /network",
		"POST /proxy",
		"POST /source",
		"POST /mirror",
		"POST /mirror/check_mirror/start",
		"POST /storage/v2/reset",
		"POST /storage",
		"POST /identity",
		"POST /ssh",
		"POST /meta/mark_configured",
		"POST /meta/client_variant",
		"POST /meta/confirm",
	}
	got := []string{}
	for _, request := range standin.requestsSnapshot() {
		if request.Method == http.MethodPost {
			got = append(got, request.Method+" "+request.Path)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("mutating request sequence\n got: %v\nwant: %v", got, want)
	}
	if standin.confirmCalls != 1 {
		t.Errorf("confirm was called %d times, want 1", standin.confirmCalls)
	}
	// Every question the installer needed answered, answered: the probe is the
	// installer's own record of the locale and the storage it now holds.
	if standin.locale != "en_GB.UTF-8" {
		t.Errorf("installer locale = %q, want en_GB.UTF-8", standin.locale)
	}
	if standin.keyboard.Layout != "gb" {
		t.Errorf("installer keyboard = %q, want gb", standin.keyboard.Layout)
	}
	if standin.identity == nil || standin.identity.UserName != "albireo" {
		t.Errorf("installer identity = %+v, want username albireo", standin.identity)
	}
	if !standin.ssh.InstallServer {
		t.Error("the installer was not told to install the SSH server")
	}
}

func TestInstallStageSendsTheProductStorageConfig(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	driveInstall(t, installer)

	var storageBody string
	for _, request := range standin.requestsSnapshot() {
		if request.Method == http.MethodPost && request.Path == "/storage" {
			storageBody = request.Body
		}
	}
	if storageBody == "" {
		t.Fatal("no storage config was posted")
	}
	posted := []map[string]any{}
	if err := json.Unmarshal([]byte(storageBody), &posted); err != nil {
		t.Fatalf("storage config is not JSON: %v", err)
	}
	if !hasExplicitRootSize(t, posted) {
		t.Fatal("the root partition has no explicit byte size, which is what curtin cannot do")
	}
	want := asJSON(t, StorageConfig("disk-sda", "/dev/sda", rootPartitionSize(21_000_000_000)))
	if len(posted) != len(want) {
		t.Fatalf("posted %d storage actions, want %d", len(posted), len(want))
	}
	for i := range want {
		for key, value := range want[i] {
			if fmt.Sprint(posted[i][key]) != fmt.Sprint(value) {
				t.Errorf("action %d field %s: posted %v, want %v", i, key, posted[i][key], value)
			}
		}
		if posted[i]["type"] != want[i]["type"] {
			t.Errorf("action %d type: posted %v, want %v", i, posted[i]["type"], want[i]["type"])
		}
	}
	// The disk has to be the one the probe offered, by path: this is the fact the
	// whole step exists to get right.
	if fmt.Sprint(posted[0]["path"]) != "/dev/sda" {
		t.Errorf("storage targets %v, want /dev/sda", posted[0]["path"])
	}
}

// The root partition needs an explicit size in bytes. A config with the
// autoinstall's -1 is accepted by the installer's model and then kills the
// install inside curtin, at the partitioning stage, where sgdisk is handed a
// partition whose end is before its start.
func TestStorageConfigGivesTheRootPartitionAnExplicitSize(t *testing.T) {
	diskSize := int64(21_000_000_000)
	config := asJSON(t, StorageConfig("disk-sda", "/dev/sda", rootPartitionSize(diskSize)))
	root := int64(0)
	for _, action := range config {
		if action["id"] != "disk-sda-root" {
			continue
		}
		size, ok := action["size"].(float64)
		if !ok {
			t.Fatalf("the root partition's size is %T, want a number of bytes", action["size"])
		}
		root = int64(size)
	}
	if root <= 0 {
		t.Fatalf("the root partition's size is %d, want a positive byte count", root)
	}
	// curtin places the second partition one mebibyte after the first ends, so
	// the EFI partition, that alignment and the root partition must fit in the
	// disk with room to spare.
	used := efiSizeBytes + oneMiB + root
	if used > diskSize {
		t.Errorf("the layout uses %d bytes of a %d byte disk", used, diskSize)
	}
	if slack := diskSize - used; slack > 4*oneMiB {
		t.Errorf("the layout wastes %d bytes of a %d byte disk", slack, diskSize)
	}
}

func TestStorageStepRefusesADiskWithNoRoomForRoot(t *testing.T) {
	standin := newStandinSubiquity(t)
	standin.mu.Lock()
	standin.disks[0]["size"] = 512 * oneMiB
	standin.mu.Unlock()
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"proxy", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
		{"mirror", map[string]any{}},
	} {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("%s: %v", step.id, err)
		}
	}
	err := installer.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sda"})
	if err == nil {
		t.Fatal("a disk with no room for the root partition was accepted")
	}
	if !strings.Contains(err.Error(), "too small") {
		t.Errorf("the refusal is %q, want it to say the disk is too small", err)
	}
	for _, request := range standin.requestsSnapshot() {
		if request.Path == "/storage" && request.Method == http.MethodPost {
			t.Error("a storage config was posted for a disk too small to hold it")
		}
	}
}

// hasExplicitRootSize reports whether the posted config sizes the root partition
// in bytes rather than leaving it to the installer's own arithmetic.
func hasExplicitRootSize(t *testing.T, config []map[string]any) bool {
	t.Helper()
	for _, action := range config {
		if action["type"] != "partition" {
			continue
		}
		// The EFI partition may keep curtin's human form ("1G"); the root one is
		// the partition that must not be left to the installer's arithmetic.
		if !strings.HasSuffix(toText(action["id"]), "-root") {
			continue
		}
		size, ok := action["size"].(float64)
		if !ok || size <= 0 {
			t.Errorf("the root partition has size %v, want a positive byte count", action["size"])
			return false
		}
		return true
	}
	t.Error("no root partition in the config")
	return false
}

// asJSON puts a config through JSON so a test can compare it with what came back
// off the wire, where every number is a float64.
func asJSON(t *testing.T, config []map[string]any) []map[string]any {
	t.Helper()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out := []map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func TestInstallStageNeverSendsThePassword(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	driveInstall(t, installer)

	const password = "correct horse battery staple"
	for _, request := range standin.requestsSnapshot() {
		if strings.Contains(request.Body, password) || strings.Contains(request.Query, password) {
			t.Errorf("the plaintext password reached the installer in %s %s", request.Method, request.Path)
		}
	}
	for _, entry := range installer.log.Entries() {
		if strings.Contains(entry.Reason, password) {
			t.Errorf("the plaintext password reached the log: %s", entry.Reason)
		}
	}
	// And the hash that did travel has to verify against the password, otherwise
	// "the password never left the client" would be true of a broken install.
	var identity IdentityData
	for _, request := range standin.requestsSnapshot() {
		if request.Method == http.MethodPost && request.Path == "/identity" {
			if err := json.Unmarshal([]byte(request.Body), &identity); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !strings.HasPrefix(identity.CryptedPassword, "$6$") {
		t.Fatalf("crypted_password is %q, not a crypt hash", identity.CryptedPassword)
	}
	if err := checkCryptPassword(password, identity.CryptedPassword); err != nil {
		t.Errorf("the hash sent to the installer does not verify against the password: %v", err)
	}
	if err := checkCryptPassword(password+"!", identity.CryptedPassword); err == nil {
		t.Error("a different password verified against the installer's hash")
	}
}

func TestConfirmWaitsForEveryStep(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()

	if err := installer.Apply(ctx, "locale", map[string]any{"locale": "en_US.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	err := installer.Apply(ctx, "confirm", map[string]any{})
	if err == nil {
		t.Fatal("confirm succeeded with eight steps unanswered")
	}
	if !strings.Contains(err.Error(), "keyboard") {
		t.Errorf("the refusal names %q, want the first unanswered step (keyboard)", err)
	}
	if standin.confirmCalls != 0 {
		t.Errorf("the installer was asked to confirm %d times, want 0", standin.confirmCalls)
	}
}

func TestMarkConfiguredAndVariantPrecedeConfirm(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	driveInstall(t, installer)

	sequence := standin.paths()
	indexOf := func(want string) int {
		for i, got := range sequence {
			if got == want {
				return i
			}
		}
		t.Fatalf("%s never happened (sequence: %v)", want, sequence)
		return -1
	}
	marked := indexOf("POST /meta/mark_configured")
	variant := indexOf("POST /meta/client_variant")
	confirmed := indexOf("POST /meta/confirm")
	if !(marked < confirmed && variant < confirmed) {
		t.Errorf("mark_configured at %d and client_variant at %d must come before confirm at %d", marked, variant, confirmed)
	}
	// mark_configured carries the endpoints this client actually answered, JSON
	// encoded as a query argument.
	for _, request := range standin.requestsSnapshot() {
		if request.Path == "/meta/mark_configured" {
			values, _ := url.ParseQuery(request.Query)
			raw, present := values["endpoint_names"]
			if !present {
				t.Fatalf("mark_configured query %q has no endpoint_names", request.Query)
			}
			names := []string{}
			if err := json.Unmarshal([]byte(raw[0]), &names); err != nil {
				t.Fatalf("endpoint_names is not JSON: %v", err)
			}
			// The answered screens, plus the screens this client declines for the
			// operator: subiquity will not reach DONE unless the postinstall-stage
			// controllers are all marked, and these are the ones with no client UI.
			want := []string{
				"identity", "keyboard", "locale", "mirror", "network", "proxy", "source", "ssh", "storage"}
			want = append(want, declinedEndpoints...)
			sort.Strings(want)
			if strings.Join(names, ",") != strings.Join(want, ",") {
				t.Errorf("mark_configured got %v, want %v", names, want)
			}
		}
	}
	if standin.variant != "server" {
		t.Errorf("variant = %q, want server", standin.variant)
	}
}

func TestStorageStepRefusesADiskTheInstallerCannotBoot(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []string{"locale", "keyboard", "network", "proxy", "source"} {
		fields := map[string]any{}
		switch step {
		case "locale":
			fields["locale"] = "en_US.UTF-8"
		case "keyboard":
			fields["layout"] = "us"
		case "source":
			fields["source_id"] = "ubuntu-server"
		}
		if err := installer.Apply(ctx, step, fields); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	err := installer.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sdb"})
	if err == nil {
		t.Fatal("a USB stick was accepted as the install disk")
	}
	if !strings.Contains(err.Error(), "boot") {
		t.Errorf("the refusal is %q, want it to name the boot requirement", err)
	}
	for _, request := range standin.requestsSnapshot() {
		if request.Path == "/storage" && request.Method == http.MethodPost {
			t.Error("a storage config was posted for a disk that cannot boot")
		}
	}
}

// A config that names the disk something new renames it inside the installer, and
// every later lookup by the original id then fails with "no such disk" - which is
// what the first run against a live installer did. The client must reference the
// id the installer itself reported.
func TestStorageStepKeepsTheInstallersDiskName(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
	} {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("%s: %v", step.id, err)
		}
	}
	if err := installer.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sda"}); err != nil {
		t.Fatalf("storage: %v", err)
	}
	if standin.diskID != "disk-sda" {
		t.Errorf("the config renamed the installer's disk to %q", standin.diskID)
	}
	// The layout is checked against the installer's own view, so the step only
	// passes if the config landed on the disk the probe reported.
	views, err := installer.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID != "storage" {
			continue
		}
		if !view.Done {
			t.Errorf("the storage step is not done after a successful config: %+v", view)
		}
	}
	// A restarted client (a fresh Installer) must find the disk already laid out
	// and mark the step answered rather than wiping it again. The early return
	// from the "layout already matches" branch skipped that bookkeeping, and
	// confirm then refused with "storage has not been answered" while the disk
	// held the right layout - which is what the live installer did.
	restarted := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
	} {
		if err := restarted.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("restarted client, %s: %v", step.id, err)
		}
	}
	if err := restarted.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sda"}); err != nil {
		t.Fatalf("restarted client, storage: %v", err)
	}
	if !restarted.configured["storage"] {
		t.Error("an idempotent storage submit left the step unmarked, so confirm cannot proceed")
	}
	// The restarted client has only answered some of the steps, so it is still
	// blocked - the point is that it is not blocked on storage, which must count
	// as answered now that the disk already carries the layout.
	if blocked := restarted.blockedOn(); blocked == "storage" {
		t.Error("the restarted client is still blocked on storage after an idempotent submit")
	}
	posts := 0
	for _, request := range standin.requestsSnapshot() {
		if request.Path == "/storage" && request.Method == http.MethodPost {
			posts++
		}
	}
	if posts != 1 {
		t.Errorf("the client posted the storage config %d times, want once for two submits", posts)
	}
}

func TestIdentityStepRefusesARejectedUsername(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	installer.Apply(ctx, "locale", map[string]any{"locale": "en_US.UTF-8"})
	installer.Apply(ctx, "keyboard", map[string]any{"layout": "us"})
	installer.Apply(ctx, "network", map[string]any{})
	installer.Apply(ctx, "source", map[string]any{"source_id": "ubuntu-server"})
	installer.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sda"})

	err := installer.Apply(ctx, "identity", map[string]any{"username": "root", "password": "pw"})
	if err == nil {
		t.Fatal("the installer's own \"no\" for the username root was ignored")
	}
	if !strings.Contains(err.Error(), "NOT_OK") {
		t.Errorf("the refusal is %q, want it to carry the installer's verdict", err)
	}
	for _, request := range standin.requestsSnapshot() {
		if request.Method == http.MethodPost && request.Path == "/identity" {
			t.Error("an identity was posted for a username the installer rejects")
		}
	}
}

// subiquity elects a mirror only once the network and proxy controllers are
// configured, and it waits on them rather than failing: a client that skips the
// proxy step hands the operator a mirror step that never returns. The stand-in
// refuses instead of hanging, which is what makes that ordering testable.
func TestMirrorStepRefusesBeforeTheProxyIsAnswered(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
	} {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("%s: %v", step.id, err)
		}
	}
	err := installer.Apply(ctx, "mirror", map[string]any{})
	if err == nil {
		t.Fatal("the mirror step ran without the proxy step being answered")
	}
	if !strings.Contains(err.Error(), "proxy") {
		t.Errorf("the refusal is %q, want it to name the proxy step", err)
	}
}

// subiquity answers NO_USABLE_MIRROR when it cannot use any candidate, and the
// step must refuse rather than go on to test a mirror it did not stage.
func TestMirrorStepRefusesWhenTheInstallerFindsNoMirror(t *testing.T) {
	standin := newStandinSubiquity(t)
	standin.mu.Lock()
	standin.mirrorElection = "NO_USABLE_MIRROR"
	standin.mu.Unlock()
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"proxy", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
	} {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("%s: %v", step.id, err)
		}
	}
	err := installer.Apply(ctx, "mirror", map[string]any{})
	if err == nil {
		t.Fatal("a NO_USABLE_MIRROR answer was accepted")
	}
	if !strings.Contains(err.Error(), "NO_USABLE_MIRROR") {
		t.Errorf("the refusal is %q, want it to carry the installer's own answer", err)
	}
}

func TestMirrorStepWaitsForTheCheck(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	driveInstall(t, installer)

	if standin.mirrorPolls < 2 {
		t.Errorf("the mirror check was polled %d times: the client accepted the check as answered without waiting for it", standin.mirrorPolls)
	}
}

// The check cannot run against a mirror nobody staged, so the step must elect one
// first. Without this the client reached confirm with the installer's own
// AttributeError standing in for the step.
func TestMirrorStepStagesTheMirrorBeforeChecking(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []struct {
		id     string
		fields map[string]any
	}{
		{"locale", map[string]any{"locale": "en_US.UTF-8"}},
		{"keyboard", map[string]any{"layout": "us"}},
		{"network", map[string]any{}},
		{"proxy", map[string]any{}},
		{"source", map[string]any{"source_id": "ubuntu-server"}},
	} {
		if err := installer.Apply(ctx, step.id, step.fields); err != nil {
			t.Fatalf("%s: %v", step.id, err)
		}
	}
	if err := installer.Apply(ctx, "mirror", map[string]any{}); err != nil {
		t.Fatalf("mirror: %v", err)
	}
	elect := -1
	check := -1
	for i, request := range standin.requestsSnapshot() {
		switch request.Path {
		case "/mirror":
			if elect == -1 {
				elect = i
			}
		case "/mirror/check_mirror/start":
			if check == -1 {
				check = i
			}
		}
	}
	if elect == -1 {
		t.Fatal("the client never asked the installer to stage a mirror")
	}
	if check == -1 {
		t.Fatal("the client never started the mirror check")
	}
	if !(elect < check) {
		t.Errorf("the mirror check started at %d before the mirror was staged at %d", check, elect)
	}
	for _, request := range standin.requestsSnapshot() {
		if request.Path == "/mirror" && request.Method == http.MethodPost {
			if strings.TrimSpace(request.Body) != "null" {
				t.Errorf("the electing call sent %q, want a null payload so the installer picks the mirror", request.Body)
			}
			break
		}
	}
}

func TestMirrorStepSurfacesAFailedCheck(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	for _, step := range []string{"locale", "keyboard", "network", "proxy", "source", "mirror", "storage", "identity", "ssh"} {
		fields := map[string]any{}
		switch step {
		case "locale":
			fields["locale"] = "en_US.UTF-8"
		case "keyboard":
			fields["layout"] = "us"
		case "source":
			fields["source_id"] = "ubuntu-server"
		case "storage":
			fields["disk_id"] = "disk-sda"
		case "identity":
			fields["username"] = "albireo"
			fields["hostname"] = "albireo"
			fields["password"] = "pw"
		}
		if err := installer.Apply(ctx, step, fields); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	standin.mu.Lock()
	standin.mirrorFinal = "FAILED"
	standin.mu.Unlock()
	err := installer.Apply(ctx, "mirror", map[string]any{})
	if err == nil {
		t.Fatal("a failed mirror check was accepted")
	}
	if !strings.Contains(err.Error(), "FAILED") {
		t.Errorf("the refusal is %q, want it to carry FAILED", err)
	}
}

func TestRebootIsRefusedUntilTheInstallIsDone(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	driveInstall(t, installer)
	ctx := context.Background()

	// confirm moved the installer to RUNNING.
	err := installer.Apply(ctx, "done", map[string]any{"action": "reboot"})
	if err == nil {
		t.Fatal("the client rebooted an install that was still running")
	}
	if standin.shutdown != "" {
		t.Errorf("a shutdown was requested as %q while the install was RUNNING", standin.shutdown)
	}

	standin.finishInstall()
	if err := installer.Apply(ctx, "done", map[string]any{"action": "reboot"}); err != nil {
		t.Fatalf("reboot after DONE: %v", err)
	}
	if standin.shutdown != "REBOOT" {
		t.Errorf("shutdown mode = %q, want REBOOT", standin.shutdown)
	}
	if standin.shutdownImmediate {
		t.Error("the client asked for an immediate shutdown; a graceful one is the point")
	}
}

func TestKeyboardStepRefusesALayoutThatNeedsAToggle(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	ctx := context.Background()
	installer.Apply(ctx, "locale", map[string]any{"locale": "en_US.UTF-8"})

	err := installer.Apply(ctx, "keyboard", map[string]any{"layout": "at", "variant": ""})
	if err == nil {
		t.Fatal("a layout that needs a toggle key was set without one: the installed system would have the wrong keys")
	}
	if !strings.Contains(err.Error(), "toggle") {
		t.Errorf("the refusal is %q, want it to mention the toggle", err)
	}
}

func TestUnknownStepIsRefused(t *testing.T) {
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	if err := installer.Apply(context.Background(), "rm-rf", map[string]any{}); err == nil {
		t.Error("an unknown step was accepted")
	}
}

func TestStorageStepBeforeTheSourceSaysSoInsteadOfHanging(t *testing.T) {
	// The real installer reports PROBING until the source is known
	// (subiquity/server/controllers/storage.py, _maybe_start_systems_probe), so a
	// client that asks for storage first would wait forever. This is that path,
	// with the wait shortened to something a test can sit through.
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	installer.probeTimeout = 400 * time.Millisecond
	ctx := context.Background()

	err := installer.Apply(ctx, "storage", map[string]any{"disk_id": "disk-sda"})
	if err == nil {
		t.Fatal("the storage step succeeded with no source configured")
	}
	if !strings.Contains(err.Error(), "PROBING") || !strings.Contains(err.Error(), "source") {
		t.Errorf("the refusal is %q; it should name the probe state and the missing source step", err)
	}
	for _, request := range standin.requestsSnapshot() {
		if request.Method == http.MethodPost && request.Path == "/storage" {
			t.Error("a storage config was posted while the installer was still probing")
		}
	}
}

func TestStorageProbeViewDoesNotWait(t *testing.T) {
	// Rendering the page must not block on the probe: /api/state has to answer
	// while the installer says PROBING.
	standin := newStandinSubiquity(t)
	installer := NewInstaller(NewSubiquity(standin.socket), NewEventLog(50))
	done := make(chan []StepView, 1)
	go func() {
		views, err := installer.View(context.Background())
		if err != nil {
			done <- nil
			return
		}
		done <- views
	}()
	select {
	case views := <-done:
		if views == nil {
			t.Fatal("View failed")
		}
		found := false
		for _, view := range views {
			if view.ID == "storage" {
				found = true
				if view.Progress != "PROBING" {
					t.Errorf("storage step progress = %q, want PROBING while the probe runs", view.Progress)
				}
			}
		}
		if !found {
			t.Error("the storage step is missing from the view")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("View blocked on the installer's disk probe: the page would never render")
	}
}
