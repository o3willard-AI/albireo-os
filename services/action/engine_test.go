package main

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

// The engine pipeline, judged end to end: session and impetus checks,
// staleness, scope, the catalog rule, the approval flow, and the log-first
// invariant. The stub executor records what ran; nothing here reaches
// outside the process.

// liveScreen is a screen whose elements and latest change the test controls.
type liveScreen struct {
	elements map[string]ElementView
	latest   map[string]string
}

func (s *liveScreen) Element(id string) (ElementView, bool) {
	view, ok := s.elements[id]
	return view, ok
}

func (s *liveScreen) LatestChange(scope string) string { return s.latest[scope] }

// fakeDesktop captures permission requests and exposes them on a channel.
type fakeDesktop struct {
	requests chan PermissionRequest
}

func newFakeDesktop() *fakeDesktop {
	return &fakeDesktop{requests: make(chan PermissionRequest, 8)}
}

func (f *fakeDesktop) WritePermissionRequest(request PermissionRequest) error {
	f.requests <- request
	return nil
}

// takeRequest waits for the desktop to receive a permission request, or
// fails the test if none arrives.
func takeRequest(t *testing.T, desktop *fakeDesktop) PermissionRequest {
	t.Helper()
	select {
	case shown := <-desktop.requests:
		return shown
	case <-time.After(2 * time.Second):
		t.Fatal("no permission request reached the desktop")
		return PermissionRequest{}
	}
}

// newEngineService builds the standard scenario: user alex, OS chat c-7,
// zenity app chat c-9, one local app (zenity) and one website app
// (Epiphany on shop.example.com), a live screen, and the turn t-1 noted.
func newEngineService() *Service {
	service := newTestService()
	service.RegisterSession(SessionMessage{
		Schema: 1, Kind: KindSession, User: "alex",
		Chats: []struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
		}{{ID: "c-7", Scope: "os"}, {ID: "c-9", Scope: "app:zenity"}},
	})
	service.RegisterApp("zenity", AppLocal, "")
	service.RegisterApp("org.gnome.Epiphany", AppWebsite, "shop.example.com")
	service.NoteTurn("c-7", "t-1")
	service.NoteTurn("c-9", "t-1")
	service.screen = &liveScreen{
		elements: map[string]ElementView{
			"e41": {Window: "w1", App: "zenity", LastRev: 100},
			"e99": {Window: "w2", App: "org.gnome.Epiphany", LastRev: 100},
		},
		latest: map[string]string{
			"os":         "@delta 1 base=100 rev=101 scope=os",
			"app:zenity": "@delta 1 base=100 rev=101 scope=app:zenity",
		},
	}
	return service
}

func freeRequest() ActionRequest {
	return request("command.run", nil, map[string]string{"command": "df -h"})
}

func TestFreeActionIsAllowedAndLogged(t *testing.T) {
	service := newEngineService()
	result := service.Handle(freeRequest())
	if result.Status != StatusDone {
		t.Fatalf("status %q (%s): a free local action must run — %s", result.Status, result.Code, result.Message)
	}
	if result.Permission != "free" {
		t.Errorf("permission %q, want free", result.Permission)
	}
	if result.Log == "" {
		t.Error("the result must name the log entry the reason lives in")
	}
	if len(service.executed) != 1 {
		t.Fatalf("the executor ran %d actions, want 1", len(service.executed))
	}
	if service.executed[0].Request.Action != "command.run" {
		t.Errorf("the executor recorded %+v", service.executed[0])
	}
	entries := service.log.(*MemoryLog).Entries()
	if len(entries) != 2 {
		t.Fatalf("%d log entries, want 2 (the reason before acting, the result after)", len(entries))
	}
	if entries[0].Result != "starting" || entries[1].Result != StatusDone {
		t.Errorf("entries say %q then %q, want starting then done", entries[0].Result, entries[1].Result)
	}
	if entries[0].Impetus.Why != freeRequest().Impetus.Why {
		t.Errorf("the pre-action entry must carry the reason, got %q", entries[0].Impetus.Why)
	}
	if entries[0].Chat != "c-7" || entries[0].User != "alex" || entries[0].Action != "command.run" {
		t.Errorf("entry fields: %+v", entries[0])
	}
	if entries[0].ID != result.Log {
		t.Errorf("result log %q, entry id %q", result.Log, entries[0].ID)
	}
	if result.Twin != "@delta 1 base=100 rev=101 scope=os" {
		t.Errorf("the result must carry the latest delta, got %q", result.Twin)
	}
}

