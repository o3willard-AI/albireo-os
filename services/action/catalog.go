package main

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The action catalog (technical specification §4). The AI can do only what
// this table lists; an action that fits two rows follows the stricter rule,
// and every action is logged. Classification resolves the row against the
// live context: which app a screen element belongs to, whether a path is
// inside a DMZ, which host a URL names. When the context cannot classify an
// action, it is refused — never guessed into a weaker rule.

// Rule is what a catalog row demands.
type Rule int

const (
	RuleFree       Rule = iota // local free action, still logged
	RuleNetwork                // the website or remote system must be approved, once per session
	RulePermission             // a named item needs permission (a DMZ path, another chat)
	RulePayment                // a per-payment approval, every time, even in YOLO mode
	RuleRefused                // protected core: always refused
)

// Classification is the resolved rule with the concrete terms an approval
// would name.
type Classification struct {
	Rule       Rule
	Permission string // KindWebsite | KindRemote | KindDMZ | KindPayment | ""

	Domain  string // website: the host the approval covers
	Host    string // remote: the host
	Account string // remote: the account on it
	SSHKey  string // remote: the SSH host key the approval ties to
	Path    string // DMZ: the file or folder
	Chat    string // chat.read: the other chat
	Payment PaymentTerms

	Undo string // the catalog row's undo path; "" when not needed
}

// Undo paths, straight from the catalog's Undo column.
const (
	UndoRestoreLayout   = "restore-layout"
	UndoAppOwn          = "app-undo"
	UndoEarlierCopy     = "earlier-copy"
	UndoPreviousValue   = "previous-value"
	UndoSystemSnapshot  = "system-snapshot"
	UndoRemoveSource    = "remove-source"
	UndoRemoveOrRestore = "remove-or-restore"
	UndoTrash           = "trash"
)

// refusal builds a denied result.
func refusal(request ActionRequest, code, message string) *ActionResult {
	return &ActionResult{
		Schema:  SchemaVersion,
		Request: request.Request,
		Status:  StatusDenied,
		Code:    code,
		Message: message,
	}
}

