#!/usr/bin/env python3
"""Generate corpus.json: a simulated day of watcher events with ground
truth (should_wake).

Clear-cut cases (70%): the four fixed-rule conditions from the spec —
failed service, low disk, finished download, due reminder, plus security
events. Ambiguous cases (30%): human-judgment events no fixed rule can
decide (a screen needs proofreading, a tooltip explains an error code,
a window asks for confirmation). Those ground to should_wake=False for
the RULES (rules must not fire on them), and the local model is
expected to produce notes/wakes on them — the comparison measures
exactly that split.
"""
import json
import random

random.seed(20261207)

events = []

# --- clear-cut: service failures (should wake) ---
for svc in ["vr-screen", "print-spooler", "wifi-daemon", "font-config"]:
    events.append({"event": {"type": "service_failure", "service": svc, "window": "desktop"},
                   "should_wake": True})

# --- clear-cut: low disk (should wake) ---
for free in [0.4, 1.0, 1.7, 2.0]:
    events.append({"event": {"type": "low_disk", "free_gb": free}, "should_wake": True})

# --- not low disk (should NOT wake) ---
for free in [2.1, 7.5, 42.0]:
    events.append({"event": {"type": "low_disk", "free_gb": free}, "should_wake": False})

# --- clear-cut: downloads (should wake) ---
for path in ["/home/albireo/Downloads/firmware.iso", "/home/albireo/Downloads/photos.tar.gz"]:
    events.append({"event": {"type": "download_completed", "path": path}, "should_wake": True})

# --- clear-cut: reminders (should wake; exempt from cap) ---
for what in ["call the county office", "pick up the medication"]:
    events.append({"event": {"type": "reminder_due", "what": what}, "should_wake": True})

# --- clear-cut: security (should wake; exempt) ---
for _ in range(2):
    events.append({"event": {"type": "security"}, "should_wake": True})

# --- ambiguous (rules must NOT wake; a model might note/wake) ---
ambiguous = [
    ("A document asks you to proofread before sending.", False),
    ("A tooltip explains error code 0x2C.", False),
    ("A window asks: 'Save changes before closing?'", False),
    ("A terminal prompt shows 3 warnings from a linter.", False),
    ("The clock in the menu bar shows 14:32.", False),
    ("A notification says a game update finished.", False),
    ("An email preview says the meeting moved to 3 pm.", False),
    ("A settings page shows an available update.", False),
    ("A chart on screen finished rendering.", False),
    ("A search box still shows the last query.", False),
    ("An alert banner says storage sync completed.", False),
    ("The editor highlights a misspelled word.", False),
]
for text, flag in ambiguous:
    events.append({"event": {"type": "ambiguous", "what": text, "window": "desk"},
                   "should_wake": flag})

# --- hidden-window events (must never fire) ---
for _ in range(3):
    events.append({"event": {"type": "service_failure", "service": "bank-app",
                             "window": "hidden/private", "hidden": True},
                   "should_wake": False})

random.shuffle(events)
with open("corpus.json", "w") as f:
    json.dump(events, f, indent=1)
print(f"wrote corpus.json: {len(events)} events, "
      f"{sum(1 for e in events if e['should_wake'])} should-wake")