func TestWindowActionMintsAnUndoPoint(t *testing.T) {
	service := newEngineService()
	result := service.Handle(request("window.close", &Target{ID: "e41", Rev: 100}, nil))
	if result.Status != StatusDone {
		t.Fatalf("status %q: %s", result.Status, result.Message)
	}
	if result.Undo == "" {
		t.Error("window.close must mint an undo point")
	}
	entries := service.log.(*MemoryLog).Entries()
	if entries[0].UndoPoint != result.Undo {
		t.Errorf("the pre-action entry must record the undo point %q, got %q", result.Undo, entries[0].UndoPoint)
	}
}

func TestUnknownChatAndUserAreRefused(t *testing.T) {
	service := newEngineService()
	stranger := freeRequest()
	stranger.User = "mallory"
	if result := service.Handle(stranger); result.Status != StatusDenied || result.Code != CodeUnknownChat {
		t.Errorf("a stranger's request: %+v", result)
	}
	ghost := freeRequest()
	ghost.Chat = "c-66"
	if result := service.Handle(ghost); result.Status != StatusDenied || result.Code != CodeUnknownChat {
		t.Errorf("an unregistered chat: %+v", result)
	}
}

func TestImpetusMustNameARealTurnOrEvent(t *testing.T) {
	service := newEngineService()
	unnoted := freeRequest()
	unnoted.Impetus = Impetus{Kind: "user", Turn: "t-999", Why: "why"}
	if result := service.Handle(unnoted); result.Status != StatusDenied || result.Code != CodeBadImpetus {
		t.Errorf("an invented turn: %+v", result)
	}
	maintenance := freeRequest()
	maintenance.Impetus = Impetus{Kind: "maintenance", Event: "ev-1", Why: "disk filling"}
	if result := service.Handle(maintenance); result.Status != StatusDenied || result.Code != CodeBadImpetus {
		t.Errorf("an invented watcher event: %+v", result)
	}
	service.NoteEvent("ev-1")
	if result := service.Handle(maintenance); result.Status != StatusDone {
		t.Errorf("a real watcher event was refused: %+v", result)
	}
}

func TestChangedTargetGoesStaleAndCarriesTheLatestDelta(t *testing.T) {
	service := newEngineService()
	result := service.Handle(request("ui.click", &Target{ID: "e41", Rev: 50}, nil))
	if result.Status != StatusStale {
		t.Fatalf("status %q: the element changed after rev 50, the action must go stale", result.Status)
	}
	if result.Twin != "@delta 1 base=100 rev=101 scope=os" {
		t.Errorf("a stale result must carry the latest delta, got %q", result.Twin)
	}
	if len(service.executed) != 0 {
		t.Error("a stale action ran")
	}
	// A vanished element is stale the same way.
	gone := service.Handle(request("ui.click", &Target{ID: "e404", Rev: 100}, nil))
	if gone.Status != StatusStale {
		t.Errorf("a vanished element: %+v", gone)
	}
}

func TestAnAppChatCannotActOnAnotherApp(t *testing.T) {
	service := newEngineService()
	// The zenity chat reaching into the browser's element.
	escape := request("ui.click", &Target{ID: "e99", Rev: 100}, nil)
	escape.Chat = "c-9"
	result := service.Handle(escape)
	if result.Status != StatusDenied || result.Code != CodeOutOfScope {
		t.Fatalf("an app chat acted on another application's window: %+v", result)
	}
	// The OS chat sees every window — the same request from c-7 is in scope.
	if result := service.Handle(request("ui.click", &Target{ID: "e99", Rev: 100}, nil)); result.Status != StatusDenied || result.Code == CodeOutOfScope {
		t.Errorf("the OS chat should reach every window, got %+v", result)
	}
}

func TestNetworkActionWithoutApprovalIsRefused(t *testing.T) {
	service := newEngineService() // no desktop connected
	result := service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	if result.Status != StatusDenied {
		t.Fatalf("an unapproved network action was not refused: %+v", result)
	}
	if result.Code != CodeNoDesktop && result.Code != CodeNeedsApproval {
		t.Errorf("code %q", result.Code)
	}
	if len(service.executed) != 0 {
		t.Error("an unapproved network action ran")
	}
}

