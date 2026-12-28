# Watcher (Go prototype)

The local service that keeps the AI present between requests without
sending every screen change to a cloud LLM (technical specification
section 3, "Staying present between requests").

## What it does

Three steps, per the spec:

1. **Fixed rules** (`watcher.go`) — clear cases with no model: a failed
   service, low disk space, a finished download, a due reminder, and
   security events. Each rule watches an event and fires a wake request
   when its condition holds.
2. **A small local model** — optional and not built here (step 2 in the
   spec); `COMPARISON.md` documents the measured comparison against
   qwen2.5-0.5b for the M1 handover.
3. **Hermes wakes** with the event and its reason, and works under the
   normal permission rules (action service, never the watcher).

The watcher also replaces Hermes scheduled jobs: `tickReminders` wakes
Hermes for due reminders on a one-minute cadence, so timed work has the
same logging and permissions as everything else.

## Limits, enforced by construction

- **Six wake-ups an hour** (`Limiter`), not counting reminders and
  security events (exempt by type).
- **No tools** — the outbound vocabulary is a single struct
  (`protocol.go`): event id, reason, type, time, related window. Unknown
  fields and actions are refused at the parse boundary.
- **Never reads hidden windows** — it consumes only the twin's pushed
  event summaries, and an event beyond that scope (twin-marked `hidden`)
  is dropped before any rule runs. There is no window-query code.
- **Saves only the events that wake Hermes** — `Stats` retains only
  sent wakes; ignored/hidden/capped events are counted, never stored.
- **Nothing leaves the machine unless Hermes wakes** — the only socket
  the watcher opens is to the local Hermes adapter.

## Sockets

- Ingest: twin/system events pushed as JSON lines (`--ingest`, default
  `/run/albireo/watcher-ingest.sock`), one `IngestEvent` each.
- Wake: wake requests dialed per wake to the Hermes adapter (`--wake`,
  default `/run/albireo/hermes-adapter.sock`), one JSON line per wake.

## Run

```sh
go build ./... && go test ./...        # green
go run .                                # ingest :watcher-ingest.sock
```

Go stdlib only. No new dependencies.