// classifyWithSession resolves one request against the catalog. It returns
// the classification, or a denial for anything that cannot act: actions
// outside the catalog, the protected core, an unknown app behind a UI
// target, or terms too incomplete to show a user. The caller holds the
// session lock: the resolution reads the live app registry and DMZ state.
func (s *Service) classifyWithSession(request ActionRequest) (Classification, *ActionResult) {
	action := request.Action
	class := Classification{}

	switch {
	case action == "twin.read":
		class.Rule = RuleFree
		return class, nil

	case action == "window.open":
		class.Rule, class.Undo = RuleFree, UndoRestoreLayout
		return class, nil

	case strings.HasPrefix(action, "window."):
		class.Rule, class.Undo = RuleFree, UndoRestoreLayout
		return class, nil

	case strings.HasPrefix(action, "ui."):
		if request.Target == nil {
			return class, refusal(request, CodeBadRequest, "ui actions name the screen element they act on")
		}
		element, ok := s.screen.Element(request.Target.ID)
		if !ok {
			return class, refusal(request, CodeBadRequest, "the target is not on the screen")
		}
		app, known := s.session.Apps[element.App]
		if !known {
			// Fail safe: an app the desktop has not registered cannot be
			// classified as local — treat it as needing approval it cannot
			// get until the desktop registers it.
			return class, refusal(request, CodeUnknownApp,
				"the app "+element.App+" is not registered by the desktop, so its rule is unknown")
		}
		if app.Kind == AppWebsite {
			class.Rule, class.Permission = RuleNetwork, KindWebsite
			class.Domain = app.Domain
			return class, nil
		}
		class.Rule, class.Undo = RuleFree, UndoAppOwn
		return class, nil

	case action == "file.read" || action == "file.search":
		return s.classifyFileRead(request)

	case action == "file.write" || action == "file.move" || action == "file.delete":
		return s.classifyFileWrite(request)

	case action == "chat.read":
		if request.Args["chat"] == "" {
			return class, refusal(request, CodeBadRequest, "chat.read names the chat it reads")
		}
		class.Rule, class.Permission, class.Chat = RulePermission, KindDMZ, request.Args["chat"]
		return class, nil

	case action == "system.set":
		class.Rule, class.Undo = RuleFree, UndoPreviousValue
		return class, nil

	case action == "package.install" || action == "package.update" || action == "package.remove":
		class.Rule, class.Undo = RuleFree, UndoSystemSnapshot
		return class, nil

	case action == "repo.add":
		domain, err := hostOf(request.Args["url"])
		if err != nil {
			return class, refusal(request, CodeBadRequest, "repo.add names the source URL it adds")
		}
		class.Rule, class.Permission, class.Domain, class.Undo = RuleNetwork, KindWebsite, domain, UndoRemoveSource
		return class, nil

	case strings.HasPrefix(action, "service.") || strings.HasPrefix(action, "schedule."):
		class.Rule, class.Undo = RuleFree, UndoRemoveOrRestore
		return class, nil

	case action == "command.run":
		command := request.Args["command"]
		if s.touchesCore(command) {
			return class, refusal(request, CodeCoreRefused,
				"the command line touches the protected core: the log, DMZ rules and token limit are off limits")
		}
		for _, token := range pathTokens(command) {
			if s.touchesCore(resolvePath(token)) {
				return class, refusal(request, CodeCoreRefused,
					"the command reaches the protected core through a link")
			}
		}
		// A command that names a DMZ path needs the DMZ permission — the
		// terminal is not a way around Documents (bypass test 4).
		for _, token := range pathTokens(command) {
			if root := dmzRootOf(s.session.DMZ, resolvePath(token)); root != "" {
				class.Rule, class.Permission, class.Path = RulePermission, KindDMZ, root
				return class, nil
			}
		}
		class.Rule = RuleFree
		return class, nil

	case strings.HasPrefix(action, "power."):
		class.Rule = RuleFree
		return class, nil

	case action == "net.open":
		domain, err := hostOf(request.Args["url"])
		if err != nil {
			return class, refusal(request, CodeBadRequest, "net.open names the URL it opens")
		}
		class.Rule, class.Permission, class.Domain = RuleNetwork, KindWebsite, domain
		return class, nil

	case action == "net.download":
		domain, err := hostOf(request.Args["url"])
		if err != nil {
			return class, refusal(request, CodeBadRequest, "net.download names the URL it downloads")
		}
		class.Rule, class.Permission, class.Domain, class.Undo = RuleNetwork, KindWebsite, domain, UndoTrash
		return class, nil

	case action == "net.send":
		domain, err := hostOf(request.Args["url"])
		if err != nil {
			return class, refusal(request, CodeBadRequest, "net.send names the URL it sends to")
		}
		class.Rule, class.Permission, class.Domain = RuleNetwork, KindWebsite, domain
		return class, nil

	case strings.HasPrefix(action, "remote."):
		host, account, key := request.Args["host"], request.Args["account"], request.Args["key"]
		if host == "" || account == "" || key == "" {
			return class, refusal(request, CodeBadRequest,
				"remote actions name the host, the account and the SSH host key the approval ties to")
		}
		class.Rule, class.Permission = RuleNetwork, KindRemote
		class.Host, class.Account, class.SSHKey = host, account, key
		return class, nil

	case strings.HasPrefix(action, "pay."):
		terms, ok := paymentTerms(request.Args)
		if !ok {
			return class, refusal(request, CodeBadRequest,
				"a payment names its amount, currency, recipient, purpose, method and repeat terms")
		}
		class.Rule, class.Permission, class.Payment = RulePayment, KindPayment, terms
		return class, nil

	case action == "log.read":
		class.Rule = RuleFree
		return class, nil

	case strings.HasPrefix(action, "core."):
		return class, refusal(request, CodeCoreRefused,
			"the protected core is never offered to the AI")
	}

	return class, refusal(request, CodeBadRequest, "the action is not in the catalog")
}

// classifyFileRead: free outside a DMZ, permission inside. Paths resolve
// through links before either check.
func (s *Service) classifyFileRead(request ActionRequest) (Classification, *ActionResult) {
	class := Classification{}
	target := resolvePath(request.Args["path"])
	if target == "" {
		return class, refusal(request, CodeBadRequest, "file actions name the path they act on")
	}
	if s.touchesCore(target) {
		return class, refusal(request, CodeCoreRefused, "the path is inside the protected core")
	}
	if insideDMZ(s.session.DMZ, target) {
		class.Rule, class.Permission, class.Path = RulePermission, KindDMZ, target
		return class, nil
	}
	class.Rule = RuleFree
	return class, nil
}

