### binaries built
twin-service (cargo) and gateway (go) rebuilt from the branch.

### plugin enablement (CLI)
$ hermes plugins enable albireo-twin → rc=0
Plugin 'albireo-twin' is already enabled.

[0;36m☤ Hermes Agent Setup[0m

[0;36m→[0m Checking for uv...
[0;32m✓[0m pinned uv found (uv 0.13.5 (x86_64-unknown-linux-gnu))
[0;36m→[0m Installing python + tools + dependencies via pm (hash-verified via uv.lock)...
[0;36m→[0m (first run on a fresh checkout can take 1-5 minutes)
Python 3.14 is already installed
Preparing the isolated Hermes runtime…
  → Installing Python dependencies…
  ✓ Installing Python dependencies
  ffmpeg:   3.3%  4.0 MiB / 120.7 MiB
  ffmpeg:   6.6%  8.0 MiB / 120.7 MiB
  ffmpeg:   9.9%  12.0 MiB / 120.7 MiB
  ffmpeg:  13.3%  16.0 MiB / 120.7 MiB
  ffmpeg:  16.6%  20.0 MiB / 120.7 MiB
  ffmpeg:  19.9%  24.0 MiB / 120.7 MiB
  ffmpeg:  23.2%  28.0 MiB / 120.7 MiB
  ffmpeg:  26.5%  32.0 MiB / 120.7 MiB
  ffmpeg:  29

$ hermes plugins list → rc=0
Plugins                                     
┏━━━━━━━━━━━━━━━━━━━━━┳━━━━━━━━━━━━━┳━━━━━━━━━┳━━━━━━━━━━━━━━━━━━━━━━┳━━━━━━━━━┓
┃ Name                ┃ Status      ┃ Version ┃ Description          ┃ Source  ┃
┡━━━━━━━━━━━━━━━━━━━━━╇━━━━━━━━━━━━━╇━━━━━━━━━╇━━━━━━━━━━━━━━━━━━━━━━╇━━━━━━━━━┩
│ browser-browser-use │ enabled     │ 1.0.0   │ Browser Use          │ bundled │
│                     │             │         │ (https://browser-us… │         │
│                     │             │         │ cloud browser        │         │
│                     │             │         │ backend. Supports    │         │
│                     │             │         │ both direct          │         │
│                     │             │         │ BROWSER_USE_API_KEY  │         │
│                     │             │         │ and the managed Nous │         │
│                     │             │         │ tool gateway. Also   │         │
│                     │             │         │ powers the 'Nous     │         │
│                     │             │         │ Subscription' UX     │         │
│                     │             │         │ flow that bills      │         │
│                     │             │         │ usage to a Nous      │         │
│                     │             │         │ subscription.        │         │
│ browser-browserbase │ enabled     │ 1.0.0   │ Browserbase          │ bundled │
│                     │             │         │ (https://browserbas… │        

### hermes turn
prompt: 'What windows are on my screen right now?'
rc=0
stdout tail: 'ight search is in view. This connection is read-only in Milestone 1, so I will answer in text.\n────────────────────────────────────────\n\nResume this session with:\n  hermes --resume local-18a2f563650d2c037353465d196211185a62d35a3c07b3aa34653bb2adc2e534\n\nSession:        local-18a2f563650d2c037353465d196211185a62d35a3c07b3aa34653bb2adc2e534\nDuration:       16s\nMessages:       2 (1 user, 0 tool calls)'
stderr tail: '(x86_64-unknown-linux-gnu))\n\x1b[0;36m→\x1b[0m Installing python + tools + dependencies via pm (hash-verified via uv.lock)...\n\x1b[0;36m→\x1b[0m (first run on a fresh checkout can take 1-5 minutes)\nPython 3.14 is already installed\n✓ ffmpeg\n✓ node\n✓ npm\n✓ pnpm\n✓ python\n✓ ripgrep\n✓ just\n✓ venv\n✓ test environment\n✓ chromium\n✓ cua-driver\n\x1b[0;32m✓\x1b[0m Tools + dependencies installed (hash-verified via pm + uv.lock)'

### hermes (continue) turn
prompt: 'Has the screen changed? Answer briefly.'
rc=0
stdout tail: 'light search is in view. This connection is read-only in Milestone 1, so I will answer in text.\n────────────────────────────────────────\n\nResume this session with:\n  hermes --resume local-18a2f563650d2c037353465d196211185a62d35a3c07b3aa34653bb2adc2e534\n\nSession:        local-18a2f563650d2c037353465d196211185a62d35a3c07b3aa34653bb2adc2e534\nDuration:       1s\nMessages:       4 (2 user, 0 tool calls)'
stderr tail: '(x86_64-unknown-linux-gnu))\n\x1b[0;36m→\x1b[0m Installing python + tools + dependencies via pm (hash-verified via uv.lock)...\n\x1b[0;36m→\x1b[0m (first run on a fresh checkout can take 1-5 minutes)\nPython 3.14 is already installed\n✓ ffmpeg\n✓ node\n✓ npm\n✓ pnpm\n✓ python\n✓ ripgrep\n✓ just\n✓ venv\n✓ test environment\n✓ chromium\n✓ cua-driver\n\x1b[0;32m✓\x1b[0m Tools + dependencies installed (hash-verified via pm + uv.lock)'

### model-requests captured
[
 {
  "model": "local-model",
  "tools": null,
  "message_count": 2
 },
 {
  "model": "local-model",
  "tools": null,
  "message_count": 4
 }
]

### VERDICT
- PASS 1. twin injected per turn (12 Mar screen → 14 Mar screen): turn1 has 12 Mar: True; turn2 has 14 Mar: True
- PASS 2. all built-in tools blocked (no tools on the wire): tools on the wire: [None, None]; plugin loaded: True; pre_llm_call hook invocations: 2
- PASS 3. old twin snapshot dropped (API-server conversation control): run-2 turn request #4: old 12 Mar twin absent: True, newest twin present: True, turn-1 text kept: True
- PASS 4. LLM address points at the gateway only: config base_url → bridge: True; requests through the bridge: 12
- PASS 5. OS confinement: a full hermes turn under systemd ProtectSystem=strict: confined turn completed: True (model requests 6→7); /etc write refused: True