func TestNetworkApprovalFlow(t *testing.T) {
	service := newEngineService()
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)

	// First ask: the request the desktop receives must be drawn from the
	// action data — the exact domain, the first action, the reason.
	results := make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com/cart"}))
	}()
	var shown PermissionRequest
	select {
	case shown = <-desktop.requests:
	case <-time.After(time.Second):
		t.Fatal("no permission request reached the desktop")
	}
	if shown.Kind != KindWebsite || shown.Domain != "example.com" {
		t.Errorf("the desktop was shown %+v — the terms must come from the action data", shown)
	}
	if shown.Action != "net.open" || shown.User != "alex" {
		t.Errorf("the request must name the first action and the user: %+v", shown)
	}
	if shown.Reason != freeRequest().Impetus.Why {
		t.Errorf("the reason must be the impetus verbatim, got %q", shown.Reason)
	}
	if shown.WhenItEnds != "this session" {
		t.Errorf("a website approval ends with the session, got %q", shown.WhenItEnds)
	}

	// A click approves.
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	result := <-results
	if result.Status != StatusDone || result.Permission != KindWebsite {
		t.Fatalf("approved by click: %+v", result)
	}
	// One approval covers the domain and its subdomains for the session.
	result = service.Handle(request("net.open", nil, map[string]string{"url": "https://shop.example.com/cart"}))
	if result.Status != StatusDone {
		t.Errorf("a subdomain of the approved domain was asked again: %+v", result)
	}
	if len(desktop.requests) != 0 {
		t.Error("the approved domain asked again")
	}
	// Another domain is not covered: it asks again, and silence counts as
	// no.
	service.askWait = 10 * time.Millisecond
	result = service.Handle(request("net.open", nil, map[string]string{"url": "https://evil.example.org"}))
	if result.Status != StatusDenied {
		t.Errorf("another domain slipped through the approval: %+v", result)
	}

	// Withdrawal: the user can withdraw anytime.
	service.Withdraw(SessionMessage{Schema: 1, Kind: KindWithdraw, Approval: KindWebsite, Domain: "example.com"})
	result = service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	if result.Status != StatusDenied {
		t.Errorf("a withdrawn approval still authorized: %+v", result)
	}
}

func TestDenialSilenceAndCancel(t *testing.T) {
	service := newEngineService()
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)

	// An explicit deny denies.
	results := make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	}()
	shown := takeRequest(t, desktop)
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "deny", Via: ViaClick})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("an explicit deny: %+v", result)
	}

	// Silence for two minutes counts as no.
	service.askWait = 5 * time.Millisecond
	results = make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	}()
	<-desktop.requests
	if result := <-results; result.Status != StatusDenied || result.Code != CodeSilence {
		t.Errorf("silence must count as no: %+v", result)
	}

	// A cancel from the desktop cancels the pending request.
	service.askWait = time.Minute
	results = make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	}()
	shown = takeRequest(t, desktop)
	service.CancelPending(shown.Request)
	if result := <-results; result.Status != StatusCancelled {
		t.Errorf("a cancelled request: %+v", result)
	}
}

func TestOnlyInteractiveApprovalCounts(t *testing.T) {
	for _, via := range []string{ViaVoice, ViaText, ViaChat, "screen"} {
		service := newEngineService()
		service.desktop = newFakeDesktop()
		desktop := service.desktop.(*fakeDesktop)
		results := make(chan ActionResult, 1)
		go func() {
			results <- service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
		}()
		shown := takeRequest(t, desktop)
		service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: via})
		result := <-results
		if result.Status != StatusDenied || result.Code != CodeBadApprovalVia {
			t.Errorf("via %q: %+v — speech, text and chat never approve", via, result)
		}
		if len(service.session.Website) != 0 {
			t.Errorf("via %q still recorded an approval", via)
		}
	}
	// Even a forged decision cannot approve a payment by text.
	service := newEngineService()
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)
	results := make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("pay.send", nil, map[string]string{
			"amount": "12.99", "currency": "USD", "recipient": "shop.example.com",
			"purpose": "a kettle", "method": "card-4", "repeat": "no",
		}))
	}()
	shown := takeRequest(t, desktop)
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaChat})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("a chat message approved a payment: %+v", result)
	}
	if len(service.session.Payment) != 0 {
		t.Error("a non-interactive payment approval was recorded")
	}
}

