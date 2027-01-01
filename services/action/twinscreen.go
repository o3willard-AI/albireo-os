package main

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"sync"
)

// TwinScreen is the production Screen: it subscribes to the twin service's
// stream socket (services/twin/src/service/stream.rs — one NDJSON envelope
// per line, scope "os") and tracks which window and app every screen element
// belongs to, at which revision it last changed, and the latest change text.
//
// Only the os-scoped stream is wired: the twin's socket does not yet let a
// client choose a per-chat scope, and an os-scoped delta must never be handed
// to an application chat — that would leak other applications' contents
// across the very boundary the twin's per-chat binding exists to hold. So
// LatestChange answers for the os scope, and application chats get no twin
// field until the twin socket grows a scope handshake.

// TwinScreen is a live tracker fed by the twin service.
type TwinScreen struct {
	mu       sync.Mutex
	elements map[string]ElementView
	latest   map[string]string
	conn     net.Conn
}

// StartTwinScreen connects to the twin stream socket and starts tracking.
func StartTwinScreen(path string) (*TwinScreen, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	screen := &TwinScreen{
		elements: map[string]ElementView{},
		latest:   map[string]string{},
		conn:     conn,
	}
	go screen.readLoop()
	return screen, nil
}

// Close stops the tracker.
func (s *TwinScreen) Close() error {
	return s.conn.Close()
}

// Element reports which window and app a screen element belongs to and the
// revision it last changed at.
func (s *TwinScreen) Element(id string) (ElementView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.elements[id]
	return view, ok
}

// LatestChange is the most recent snapshot or delta text for a scope.
func (s *TwinScreen) LatestChange(scope string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest[scope]
}

// readLoop consumes envelopes until the twin closes the socket. A malformed
// line is skipped, never fatal: the tracker keeps what it had and the next
// envelope re-syncs it.
func (s *TwinScreen) readLoop() {
	reader := bufio.NewReader(s.conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		var envelope struct {
			Schema int    `json:"schema"`
			Kind   string `json:"kind"`
			Scope  string `json:"scope"`
			Rev    int64  `json:"rev"`
			Twin   string `json:"twin"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &envelope); err != nil {
			continue
		}
		s.mu.Lock()
		switch envelope.Kind {
		case "snapshot":
			s.elements = parseSnapshot(envelope.Rev, envelope.Twin)
		case "delta":
			parseDeltaInto(s.elements, envelope.Rev, envelope.Twin)
		}
		s.latest[envelope.Scope] = envelope.Twin
		s.mu.Unlock()
	}
}

// parseSnapshot rebuilds the element map from a full snapshot. Every element
// in a snapshot is marked as changed at the snapshot's revision: a tracker
// that joined late cannot know per-element history, so it stays on the safe
// side (an over-eager stale beats a missed one).
func parseSnapshot(rev int64, dsl string) map[string]ElementView {
	elements := map[string]ElementView{}
	window, app := "", ""
	for _, raw := range strings.Split(dsl, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "@") {
			continue
		}
		tokens := tokenizeDSL(line)
		if len(tokens) < 2 {
			continue
		}
		role, id := tokens[0], tokens[1]
		if role == "win" {
			window, app = id, attrValue(tokens, "app")
		}
		elements[id] = ElementView{Window: window, App: app, LastRev: rev}
	}
	return elements
}

// parseDeltaInto applies one delta to the element map: updates bump the
// touched element's revision, removals delete it, and the node lines after
// an add register the new elements under the add's parent window.
func parseDeltaInto(elements map[string]ElementView, rev int64, dsl string) {
	addParent := ""
	for _, raw := range strings.Split(dsl, "\n") {
		line := strings.TrimLeft(raw, " ")
		if line == "" || strings.HasPrefix(line, "@") {
			continue
		}
		tokens := tokenizeDSL(line)
		if len(tokens) == 0 {
			continue
		}
		switch tokens[0] {
		case "~":
			addParent = ""
			if len(tokens) > 1 {
				if view, ok := elements[tokens[1]]; ok {
					view.LastRev = rev
					elements[tokens[1]] = view
				}
			}
		case "-":
			addParent = ""
			if len(tokens) > 1 {
				delete(elements, tokens[1])
			}
		case "+":
			addParent = attrValue(tokens, "parent")
		default:
			// A node line inside an add block.
			if addParent == "" || len(tokens) < 2 {
				continue
			}
			parent, ok := elements[addParent]
			if !ok {
				continue
			}
			elements[tokens[1]] = ElementView{Window: parent.Window, App: parent.App, LastRev: rev}
			// Children of the added node belong to the same window.
			addParent = tokens[1]
			elements[addParent] = ElementView{Window: parent.Window, App: parent.App, LastRev: rev}
		}
	}
}

// tokenizeDSL splits a DSL line into tokens, keeping quoted strings whole so
// titles and values with spaces never confuse the element ids.
func tokenizeDSL(line string) []string {
	tokens := []string{}
	index := 0
	for index < len(line) {
		for index < len(line) && line[index] == ' ' {
			index++
		}
		if index >= len(line) {
			break
		}
		if line[index] == '"' {
			end := index + 1
			for end < len(line) {
				if line[end] == '\\' && end+1 < len(line) {
					end += 2
					continue
				}
				if line[end] == '"' {
					end++
					break
				}
				end++
			}
			tokens = append(tokens, line[index:end])
			index = end
			continue
		}
		end := index
		for end < len(line) && line[end] != ' ' {
			end++
		}
		tokens = append(tokens, line[index:end])
		index = end
	}
	return tokens
}

// attrValue reads a BARE `key=value` attribute or a quoted `key "value"`.
func attrValue(tokens []string, key string) string {
	for index, token := range tokens {
		if token == key && index+1 < len(tokens) {
			return unquote(tokens[index+1])
		}
		if value, found := strings.CutPrefix(token, key+"="); found {
			return value
		}
	}
	return ""
}

// unquote strips one pair of double quotes.
func unquote(token string) string {
	if len(token) >= 2 && strings.HasPrefix(token, `"`) && strings.HasSuffix(token, `"`) {
		return token[1 : len(token)-1]
	}
	return token
}
