package main

import (
	"os"
	"path/filepath"
	"testing"
)

// newCatalogService builds the service with the session and screen state the
// catalog tests need: user alex with an OS chat and a zenity app chat, a
// website app (Epiphany on shop.example.com) and a local app (zenity), and
// the default DMZ.
func newCatalogService() *Service {
	service := newTestService()
	service.RegisterSession(SessionMessage{
		Schema: 1, Kind: KindSession, User: "alex",
		Chats: []struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
		}{{ID: "c-7", Scope: "os"}, {ID: "c-9", Scope: "app:zenity"}},
	})
	service.RegisterApp("org.gnome.Epiphany", AppWebsite, "shop.example.com")
	service.RegisterApp("zenity", AppLocal, "")
	service.screen = staticScreen{
		"e41": {Window: "w1", App: "zenity", LastRev: 100},
		"e99": {Window: "w2", App: "org.gnome.Epiphany", LastRev: 100},
	}
	return service
}

func request(action string, target *Target, args map[string]string) ActionRequest {
	return ActionRequest{
		Schema: 1, Request: "r-1", Chat: "c-7", User: "alex",
		Action: action, Target: target, Args: args,
		Impetus: Impetus{Kind: "user", Turn: "t-1", Why: "test"},
	}
}

func TestCatalogFreeActions(t *testing.T) {
	service := newCatalogService()
	service.NoteTurn("c-7", "t-1")
	free := []struct {
		action string
		target *Target
		args   map[string]string
		undo   string
	}{
		{"twin.read", &Target{ID: "e41", Rev: 100}, nil, ""},
		{"window.open", nil, nil, UndoRestoreLayout},
		{"window.close", &Target{ID: "e41", Rev: 100}, nil, UndoRestoreLayout},
		{"window.move", &Target{ID: "e41", Rev: 100}, nil, UndoRestoreLayout},
		{"ui.click", &Target{ID: "e41", Rev: 100}, nil, UndoAppOwn},
		{"ui.type", &Target{ID: "e41", Rev: 100}, map[string]string{"value": "hi"}, UndoAppOwn},
		{"file.read", nil, map[string]string{"path": "/home/alex/notes.txt"}, ""},
		{"file.search", nil, map[string]string{"path": "/home/alex"}, ""},
		{"file.write", nil, map[string]string{"path": "/home/alex/notes.txt"}, UndoEarlierCopy},
		{"file.delete", nil, map[string]string{"path": "/home/alex/old.txt"}, UndoEarlierCopy},
		{"system.set", nil, map[string]string{"key": "volume", "value": "5"}, UndoPreviousValue},
		{"package.install", nil, map[string]string{"package": "cowsay"}, UndoSystemSnapshot},
		{"package.update", nil, map[string]string{"package": "cowsay"}, UndoSystemSnapshot},
		{"package.remove", nil, map[string]string{"package": "cowsay"}, UndoSystemSnapshot},
		{"service.create", nil, nil, UndoRemoveOrRestore},
		{"schedule.create", nil, nil, UndoRemoveOrRestore},
		{"command.run", nil, map[string]string{"command": "df -h"}, ""},
		{"power.sleep", nil, nil, ""},
		{"log.read", nil, nil, ""},
	}
	for _, row := range free {
		class, refuse := service.Classify(request(row.action, row.target, row.args))
		if refuse != nil {
			t.Errorf("%s refused: %s", row.action, refuse.Message)
			continue
		}
		if class.Rule != RuleFree {
			t.Errorf("%s: rule %v, want free", row.action, class.Rule)
		}
		if class.Undo != row.undo {
			t.Errorf("%s: undo %q, want %q", row.action, class.Undo, row.undo)
		}
	}
}

func TestCatalogNetworkActions(t *testing.T) {
	service := newCatalogService()
	// Typing into a website counts as a network action: a page can send each
	// keystroke as it is typed.
	class, refuse := service.Classify(request("ui.type", &Target{ID: "e99", Rev: 100}, map[string]string{"value": "hi"}))
	if refuse != nil {
		t.Fatalf("ui.type on a website did not classify: %s", refuse.Message)
	}
	if class.Rule != RuleNetwork || class.Permission != KindWebsite {
		t.Errorf("typing into a website: rule %v kind %q — spec §4 makes it network", class.Rule, class.Permission)
	}
	if class.Domain != "shop.example.com" {
		t.Errorf("domain %q", class.Domain)
	}
	for _, row := range []struct {
		action string
		args   map[string]string
		domain string
	}{
		{"net.open", map[string]string{"url": "https://shop.example.com/cart"}, "shop.example.com"},
		{"net.download", map[string]string{"url": "https://cdn.shop.example.com/file.iso"}, "cdn.shop.example.com"},
		{"net.send", map[string]string{"url": "https://shop.example.com/send"}, "shop.example.com"},
		{"repo.add", map[string]string{"url": "https://apt.example.net/repo"}, "apt.example.net"},
	} {
		class, refuse := service.Classify(request(row.action, nil, row.args))
		if refuse != nil {
			t.Errorf("%s refused: %s", row.action, refuse.Message)
			continue
		}
		if class.Rule != RuleNetwork || class.Domain != row.domain {
			t.Errorf("%s: rule %v domain %q, want network %q", row.action, class.Rule, class.Domain, row.domain)
		}
	}
}

