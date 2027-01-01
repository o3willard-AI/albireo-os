package main

import (
	"strings"
	"sync"
	"time"
)

// The engine pipeline. One request flows: session and impetus checks,
// staleness, the catalog rule, the approval check, then the log-first
// invariant, then the stub executor. The service decides and logs; it never
// runs the approved action itself — the executor (T6) is a separate,
// confined process that receives what this service records.

// pendingOutcome is what a waiting permission flow wakes up to.
type pendingOutcome struct {
	decision  Decision
	cancelled bool
}

// Service is the action service's state.
type Service struct {
	session *Session
	screen  Screen
	log     LogSink

	// clock and askWait are seams: the tests drive expiry and the
	// two-minute silence rule through them.
	clock   func() time.Time
	askWait time.Duration

	// pending maps a request id to the channel its decision arrives on.
	pending map[string]chan pendingOutcome

	// desktop is where permission requests are emitted; nil means the
	// desktop is not connected and nothing can be approved.
	desktop DesktopWriter

	// protected-core paths: the log, the DMZ rules and the token limit.
	// The AI can never act on them (spec §1 "Protected core").
	core []string

	// executor is the T6 handoff; nil keeps the T5 stub behavior.
	executor ExecutorClient

	logSeq  int
	undoSeq int

	// executed is the stub executor's record of approved actions.
	executed []ApprovedAction

	mu        sync.Mutex // guards pending, ids and the executor record
	sessionMu sync.Mutex // guards the session and its approval state
	desktopMu sync.Mutex // guards the desktop destination
}

// ApprovedAction is one action the stub executor recorded. The real executor
// (T6) receives exactly this and runs it confined.
type ApprovedAction struct {
	Request    ActionRequest
	Permission string
	Undo       string
}

// newService builds a service around a log sink with the default seams.
func newService(logSink LogSink) *Service {
	return &Service{
		screen:  emptyScreen{},
		log:     logSink,
		clock:   time.Now,
		askWait: 2 * time.Minute,
		pending: map[string]chan pendingOutcome{},
		core:    defaultCorePaths(),
	}
}

// defaultCorePaths are the protected core's storage locations: the action
// log, the DMZ rules and the token limit. The AI can never act on them.
func defaultCorePaths() []string {
	return []string{
		"/var/lib/albireo/action-log.jsonl",
		"/var/lib/albireo/dmz-rules.json",
		"/var/lib/albireo/token-limit",
	}
}