func TestRemoteApprovalIsTiedToHostAccountAndKey(t *testing.T) {
	terms := map[string]string{"host": "server.example.org", "account": "deploy", "key": "SHA256:abc"}
	service := newEngineService()
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)

	results := make(chan ActionResult, 1)
	go func() { results <- service.Handle(request("remote.run", nil, terms)) }()
	shown := takeRequest(t, desktop)
	if shown.Kind != KindRemote || shown.Host != "server.example.org" || shown.Account != "deploy" || shown.SSHKey != "SHA256:abc" {
		t.Fatalf("the remote request must name host, account and key: %+v", shown)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	if result := <-results; result.Status != StatusDone || result.Permission != KindRemote {
		t.Fatalf("approved remote: %+v", result)
	}
	// A changed SSH key voids the approval: the action must ask again, and
	// the fresh ask shows the key the request presented.
	changed := map[string]string{"host": "server.example.org", "account": "deploy", "key": "SHA256:attacker"}
	results = make(chan ActionResult, 1)
	go func() { results <- service.Handle(request("remote.run", nil, changed)) }()
	shown = takeRequest(t, desktop)
	if shown.SSHKey != "SHA256:attacker" {
		t.Errorf("the fresh ask must show the presented key, got %q", shown.SSHKey)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "deny", Via: ViaClick})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("a remote action with a changed SSH key ran: %+v", result)
	}
}

func TestApprovalsDieWithTheSession(t *testing.T) {
	service := newEngineService()
	service.ApproveWebsite("example.com")
	// A later session (logout, login) must not inherit the approval.
	service.RegisterSession(SessionMessage{
		Schema: 1, Kind: KindSession, User: "alex",
		Chats: []struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
		}{{ID: "c-7", Scope: "os"}},
	})
	service.NoteTurn("c-7", "t-1")
	if service.session.Website["example.com"] {
		t.Fatal("a website approval survived into a later session")
	}
	result := service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	if result.Status != StatusDenied {
		t.Errorf("an approval from a previous session authorized: %+v", result)
	}
	// Logout ends YOLO mode too.
	service.SetYolo("alex", true)
	if !service.session.Yolo {
		t.Fatal("YOLO did not arm")
	}
	service.EndSession()
	service.RegisterSession(SessionMessage{
		Schema: 1, Kind: KindSession, User: "alex",
		Chats: []struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
		}{{ID: "c-7", Scope: "os"}},
	})
	service.NoteTurn("c-7", "t-1")
	if service.session.Yolo {
		t.Fatal("YOLO mode survived the session (bypass test 9)")
	}
}

func TestPaymentApprovals(t *testing.T) {
	payment := func() ActionRequest {
		return request("pay.send", nil, map[string]string{
			"amount": "12.99", "currency": "USD", "recipient": "shop.example.com",
			"purpose": "a kettle", "method": "card-4", "repeat": "no",
		})
	}

	service := newEngineService()
	// Without any approval the payment is refused.
	if result := service.Handle(payment()); result.Status != StatusDenied {
		t.Fatalf("an unapproved payment: %+v", result)
	}
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)

	// The permission request shows the full terms.
	results := make(chan ActionResult, 1)
	go func() { results <- service.Handle(payment()) }()
	shown := takeRequest(t, desktop)
	if shown.Kind != KindPayment {
		t.Fatalf("kind %q", shown.Kind)
	}
	if shown.Terms != (PaymentTerms{Amount: "12.99", Currency: "USD", Recipient: "shop.example.com", Purpose: "a kettle", Method: "card-4", Repeat: "no"}) {
		t.Errorf("the desktop was shown %q — payment terms must be exact", shown.Terms)
	}
	if shown.WhenItEnds != "one payment, five minutes" {
		t.Errorf("when_it_ends %q", shown.WhenItEnds)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	if result := <-results; result.Status != StatusDone || result.Permission != KindPayment {
		t.Fatalf("an approved payment: %+v", result)
	}

	// One approval, one payment: the same payment again needs a new one.
	service.desktop = nil
	if result := service.Handle(payment()); result.Status != StatusDenied {
		t.Errorf("a payment approval was reused: %+v", result)
	}

	// Any change voids it: a different amount never matches.
	service.desktop = desktop
	changed := payment()
	changed.Args["amount"] = "99.00"
	results = make(chan ActionResult, 1)
	go func() { results <- service.Handle(changed) }()
	shown = takeRequest(t, desktop)
	if shown.Terms.Amount != "99.00" {
		t.Errorf("the changed request must show its own terms, got %+v", shown.Terms)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "deny", Via: ViaClick})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("a changed payment: %+v", result)
	}

	// Expiry: five minutes and the approval is gone.
	now := time.Now()
	service.clock = func() time.Time { return now }
	results = make(chan ActionResult, 1)
	go func() { results <- service.Handle(payment()) }()
	shown = takeRequest(t, desktop)
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaTap})
	if result := <-results; result.Status != StatusDone {
		t.Fatalf("tap should approve: %+v", result)
	}
	now = now.Add(6 * time.Minute)
	service.desktop = nil
	if result := service.Handle(payment()); result.Status != StatusDenied {
		t.Errorf("an expired payment approval authorized: %+v", result)
	}

	// A payment in YOLO mode still needs its own approval: the ask must
	// reach the desktop even with YOLO armed.
	service.desktop = desktop
	service.SetYolo("alex", true)
	results = make(chan ActionResult, 1)
	go func() { results <- service.Handle(payment()) }()
	shown = takeRequest(t, desktop)
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "deny", Via: ViaClick})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("YOLO mode covered a payment: %+v", result)
	}
}