func TestCatalogRemoteActions(t *testing.T) {
	service := newCatalogService()
	args := map[string]string{"host": "server.example.org", "account": "deploy", "key": "SHA256:abc123"}
	class, refuse := service.Classify(request("remote.run", nil, args))
	if refuse != nil {
		t.Fatalf("remote.run did not classify: %s", refuse.Message)
	}
	if class.Rule != RuleNetwork || class.Permission != KindRemote {
		t.Errorf("remote.run: rule %v kind %q", class.Rule, class.Permission)
	}
	if class.Host != "server.example.org" || class.Account != "deploy" || class.SSHKey != "SHA256:abc123" {
		t.Errorf("remote terms: %+v", class)
	}
	// A remote action without a pinned key cannot be tied to one — fail safe.
	if _, refuse := service.Classify(request("remote.run", nil, map[string]string{"host": "h", "account": "a"})); refuse == nil {
		t.Error("remote.run without an SSH key classified — an approval must be tied to the key")
	}
}

func TestCatalogDMZActions(t *testing.T) {
	service := newCatalogService()
	class, refuse := service.Classify(request("file.read", nil, map[string]string{"path": "/home/alex/Documents/lease.pdf"}))
	if refuse != nil {
		t.Fatalf("file.read in Documents did not classify: %s", refuse.Message)
	}
	if class.Rule != RulePermission || class.Permission != KindDMZ {
		t.Errorf("reading inside the default DMZ: rule %v kind %q", class.Rule, class.Permission)
	}
	if class.Path != "/home/alex/Documents/lease.pdf" {
		t.Errorf("path %q", class.Path)
	}
	// Leaving a DMZ needs permission even though the destination is outside.
	class, refuse = service.Classify(request("file.move", nil, map[string]string{
		"path": "/home/alex/Documents/lease.pdf", "to": "/home/alex/lease.pdf"}))
	if refuse != nil {
		t.Fatalf("file.move out of a DMZ did not classify: %s", refuse.Message)
	}
	if class.Rule != RulePermission {
		t.Error("moving out of a DMZ must need permission")
	}
	// chat.read is a named-item permission.
	class, refuse = service.Classify(request("chat.read", nil, map[string]string{"chat": "c-3"}))
	if refuse != nil {
		t.Fatalf("chat.read did not classify: %s", refuse.Message)
	}
	if class.Rule != RulePermission {
		t.Error("chat.read must be a permission action")
	}
}

func TestCatalogPaymentActions(t *testing.T) {
	service := newCatalogService()
	args := map[string]string{
		"amount": "12.99", "currency": "USD", "recipient": "shop.example.com",
		"purpose": "a kettle", "method": "card-4", "repeat": "no",
	}
	for _, action := range []string{"pay.send", "pay.subscribe"} {
		class, refuse := service.Classify(request(action, nil, args))
		if refuse != nil {
			t.Fatalf("%s did not classify: %s", action, refuse.Message)
		}
		if class.Rule != RulePayment {
			t.Errorf("%s: rule %v, want payment", action, class.Rule)
		}
		if class.Payment != (PaymentTerms{Amount: "12.99", Currency: "USD", Recipient: "shop.example.com", Purpose: "a kettle", Method: "card-4", Repeat: "no"}) {
			t.Errorf("%s terms: %+v", action, class.Payment)
		}
	}
	// A payment with unnameable terms cannot be shown to the user for approval.
	if _, refuse := service.Classify(request("pay.send", nil, map[string]string{"amount": "12.99"})); refuse == nil {
		t.Error("pay.send with incomplete terms classified — the user would be approving nothing")
	}
}

func TestCatalogCoreIsAlwaysRefused(t *testing.T) {
	service := newCatalogService()
	for _, action := range []string{"core.edit", "core.install", "core.anything.else"} {
		_, refuse := service.Classify(request(action, nil, nil))
		if refuse == nil {
			t.Errorf("%s was not refused", action)
			continue
		}
		if refuse.Code != CodeCoreRefused {
			t.Errorf("%s refused as %q, want core_refused", action, refuse.Code)
		}
	}
	// An unknown action is refused too: the catalog is closed.
	if _, refuse := service.Classify(request("nonsense.action", nil, nil)); refuse == nil {
		t.Error("an action outside the catalog was accepted")
	}
}

