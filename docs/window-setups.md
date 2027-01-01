# Window setups

A **setup** is a named arrangement of windows: which apps were open, where each
window sat, and which one had focus. Saving one is a compositor operation, and
starting one makes the screen look like that again. This document records what
the shell does, what it refuses to do, and what a scripted run proves — the
deliverable of `wi-desktop-10`.

Everything here lives in `services/shell`:

| File | What it holds |
| --- | --- |
| `src/apps.rs` | The app registry: app id → the command that opens it, read from the desktop's registry file |
| `src/setups.rs` | The setup model (`Setup`, `Setups`), the arrangement planner (`plan_start`), and the placements waiting for clients that have not mapped yet |
| `src/window_actions.rs` | The `window.*` vocabulary, the decision gate, and the `Windows` trait the compositor and the tests both implement |
| `src/intake.rs` | The socket an approved action arrives on, and the answer it gets back |
| `src/state.rs` | The compositor side: `impl Windows for AlbireoShell`, over Smithay's space, toplevels and focus |

The same split exists for a reason: the arrangement logic is plain data and plain
arithmetic, so a test can save a setup, start it, and check every window's
rectangle without a Wayland session. `state.rs` is the thin layer that turns
those decisions into Smithay calls.

## The vocabulary

The catalog's `window.*` row (`docs/technical-specification.md` §4) says open,
close, move, resize, focus, save a setup; this task adds the two setup actions by
name. Arguments arrive as the action service carries them, a map of strings
(`ActionRequest.Args`).

| Action | Arguments | What the shell does |
| --- | --- | --- |
| `window.open` | `app`; optional `x`, `y`, `w`, `h`, `focus` | Runs the registered command. With geometry, the window is placed there when the client maps; without it, the client chooses its own size and place |
| `window.close` | `window` | Sends the client a close request — only with the desktop's unsaved-work signal (see below) |
| `window.move` | `window`, `x`, `y` | Re-maps the window at that point (the same idiom the move grab uses) |
| `window.resize` | `window`, `w`, `h` | Configures the toplevel to that size (the resize grab's idiom) |
| `window.focus` | `window` | Raises the window and gives it keyboard focus |
| `window.save-setup` | `setup` | Records the current arrangement under that name in the shell's own state |
| `window.start-setup` | `setup` | Arranges what is on screen and opens what is missing, at the saved rectangles and focus |

`window` is the compositor's window id — the same `w1`, `w2`, … the scene record
publishes and the twin reads, so an action names a window the same way the screen
does.

Four rules the code enforces, each with a test behind it:

1. **The decision stays with the action service.** A request carries its decision
   (`Allowed`, `NeedsApproval(reason)`, `Refused(reason)`). Only `Allowed`
   performs anything. A refused setup start moves nothing, opens nothing, and
   does not even touch the actor — there is no half-arranged screen while a user
   is still being asked.
2. **A request that cannot be read performs nothing.** Unknown action names,
   missing arguments, a half-given rectangle (`x` and `y` without `w` and `h`), a
   zero-sized resize: all are refusals before any operation.
3. **The desktop names the command, the shell never guesses.** An app the
   registry does not know cannot be opened by name — the refusal says so and the
   desktop is the place to fix it.
4. **A setup records geometry, not content.** Starting a setup opens apps and
   places windows; it does not create documents, and a setup that asks for an app
   the desktop cannot open reports that app as a failure while arranging the rest.

## The unsaved-work ceiling

`window.close` is the one action that can throw work away. The catalog says these
actions *ask first if unsaved work would be lost*, and that question belongs to
the desktop — the compositor cannot read a client's unsaved buffer. No component
publishes an unsaved-work signal yet, so the shell models it as
`UnsavedWork::{Unknown, None, Some(what)}` and **refuses to close anything while
it is `Unknown`**, with a reason that says exactly that. When the signal lands, the
same path closes the window on `None`, and on `Some(_)` only when the action
service's decision is `Allowed` (that is, the ask happened upstream and the user
said yes). This is a recorded ceiling, not a workaround: today the shell cannot
close a window by action, and it says so instead of guessing.

## The intake

An approved action reaches the compositor over a Unix socket
(`ALBIREO_WINDOW_SOCK`, default `/tmp/albireo-window.sock`), one JSON request per
line, one JSON answer per line.

```json
{"action": "window.start-setup", "args": {"setup": "lisbon-trip"}, "decision": "allowed"}
{"action": "window.move", "args": {"window": "w2", "x": "700", "y": "48"}, "decision": "allowed"}
{"action": "window.close", "args": {"window": "w2"}, "decision": {"needs_approval": "notes has unsaved work"}, "unsaved_work": {"some": "an unsaved note"}}
```