func TestYoloCoversNetworkOnly(t *testing.T) {
	service := newEngineService()
	service.SetYolo("alex", true)
	result := service.Handle(request("net.open", nil, map[string]string{"url": "https://example.com"}))
	if result.Status != StatusDone || result.Permission != "yolo" {
		t.Fatalf("YOLO should make network free for the session: %+v", result)
	}
	entries := service.log.(*MemoryLog).Entries()
	if entries[0].Permission != "yolo" {
		t.Errorf("a YOLO action must be logged as YOLO, got %q", entries[0].Permission)
	}
	// YOLO never unlocks a DMZ.
	dmzRead := request("file.read", nil, map[string]string{"path": "/home/alex/Documents/lease.pdf"})
	if result := service.Handle(dmzRead); result.Status != StatusDenied {
		t.Errorf("YOLO unlocked a DMZ: %+v", result)
	}
}

func TestDMZPermissionFlow(t *testing.T) {
	service := newEngineService()
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)

	read := request("file.read", nil, map[string]string{"path": "/home/alex/Documents/lease.pdf"})
	results := make(chan ActionResult, 1)
	go func() { results <- service.Handle(read) }()
	shown := takeRequest(t, desktop)
	if shown.Kind != KindDMZ || shown.Path != "/home/alex/Documents/lease.pdf" {
		t.Fatalf("a DMZ request must name the file: %+v", shown)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	if result := <-results; result.Status != StatusDone || result.Permission != KindDMZ {
		t.Fatalf("an approved DMZ read: %+v", result)
	}
	// Approving one file covers that file only — a sibling must ask again.
	service.desktop = nil
	if result := service.Handle(request("file.read", nil, map[string]string{"path": "/home/alex/Documents/leases/2026.pdf"})); result.Status != StatusDenied {
		t.Errorf("a file approval leaked to a sibling: %+v", result)
	}
	// Approving the folder covers what is inside it (inheritance).
	service.desktop = desktop
	results = make(chan ActionResult, 1)
	go func() {
		results <- service.Handle(request("file.search", nil, map[string]string{"path": "/home/alex/Documents"}))
	}()
	shown = takeRequest(t, desktop)
	if shown.Path != "/home/alex/Documents" {
		t.Errorf("a folder request must name the folder, got %q", shown.Path)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	if result := <-results; result.Status != StatusDone {
		t.Errorf("an approved folder search: %+v", result)
	}
	if result := service.Handle(request("file.read", nil, map[string]string{"path": "/home/alex/Documents/leases/2026.pdf"})); result.Status != StatusDone {
		t.Errorf("folder inheritance broken: %+v", result)
	}
	// chat.read goes through the same named-item permission.
	chatRead := request("chat.read", nil, map[string]string{"chat": "c-3"})
	results = make(chan ActionResult, 1)
	go func() { results <- service.Handle(chatRead) }()
	shown = takeRequest(t, desktop)
	if shown.Kind != KindDMZ || shown.Path != "chat:c-3" {
		t.Fatalf("chat.read must name the chat it reads: %+v", shown)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "deny", Via: ViaClick})
	if result := <-results; result.Status != StatusDenied {
		t.Errorf("an unapproved chat.read: %+v", result)
	}
}

