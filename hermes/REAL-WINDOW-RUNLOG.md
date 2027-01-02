# The real-window run log (wi-desktop-19)

One model turn answered from a **live** app window — the real
`gtk4-demo` mapped inside the nested shell, the real merged twin
(scene geometry + a11y content, wi-desktop-18) over the real §3
stream socket, the real Hermes v1.1.0 chain.

**The model is the mock** (`hermes/demo/mock_model.py`): this box's
OpenRouter key does not authenticate (401, recorded in wi-desktop-12)
and no local model answers on this network — the run is honestly
labelled, never claimed as a real-model run. The mock's *input* is
the real wire: the model log below is exactly what a provider would
receive — the injected twin carrying the live window's
`rect`/`app_id` and its `Demo list` buttons — and the mock's
demo-list mode answers by naming the real entries it found in that
input. Driver: `hermes/real_window_demo.py`.

### the shell is up (nested, Xvfb, llvmpipe)
wayland socket: wayland-1

### the merged twin is warm
win w1 "GTK Demo" app=org.gtk.Demo4 rect=512,360,800,600 focused
  win e333 "GTK Demo"
    group e650
      group e371
        group e764 "Search"
          group e823
        group e220
          list e797 "Demo list"
            item e143 selected
              button e602 "GTK Demo" focused
                text e541 "GTK Demo"
            item e367
              button e983 "Application Class"


### the turn ran against the live window
question: 'What does the demo window list?'
status=completed
reply: The GTK Demo window lists: "Application Class", "Assistant", "Benchmark", "Builder", "Clipboard", "Close", "Combo Boxes", "Constraints".

### VERDICT
- PASS warm: the merged twin carries the live window: scope=app:org.gtk.Demo4 rev=154 — rect, app_id and Demo list all present in the probe envelope
- PASS gate 3: the injected twin carries the real window (rect/app_id AND Demo list content): twin block present: True; app_id=org.gtk.Demo4 in twin: True; Demo list in twin: True; buttons found in the twin: ['Application Class', 'Assistant', 'Benchmark', 'Builder', 'Clipboard', 'Close']
- PASS gate 4: the (mock) model's reply names real entries from the LIVE window's list: reply names ['Application Class', 'Assistant', 'Benchmark', 'Builder', 'Clipboard', 'Close', 'Combo Boxes', 'Constraints'] — entries parsed from the model's own input (the injected twin), mock brain, real content



---

# wi-desktop-20 — the act path on the real desktop

The same chain, extended with the ACT turn: "What is today's date and
time?" — a question the model cannot answer from the window alone and
must DO. The executor (the confined runner) now boots too — via sudo,
as root, the one thing root is for — and the action service is wired
to it with --executor-socket.

**The executor needs the demo user's home**: it derives
`InaccessiblePaths=/home/<user>/Documents` from the request's user,
and a missing home kills every unit with `status=226/NAMESPACE`
(found by the bring-up; the driver creates the home first).

The full act chain, from the wires (2027-01-02, all seven gates
PASS):

 (nested, Xvfb, llvmpipe)
wayland socket: wayland-1

### the merged twin is warm
win w1 "GTK Demo" app=org.gtk.Demo4 rect=512,360,800,600 focused
  win e857 "GTK Demo"
    group e463
      group e505
        group e123 "Search"
          group e529
        group e525
          list e662 "Demo list"
            item e103 selected
              button e755 "GTK Demo" focused
                text e351 "GTK Demo"
            item e692
              button e525 "Application Class"


### the turn ran against the live window
question: 'What does the demo window list?'
status=completed
reply: The GTK Demo window lists: "Application Class", "Assistant", "Benchmark", "Builder", "Clipboard", "Close", "Combo Boxes", "Constraints".

### the act turn ran
question: "What is today's date and time?"
status=completed
reply: Today's date and time: Running as unit: albireo-action-r-807693-1.service; invocation ID: c9b8c07cb3314472aaf77170cef25971
Sat Jan  2 08:11:38 AM UTC 2027
Finished with result: success
Main processes terminated with: code=exited/status=0
Service runtime: 58ms
CPU time consumed: 56ms
Memory peak: 256.0K
Memory swap peak: 0B

### VERDICT
- PASS warm: the merged twin carries the live window: scope=app:org.gtk.Demo4 rev=144 — rect, app_id and Demo list all present in the probe envelope
- PASS read gate: the REAL request (bridge) carried the twin with the live window: twin block: True; app_id=org.gtk.Demo4 in twin: True; buttons in the twin: ['Application Class', 'Assistant', 'Benchmark', 'Builder', 'Clipboard', 'Close']; Demo list in twin: True
- PASS read gate: the (mock) model's reply names real entries from the LIVE window's list: reply names ['Application Class', 'Assistant', 'Benchmark', 'Builder', 'Clipboard', 'Close', 'Combo Boxes', 'Constraints'] — parsed from the bridge-request twin, mock brain, real content
- PASS act gate: the model's act call became a schema-1 action request (command.run): mcp log: action=command.run, args={'command': 'date'}
- PASS act gate: the action service logged the reason BEFORE acting (log-before-act): pre-entry: l-1 permission=free reason="The user asked for today's date and time."; done-entry: l-2
- PASS act gate: the executor ran the command confined (a transient systemd unit) and its Output is the REAL date: executor output: 'Running as unit: albireo-action-r-807693-1.service; invocation ID: c9b8c07cb3314472aaf77170cef25971\nSat Jan  2 08:11:38 '; the box's own date today: 'Sat Jan  2 08:11'
- PASS act gate: the (mock) model's reply carries the executor's REAL Output: reply: "Today's date and time: Running as unit: albireo-action-r-807693-1.service; invocation ID: c9b8c07cb3314472aaf77170cef259" — parsed from the tool result