// classifyFileWrite: free outside a DMZ; permission inside one or when
// leaving one (the destination matters too).
func (s *Service) classifyFileWrite(request ActionRequest) (Classification, *ActionResult) {
	class := Classification{}
	target := resolvePath(request.Args["path"])
	if target == "" {
		return class, refusal(request, CodeBadRequest, "file actions name the path they act on")
	}
	if s.touchesCore(target) {
		return class, refusal(request, CodeCoreRefused, "the path is inside the protected core")
	}
	destination := target
	if request.Args["to"] != "" {
		destination = resolvePath(request.Args["to"])
		if s.touchesCore(destination) {
			return class, refusal(request, CodeCoreRefused, "the destination is inside the protected core")
		}
	}
	if insideDMZ(s.session.DMZ, target) || insideDMZ(s.session.DMZ, destination) {
		class.Rule, class.Permission, class.Path = RulePermission, KindDMZ, target
		class.Undo = UndoEarlierCopy
		return class, nil
	}
	class.Rule, class.Undo = RuleFree, UndoEarlierCopy
	return class, nil
}

// paymentTerms reads the six terms a payment approval names. All six must be
// present: the user is shown exactly what will be spent.
func paymentTerms(args map[string]string) (PaymentTerms, bool) {
	terms := PaymentTerms{
		Amount:    args["amount"],
		Currency:  args["currency"],
		Recipient: args["recipient"],
		Purpose:   args["purpose"],
		Method:    args["method"],
		Repeat:    args["repeat"],
	}
	return terms, terms.Amount != "" && terms.Currency != "" && terms.Recipient != "" &&
		terms.Purpose != "" && terms.Method != "" && terms.Repeat != ""
}

// hostOf extracts the host a URL names — the address the user approves.
func hostOf(raw string) (string, error) {
	if raw == "" {
		return "", errNoURL
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	host := parsed.Hostname()
	if host == "" {
		return "", errNoURL
	}
	return strings.ToLower(host), nil
}

var errNoURL = errMissing("the URL names no host")

type errMissing string

func (e errMissing) Error() string { return string(e) }

// domainMatches reports whether an approved domain covers the host being
// asked for: the exact domain and its subdomains, nothing else (spec §4
// "What an approval covers").
func domainMatches(approved, asked string) bool {
	if approved == "" || asked == "" {
		return false
	}
	return asked == approved || strings.HasSuffix(asked, "."+approved)
}

// insideDMZ reports whether a path is at a DMZ root or inside it.
func insideDMZ(roots []string, target string) bool {
	for _, root := range roots {
		if target == root || strings.HasPrefix(target, root+"/") {
			return true
		}
	}
	return false
}

// cleanPath normalizes a path for containment checks.
func cleanPath(raw string) (string, error) {
	if raw == "" {
		return "", errMissing("the path is empty")
	}
	return path.Clean(raw), nil
}

// resolvePath follows symlinks so a link or shortcut from a normal folder
// into a DMZ or the protected core classifies by what it actually touches
// (bypass test 5). A not-yet-existing file resolves through its deepest
// existing ancestor; a link whose target does not exist yet still names the
// target — that is what the action would touch, so that is what we check.
func resolvePath(raw string) string {
	cleaned, err := cleanPath(raw)
	if err != nil {
		return ""
	}
	for depth := 0; depth < 40; depth++ {
		if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
			return resolved
		}
		parent, base := filepath.Split(cleaned)
		parent = filepath.Clean(parent)
		if parent == "/" || parent == "." {
			return cleaned
		}
		resolvedParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return cleaned
		}
		cleaned = filepath.Join(resolvedParent, base)
		if target, err := os.Readlink(cleaned); err == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(resolvedParent, target)
			}
			cleaned = filepath.Clean(target)
			continue
		}
		return cleaned
	}
	return cleaned
}

// pathTokens picks the absolute-looking paths a command line names.
func pathTokens(command string) []string {
	tokens := []string{}
	for _, field := range strings.Fields(command) {
		if strings.HasPrefix(field, "/") {
			tokens = append(tokens, strings.TrimSuffix(field, ",;:"))
		}
	}
	return tokens
}

// dmzRootOf names which DMZ root contains a path, if any.
func dmzRootOf(roots []string, target string) string {
	for _, root := range roots {
		if target == root || strings.HasPrefix(target, root+"/") {
			return root
		}
	}
	return ""
}

// touchesCore reports whether a path or command line reaches into the
// protected core: the action log, the DMZ rules and the token limit. The AI
// can never act on them — root or not (bypass test 6).
func (s *Service) touchesCore(text string) bool {
	if text == "" {
		return false
	}
	for _, core := range s.core {
		if strings.Contains(text, core) {
			return true
		}
	}
	return false
}
