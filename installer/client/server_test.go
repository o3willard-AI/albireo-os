package main

// The HTTP surface is the only way anything drives this client, and it can erase
// a disk. These tests hold the three guards up: loopback binding, the Host check,
// and the per-run token - plus the -check path's refusal to bind anything else.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) (*Server, *standinSubiquity) {
	t.Helper()
	standin := newStandinSubiquity(t)
	subiquity := NewSubiquity(standin.socket)
	provd := NewProvd(t.TempDir() + "/no-provd.socket")
	t.Cleanup(provd.Close)
	return NewServer("127.0.0.1:0", "testtoken", subiquity, provd, nil, NewEventLog(50)), standin
}

func TestPageCarriesTheTokenAndNothingElseDrivesTheAPI(t *testing.T) {
	server, _ := newTestServer(t)
	harness := httptest.NewServer(server.Handler())
	defer harness.Close()

	response, err := http.Get(harness.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d", response.StatusCode)
	}
	if !strings.Contains(string(page), "testtoken") {
		t.Error("the page does not carry the client token, so its own JavaScript cannot call the API")
	}
	if !strings.Contains(string(page), "Albireo OS setup") {
		t.Error("the page is not the configurator page")
	}

	// Without the token, every API call is refused - a page on another origin
	// cannot drive this client even though it is on loopback.
	for _, path := range []string{"/api/state", "/api/health", "/api/log"} {
		response, err := http.Get(harness.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s without the token = %d, want 403", path, response.StatusCode)
		}
	}

	request, _ := http.NewRequest(http.MethodGet, harness.URL+"/api/health", nil)
	request.Header.Set("X-Albireo-Client", "testtoken")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/health with the token = %d, body %s", response.StatusCode, body)
	}
	health := map[string]any{}
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatal(err)
	}
	subiquityHealth, _ := health["subiquity"].(map[string]any)
	if subiquityHealth["reachable"] != true {
		t.Errorf("health says subiquity is not reachable: %v", body)
	}
	provdHealth, _ := health["provd"].(map[string]any)
	if provdHealth["reachable"] != false {
		t.Errorf("health says provd is reachable when its socket does not exist: %v", body)
	}
}

func TestHostHeaderIsChecked(t *testing.T) {
	server, _ := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	request.Host = "albireo.example.com"
	request.Header.Set("X-Albireo-Client", "testtoken")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Errorf("a request with Host albireo.example.com got %d, want 403: a name that resolves to 127.0.0.1 must not reach this client", recorder.Code)
	}
}

func TestInstallStepNeedsJSONAndTheRightMethod(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	request := httptest.NewRequest(http.MethodGet, "/api/install/locale", nil)
	request.Host = "127.0.0.1:8077"
	request.Header.Set("X-Albireo-Client", "testtoken")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET on an install step = %d, want 405", recorder.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/install/locale", strings.NewReader("locale=en_US.UTF-8"))
	request.Host = "127.0.0.1:8077"
	request.Header.Set("X-Albireo-Client", "testtoken")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("a form-encoded step = %d, want 400", recorder.Code)
	}
}