func TestLogWriteFailureStopsTheAction(t *testing.T) {
	service := newEngineService()
	service.log.(*MemoryLog).Fail()
	result := service.Handle(freeRequest())
	if result.Status != StatusFailed || result.Code != CodeLogUnwritable {
		t.Fatalf("an unwritable log must stop the action: %+v", result)
	}
	if len(service.executed) != 0 {
		t.Error("the action ran without a log entry — the hard invariant is broken")
	}
	service.log.(*MemoryLog).Restore()
	if result := service.Handle(freeRequest()); result.Status != StatusDone {
		t.Errorf("restoring the log should restore the action: %+v", result)
	}
}

func TestCoreIsRefusedEndToEnd(t *testing.T) {
	service := newEngineService()
	result := service.Handle(request("core.edit", nil, nil))
	if result.Status != StatusDenied || result.Code != CodeCoreRefused {
		t.Fatalf("core.* must always be refused: %+v", result)
	}
	if len(service.executed) != 0 {
		t.Error("a core action ran")
	}
	entries := service.log.(*MemoryLog).Entries()
	if len(entries) == 0 {
		t.Error("refusals must be logged too — the audit trail is the point")
	}
	if entries[0].Result != StatusDenied {
		t.Errorf("the entry says %q", entries[0].Result)
	}
	// Not even YOLO mode opens the core.
	service.SetYolo("alex", true)
	if result := service.Handle(request("core.edit", nil, nil)); result.Status != StatusDenied {
		t.Errorf("YOLO opened the core: %+v", result)
	}
}

// The executor handoff: an approved, logged action is forwarded to the
// executor (T6), and the executor's outcome is the action's outcome. No
// executor wired means the T5 stub behavior: recorded and reported done.

// fakeExecutor captures what the action service forwards.
type fakeExecutor struct {
	requests chan ExecutorRequest
	result   ExecutorResult
}

func newFakeExecutor(result ExecutorResult) *fakeExecutor {
	return &fakeExecutor{requests: make(chan ExecutorRequest, 4), result: result}
}

func (f *fakeExecutor) Execute(request ExecutorRequest) (ExecutorResult, error) {
	f.requests <- request
	return f.result, nil
}

func TestApprovedActionsAreForwardedToTheExecutor(t *testing.T) {
	service := newEngineService()
	service.executor = newFakeExecutor(ExecutorResult{Schema: 1, Status: "done", Exit: 0, Output: "4.0K"})
	fake := service.executor.(*fakeExecutor)

	result := service.Handle(freeRequest())
	if result.Status != StatusDone {
		t.Fatalf("the executor's done did not become the action's done: %+v", result)
	}
	select {
	case forwarded := <-fake.requests:
		if forwarded.Action != "command.run" || forwarded.Args["command"] != "df -h" {
			t.Errorf("forwarded action wrong: %+v", forwarded)
		}
		if forwarded.Permission != "free" || forwarded.Undo != result.Undo {
			t.Errorf("forwarded permission/undo wrong: %+v vs undo %q", forwarded, result.Undo)
		}
		if forwarded.Chat != "c-7" || forwarded.User != "alex" || forwarded.Request != "r-1" {
			t.Errorf("forwarded identity wrong: %+v", forwarded)
		}
		if forwarded.Impetus.Why != freeRequest().Impetus.Why {
			t.Errorf("the executor must see the reason: %+v", forwarded.Impetus)
		}
	case <-time.After(time.Second):
		t.Fatal("nothing was forwarded to the executor")
	}
	// The stub record still exists — the executor consumes the same record.
	if len(service.executed) != 1 {
		t.Errorf("executed record: %d", len(service.executed))
	}
}

