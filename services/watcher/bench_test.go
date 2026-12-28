package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The rules-vs-local-model corpus: a simulated day of events with
// ground truth (should_wake). Built by gen_corpus.py (deterministic).
// Corpus properties the comparison relies on: roughly 70% of events
// are clear-cut rule cases, 30% are ambiguous human-judgment cases.

type labeledEvent struct {
	Event      IngestEvent `json:"event"`
	ShouldWake bool        `json:"should_wake"`
}

func loadCorpus(t testing.TB, path string) []labeledEvent {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var corpus []labeledEvent
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	return corpus
}

// TestRulesAgainstCorpus: the rules' corpus scores (misses/false wakes)
// are the baseline the local-model comparison measures against. The
// corpus was built from the same conditions the rules check, so classic
// misses are expected to be ~0 and the honest finding is about the
// ambiguous slice and cost.
func TestRulesAgainstCorpus(t *testing.T) {
	if _, err := os.Stat("corpus.json"); os.IsNotExist(err) {
		t.Skip("corpus.json not generated (run gen_corpus.py)")
	}
	corpus := loadCorpus(t, "corpus.json")
	cfg := config{capPerHour: 6, diskLowGB: 2.0}
	w := NewWatcher(cfg)
	w.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	w.SetSink(func(WakeRequest) {})

	missed, falseWakes, total := 0, 0, 0
	for _, le := range corpus {
		woke := w.Observe(le.Event)
		switch {
		case le.ShouldWake && !woke:
			missed++
		case !le.ShouldWake && woke:
			falseWakes++
		}
		total++
	}
	t.Logf("corpus: %d events, missed=%d, false_wakes=%d", total, missed, falseWakes)
}

// BenchmarkObserve: rules cost per event (ns + B/op) — the processor and
// memory side of the rules-vs-model comparison.
func BenchmarkObserve(b *testing.B) {
	corpus := loadCorpus(b, "corpus.json")
	cfg := config{capPerHour: 6, diskLowGB: 2.0}
	w := NewWatcher(cfg)
	w.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	w.SetSink(func(WakeRequest) {})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, le := range corpus {
			w.Observe(le.Event)
		}
	}
}
