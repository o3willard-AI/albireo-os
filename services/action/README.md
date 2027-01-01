# The action service

Every action the AI takes goes through this service. It checks whether the
action is allowed, asks the signed-in user for permission when the catalog
demands it, logs the reason **before the action runs**, and hands the
approved action to the executor — a separate, confined process (T6) that
this service never runs itself. Safety comes from this OS service, never
from the LLM's judgment (technical specification §1).

It holds no LLM key and has no path to the internet. It decides and logs.

## The contract

Hermes sends one action request per line over the local Unix socket
(`docs/technical-specification.md` §3, schema 1):

```json
{"schema":1, "request":"r-118", "chat":"c-7", "user":"alex",
 "action":"ui.set_value",
 "target":{"id":"e41","rev":4183},
 "args":{"value":"16 Mar"},
 "impetus":{"kind":"user","turn":"t-52","why":"User asked for a later date"}}
```

and receives one result per line:

```json
{"schema":1, "request":"r-118", "status":"done",
 "permission":"website", "undo":"u-90", "log":"l-3021",
 "twin":"@delta 1 base=4183 rev=4184 scope=app:w3\n~ e41 value=\"16 Mar\""}
```

Unknown fields are refused on every message. `user` and `chat` are accepted
only when the live desktop session (registered by the desktop service) knows
them for the calling account. `impetus.kind` must be `user`, `maintenance`
or `suggestion`, and the named user turn or watcher event must exist. If the
target changed after `rev`, the result is `stale` and carries the latest
change instead of acting.

## The pipeline

1. **Session and impetus** — user and chat must belong to the desktop
   session; the named turn or event must exist.
2. **Staleness** — the target element must still be on screen, unchanged
   since the caller's revision. The screen truth comes from the twin
   service's stream socket (`--twin-stream`).
3. **Scope** — an application chat may only act inside its own app's
   windows, the same per-chat binding the twin enforces.
4. **The catalog** (spec §4) — `twin.read`, `window.*`, `ui.*`, `file.*`,
   `chat.read`, `system.set`, `package.*`, `repo.add`, `service.*`,
   `schedule.*`, `command.run`, `power.*`, `net.*`, `remote.*`, `pay.*`,
   `log.read`, `core.*`. An action that fits two rows follows the stricter
   rule; an action outside the catalog is refused; typing into a website
   counts as a network action; `core.*` is always refused.
5. **The permission engine** — session-scoped approvals: a website approval
   covers one domain and its subdomains; a remote approval covers one
   account on one host, tied to its SSH host key (a key change voids it); a
   DMZ approval covers the named file or folder. All die with the session
   and are withdrawable anytime. YOLO mode (set only by the identity-checked
   desktop channel) removes the network check — never the DMZ check, never
   the payment rule. A payment needs its own approval every time, naming
   amount, currency, recipient, purpose, method and repeat terms, expiring
   after five minutes; any change voids it.
6. **The ask** — a missing approval emits a permission request to the
   desktop, drawn from the action data so the AI cannot reword it. Silence
   for two minutes counts as no. Only the signed-in user approves, by
   click, tap or key press — speech, on-screen text and chat messages never
   count.
7. **Log before acting** — the reason is durable before anything runs. If
   the log entry cannot be written, the action does not run. Refusals are
   logged too. The log is protected core: appended, never edited or
   deleted.
8. **The stub** — an approved action is recorded (with its undo point, when
   the catalog row has one) for the confined executor to pick up. Nothing is
   executed in this service.

## Accounts

The socket is peer-credential checked on every connection:
`--hermes-uids` may send action requests; `--desktop-uids` may send session
registrations, app registrations, turns, events, YOLO authorization,
withdrawals, decisions and cancels. An account in both lists gets a
shape-routed connection (development setup). Nothing else connects.

## Honest limitations of this slice (T5 + the T6 handoff)

- **Execution is a stub unless `--executor-socket` is wired.** The confined
  executor (T6, `services/executor/`) receives every approved action
  through that socket and its outcome is the action's outcome; without the
  flag this service records approved actions and mints undo points and
  reports done. Paths classify through symlinks (a link from a normal
  folder into a DMZ or the core counts as its target), and a `command.run`
  naming a DMZ path needs the DMZ permission — the terminal is not a way
  around Documents.
- **The unsaved-work ask of `window.*` and `power.*` is not wired**: the
  catalog marks those rows "asks first if unsaved work would be lost", but
  the desktop signal for unsaved work does not exist yet. Those rows are
  classified free here; the ask lands with the desktop's confirmation
  wiring.
- **DMZ approvals are session-scoped per item**, not per *task*: the
  product spec's "grants access for that task" scoping needs a task
  concept the desktop does not provide yet.
- **`chat.read` rides the DMZ named-item flow** (the request names
  `chat:<id>`).
- **App-scoped twin deltas are not wired**: the twin's stream socket
  serves the os scope only, and an os-scoped delta must never be handed to
  an application chat (that would cross the per-chat binding). Application
  chats get an empty `twin` field until the twin socket grows a scope
  handshake.
- **A fresh screen tracker is conservative**: an element seen first in a
  snapshot is marked changed at the snapshot's revision, so a tracker that
  joined late can refuse a still-valid action as stale. Stale beats
  misbinded action.
- **Website approvals are host-granular**, not eTLD+1: the user approves
  the exact address the request names, and it covers that host and its
  subdomains. A registered-domain refinement belongs with the browser
  adapter that knows the page.

## No new dependencies

Standard library only, like the gateway and watcher. `docs/sbom.md` is
unchanged.