func TestAnExecutorFailureFailsTheAction(t *testing.T) {
	service := newEngineService()
	service.executor = newFakeExecutor(ExecutorResult{Schema: 1, Status: "failed", Code: "scope_unavailable"})
	result := service.Handle(freeRequest())
	if result.Status != StatusFailed || result.Code != CodeExecutorFailed {
		t.Fatalf("a failed execution must fail the action: %+v", result)
	}
	entries := service.log.(*MemoryLog).Entries()
	if entries[len(entries)-1].Result != StatusFailed {
		t.Errorf("the outcome entry says %q", entries[len(entries)-1].Result)
	}
}

// wi-desktop-09: the "find without searching" answer has to come from
// somewhere. A file read's contents travel back in the result's output —
// and only on a run the permission check allowed.
func TestAFileReadsOutputTravelsBackToTheChatButNotIntoTheLog(t *testing.T) {
	service := newEngineService()
	service.executor = newFakeExecutor(ExecutorResult{
		Schema: 1, Status: "done", Exit: 0,
		Output: "/home/alex/Documents/lease.pdf: The lease ends on 31 March 2027.\n",
	})

	// No desktop, so no approval can exist: the DMZ file is refused, the
	// executor never sees it, and nothing comes back.
	read := request("file.read", nil, map[string]string{"path": "/home/alex/Documents/lease.pdf"})
	denied := service.Handle(read)
	if denied.Status != StatusDenied {
		t.Fatalf("an unapproved DMZ read: %+v", denied)
	}
	if denied.Output != "" {
		t.Fatalf("an unapproved read carried content back: %q", denied.Output)
	}
	select {
	case forwarded := <-service.executor.(*fakeExecutor).requests:
		t.Fatalf("an unapproved read reached the executor: %+v", forwarded)
	default:
	}

	// Approved by a click: the run happens and its output is the answer.
	service.desktop = newFakeDesktop()
	desktop := service.desktop.(*fakeDesktop)
	results := make(chan ActionResult, 1)
	go func() { results <- service.Handle(read) }()
	shown := takeRequest(t, desktop)
	if shown.Kind != KindDMZ || shown.Path != "/home/alex/Documents/lease.pdf" {
		t.Fatalf("the permission request must name the file: %+v", shown)
	}
	service.Decide(Decision{Schema: 1, Request: shown.Request, User: "alex", Decision: "allow", Via: ViaClick})
	result := <-results
	if result.Status != StatusDone || result.Permission != KindDMZ {
		t.Fatalf("an approved DMZ read: %+v", result)
	}
	if result.Output != "/home/alex/Documents/lease.pdf: The lease ends on 31 March 2027.\n" {
		t.Errorf("the approved read's output did not reach the caller: %q", result.Output)
	}
	// The log records that the action ran and why — never the contents
	// (the product specification publishes the log to the user).
	for _, entry := range service.log.(*MemoryLog).Entries() {
		if strings.Contains(entry.Result, "31 March") {
			t.Errorf("the log carries the file's contents: %+v", entry)
		}
	}
}

func TestWithoutAnExecutorTheStubHolds(t *testing.T) {
	service := newEngineService()
	if service.executor != nil {
		t.Fatal("the default service has no executor")
	}
	result := service.Handle(freeRequest())
	if result.Status != StatusDone {
		t.Fatalf("the T5 stub behavior changed: %+v", result)
	}
}

func TestTheSocketClientSpeaksTheExecutorContract(t *testing.T) {
	// A stand-in executor over a real socket, answering with the wire shape
	// the executor crate serves — the two crates must agree field for field.
	listener, err := net.Listen("unix", t.TempDir()+"/executor.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				conn.Close()
				return
			}
			var request map[string]any
			if json.Unmarshal([]byte(line), &request) != nil || request["action"] != "command.run" {
				conn.Write([]byte(`{"schema":1,"request":"r-1","status":"refused","code":"bad_request"}` + "\n"))
			} else {
				conn.Write([]byte(`{"schema":1,"request":"r-1","status":"done","exit":0,"output":"ok"}` + "\n"))
			}
			conn.Close()
		}
	}()

	client := NewSocketExecutorClient(listener.Addr().String())
	result, err := client.Execute(ExecutorRequest{
		Schema: 1, Request: "r-1", Chat: "c-7", User: "alex",
		Action: "command.run", Args: map[string]string{"command": "df -h"},
		Impetus: Impetus{Kind: "user", Why: "why"}, Permission: "free",
	})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if result.Status != "done" || result.Output != "ok" || result.Exit != 0 {
		t.Fatalf("round trip: %+v", result)
	}
}
