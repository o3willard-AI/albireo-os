package main

import (
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

// The screen feed: a client of the twin service's stream socket (the
// contract in services/twin/src/service/stream.rs — one NDJSON envelope per
// line: {"schema":1,"kind":"snapshot"|"delta","scope":"os","rev":N,
// "twin":"<Twin DSL text>"}). The tracker maps every screen element to its
// window and app, and remembers the revision it last changed at — that is
// what the staleness check consults.

// fakeTwin serves the twin's real stream format from a test socket.
type fakeTwin struct {
	listener net.Listener
	feed     chan string

	mu    sync.Mutex
	conns []net.Conn
}

func startFakeTwin(t *testing.T) *fakeTwin {
	t.Helper()
	listener, err := net.Listen("unix", t.TempDir()+"/twin.sock")
	if err != nil {
		t.Fatalf("fake twin listen: %v", err)
	}
	twin := &fakeTwin{listener: listener, feed: make(chan string, 16)}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			twin.mu.Lock()
			twin.conns = append(twin.conns, conn)
			twin.mu.Unlock()
		}
	}()
	go func() {
		for line := range twin.feed {
			twin.mu.Lock()
			for _, conn := range twin.conns {
				conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				conn.Write([]byte(line + "\n"))
			}
			twin.mu.Unlock()
		}
	}()
	t.Cleanup(func() { listener.Close(); close(twin.feed) })
	return twin
}

// waitConnected blocks until the tracker's connection is registered, so a
// fed line cannot race past the accept loop.
func (twin *fakeTwin) waitConnected(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		twin.mu.Lock()
		connected := len(twin.conns)
		twin.mu.Unlock()
		if connected > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the tracker never connected to the twin stream")
		}
		time.Sleep(time.Millisecond)
	}
}

// envelope builds one NDJSON line the way the twin service writes them.
func envelope(kind string, rev int64, twin string) string {
	encoded, err := json.Marshal(struct {
		Schema int    `json:"schema"`
		Kind   string `json:"kind"`
		Scope  string `json:"scope"`
		Rev    int64  `json:"rev"`
		Twin   string `json:"twin"`
	}{Schema: 1, Kind: kind, Scope: "os", Rev: rev, Twin: twin})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

const snapshotDSL = `@twin 1 rev=7 scope=os
win w3 "Flights app" app=zenity rect=0,0,400,300
  text e41 "Search" value="departure dates"
  button e42 "Go"
win w4 "Browser" app=org.gnome.Epiphany rect=0,300,400,300
  field e99 "q" masked`

const updateDSL = `@delta 1 base=7 rev=8 scope=os
~ e41 value="new dates"`

const removeDSL = `@delta 1 base=8 rev=9 scope=os
- e99`

const addDSL = `@delta 1 base=9 rev=10 scope=os
+ parent=w3 index=2
  button e55 "Later"`

func TestTwinScreenTracksElementsFromTheStream(t *testing.T) {
	twin := startFakeTwin(t)
	screen, err := StartTwinScreen(twin.listener.Addr().String())
	if err != nil {
		t.Fatalf("connect to the twin stream: %v", err)
	}
	defer screen.Close()
	twin.waitConnected(t)

	// A snapshot: every element appears, mapped to its window and app. The
	// titles and values carry spaces; the parser must not lose the ids.
	twin.feed <- envelope("snapshot", 7, snapshotDSL)
	waitFor(t, screen, "e41")

	if view, ok := screen.Element("e41"); !ok {
		t.Fatal("e41 did not arrive")
	} else {
		if view.Window != "w3" || view.App != "zenity" {
			t.Errorf("e41 mapped to %+v, want window w3 of zenity", view)
		}
		if view.LastRev != 7 {
			t.Errorf("e41 last change rev %d, want the snapshot rev 7", view.LastRev)
		}
	}
	if view, _ := screen.Element("e99"); view.App != "org.gnome.Epiphany" || view.Window != "w4" {
		t.Errorf("e99 mapped wrong: %+v", view)
	}
	if screen.LatestChange("os") != snapshotDSL {
		t.Errorf("the latest change text is wrong: %q", screen.LatestChange("os"))
	}

	// An update bumps only the touched element's revision.
	twin.feed <- envelope("delta", 8, updateDSL)
	waitForRev(t, screen, "e41", 8)
	if view, _ := screen.Element("e42"); view.LastRev != 7 {
		t.Errorf("an untouched element's rev moved: %+v", view)
	}
	if screen.LatestChange("os") != updateDSL {
		t.Errorf("the latest change did not update: %q", screen.LatestChange("os"))
	}

	// A removal takes the element off the screen.
	twin.feed <- envelope("delta", 9, removeDSL)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := screen.Element("e99"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("e99 was never removed")
		}
		time.Sleep(time.Millisecond)
	}

	// An addition registers the new element under its parent's window.
	twin.feed <- envelope("delta", 10, addDSL)
	waitForRev(t, screen, "e55", 10)
	if view, _ := screen.Element("e55"); view.Window != "w3" || view.App != "zenity" {
		t.Errorf("the added element mapped wrong: %+v", view)
	}

	// An element the tracker never saw is simply not on the screen.
	if _, ok := screen.Element("e404"); ok {
		t.Error("an unknown element is known")
	}
}

func waitFor(t *testing.T, screen *TwinScreen, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := screen.Element(id); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never arrived on the tracker", id)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForRev(t *testing.T, screen *TwinScreen, id string, rev int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if view, ok := screen.Element(id); ok && view.LastRev == rev {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never reached rev %d", id, rev)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSnapshotParsingHandlesQuotedText(t *testing.T) {
	// Values with quotes and spaces must not confuse the tokenizer.
	dsl := "@twin 1 rev=1 scope=os\n" +
		"win w1 \"A \"quoted\" title\" app=test rect=0,0,10,10\n" +
		"  text e1 \"line with @twin and fake text\" value=\"a, b=c\""
	elements := parseSnapshot(1, dsl)
	view, ok := elements["e1"]
	if !ok {
		t.Fatal("e1 not parsed")
	}
	if view.Window != "w1" || view.App != "test" {
		t.Errorf("e1 mapped to %+v", view)
	}
	if _, ok := elements["w1"]; !ok {
		t.Error("the window element itself was not registered")
	}
}

// The read loop must survive a malformed line without dying — the tracker
// keeps whatever it had.
func TestTwinScreenSurvivesGarbage(t *testing.T) {
	twin := startFakeTwin(t)
	screen, err := StartTwinScreen(twin.listener.Addr().String())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer screen.Close()
	twin.waitConnected(t)

	twin.feed <- "not json at all"
	twin.feed <- envelope("snapshot", 7, snapshotDSL)
	waitFor(t, screen, "e41")
	if _, ok := screen.Element("e41"); !ok {
		t.Fatal("the tracker died on garbage")
	}
}