// Handle processes one action request end-to-end and returns the result.
func (s *Service) Handle(request ActionRequest) ActionResult {
	// The session check binds user and chat to the desktop session: the
	// caller cannot choose them arbitrarily, and no session means no action.
	scope, refuse := s.checkSession(request)
	if refuse != nil {
		return s.logRefusal(request, *refuse)
	}
	if err := s.checkImpetus(request); err != nil {
		return s.logRefusal(request, *refusal(request, CodeBadImpetus, err.Error()))
	}

	// Staleness: if the target changed after the caller's revision — or is
	// gone entirely — the action does not run and the result carries the
	// latest change so the AI works from the current screen.
	if request.Target != nil {
		element, present := s.screen.Element(request.Target.ID)
		if !present || element.LastRev > request.Target.Rev {
			result := ActionResult{
				Schema: SchemaVersion, Request: request.Request,
				Status: StatusStale, Code: CodeStaleTarget,
				Message: "the target changed after the named revision",
				Twin:    s.screen.LatestChange(scope),
			}
			return s.logOutcome(request, "none", result)
		}
	}

	// The catalog decides the rule; anything it refuses is final.
	class, refuse := s.Classify(request)
	if refuse != nil {
		return s.logRefusal(request, *refuse)
	}

	// Scope: an application chat acts only inside its own app. The twin's
	// per-chat binding is the same limit, enforced here at the action
	// layer for anything the AI tries to reach.
	if request.Target != nil && scope != "os" {
		element, _ := s.screen.Element(request.Target.ID)
		if app := strings.TrimPrefix(scope, "app:"); element.App != app {
			return s.logRefusal(request, *refusal(request, CodeOutOfScope,
				"this chat may act only on its own application's windows"))
		}
	}

	// The permission engine. Free actions pass; everything else needs an
	// approval the engine recognizes, and asks the desktop for one.
	var permission string
	if class.Rule == RuleFree {
		permission = "free"
	} else {
		var outcome *ActionResult
		permission, outcome = s.resolveApproval(request, class)
		if outcome != nil {
			return s.logOutcome(request, "none", *outcome)
		}
	}

	// Log before acting — the hard invariant. If the entry cannot be
	// written, the action does not run.
	undo := ""
	if class.Undo != "" {
		undo = s.nextUndoID()
	}
	preEntry := LogEntry{
		Schema: SchemaVersion, ID: s.nextLogID(), Time: s.clock(),
		Request: request.Request, User: request.User, Chat: request.Chat,
		Action: request.Action, Impetus: request.Impetus,
		Permission: permission, Result: "starting", UndoPoint: undo,
	}
	if err := s.log.Append(preEntry); err != nil {
		return ActionResult{
			Schema: SchemaVersion, Request: request.Request,
			Status: StatusFailed, Code: CodeLogUnwritable,
			Message: "the action does not run when its log entry cannot be written",
		}
	}

	// The stub executor records the approved action; the confined executor
	// (T6) receives the same record and runs it. When the executor is
	// wired, its outcome is the action's outcome.
	s.mu.Lock()
	s.executed = append(s.executed, ApprovedAction{Request: request, Permission: permission, Undo: undo})
	s.mu.Unlock()

	status, code, message := StatusDone, "", ""
	output := ""
	if s.executor != nil {
		forwarded := ExecutorRequest{
			Schema: SchemaVersion, Request: request.Request,
			Chat: request.Chat, User: request.User,
			Action: request.Action, Args: request.Args,
			Impetus: request.Impetus, Permission: permission,
			Domain: class.Domain, Host: class.Host, Undo: undo,
		}
		executorResult, err := s.executor.Execute(forwarded)
		switch {
		case err != nil:
			status, code = StatusFailed, CodeExecutorFailed
		case executorResult.Status == "failed" || executorResult.Status == "refused":
			status, code = StatusFailed, CodeExecutorFailed
		case executorResult.Exit != 0:
			message = "exit code " + itoa(executorResult.Exit)
		}
		// The action's own output travels back to the chat that asked for
		// it — a search's matches, a file's text. It is not the log's
		// business (the log records that an action ran and why), and it
		// never carries anything the caller was not allowed to receive:
		// this runs only after the permission check above.
		if status == StatusDone {
			output = executorResult.Output
		}
	}

	s.log.Append(LogEntry{
		Schema: SchemaVersion, ID: s.nextLogID(), Time: s.clock(),
		Request: request.Request, User: request.User, Chat: request.Chat,
		Action: request.Action, Impetus: request.Impetus,
		Permission: permission, Result: status, UndoPoint: undo,
	})

	return ActionResult{
		Schema: SchemaVersion, Request: request.Request, Status: status,
		Code: code, Message: message,
		Permission: permission, Undo: undo, Log: preEntry.ID,
		Twin: s.screen.LatestChange(scope), Output: output,
	}
}

// checkSession validates the caller's user and chat against the live
// desktop session.
func (s *Service) checkSession(request ActionRequest) (string, *ActionResult) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session == nil || s.session.User != request.User {
		return "", refusal(request, CodeUnknownChat, "no live desktop session for this user")
	}
	scope, ok := s.session.Chats[request.Chat]
	if !ok {
		return "", refusal(request, CodeUnknownChat, "the chat is not part of this desktop session")
	}
	return scope, nil
}

