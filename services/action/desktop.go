package main

// The desktop channel (technical specification §3 rows "Action service ->
// Desktop: Permission request" and "Desktop -> Action service: Decision").
// Every message on this channel is discriminated by `kind`; the channel is
// reachable only by the desktop service's account, verified per connection
// by peer credentials — speech, chat text and web pages cannot arrive here.

// PermissionRequest is what the service sends the desktop when an action
// needs approval. Every term is drawn from the action data itself: the
// desktop renders the structured fields, so the AI cannot reword what the
// user is approving (spec §4 "What a permission request shows").
type PermissionRequest struct {
	Schema     int          `json:"schema"`
	Request    string       `json:"request"`
	Kind       string       `json:"kind"` // website | remote | dmz | payment
	User       string       `json:"user"`
	Action     string       `json:"action"`
	Terms      PaymentTerms `json:"terms,omitempty"`
	Domain     string       `json:"domain,omitempty"`
	Host       string       `json:"host,omitempty"`
	Account    string       `json:"account,omitempty"`
	SSHKey     string       `json:"ssh_key,omitempty"`
	Path       string       `json:"path,omitempty"`
	Reason     string       `json:"reason"` // the impetus, verbatim
	WhenItEnds string       `json:"when_it_ends"`
}

// PaymentTerms is the full set a payment approval names. Any difference at
// the final step voids the approval.
type PaymentTerms struct {
	Amount    string `json:"amount"`
	Currency  string `json:"currency"`
	Recipient string `json:"recipient"`
	Purpose   string `json:"purpose"`
	Method    string `json:"method"`
	Repeat    string `json:"repeat"`
}

// Approval kinds.
const (
	KindWebsite = "website"
	KindRemote  = "remote"
	KindDMZ     = "dmz"
	KindPayment = "payment"
)

// DesktopWriter is where the service emits permission requests. The
// production writer is the desktop connection on the peer-verified socket;
// the tests capture what the user would be shown.
type DesktopWriter interface {
	WritePermissionRequest(request PermissionRequest) error
}

// Decision is the desktop's answer to a permission request. Via records how
// the user expressed it. Only click, tap or key press approve: speech, text
// on screen and chat messages do not count, so a recording or a web page
// cannot imitate an approval.
type Decision struct {
	Schema   int    `json:"schema"`
	Request  string `json:"request"`
	User     string `json:"user"`
	Decision string `json:"decision"` // allow | deny
	Via      string `json:"via"`      // click | tap | key | voice | text | chat
}

// Cancel stops a pending request; the action resolves as cancelled.
type Cancel struct {
	Schema  int    `json:"schema"`
	Request string `json:"request"`
}

// How a user may approve.
const (
	ViaClick = "click"
	ViaTap   = "tap"
	ViaKey   = "key"
	ViaVoice = "voice"
	ViaText  = "text"
	ViaChat  = "chat"
)

// SessionMessage is anything the desktop session service tells the action
// service. Kind switches on the shape; unknown kinds are refused.
type SessionMessage struct {
	Schema   int    `json:"schema"`
	Kind     string `json:"kind"`
	User     string `json:"user,omitempty"`
	Chat     string `json:"chat,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Turn     string `json:"turn,omitempty"`
	Event    string `json:"event,omitempty"`
	On       bool   `json:"on,omitempty"`
	Approval string `json:"approval,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Host     string `json:"host,omitempty"`
	Path     string `json:"path,omitempty"`
	App      string `json:"app,omitempty"`
	AppKind  string `json:"app_kind,omitempty"` // local | website
	Chats    []struct {
		ID    string `json:"id"`
		Scope string `json:"scope"`
	} `json:"chats,omitempty"`
}

// Session-message kinds.
const (
	KindSession  = "session"  // a login: user + live chats with twin scopes
	KindEnd      = "end"      // logout or restart
	KindTurn     = "turn"     // a user turn exists in this chat
	KindEvent    = "event"    // a watcher event exists
	KindYolo     = "yolo"     // the user enabled YOLO mode (identity-checked)
	KindWithdraw = "withdraw" // withdraw an approval anytime
	KindApp      = "app"      // register an app's kind and website domain
)
