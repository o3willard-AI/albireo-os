# Spec corrections — Milestone 1 (wi-albireo-11)

Milestone 1's implementation surfaced places where the specs' assumptions did not match how Hermes v1.1.0 (and our own services) actually behave. This is the changelog of every correction folded back into the two specs — accuracy only, no redesign. Each entry names the behavior it corrects and the code or run log that grounds it.

## Technical specification

### 1. §5 "Only the newest twin snapshot stays in the conversation" — the real mechanism

**Was:** the rule asserted older snapshots are removed and that M1 must prove Hermes allows this.

**Now (§5, LLM usage):** states the measured mechanism. `pre_llm_call` context is ephemeral in v1.1.0 (added to the current turn's request only, never to the session's message list), **but** the CLI chat path persists each turn's `api_content` sidecar — the exact bytes sent live, injected twin included — and replays it verbatim on continuation, so old twins accumulate on that path. The working mechanism is the one §3 already assigns conversation ownership to: the adapter drives turns through the local API server, where `/v1/runs` `conversation_history` is authoritative.

**Grounding:** wi-albireo-07's wire log (`hermes/demo/RUNLOG.md`, gate 3): run 2's turn request carries turn 1's plain text and the newest twin, and no old twin. The sidecar replay is v1.1.0's documented prompt-cache behavior (historical rows replay their `api_content`); the persistence was observed on the wire (turn 2's request contained turn 1's twin verbatim).

### 2. §3 "Connecting Hermes" — exit-75 stale-gateway operational note

**Was:** nothing. A killed Hermes run could leave every later turn failing with no documented cause.

**Now (§3, after the per-chat session paragraph):** a stale gateway that still owns the host makes fresh gateways refuse to start with exit 75 (EX_TEMPFAIL, transient by design — "A gateway already owns this host and has not published its served set yet"). The adapter must sweep stale gateway processes and the spawn ledger before starting.

**Grounding:** observed live during wi-albireo-07 (scratch home `logs/errors.log`, two refusals logged); fixed by `sweep_stale()` in `hermes/demo/run_demo.py`, after which all five gates passed.

### 3. §3 "Connecting Hermes" — the LLM access row names the bridge

**Was:** "Custom LLM address — points to the LLM gateway only," with no statement of how an OpenAI-speaking Hermes reaches a line-protocol gateway.

**Now:** the row names the shipped bridge (`hermes/gateway_bridge.py`, wi-albireo-07): Hermes speaks OpenAI HTTP, the gateway its schema-1 socket protocol, and v1.1.0 streams every turn, so the bridge translates both directions including SSE — no OpenRouter address is ever configured.

**Grounding:** wi-albireo-07: before the bridge spoke SSE, every turn failed with `EmptyStreamError` after 3×3 retries against a plain-JSON bridge; with SSE, turns completed (turn 1 answered in ~1 s). The failure and fix are both in the demo run logs.

### 4. §3 service contracts — M1 implementation notes under the table

**Was:** the table's rows were unimplemented contracts when written.

**Now:** a note under the table maps the live rows to code: the strict screen-change contract (`services/twin/src/service/receive.rs` — schema 1, unknown fields refused, the DSL fragment parsed by the twin's own parser); the Twin → Hermes stream channel (`services/twin/src/service/stream.rs` — one connection per subscribed chat, current snapshot immediately then deltas, NDJSON envelopes carrying scope, `rev` and the Twin DSL text; the per-chat Chat ID binding arrives with the desktop app); and the gateway bridge for the Hermes → LLM gateway row.

**Grounding:** the referenced files; the envelopes' shape is asserted by `service::stream::tests::a_late_connection_starts_from_the_current_state` (late joiners get the current state, not a replay of history).

### 5. §2 rule 1 — root-window delta adds are inexpressible; the escape hatch covers them

**Was:** rule 1 implied every change can be a delta with the snapshot fallback reserved for a receiver that lost its base.

**Now:** rule 1 also states that the delta grammar cannot add a new top-level window (`+ parent=` needs an existing parent), so a window opening or being retitled at the root makes the sender fall back to a fresh snapshot — the same escape hatch.

**Grounding:** `services/twin/src/service/diff.rs` — the LCS diff flags root-level adds as inexpressible (`root_adds`), and `TwinService::emit` then sends a snapshot; proven end-to-end in the wi-albireo-03 tests (`snapshot_then_deltas_equals_fresh_snapshot` replays the exact wire protocol, root adds included).

## Product specification

### 6. "Where it comes from" — source precedence stated

**Was:** the four-source table implied a merge with no stated precedence.

**Now:** one sentence: an app adapter's content wins over the accessibility tree's for the same window (the twin service applies that precedence), and the browser and terminal adapters are the first two to fill those slots.

**Grounding:** `services/twin/src/service/mod.rs` — `A11yContent` is applied only when the window's content is not already adapter-owned; the wi-albireo-03/04 tests cover the precedence and both adapters' delivery.

## Checked and left alone (no mismatch found)

- **§2 grammar and vocabulary** — the parser, serializer, corpus and 1,000-change property test (wi-albireo-01/02) implement them exactly: 20 roles, 6 flags, ID shape, BARE charset, JSON strings, two-space indents, rules 4–8 semantics. No drift.
- **§6 Twin tests** — 50 saved screens exist with role/app/scoping coverage asserted (`tests/corpus_round_trip.rs`), the property test passes unchanged, injection tests pass.
- **Watcher contract (§3 table + limits)** — `services/watcher/watcher.go` implements the fixed rules (service-failed, low-disk, download-completed, reminder-due), refuses hidden-window events, and builds wake requests carrying event ID and reason, matching the spec rows and limits.
- **Confinement (§3 no-isolation bullet)** — already corrected by wi-albireo-10, including the honest wi-albireo-07 DAC correction; referenced from the spec.