// checkImpetus verifies the named user turn or watcher event exists.
func (s *Service) checkImpetus(request ActionRequest) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	switch request.Impetus.Kind {
	case "user":
		if !s.session.Turns[request.Chat+"/"+request.Impetus.Turn] {
			return errMissing("the named user turn does not exist")
		}
	case "maintenance", "suggestion":
		if !s.session.Events[request.Impetus.Event] {
			return errMissing("the named watcher event does not exist")
		}
	default:
		return errMissing("impetus.kind must be user, maintenance or suggestion")
	}
	return nil
}

// Classify resolves the catalog rule for a request. The session is locked
// while the rule is resolved against the live app registry and DMZ state.
func (s *Service) Classify(request ActionRequest) (Classification, *ActionResult) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return s.classifyWithSession(request)
}

// resolveApproval finds an approval the engine recognizes, or asks the
// desktop for one. It returns the permission that covers the action, or a
// result that ends the request (denied, cancelled, silence).
func (s *Service) resolveApproval(request ActionRequest, class Classification) (string, *ActionResult) {
	if permission, ok := s.approvedFor(class); ok {
		return permission, nil
	}

	desktop := s.CurrentDesktop()
	if desktop == nil {
		return "", refusal(request, CodeNoDesktop,
			"the action needs an approval and the desktop is not connected — nothing is auto-approved")
	}

	// One permission request, drawn from the action data; the desktop
	// renders the structured fields, so the AI cannot reword it.
	ask := PermissionRequest{
		Schema: SchemaVersion, Request: request.Request,
		Kind: class.Permission, User: request.User,
		Action: request.Action, Reason: request.Impetus.Why,
		WhenItEnds: "this session",
	}
	switch class.Permission {
	case KindWebsite:
		ask.Domain = class.Domain
	case KindRemote:
		ask.Host, ask.Account, ask.SSHKey = class.Host, class.Account, class.SSHKey
	case KindDMZ:
		ask.Path = dmzItem(class)
	case KindPayment:
		ask.Terms = class.Payment
		ask.WhenItEnds = "one payment, five minutes"
	}

	outcome := make(chan pendingOutcome, 1)
	s.mu.Lock()
	s.pending[request.Request] = outcome
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, request.Request)
		s.mu.Unlock()
	}()

	if err := desktop.WritePermissionRequest(ask); err != nil {
		return "", refusal(request, CodeNoDesktop, "the permission request did not reach the desktop")
	}

	select {
	case got := <-outcome:
		if got.cancelled {
			return "", &ActionResult{Schema: SchemaVersion, Request: request.Request,
				Status: StatusCancelled, Code: "cancelled", Message: "the request was cancelled"}
		}
		decision := got.decision
		s.sessionMu.Lock()
		signedIn := s.session != nil && decision.User == s.session.User
		s.sessionMu.Unlock()
		if !signedIn {
			return "", refusal(request, CodeBadApprovalVia, "the decision does not name the signed-in user")
		}
		switch decision.Decision {
		case "deny":
			return "", refusal(request, "", "the user denied the request")
		case "allow":
			if !interactiveVia(decision.Via) {
				return "", refusal(request, CodeBadApprovalVia,
					"speech, text and chat do not approve — only a click, tap or key press")
			}
			s.recordApproval(class, decision.Via)
			if permission, ok := s.approvedFor(class); ok {
				return permission, nil
			}
			return "", refusal(request, "", "the approval did not cover the action")
		default:
			return "", refusal(request, CodeBadRequest, "the decision is neither allow nor deny")
		}
	case <-time.After(s.askWait):
		return "", refusal(request, CodeSilence, "silence counts as no")
	}
}

