# The executor

Approved actions run here — and nowhere else. The action service
(`services/action`, wi-desktop-05) decides and logs; this service receives
the approved action over its socket, runs the process-shaped part inside a
transient systemd unit carrying the **full confinement set from
`docs/confinement.md` §4**, and reports what happened. If the scope cannot
be created, the action does not run: fail closed, always.

It runs as root for exactly one thing: creating system scopes for executed
actions. Every executed action itself runs as a dedicated unprivileged
account (`--account-uid`, default 900), never root.

## The contract

The action service submits one approved action per line (schema 1, unknown
fields refused, only the action service's account may submit — peer
credentials checked per connection):

```json
{"schema":1,"request":"r-118","chat":"c-7","user":"alex",
 "action":"command.run","args":{"command":"df -h"},
 "impetus":{"kind":"user","turn":"t-52","why":"User asked for disk usage"},
 "permission":"free","undo":"u-90"}
```

and receives:

```json
{"schema":1,"request":"r-118","status":"done","exit":0,"undo":"u-90"}
```

`status` is `done` (it ran confined; `exit` and `output` say the rest),
`failed` (the scope could not be created — nothing ran), `recorded` (the
action has no process form in this slice; the desktop consumes it), or
`refused` (the executor will not run it: a bad message, a core destination).

## The confinement

Every launch is `systemd-run --collect --unit=albireo-action-<id>
--uid=<account> --property=…` with the full §4 set: `ProtectSystem=strict`,
`ProtectHome=read-only`, `PrivateTmp`, `PrivateDevices`, `UMask=0077`,
`NoNewPrivileges`, empty capability sets, `RestrictSUIDSGID`, the kernel
surface blocks, `SystemCallFilter=@system-service`,
`SystemCallArchitectures=native`, `LockPersonality`, and the loopback-only
network. The set is asserted property-for-property against the doc's list
in the tests, and the base list cannot drift from the doc's transcription.
The only additions a launch ever makes:

- `ReadWritePaths=` — the parent directories of the action's own file
  targets, the narrowest grant that can create, write or delete the named
  file. A `command.run` grants nothing writable.
- `InaccessiblePaths=<user's Documents>` — for actions the user did not
  grant DMZ access, the DMZ is not merely read-only inside the sandbox: it
  is not there at all. `InaccessiblePaths` takes precedence over any
  `ReadWritePaths` grant, so a free home write cannot touch the DMZ.
- network widening for approvals (below).

Limits follow the work: the transient unit wraps the whole process tree —
a script, a second program, a background process the action starts all
inherit the confinement. A `schedule.create` registers a transient timer
with the same set (`--on-active=`), so the scheduled job is confined too.

## Network policy

The default is the doc's loopback-only set. A website- or remote-approved
action widens only the allow line — to the addresses the approved domain
or host resolves to at launch (the resolution runs through the system's
local DNS stub, the only network the executor's own unit permits). YOLO
— this session only — drops the deny and grants network generally. A
payment gets nothing special.

## The mark registry

Every file the AI writes or moves is recorded (`--marks`, JSONL,
append-only). When the user starts a marked program later, the desktop asks
this executor to run it — through the same confinement (spec §1 rule 3).

## Accounts and honesty

- `--action-uids` names the action service's account; nobody else connects.
- The shipped unit template (`albireo-executor.service`) confines the
  executor itself with the same doc set plus `ProtectHome=yes` — it
  reaches neither the internet (loopback DNS aside) nor the user's home
  directly.
- No LLM key, no screenshots, no environment reads; `os/exec` lives only
  in the launcher seam (asserted by `imports_test.go`).
- No new dependencies — Go standard library and systemd only; the SBOM is
  unchanged.

## Honest limitations of this slice (T6)

- **Live scope verification on this host was blocked**: the sandbox probe
  (`systemd-run` with the property set) hit a consent gate and was not
  run. The property set itself is already live-verified by the doc's own
  probe (`confinement.md` §4, "full-hardening-set: runtime OK"); this
  slice's tests pin the executor to that exact list, argv-for-argv, and
  fail closed on any inability to create a scope. The end-to-end live run
  on the target system is the bring-up checklist item.
- **Desktop-shaped actions are recorded, not run**: `ui.*`, `window.*`,
  `twin.read`, `chat.read`, `log.read`, `system.set`, `power.*`,
  `package.*`, `repo.add`, `remote.*`, `pay.*`, `net.open`, `net.send`
  have no process form here — the desktop/adapter wiring consumes them.
  `command.run`, `file.*`, `net.download`, `schedule.create` and
  `service.create` are executed confined.
- **`file.search` runs `grep -r`/`find`**; the pattern rides as an argument.
- **Writable grants are parent directories**: the narrowest systemd grant
  that can create a file is its directory, which is wider than the file.
  The DMZ stays protected by `InaccessiblePaths`, and the core by refusal.
- **`service.create` is a transient service creation** — persistence across
  reboot and unit-property review for created services belong to the
  integration slice.
- **Command-line DMZ detection is heuristic** (the action service scans
  the named absolute paths and resolves links); the sandbox's
  `InaccessiblePaths` is the backstop, not the primary control.