func TestStateEndpointReportsTheInstallSteps(t *testing.T) {
	server, _ := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	request.Host = "127.0.0.1:8077"
	request.Header.Set("X-Albireo-Client", "testtoken")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d, body %s", recorder.Code, recorder.Body.String())
	}
	state := map[string]any{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	install, ok := state["install"].([]any)
	if !ok || len(install) == 0 {
		t.Fatalf("state has no install steps: %s", recorder.Body.String())
	}
	first, _ := install[0].(map[string]any)
	for _, field := range []string{"id", "title", "help", "done", "current"} {
		if _, present := first[field]; !present {
			t.Errorf("install step is missing %q: the page renders nothing without it", field)
		}
	}
	if first["id"] != "locale" {
		t.Errorf("first install step is %v, want locale", first["id"])
	}
	// The storage step carries the installer's own probe. Before the source is
	// answered the real installer reports PROBING and no disks
	// (subiquity/server/controllers/storage.py, _maybe_start_systems_probe), and
	// the page has to render that rather than hang - the earlier version of this
	// client sat on "checking the installer..." for exactly this reason.
	storageStep := func(state map[string]any) map[string]any {
		install, _ := state["install"].([]any)
		for _, raw := range install {
			step, _ := raw.(map[string]any)
			if step["id"] == "storage" {
				return step
			}
		}
		return nil
	}
	storage := storageStep(state)
	if storage == nil {
		t.Fatal("the state has no storage step")
	}
	if storage["progress"] != "PROBING" {
		t.Errorf("storage progress = %v, want PROBING before the source is answered", storage["progress"])
	}
	if disks, _ := storage["disks"].([]any); len(disks) != 0 {
		t.Errorf("storage offers %d disks while the installer is still probing", len(disks))
	}

	// Answer the source, then look again: now the probe finishes and the disks
	// the storage step offers are the installer's.
	body, _ := json.Marshal(map[string]any{"source_id": "ubuntu-server"})
	needle, _ := http.NewRequest(http.MethodPost, "/api/install/source", strings.NewReader(string(body)))
	needle.Host = "127.0.0.1:8077"
	needle.Header.Set("X-Albireo-Client", "testtoken")
	needle.Header.Set("Content-Type", "application/json")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, needle)
	if recorder.Code != http.StatusOK {
		t.Fatalf("setting the source = %d: %s", recorder.Code, recorder.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	request.Host = "127.0.0.1:8077"
	request.Header.Set("X-Albireo-Client", "testtoken")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	state = map[string]any{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	storage = storageStep(state)
	if disks, _ := storage["disks"].([]any); len(disks) != 2 {
		t.Errorf("after the source step the storage step offers %d disks, want the 2 the installer probes: %s", len(disks), recorder.Body.String())
	}
}

func TestListenAddressMustBeLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8077", "localhost:8077", "[::1]:8077"} {
		if err := loopbackOnly(address); err != nil {
			t.Errorf("loopbackOnly(%q) = %v, want nil", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:8077", ":8077", "192.168.101.42:8077", "albireo:8077"} {
		if err := loopbackOnly(address); err == nil {
			t.Errorf("loopbackOnly(%q) = nil: this client would be reachable from the network", address)
		}
	}
}

func TestFullInstallThroughTheHTTPAPI(t *testing.T) {
	// The whole point of the client, exercised the way the page drives it: every
	// call goes through the HTTP surface with the token, and the installer
	// stand-in sees the same sequence it saw in the direct test.
	server, standin := newTestServer(t)
	harness := httptest.NewServer(server.Handler())
	defer harness.Close()

	post := func(path string, fields map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(fields)
		request, err := http.NewRequest(http.MethodPost, harness.URL+path, strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-Albireo-Client", "testtoken")
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := io.ReadAll(response.Body)
		response.Body.Close()
		answer := map[string]any{}
		if err := json.Unmarshal(payload, &answer); err != nil {
			t.Fatalf("%s: %s", path, payload)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, response.StatusCode, payload)
		}
		return answer
	}

	post("/api/install/locale", map[string]any{"locale": "en_US.UTF-8"})
	post("/api/install/keyboard", map[string]any{"layout": "us"})
	post("/api/install/network", map[string]any{})
	post("/api/install/proxy", map[string]any{})
	post("/api/install/source", map[string]any{"source_id": "ubuntu-server"})
	post("/api/install/mirror", map[string]any{})
	post("/api/install/storage", map[string]any{"disk_id": "disk-sda"})
	post("/api/install/identity", map[string]any{"username": "albireo", "hostname": "albireo", "password": "pw"})
	post("/api/install/ssh", map[string]any{"install_server": true})
	answer := post("/api/install/confirm", map[string]any{})

	if answer["installer_state"] != "RUNNING" {
		t.Errorf("after confirm the installer state is %v, want RUNNING (the stand-in moves to RUNNING on confirm and reports DONE later)", answer["installer_state"])
	}
	if standin.confirmCalls != 1 {
		t.Errorf("confirm was called %d times, want 1", standin.confirmCalls)
	}

	// A step the installer refuses comes back as an error with the installer's own
	// message, not as a 500 with a stack trace.
	body, _ := json.Marshal(map[string]any{"disk_id": "nope"})
	request, _ := http.NewRequest(http.MethodPost, harness.URL+"/api/install/storage", strings.NewReader(string(body)))
	request.Header.Set("X-Albireo-Client", "testtoken")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Errorf("an unknown disk = %d, want 409: %s", response.StatusCode, payload)
	}

	// The log the page shows carries no password.
	request, _ = http.NewRequest(http.MethodGet, harness.URL+"/api/log", nil)
	request.Header.Set("X-Albireo-Client", "testtoken")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	logPayload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if strings.Contains(string(logPayload), `"pw"`) || strings.Contains(string(logPayload), "password=pw") {
		t.Errorf("the log carries a password: %s", logPayload)
	}
}
