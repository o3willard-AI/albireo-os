package main

// The wire contract with Hermes (technical specification §3, "Action request
// and result", schema 1). The structs are the data shapes; the decoding
// behavior (strict unknown-field refusal, schema check) is in decode.go and
// is what protocol_test.go judges.

// SchemaVersion is the only wire version this service speaks.
const SchemaVersion = 1

// Target names the screen element the action is about, at the revision the
// caller last saw. The action service compares target.Rev against the live
// screen: if the element changed after that revision, the action goes stale.
type Target struct {
	ID  string `json:"id"`
	Rev int64  `json:"rev"`
}

// Impetus is why the action is asked for. Kind is "user", "maintenance" or
// "suggestion" — the same vocabulary the LLM gateway uses for origin. A user
// impetus names the user turn; maintenance and suggestion name the watcher
// event. The named turn or event must exist.
type Impetus struct {
	Kind  string `json:"kind"`
	Turn  string `json:"turn,omitempty"`
	Event string `json:"event,omitempty"`
	Why   string `json:"why"`
}

// ActionRequest is what Hermes sends. User and Chat come from the desktop
// session: the service accepts them only when the session registry knows
// that user and chat for the calling account.
type ActionRequest struct {
	Schema  int               `json:"schema"`
	Request string            `json:"request"`
	Chat    string            `json:"chat"`
	User    string            `json:"user"`
	Action  string            `json:"action"`
	Target  *Target           `json:"target,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	Impetus Impetus           `json:"impetus"`
}

// ActionResult is what the service answers with. Status is "done", "denied",
// "stale", "failed" or "cancelled". Permission names what authorized the
// action: "free", "dmz", "website", "remote", "payment" or "yolo". Undo is
// the undo point the executor minted, if the catalog row has one. Log is the
// id of the log entry the reason lives in. Twin carries the latest change so
// the next turn does not work from an old screen. Output carries what the
// action produced when it produces text (a file's contents, a search's
// matches, a command's output) — it travels to the chat that asked, is never
// written to the action log and is capped by the executor (wi-desktop-09:
// the "find without searching" answer has nowhere to come from without it).
type ActionResult struct {
	Schema     int    `json:"schema"`
	Request    string `json:"request"`
	Status     string `json:"status"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	Permission string `json:"permission,omitempty"`
	Undo       string `json:"undo,omitempty"`
	Log        string `json:"log,omitempty"`
	Twin       string `json:"twin,omitempty"`
	Output     string `json:"output,omitempty"`
}

// Result statuses.
const (
	StatusDone      = "done"
	StatusDenied    = "denied"
	StatusStale     = "stale"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Denial and failure codes. Each names something the caller can act on.
const (
	CodeBadRequest     = "bad_request"
	CodeWrongSchema    = "wrong_schema"
	CodeUnknownChat    = "unknown_chat"
	CodeBadImpetus     = "bad_impetus"
	CodeOutOfScope     = "out_of_scope"
	CodeStaleTarget    = "stale_target"
	CodeNeedsApproval  = "needs_approval"
	CodeSilence        = "silence"
	CodeNoDesktop      = "no_desktop"
	CodeBadApprovalVia = "bad_approval_via"
	CodeCoreRefused    = "core_refused"
	CodeLogUnwritable  = "log_unwritable"
	CodeExecutorFailed = "executor_failed"
	CodeUnknownApp     = "unknown_app"
)
