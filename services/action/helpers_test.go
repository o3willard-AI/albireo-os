package main

// Shared test helpers. The seams the engine exposes — clock, log sink,
// screen — are all injectable so the tests judge behavior without sleeping
// or reaching anything outside the process.

// newTestService builds a service with memory state.
func newTestService() *Service {
	return newService(&MemoryLog{})
}

// staticScreen is a screen the test fixes in place.
type staticScreen map[string]ElementView

func (s staticScreen) Element(id string) (ElementView, bool) {
	view, ok := s[id]
	return view, ok
}

func (s staticScreen) LatestChange(string) string { return "" }
