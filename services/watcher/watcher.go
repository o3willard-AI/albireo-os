package main

import (
	"sync"
	"time"
)

// Fixed rules: clear cases judged with no model, per the spec. Each rule
// watches a signal and fires a wake when its condition holds. The rules
// have no tools and no discretion — every judgment is deterministic on
// the event's own fields, so a hostile page can at most produce an
// unnecessary wake-up.

// Rule is one fixed check over an ingest event. Fire reports whether the
// rule's condition holds for e; the wake request is then built from e.
type Rule interface {
	// Name is the rule's stable id, used in logs.
	Name() string
	// Applies reports the event kinds this rule watches.
	Applies(e IngestEvent) bool
	// Fire reports whether the condition is met right now.
	Fire(e IngestEvent, now time.Time) bool
}

// failedServiceRule fires on a service that stopped healthy -> failed.
type failedServiceRule struct{}

func (failedServiceRule) Name() string               { return "service-failed" }
func (failedServiceRule) Applies(e IngestEvent) bool { return e.Type == EventServiceFailure }
func (failedServiceRule) Fire(e IngestEvent, _ time.Time) bool {
	return e.Service != ""
}

// lowDiskRule fires when free space is at or below the configured floor.
type lowDiskRule struct{ floorGB float64 }

func (lowDiskRule) Name() string               { return "low-disk" }
func (lowDiskRule) Applies(e IngestEvent) bool { return e.Type == EventLowDisk }
func (r lowDiskRule) Fire(e IngestEvent, _ time.Time) bool {
	return e.FreeGB > 0 && e.FreeGB <= r.floorGB
}

// downloadDoneRule fires when a download reports completion.
type downloadDoneRule struct{}

func (downloadDoneRule) Name() string               { return "download-completed" }
func (downloadDoneRule) Applies(e IngestEvent) bool { return e.Type == EventDownloadCompleted }
func (downloadDoneRule) Fire(e IngestEvent, _ time.Time) bool {
	return e.Path != ""
}

// reminderRule fires when a reminder's due time has arrived. It does not
// depend on an incoming event's fields: reminders are the watcher's own
// clock, checked by Tick.
type reminderRule struct {
	reminders []reminder
}

func (reminderRule) Name() string               { return "reminder-due" }
func (reminderRule) Applies(e IngestEvent) bool { return e.Type == EventReminderDue }
func (reminderRule) Fire(e IngestEvent, _ time.Time) bool {
	return e.What != ""
}

// securityRule: a security event always warrants a wake, no condition.
// Exempt from the cap by construction (CountsAgainstCap=false).
type securityRule struct{}

func (securityRule) Name() string               { return "security-event" }
func (securityRule) Applies(e IngestEvent) bool { return e.Type == EventSecurity }
func (securityRule) Fire(_ IngestEvent, _ time.Time) bool {
	return true
}

// RuleSet is ordered: first firing rule wins for a given event (one wake
// per event, never doubled).
type RuleSet []Rule

// Decide returns the wake request for e when some rule fires, and the
// firing rule's name. Hidden-window events never decide anything: the
// watcher never reads hidden windows, so a twin-marked hidden event
// cannot produce a wake (twin summaries of hidden windows do not
// exist; marking it here is defense in depth).
func (rs RuleSet) Decide(e IngestEvent, now time.Time, eventID string) (WakeRequest, string, bool) {
	if e.Hidden {
		return WakeRequest{}, "hidden-window", false
	}
	for _, r := range rs {
		if r.Applies(e) && r.Fire(e, now) {
			return e.makeWake(eventID, now), r.Name(), true
		}
	}
	return WakeRequest{}, "", false
}

// ---------- the six-per-hour limiter ----------

const capWindow = time.Hour

// Limiter enforces the spec's wake-up budget: at most cap wakes per
// rolling hour, not counting reminders and security events. Exempt kinds
// always pass (they still get counted for observability).
type Limiter struct {
	cap int

	mu    sync.Mutex
	wakes []time.Time // counted wakes inside the rolling window
}

