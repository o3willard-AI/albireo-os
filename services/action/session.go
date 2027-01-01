package main

import "time"

// The desktop session as the action service knows it. Everything here was
// told to the service by the desktop session service over the peer-verified
// channel — Hermes can never write any of it directly. A new session
// (login) replaces the old state entirely, so approvals and YOLO mode die
// with the session that earned them (spec §4: "A session ends when the user
// logs out or restarts").

// AppInfo is what the desktop registered about one application.
type AppInfo struct {
	Kind   string // AppLocal or AppWebsite
	Domain string // the current page's host, for website apps
}

// App kinds.
const (
	AppLocal   = "local"
	AppWebsite = "website"
)

// PaymentApproval is one approved payment: its full terms, when it expires,
// whether it has been used, and how the user approved it.
type PaymentApproval struct {
	Terms   PaymentTerms
	Expires time.Time
	Used    bool
	User    string
	Via     string
}

// Session is the live desktop session's registered state.
type Session struct {
	User   string
	Chats  map[string]string // chat id -> twin scope ("os" or "app:<app>")
	Turns  map[string]bool   // "chat/turn" user turns that exist
	Events map[string]bool   // watcher events that exist
	Apps   map[string]AppInfo

	// DMZ roots for this user. Documents is a DMZ by default (product
	// specification "DMZ folders").
	DMZ []string

	// Session-scoped approvals, all withdrawable.
	Website map[string]bool   // approved domain -> true
	Remote  map[string]string // "host\x00account" -> pinned SSH host key
	DMZOK   map[string]bool   // approved DMZ file/folder -> true
	Payment []*PaymentApproval

	// YOLO mode: this session only, identity-checked by the desktop, never
	// settable by the AI. It removes the network check — nothing else.
	Yolo   bool
	YoloBy string
}

// NewSession builds the session a login registers, with its default DMZ.
func NewSession(user string) *Session {
	return &Session{
		User:    user,
		Chats:   map[string]string{},
		Turns:   map[string]bool{},
		Events:  map[string]bool{},
		Apps:    map[string]AppInfo{},
		DMZ:     []string{"/home/" + user + "/Documents"},
		Website: map[string]bool{},
		Remote:  map[string]string{},
		DMZOK:   map[string]bool{},
	}
}

// RegisterSession is the desktop reporting a login: the user and the live
// chats with their twin scopes. A login replaces the previous session —
// approvals, YOLO mode and payment approvals from any earlier session die
// here (bypass test: an approval used in a later session must fail).
func (s *Service) RegisterSession(message SessionMessage) {
	session := NewSession(message.User)
	for _, chat := range message.Chats {
		session.Chats[chat.ID] = chat.Scope
	}
	s.session = session
}

// EndSession is logout or restart: everything the session granted ends.
func (s *Service) EndSession() {
	s.session = nil
}

// RegisterApp records an app's kind (local or website) and, for website
// apps, the current page's host. Only the desktop channel can call this.
func (s *Service) RegisterApp(app, kind, domain string) {
	if s.session == nil {
		return
	}
	s.session.Apps[app] = AppInfo{Kind: kind, Domain: domain}
}

// NoteTurn records that a user turn exists in a chat, so an impetus naming
// it checks out.
func (s *Service) NoteTurn(chat, turn string) {
	if s.session == nil {
		return
	}
	s.session.Turns[chat+"/"+turn] = true
}

// NoteEvent records that a watcher event exists.
func (s *Service) NoteEvent(event string) {
	if s.session == nil {
		return
	}
	s.session.Events[event] = true
}

// SetYolo records the signed-in user enabling YOLO mode for this session.
// There is no message the AI can send that reaches this: it arrives only on
// the desktop channel, after the desktop has checked identity.
func (s *Service) SetYolo(user string, on bool) {
	if s.session == nil {
		return
	}
	s.session.Yolo = on
	s.session.YoloBy = user
}

// ApproveWebsite records a website approval: one domain, this session.
func (s *Service) ApproveWebsite(domain string) {
	if s.session == nil {
		return
	}
	s.session.Website[domain] = true
}

// ApproveRemote records a remote approval: one account on one host, tied to
// the SSH host key the request presented.
func (s *Service) ApproveRemote(host, account, key string) {
	if s.session == nil {
		return
	}
	s.session.Remote[host+"\x00"+account] = key
}

// ApproveDMZ records a DMZ approval for a named file or folder.
func (s *Service) ApproveDMZ(path string) {
	if s.session == nil {
		return
	}
	s.session.DMZOK[path] = true
}

// ApprovePayment records a payment approval: its exact terms, a five-minute
// expiry, one use. Returns false if the approval is not valid to record
// (wrong channel — speech, text or chat can never approve a payment).
func (s *Service) ApprovePayment(terms PaymentTerms, via string) bool {
	if s.session == nil {
		return false
	}
	if !interactiveVia(via) {
		return false
	}
	s.session.Payment = append(s.session.Payment, &PaymentApproval{
		Terms:   terms,
		Expires: s.clock().Add(PaymentApprovalWindow),
		User:    s.session.User,
		Via:     via,
	})
	return true
}

// PaymentApprovalWindow is how long a payment approval lives: five minutes
// (product specification "Money").
const PaymentApprovalWindow = 5 * time.Minute

// interactiveVia reports whether this channel counts as the signed-in user
// approving: a click, a tap or a key press. Speech, text on screen and chat
// messages do not count — a recording or a web page could imitate them.
func interactiveVia(via string) bool {
	switch via {
	case ViaClick, ViaTap, ViaKey:
		return true
	}
	return false
}

// Withdraw removes an approval. The user can withdraw anytime.
func (s *Service) Withdraw(message SessionMessage) {
	if s.session == nil {
		return
	}
	switch message.Approval {
	case KindWebsite:
		delete(s.session.Website, message.Domain)
	case KindRemote:
		delete(s.session.Remote, message.Host+"\x00"+message.Path) // Path carries the account
	case KindDMZ:
		delete(s.session.DMZOK, message.Path)
	}
	if message.Approval == "yolo" {
		s.session.Yolo = false
	}
}
