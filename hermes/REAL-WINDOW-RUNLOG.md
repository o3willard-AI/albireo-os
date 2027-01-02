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