func NewLimiter(cap int) *Limiter {
	if cap <= 0 {
		cap = 6
	}
	return &Limiter{cap: cap}
}

// Allow reports whether a wake of this kind may proceed now, and records
// it if so. Exempt kinds are always allowed and never consume budget.
func (l *Limiter) Allow(w WakeRequest, now time.Time) bool {
	if !w.CountsAgainstCap {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-capWindow)
	kept := l.wakes[:0]
	for _, t := range l.wakes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	l.wakes = kept
	if len(l.wakes) >= l.cap {
		return false
	}
	l.wakes = append(l.wakes, now)
	return true
}

// Counted returns how many budgeted wakes are in the current window.
func (l *Limiter) Counted(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-capWindow)
	n := 0
	for _, t := range l.wakes {
		if t.After(cutoff) {
			n++
		}
	}
	return n
}

// ---------- stats (memory of what the watcher saw) ----------

// Stats keeps the watcher's own ledger of the wake events it sent.
// Per the spec it saves ONLY the events that wake Hermes: ignored events
// are counted transiently (for observability) but never retained.
type Stats struct {
	mu       sync.Mutex
	wakes    []WakeRequest // the ONLY retained records
	ignored  int           // events no rule fired on (not saved)
	hidden   int           // hidden-window events dropped
	capped   int           // wakes the limiter refused
	exempted int           // wakes beyond the cap that the spec exempts
}

func (s *Stats) recordWake(w WakeRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wakes = append(s.wakes, w) // only wake events are saved
}

func (s *Stats) countIgnored() { s.mu.Lock(); s.ignored++; s.mu.Unlock() }
func (s *Stats) countHidden()  { s.mu.Lock(); s.hidden++; s.mu.Unlock() }
func (s *Stats) countCapped()  { s.mu.Lock(); s.capped++; s.mu.Unlock() }
func (s *Stats) countExempt()  { s.mu.Lock(); s.exempted++; s.mu.Unlock() }

func (s *Stats) snapshot() (wakes int, ignored, hidden, capped, exempted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.wakes), s.ignored, s.hidden, s.capped, s.exempted
}

// ---------- the watcher core ----------

// Watcher wires ingest -> rules -> limiter -> wake sink. It has no
// tools: the only outbound act is sending a WakeRequest value to the
// wake sink; there is no command path.
type Watcher struct {
	cfg   config
	rules RuleSet
	lim   *Limiter
	stats *Stats
	sink  func(WakeRequest)
	now   func() time.Time
}

func NewWatcher(cfg config) *Watcher {
	w := &Watcher{
		cfg: cfg,
		rules: RuleSet{
			failedServiceRule{},
			lowDiskRule{floorGB: cfg.diskLowGB},
			downloadDoneRule{},
			reminderRule{reminders: cfg.reminders},
			securityRule{},
		},
		lim:   NewLimiter(cfg.capPerHour),
		stats: &Stats{},
		sink:  func(WakeRequest) {},
		now:   time.Now,
	}
	return w
}

// SetSink wires the live wake emitter (the Hermes adapter socket).
func (w *Watcher) SetSink(sink func(WakeRequest)) { w.sink = sink }

// Observe processes one ingest event end to end. Returns true when a
// wake was sent. Hidden-window events are dropped before any rule runs:
// the watcher never reads hidden windows.
func (w *Watcher) Observe(e IngestEvent) bool {
	now := w.now()
	if e.Hidden {
		w.stats.countHidden()
		return false
	}
	wake, rule, fired := w.rules.Decide(e, now, eventIDFor(e, now))
	if !fired {
		w.stats.countIgnored()
		return false
	}
	if !w.lim.Allow(wake, now) {
		w.stats.countCapped()
		return false
	}
	if !wake.CountsAgainstCap {
		w.stats.countExempt()
	}
	w.stats.recordWake(wake)
	w.sink(wake)
	_ = rule
	return true
}

// eventIDFor derives the stable event id a wake carries: type + time +
// a content thumbprint-quote free of window contents.
func eventIDFor(e IngestEvent, now time.Time) string {
	return e.Reason() + "@" + now.UTC().Format(time.RFC3339)
}