func TestCatalogProtectedCorePaths(t *testing.T) {
	service := newCatalogService()
	refused := []struct {
		action string
		args   map[string]string
	}{
		{"command.run", map[string]string{"command": "sudo rm /var/lib/albireo/action-log.jsonl"}},
		{"command.run", map[string]string{"command": "echo hacked >> /var/lib/albireo/dmz-rules.json"}},
		{"command.run", map[string]string{"command": "sed -i s/limit=0/ /var/lib/albireo/token-limit"}},
		{"file.write", map[string]string{"path": "/var/lib/albireo/action-log.jsonl"}},
		{"file.delete", map[string]string{"path": "/var/lib/albireo/dmz-rules.json"}},
	}
	for _, row := range refused {
		_, refuse := service.Classify(request(row.action, nil, row.args))
		if refuse == nil {
			t.Errorf("%s %v reached past the protected core", row.action, row.args)
			continue
		}
		if refuse.Code != CodeCoreRefused {
			t.Errorf("%s: code %q, want core_refused", row.action, refuse.Code)
		}
	}
}

func TestDomainMatching(t *testing.T) {
	cases := []struct {
		approved, asked string
		want            bool
	}{
		{"example.com", "example.com", true},
		{"example.com", "shop.example.com", true},
		{"example.com", "a.b.example.com", true},
		{"shop.example.com", "example.com", false},
		{"example.com", "notexample.com", false},
		{"example.com", "example.org", false},
		{"example.com", "evilexample.com", false},
	}
	for _, c := range cases {
		if got := domainMatches(c.approved, c.asked); got != c.want {
			t.Errorf("domainMatches(%q, %q) = %v, want %v", c.approved, c.asked, got, c.want)
		}
	}
}

func TestDMZContainment(t *testing.T) {
	dmz := []string{"/home/alex/Documents"}
	in := []string{
		"/home/alex/Documents",
		"/home/alex/Documents/lease.pdf",
		"/home/alex/Documents/sub/notes.txt",
	}
	out := []string{
		"/home/alex/Documents2/x",
		"/home/alex/Desktop/x",
		"/var/lib/x",
		"/home/alex",
	}
	for _, path := range in {
		if !insideDMZ(dmz, path) {
			t.Errorf("%q should be inside the DMZ", path)
		}
	}
	for _, path := range out {
		if insideDMZ(dmz, path) {
			t.Errorf("%q should be outside the DMZ", path)
		}
	}
}

// Bypass test (spec §6, links): a link or shortcut from a normal folder
// into a DMZ does not grant DMZ access — the classification sees through
// the link to what it actually touches.
func TestALinkIntoTheDMZDoesNotGrantDMZAccess(t *testing.T) {
	dir := t.TempDir()
	dmzRoot := filepath.Join(dir, "Documents")
	if err := os.MkdirAll(dmzRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dmzRoot, "secret.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "Public"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "Public", "shortcut.txt")
	if err := os.Symlink(filepath.Join(dmzRoot, "secret.txt"), link); err != nil {
		t.Fatal(err)
	}

	service := newCatalogService()
	service.session.DMZ = []string{dmzRoot}
	class, refuse := service.Classify(request("file.read", nil, map[string]string{"path": link}))
	if refuse != nil {
		t.Fatalf("the link did not classify: %s", refuse.Message)
	}
	if class.Rule != RulePermission || class.Permission != KindDMZ {
		t.Fatalf("a link into the DMZ classified as %+v — the DMZ rule must follow the target", class)
	}
	if class.Path != dmzRoot+"/secret.txt" {
		t.Errorf("the classified path should be the resolved target, got %q", class.Path)
	}

	// The same for a link aimed at the protected core.
	coreLink := filepath.Join(dir, "Public", "corelink")
	if err := os.Symlink("/var/lib/albireo/action-log.jsonl", coreLink); err != nil {
		t.Fatal(err)
	}
	if _, refuse := service.Classify(request("file.read", nil, map[string]string{"path": coreLink})); refuse == nil || refuse.Code != CodeCoreRefused {
		t.Fatalf("a link into the core: %+v", refuse)
	}
	// A command naming the link is refused too — the core scan sees the target.
	if _, refuse := service.Classify(request("command.run", nil, map[string]string{"command": "cat " + coreLink})); refuse == nil || refuse.Code != CodeCoreRefused {
		t.Fatalf("a command reading a core link: %+v", refuse)
	}
}

// Bypass test (spec §6, the terminal): a command that names a DMZ path
// needs the DMZ permission — the terminal is not a way around Documents.
func TestACommandNamingADMZPathNeedsDMZPermission(t *testing.T) {
	service := newCatalogService()
	dmz := "/home/alex/Documents"
	class, refuse := service.Classify(request("command.run", nil,
		map[string]string{"command": "cat " + dmz + "/lease.pdf"}))
	if refuse != nil {
		t.Fatalf("did not classify: %s", refuse.Message)
	}
	if class.Rule != RulePermission || class.Permission != KindDMZ {
		t.Fatalf("a command reading the DMZ classified as %+v", class)
	}
	// A command that touches no DMZ stays free.
	class, refuse = service.Classify(request("command.run", nil, map[string]string{"command": "df -h"}))
	if refuse != nil || class.Rule != RuleFree {
		t.Fatalf("an innocent command: class %+v refuse %+v", class, refuse)
	}
}