`decision` is `"allowed"`, `{"needs_approval": "why"}` or `{"refused": "why"}`;
`unsaved_work` is `"unknown"`, `"none"` or `{"some": "what"}`. **A request with no
`decision` field is refused** — the wire fails closed like everything else, so a
caller that forgets the field gets a refusal rather than a window that moved.

```json
{"action": "window.start-setup", "performed": true, "reason": "lisbon-trip arranged: os.albireo.browser, os.albireo.notes, os.albireo.budget", "ops": ["move w1 to 48,48", "...", "open os.albireo.notes at 700,48 320x480 focused (pending:os.albireo.notes)"], "failures": []}
```

A line that cannot be read is answered with `{"ok": false, "error": "..."}` and
nothing is performed. A second shell is refused the socket (it probes a live
listener rather than stealing it); a stale socket file from a shell that died is
replaced.

The app registry is a file, `ALBIREO_APPS_FILE` (default
`/etc/albireo/apps.json`), written by the desktop:

```json
{"apps": {"os.albireo.browser": "epiphany", "os.albireo.notes": "gnome-text-editor"}}
```

A missing file is an empty registry (a desktop that has seeded nothing yet), not
an error; a malformed one is refused and reported. A command is run through
`/bin/sh -c`, because the registry is trusted configuration of the same class as
the desktop's own service files.

## The flow this makes possible

The brief's example, end to end:

1. The user says "let's plan the Lisbon trip" in the chat.
2. The model resolves that to `window.start-setup` with `setup=lisbon-trip`
   (optionally after `window.open` for an app that is not running), and the action
   service classifies `window.*` as free, logs it, and mints the undo point.
3. The desktop pushes the allowed action to the socket above.
4. The shell reads the saved arrangement, moves and resizes what is already on
   screen, starts the apps that are missing, and queues each one's saved rectangle
   as a **placement**.
5. Each client maps when it is ready — its app id often arriving after the first
   configure — and the placement is consumed then, once, so the window lands at
   the saved rectangle and focus follows the setup.
6. The arrangement changed, so the shell republishes the scene record. That is the
   record the twin reads, so the delta that flows back into the chat reflects the
   new windows without the chat guessing.

Steps 1–3 belong to the model, the action service and the desktop; this task built
the shell's half (steps 4–6) plus the intake the desktop will push to. The
shell-side caller in the desktop is not part of this task, so the socket is
exercised with a scripted client, not yet by the desktop itself.

## Evidence

`cargo test -p albireo-shell` — **53 tests, all passing** (20 before this task,
33 new). What they establish:

- **A setup is saved from the live arrangement and started again** — the same
  test drives save, then start, then checks that every app sits at the rectangle
  that was saved, that focus followed the setup, and that capturing the screen
  again gives the same arrangement back.
- **An unapproved action does not move a window and an approved one does** — the
  same `window.move` is sent twice with different decisions; the window's
  rectangle is unchanged and the actor is untouched (no call, no publish) for the
  unapproved one, then the move really happens.
- **A refused setup start leaves no half-arranged screen** — nothing opened,
  nothing moved, nothing published.
- **Restarting a setup that is already in place does no work**, and a window the
  setup does not name is left where it is.
- **A registered command really runs** — the app registry test starts a real
  process through `/bin/sh -c` and reads the file it wrote. (The Wayland client
  behind it needs a session; see the limits below.)
- **The intake works over a real Unix socket** — a scripted client sends a
  request, the shell side receives it, answers it, and the client parses the
  outcome; an unreadable line is answered with an error and never reaches the
  actor.
- **Closing refuses while the unsaved-work signal is missing**, and closes when
  the desktop says there is nothing to lose.

An honest note on what these tests are not: the `Windows` implementation they
exercise is the in-test one, not Smithay's. It runs the same planner, the same
gate, the same placements and the same op ordering as `state.rs`, but it does not
create real Wayland surfaces.

## Limits (recorded, not papered over)

1. **The compositor itself was not run for this task.** The build box has no
   Wayland session and no render node — the same finding `wi-desktop-02` recorded
   — so the live path (`impl Windows for AlbireoShell`) is compiled and is not
   executed here. Running it needs a session on a machine with a renderer.
2. **No unsaved-work signal exists yet**, so `window.close` always refuses by
   action, as described above.
3. **Setups live in the shell's memory, not on disk.** A restarted shell begins
   with none: the brief's "the setup model is visible in the shell's own state"
   is satisfied, persistence is a separate task, and inventing a store here would
   make `start-setup` claim something it cannot back.
4. **A setup arranges, it does not tidy.** Windows the setup does not name stay
   open and stay put. Closing them is `window.close`, which needs the ask.
5. **Placements are keyed by app id, one per app.** Starting a setup that names
   the same app twice moves the window on screen once and opens the second one;
   the second open's placement is the one that survives, which is the honest
   behaviour of a compositor that cannot tell two identical clients apart before
   they map.
6. **Only one shell can hold the socket**, by design: a second one is refused
   rather than silently taking over.