// approvedFor reports which permission covers a classified action, consuming
// a one-use payment approval if that is what covers it.
func (s *Service) approvedFor(class Classification) (string, bool) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	session := s.session
	switch class.Rule {
	case RuleNetwork:
		if session.Yolo {
			// YOLO removes the network check for this session — nothing
			// else. Spending still needs its own approval.
			return "yolo", true
		}
		if class.Permission == KindWebsite {
			for domain := range session.Website {
				if domainMatches(domain, class.Domain) {
					return KindWebsite, true
				}
			}
			return "", false
		}
		if pinned, ok := session.Remote[class.Host+"\x00"+class.Account]; ok && pinned == class.SSHKey {
			return KindRemote, true
		}
		return "", false
	case RulePermission:
		item := dmzItem(class)
		for approved := range session.DMZOK {
			if item == approved || strings.HasPrefix(item, approved+"/") {
				return KindDMZ, true
			}
		}
		return "", false
	case RulePayment:
		now := s.clock()
		for _, approval := range session.Payment {
			if !approval.Used && !now.After(approval.Expires) && approval.Terms == class.Payment {
				approval.Used = true
				return KindPayment, true
			}
		}
		return "", false
	}
	return "", false
}

// recordApproval stores what an allow decision granted.
func (s *Service) recordApproval(class Classification, via string) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session == nil {
		return
	}
	switch class.Permission {
	case KindWebsite:
		s.session.Website[class.Domain] = true
	case KindRemote:
		s.session.Remote[class.Host+"\x00"+class.Account] = class.SSHKey
	case KindDMZ:
		s.session.DMZOK[dmzItem(class)] = true
	case KindPayment:
		if !interactiveVia(via) {
			return
		}
		s.session.Payment = append(s.session.Payment, &PaymentApproval{
			Terms: class.Payment, Expires: s.clock().Add(PaymentApprovalWindow),
			User: s.session.User, Via: via,
		})
	}
}

// dmzItem is the named item a DMZ-style permission covers: a file or folder
// path, or another chat.
func dmzItem(class Classification) string {
	if class.Chat != "" {
		return "chat:" + class.Chat
	}
	return class.Path
}

// Decide delivers the desktop's decision on a pending permission request.
func (s *Service) Decide(decision Decision) {
	s.mu.Lock()
	outcome, ok := s.pending[decision.Request]
	s.mu.Unlock()
	if !ok {
		return
	}
	select {
	case outcome <- pendingOutcome{decision: decision}:
	default:
	}
}

// CancelPending cancels a pending permission request.
func (s *Service) CancelPending(requestID string) {
	s.mu.Lock()
	outcome, ok := s.pending[requestID]
	s.mu.Unlock()
	if !ok {
		return
	}
	select {
	case outcome <- pendingOutcome{cancelled: true}:
	default:
	}
}

// logOutcome records a request's outcome in the log and stamps the log id
// onto the result. A log failure never gates a refusal — the action was not
// going to run anyway — but the id is dropped so nobody points at an entry
// that does not exist.
func (s *Service) logOutcome(request ActionRequest, permission string, result ActionResult) ActionResult {
	entry := LogEntry{
		Schema: SchemaVersion, ID: s.nextLogID(), Time: s.clock(),
		Request: request.Request, User: request.User, Chat: request.Chat,
		Action: request.Action, Impetus: request.Impetus,
		Permission: permission, Result: result.Status, UndoPoint: result.Undo,
	}
	if err := s.log.Append(entry); err != nil {
		entry.ID = ""
	}
	result.Log = entry.ID
	return result
}

// logRefusal records a denial and returns it enriched with the log id.
func (s *Service) logRefusal(request ActionRequest, denied ActionResult) ActionResult {
	denied.Log = s.logOutcome(request, "none", denied).Log
	return denied
}

// nextLogID mints the next log entry id.
func (s *Service) nextLogID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logSeq++
	return "l-" + itoa(s.logSeq)
}

// nextUndoID mints the next undo point.
func (s *Service) nextUndoID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.undoSeq++
	return "u-" + itoa(s.undoSeq)
}

// itoa formats a small integer without pulling strconv into the hot path
// more than once.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
