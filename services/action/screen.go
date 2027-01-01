package main

// Screen is the live-screen authority the action service consults. The
// production implementation (screen.go, TwinScreen) subscribes to the twin
// service's stream socket and tracks which app a screen element belongs to
// and the revision it last changed at; the tests drive a static fake.

type Screen interface {
	// Element reports which window and app a screen element belongs to and
	// the revision it last changed at.
	Element(id string) (ElementView, bool)
	// LatestChange is the most recent snapshot or delta text for a scope,
	// so an action result can carry the current screen to the AI.
	LatestChange(scope string) string
}

// ElementView is what the screen knows about one element.
type ElementView struct {
	Window  string
	App     string
	LastRev int64
}

// emptyScreen is the Screen with nothing on it: the fallback when no twin
// stream is wired. Screen-targeted actions then go stale (the element is not
// on the screen), which fails safe.
type emptyScreen struct{}

// Element reports nothing on the screen.
func (emptyScreen) Element(string) (ElementView, bool) { return ElementView{}, false }

// LatestChange has no change to carry.
func (emptyScreen) LatestChange(string) string { return "" }
