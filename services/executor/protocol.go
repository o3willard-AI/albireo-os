package main

// The wire contract with the action service (technical specification §1:
// the executor "runs approved work... always confined"). The action service
// submits one approved, already-logged action; the executor answers with
// what actually happened inside the confinement. Unknown fields are refused
// on every message: the executor's behavior must not be steerable by fields
// the contract does not have.

// SchemaVersion is the only wire version this service speaks.
const SchemaVersion = 1

// ExecutorRequest is one approved action, exactly as the action service
// logged it. The executor derives every sandbox property from the action
// itself — the caller never grants paths or network directly.
type ExecutorRequest struct {
	Schema     int               `json:"schema"`
	Request    string            `json:"request"`
	Chat       string            `json:"chat"`
	User       string            `json:"user"`
	Action     string            `json:"action"`
	Args       map[string]string `json:"args"`
	Impetus    Impetus           `json:"impetus"`
	Permission string            `json:"permission"` // free|website|remote|dmz|payment|yolo
	Domain     string            `json:"domain,omitempty"`
	Host       string            `json:"host,omitempty"`
	Undo       string            `json:"undo,omitempty"`
}

// Impetus is why the action was asked for, carried for the record.
type Impetus struct {
	Kind  string `json:"kind"`
	Turn  string `json:"turn,omitempty"`
	Event string `json:"event,omitempty"`
	Why   string `json:"why"`
}

// Result statuses: done (it ran, confined), failed (the scope could not be
// created — the action did not run), recorded (the action has no process
// form; the desktop consumes it), refused (the executor will not run it).
const (
	StatusDone     = "done"
	StatusFailed   = "failed"
	StatusRecorded = "recorded"
	StatusRefused  = "refused"
)

// ExecutorResult is the executor's answer.
type ExecutorResult struct {
	Schema  int    `json:"schema"`
	Request string `json:"request"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Exit    int    `json:"exit"` // 0 is meaningful; never omitted
	Output  string `json:"output,omitempty"`
	Undo    string `json:"undo,omitempty"`
}
