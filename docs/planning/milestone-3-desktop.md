# Milestone 3 — New desktop (with M2 "paired action" folded in)

Status: **proposed** — the next phase after the M1 twin proof (done) and the
pulled-forward installer (M5, done). M2 ("paired action") and M3 ("new desktop")
are built together, because the action service's target *is* the new shell.

## Goal

The "talk with your computer" desktop: a background, a full-width taskbar, and a
centered chat window floating above it. Every item is a chat — an OS chat (sees
every window), topic chats, and per-application chats (each scoped to its app).
The AI reads the desktop through the twin (structured text, no screenshots) and
acts through the action service (permission-checked, logged). "Conversational
files" replace the file-manager model.

**Exit test:** the five-activity demo works without a file manager — find
without searching, start a whole activity, point with words, let the computer
look after itself, ask for the reason.

## Decisions

1. **Desktop foundation — RESOLVED (wi-desktop-02, merged `0b8300f`):** the
   measured comparison (`docs/planning/desktop-foundation.md`) chose a
   **purpose-built Rust compositor on Smithay**, with a **GNOME Shell
   extension** as the fallback if Wave 1 overruns. AT-SPI cannot report window
   geometry on Wayland (`[0,0,w,h]` everywhere), so the twin's
   geometry/stacking/focus/`scope=app:<id>` path must come from the compositor —
   and only a compositor we own publishes it first-class. The twin's a11y
   *content* path is compositor-independent (measured identical on
   GNOME/COSMIC/purpose-built), so wi-desktop-01's GNOME results carry over.
2. **M2 folded into M3:** the action service + permissions + log are built as
   part of this phase, not against the standard GNOME desktop.

## Scope (folded M2 + M3)

- The desktop shell: taskbar, chat windows, application frames, conversational files.
- The twin's live desktop path (AT-SPI/a11y + compositor, no screenshots).
- The action service: action catalog, permission checks, executor + confinement, log.
- The per-chat Hermes adapter (each chat = a Hermes session; the plugin injects the twin).
- The five-activity demo (the exit test).

## Decomposition

**Wave 0 — desktop foundation (risk-first):**

- **T1** — prove the twin on GNOME: the AT-SPI/a11y + compositor live path, so
  the twin reads a real GNOME desktop (windows, apps, text) as Twin DSL.
  **DONE — merged `58b1142` (wi-desktop-01).**
- **T2** — compare COSMIC's components with a purpose-built shell, and recommend
  the foundation. **DONE — merged `0b8300f` (wi-desktop-02)** — see
  `docs/planning/desktop-foundation.md`.

**Wave 1 — the shell (on the purpose-built Smithay compositor):**

- **T3** — the compositor foundation + the scene publisher: a real Smithay
  compositor (seat, outputs, window management) + a layer-shell taskbar + the
  centered chat frame + the `albireo.desktop.scene/1` scene publisher
  (rect/stacking/focused/scope), wired into the twin's compositor source. Exit:
  a running compositor whose scene gives the twin real geometry + scope.
- **T4** — the chat model: OS/topic/application chats + the per-chat Chat ID
  binding + application frames. Exit: multiple chats scoped correctly.

**Wave 2 — the action path (M2):**

- **T5** — the action service: the action catalog + permission checks + the log
  (security-sensitive; second review + attack tests required).
- **T6** — the executor + confinement: the confined process running approved work.
- **T7** — the Hermes adapter: per-chat sessions, twin injection, action requests.

**Wave 3 — complete the desktop:**

- **T8** — application frames: each app gets a chat panel that sees only that app.
- **T9** — conversational files: every item is a chat, no file manager.

**Wave 4 — demo + measurements:**

- **T10** — the five-activity demo (the exit test).
- **T11** — measurements against the technical-spec targets + spec corrections.

## Agent mapping (provisional)

Sergey: T3 (compositor), T4 (chat model), T5, T6 (tricky/security). Mark: T7, T8
(mid). Mike: T9 (mechanical). Hephaestus: T10 (demo verification on the VM) + T11
(measurements).

## Exit criteria

- The five-activity demo passes ≥ 9 of 10 runs (typed + recorded speech).
- Twin coverage, speed, memory, tokens and cost measured against §5 targets.
- The bypass, payment and planted-attack tests pass (technical-spec §6).
