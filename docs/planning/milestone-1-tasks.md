# Milestone 1 — initial implementation task list

Status: **proposed** — for the implementation team to review against the full specification before work begins. Milestone 1 ("twin proof") is the only thing in scope. Tasks are ordered to test the riskiest idea first.

## The M1 claim

A non-technical person can do real work by talking to a collaborator that already sees their screen — proven by an LLM answering questions about a live browser and terminal with no screenshots.

## Tasks

1. **Repository scaffolding** — CI skeleton, test-runner wiring, and the Twin DSL parser as the first Rust crate.
2. **Twin DSL v1** — parser + serializer (Rust) plus the 50-saved-screen corpus. Exit: the saved-screen tests pass; quotes, line breaks and fake twin lines never create a new element.
3. **Twin service** — merge compositor + AT-SPI + adapters into Twin DSL, scoped by chat, pushed not fetched, memory-only. Exit: snapshot plus deltas equal a fresh snapshot after 1,000 random changes.
4. **Adapters** — browser page structure (CDP/DevTools protocol) and terminal contents (pty). Exit: both feed the twin with correct roles and trust labels.
5. **LLM gateway (Go)** — OpenRouter client with token counting and the privacy fields (`provider.only`, `allow_fallbacks=false`, `require_parameters`, `data_collection=deny`, `zdr`). Exit: token counts match OpenRouter's own usage figures.
6. **Prototype watcher (Go)** — fixed rules plus events. Exit: a comparison of watcher rules vs a small local model (memory, CPU, missed events, false wake-ups).
7. **Minimal Hermes connection (read-only)** — the `pre_llm_call` hook injects the twin; all built-in tools (including computer use) are blocked; the twin can be read but nothing acted on. Exit: proof that all Hermes built-in tools can be blocked, and that old snapshots can be removed from a Hermes conversation.
8. **M1 demo** — the LLM answers questions about the live screen without screenshots.
9. **Measurements** — twin coverage, speed, memory, tokens and cost per turn, against the targets in the technical spec.
10. **Model verification** — at least three OpenRouter models, forming the first advice list.
11. **Confinement research** — a recommended mechanism mix (AppArmor, Landlock, systemd sandboxing, network namespaces) plus a working DMZ example.
12. **Spec corrections** — proposed changes to the two specifications, surfaced back to the author.

## Test environments

- **Primary:** Ubuntu 26.04 LTS + GNOME virtual machine, 8 GB, cloud LLM via OpenRouter (hosted on moxy).
- **Later:** a laptop (real microphone, battery, graphics) and a GPU desktop (local LLM, offline).

## Exit criteria for M1

Every deliverable in the technical spec's "Milestone 1 handover" checklist, plus the M1 demo passing at least 9 of 10 runs.
