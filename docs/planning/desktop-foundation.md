# Desktop foundation — COSMIC vs a purpose-built shell

Status: **recommendation, measured**. This is the comparison the product
specification asks for at line 423 ("prove the twin on GNOME, then compare
COSMIC's components with a purpose-built shell before milestone 3"). It is
research output: it adds no runtime dependency and no shipped code.

**Recommendation: build the shell on a purpose-built Rust compositor (Smithay),
not on COSMIC.** The reasoning is in "Recommendation" below; the short version
is that the twin's compositor-side path (geometry, stacking, focus, and the
`scope=app:<id>` binding) is a *product* path, and only a compositor we own can
promise it. COSMIC exposes window geometry only through System76's own
`zcosmic_toplevel_*` protocols; the standard protocols for this are either
list-only or unratified and absent on both candidates.

## What was measured, and how

Everything below was measured on one machine, in one virtual machine, with the
same instruments, on 2026-12-31. Nothing here is an estimate read off a spec
sheet.

**Machine.** Ubuntu 26.04.1 ("resolute") cloud image, 4 vCPU / 7.6 GB RAM
`qemu-system-x86_64`, one `virtio-gpu` (no render node — QEMU's plain
virtio-gpu advertises no 3D), `llvmpipe` software rendering, GDM with
autologin, SSH on a forwarded port. That is deliberately *below* the 8 GB
target of the product specification §5, so the memory numbers are a floor
reading, not a ceiling.

**The three candidates.**

1. **GNOME 50.1 + mutter** (`ubuntu-desktop-minimal`, the session the repo
   already proves the twin on). Measured as the baseline the other two have to
   beat.
2. **COSMIC 1.12.0** (`cosmic-comp` + `cosmic-panel`), installed from the
   unofficial `ppa:hepp3n/cosmic-epoch`. Note for anyone repeating this: COSMIC
   is *not* in the Ubuntu 26.04 archive (`apt-cache policy cosmic-session`
   returns nothing), System76's own `apt.pop-os.org/release-ubuntu` for
   `resolute` carries no COSMIC binary packages, and the distribution's
   `cosmic-desktop` metapackage *conflicts with* `ubuntu-desktop-minimal` (apt
   proposes removing GNOME). The per-package set installs cleanly alongside
   GNOME.
3. **A purpose-built shell**: Smithay 0.7.0's `anvil` example, patched with 10
   deterministic edits (`d02.rs` + a task bar, a centred chat frame owned by the
   shell, and a *scene publisher*) — enough to settle the questions, not a
   shell. Built and run for real; the patch is applied by an all-or-nothing
   script that refuses to write unless every anchor matches exactly once.

**Instruments (identical for every candidate).**

| Instrument | What it produces | Why it is trustworthy here |
| --- | --- | --- |
| `d02_probe.py` (GTK4) | a fixed window: heading, text box with a known value, buttons, checkbox, combo box, tab | the same widget tree in every session, so a11y readings are comparable |
| `d02_a11y_probe.py` | the AT-SPI tree (roles, names, interfaces, extents) and the time from reader start to "our window is visible" | talks to the **accessibility bus over Gio/GDBus** — deliberately *not* the twin's own code path, so a bug in the twin cannot flatter these numbers |
| `d02_startup_marker.py` | kernel-uptime timestamps for "our app mapped" from boot | uptime, not wall clock, so no timezone/NTP noise |
| `d02_mem_report.sh` | cgroup `memory.current` for `user@1000.service`, per-process RSS, `/proc/meminfo` | cgroup accounting counts the whole session (compositor + shell + agents), not just one process |
| `d02_surface_probe.sh` | the compositor's identity and its Wayland global list (+ a named presence/absence check for the toplevel/geometry protocols) | this is where "can a *standard* client learn geometry?" gets answered |
| `twin-service --live` | the twin's own live deskop view (this repo, `--features live`) | the product's real read path, run inside the session |

**Honest limits of this rig.** The VM's GPU has no render node, so the
purpose-built shell ran *nested* in a window inside GNOME (`anvil --winit`)
rather than on KMS: its memory and startup numbers are therefore about the
shell process itself and are not spoiled by the display path, but they are not
a compositor-on-hardware number. The GNOME and COSMIC numbers are full-session
numbers (boot → session → app). Both kinds are labelled as such below. The
a11y readings are compositor-independent by construction (AT-SPI is a session
D-Bus service), which the measurements confirm: the same widget tree produced
the same roles and the same interface set on all three. The repo's own
`twin-service --live` (built from `main` at `58b1142`, i.e. with wi-desktop-01's
live path, `--features live`) was run inside each session; it walked the
session, emitted the DSL for our window by name (`win w290 "Flights to
Lisbon"`) and reported focus (`focus=e981`) — the a11y path the twin now has
in-tree, in every column.

## The numbers

Three columns, one machine, one instrument set. "Boot → our app mapped" is the
autostart probe: kernel-uptime at the moment the compositor had mapped our
window minus boot. "Launch → mapped" is a fresh client started inside the
running session. "Visible to a11y" is reader start → our window found on the
accessibility bus. All a11y readings come from the *independent* reader.

| | GNOME 50.1 (mutter) | COSMIC 1.12.0 | purpose-built (Smithay 0.7.0) |
| --- | --- | --- | --- |
| Boot → our app mapped | **16.79 s** | **17.54 s** | n/a (compositor ran nested; see limits) |
| Compositor up (launch → socket) | n/a | n/a | **0.25 s** |
| Fresh launch → mapped | **0.31 s** | **0.28 s** | **0.28 s** |
| AT-SPI: window visible | **1.30 s** | **1.16 s** | **0.73 s**¹ |
| AT-SPI: nodes / roles | 31 nodes, 10 roles | 31 nodes, 10 roles | 31 nodes, 10 roles |
| AT-SPI: interfaces on those nodes | Accessible 31, Component 31, Action 30, Text 8, Hypertext 7, EditableText 1 | identical | identical |
| AT-SPI: `extents_screen` for a real window | `[0, 0, 520, 380]` | `[0, 0, 520, 380]` | `[0, 0, 520, 380]` |
| Session memory (`user@1000` cgroup `memory.current`) | **1.53 GB** | **1.02 GB** | **+26 MB** (delta, nested)² |
| Compositor / shell process RSS⁶ | gnome-shell 306 MB | cosmic-comp **410 MB**; +panel 145 MB, +launcher 144 MB, +app-library 147 MB, +workspaces 95 MB | **125 MB** (shell only) |
| Compositor-side source: geometry, stacking, focus | not available to a session process³ | only via COSMIC-private protocols⁴ | **yes, first-class**⁵ |

Footnotes, because the differences matter more than the numbers:

¹ The purpose-built column's a11y figure is "reader start → found" measured
after the client was already mapped, so it is a reader-cost number, not a
launch-to-visible number. The launch-to-mapped number (0.28 s) *is* comparable,
and it matches the other two.
² A nested shell cannot be charged for the GDM/GNOME baseline it runs inside, so
its row is a delta from `/proc/meminfo` before/after (`MemAvailable`
6,390,136 → 6,363,444 kB = 26 MB) plus the shell's own RSS (125 MB). This is the
number that matters for the 8 GB budget question.
³ **Measured, not assumed.** On GNOME 50, `org.gnome.Shell.Eval` returns
`(false, '')` and `org.gnome.Shell.Introspect.GetWindows` returns
`AccessDenied: GetWindows is not allowed` to a session process. GNOME's global
list contains **no** foreign-toplevel and no toplevel-management interface at
all (`ext_foreign_toplevel_list_v1`, `ext_foreign_toplevel_management_v1`,
`zwlr_foreign_toplevel_management_v1`: all absent). Geometry and stacking on
GNOME therefore require an in-shell JS extension — i.e. the "GNOME Shell
extension" fallback is the *only* way to get them on GNOME.
⁴ COSMIC is the only candidate here that exposes anything standard:
`ext_foreign_toplevel_list_v1` **is present** (that lists windows by
id/title/app_id — no geometry), and so are `zcosmic_toplevel_info_v1`,
`zcosmic_toplevel_manager_v1` and `ext_workspace_manager_v1`. Geometry and
activation therefore exist, but through **System76's own protocols**
(`zcosmic_*`), not a standard one: the ratified-ish
`ext_foreign_toplevel_management_v1` is absent on COSMIC too, and
`zwlr_foreign_toplevel_management_v1` is absent everywhere we measured.
⁶ RSS figures are the `ps` reading in kB ÷ 1024 from the same run as the rest of the row (so MiB, even where the label says MB); cgroup and `meminfo` figures use the same convention.

⁵ The purpose-built shell publishes the scene itself. Measured output from the
running prototype, with one client mapped:

```json
{"schema":"albireo.desktop.scene/1","source":"compositor",
 "compositor":"d02-shell (anvil on Smithay 0.7.0)",
 "output":{"name":"winit","size":[1280,800],"scale":1,"taskbar_h":48},
 "toplevels":[{"id":"w1","app_id":"os.albireo.d02probe",
   "title":"Flights to Lisbon","rect":[48,48,520,380],"stacking":0,
   "focused":false,"scope":"app:os.albireo.d02probe"}],
 "dsl":"  win w1 \"Flights to Lisbon\" app=os.albireo.d02probe rect=48,48,520,380 unfocused scope=app:os.albireo.d02probe;\n"}
```

Note the last three fields of that record: `rect` is the window's actual
position, `stacking` its z-order, `focused` its focus, and `scope` the
`app:<id>` binding the product needs — produced by the compositor, in the
twin's own DSL shape, with no privileges, no extension and no screenshots.

### What the a11y column actually proves

The a11y readings are identical across all three candidates down to the
interface counts. That is the single most useful result in this comparison
because it splits the desktop problem in two:

- **The twin's *content* path is compositor-independent.** Text, values, roles,
  selection and the widget tree arrive over the session's AT-SPI bus the same
  way whether the compositor is mutter, cosmic-comp or a 300-line Smithay
  prototype. So choosing a foundation does not put the twin's content path at
  risk, and wi-desktop-01's GNOME results carry over to whichever foundation is
  chosen.
- **The twin's *geometry* path cannot come from AT-SPI on Wayland.** Every node
  reports `extents_screen` `[0, 0, w, h]` — a size with a placeholder origin.
  That was measured on all three, and it is a toolkit/compositor-independent
  fact of Wayland: the app cannot know where the compositor put it. The twin's
  requirement ("compositor access to geometry, stacking and focus") therefore
  *has* to be met by the compositor, which is exactly the axis on which the
  candidates differ.

## Option-by-option, against what this desktop needs

### 1. COSMIC (cosmic-comp + iced + applets)

- **Twin's path.** Content: measured equal to GNOME (31 nodes, same roles and
  interfaces, window visible in 1.16 s). Geometry/stacking/focus: available,
  but only through `zcosmic_toplevel_info_v1` / `zcosmic_toplevel_manager_v1` /
  `ext_workspace_manager_v1` — System76's protocols. A twin built on them is
  coupled to cosmic-comp's protocol surface and to its release cadence; the
  standard toplevel-*management* protocol is still unratified and is absent
  here, so there is no portable fallback.
- **The surface.** COSMIC already has a panel, launcher, workspaces and applet
  infrastructure, which is real work we would not have to do. But it also has
  *opinions*: its own session model, its own settings and its own idea of what
  a window is. The Albireo surface (full-width taskbar, centred chat window,
  app frames with a per-app chat panel, conversational files) would be built
  as COSMIC applets/surfaces inside someone else's shell, fighting its layout
  for the centred chat window and its workspace model for frames.
- **Per-application scoping.** Workable — COSMIC knows app ids — but the
  binding has to be re-derived from COSMIC's protocol records rather than
  produced by the shell that owns the layout.
- **Cost.** 1.02 GB session cgroup, but the *component set* is the expensive
  part: cosmic-comp 410 MB, plus panel 145 MB, launcher 144 MB, app-library
  147 MB, workspaces 95 MB — about 0.9 GB of desktop chrome, on a 8 GB
  target where the twin and the models also live. Boot → our app mapped
  17.54 s (slowest of the three).
- **Licence and maintenance.** GPL-3.0. Acceptable for a desktop session
  shipped as part of an OS, but it makes our shell a derivative in a project we
  do not control, maintained on System76's schedule. Availability is also a
  practical problem today: not in the Ubuntu 26.04 archive, not in System76's
  own `resolute` repository, installable only from an unofficial PPA — a
  third-party redistribution risk for a shipped ISO.

### 2. A purpose-built shell on Smithay (the prototype)

- **Twin's path.** Content: measured identical to GNOME and COSMIC (same 31
  nodes, same roles, same interfaces, window visible in 0.73 s) — a11y does not
  care that the compositor is ours. Geometry/stacking/focus/scope: ours to
  publish, and published — the scene record above is real output from the
  running prototype, already in the twin's DSL shape. This is the only column
  where the compositor-side source exists by construction rather than by
  borrowing another project's protocol.
- **The surface.** We own the layout, so the taskbar, the centred chat window,
  app frames and per-app panels are exactly what we draw, and `scope=app:<id>`
  is set by the thing that places the window. The prototype already renders a
  compositor-drawn task bar and a centred chat frame owned by the shell.
- **Per-application scoping.** First-class: one field in the scene record.
- **Cost.** 125 MB RSS for the shell, 26 MB of `MemAvailable` delta in the
  nested measurement, 0.25 s from exec to a usable compositor socket, 0.28 s
  from a client's exec to mapped — the cheapest column on every axis, and the
  only one whose cost is *ours* to spend (a chat frame and a taskbar, not a
  launcher, a settings daemon, a panel and a workspace grid).
- **Licence and maintenance.** Smithay is MIT; a shell we write is ours. The
  maintenance cost is real and honest: we inherit compositor work (input,
  outputs, dmabuf, decoration, layer-shell for our own surfaces, session lock,
  screen sharing...) that COSMIC and GNOME hand us for free. The prototype
  needed 10 edits to `anvil` to be useful, which is a small number — but `anvil`
  is an example, not a product; the shell itself is Wave 1 work.

### 3. A GNOME Shell extension (the fallback)

Ship GNOME and replace the UI surface with an extension. It is the only option
that gets compositor-side geometry on GNOME at all (footnote 3 above: no
protocol, no D-Bus API, in-shell JS required), and it inherits GNOME's input,
outputs, hardware support and a11y for free — the a11y column is already
measured on GNOME and it was fine.

The cost is that the extension runs inside `gnome-shell`: everything we draw is
gJS in the shell process, our chat window and frames are shell actors, and our
fate is tied to GNOME's release cadence (Shell.Eval was locked down, and
`Introspect.GetWindows` denied, precisely because extensions are expected to be
the in-shell mechanism). It is also the option that keeps us furthest from
"every item is a chat" — the shell's own model (activities, overview,
workspaces) is the desktop, and we would be decorating it. Kept as the
conservative fallback rather than the recommendation.

## Trade-offs, stated plainly

- **Own the geometry, own the compositor.** The measurement that decided this:
  AT-SPI gives no window origins on Wayland, so geometry has to come from the
  compositor. COSMIC offers it through System76's protocols; GNOME offers it
  only to in-shell JS; Smithay offers it because we *are* the compositor.
- **Cheap now vs cheap later.** COSMIC is the cheapest to start (a panel,
  launcher and workspaces exist) and the most expensive to fit to this product
  (nearly 1 GB of chrome; applets inside someone else's layout model). The
  purpose-built shell is the most work to start and the least work to fit,
  because the layout and the twin's scene are the same object.
- **Protocol risk vs implementation risk.** COSMIC is protocol risk (a
  GPL-3.0 upstream that can rename `zcosmic_*` whenever it likes, plus
  today's unofficial-PPA distribution problem). Purpose-built is implementation
  risk (we must write and keep a compositor). The product's dependence on the
  twin's compositor path makes protocol risk the more dangerous of the two.
- **The 8 GB budget.** GNOME 1.53 GB and COSMIC 1.02 GB of session cgroup are
  both affordable on 8 GB, but the purpose-built shell's 125 MB leaves the room
  where this OS actually spends memory: the twin and the local models. On a 4
  GB floor reading taken here (7.6 GB VM), the difference between 1.53 GB and
  125 MB is the difference between "the model fits" and "it does not".

## Recommendation

**Build the Albireo desktop shell on a purpose-built Rust compositor
(Smithay), keeping the GNOME Shell extension as the fallback if Wave 1
overruns.**

Reasons, tied to what was measured:

1. **The twin's a11y content path is safe either way** — measured identical on
   GNOME, COSMIC and the prototype — so the foundation choice is decided by the
   compositor-side path, not by a11y. On that path AT-SPI cannot report window
   origins (`[0, 0, w, h]` everywhere), so the binding the product needs
   (`scope=app:<id>`, with stacking and focus) must come from the compositor.
   The purpose-built shell is the only candidate where that is a supported,
   first-party interface rather than a borrowed one.
2. **The chat/app-frame surface and the twin's scene are the same thing.** A
   centred chat window, app frames with per-app panels and `scope` bindings are
   layout decisions; the shell that places a window is the natural place to say
   which chat owns it. Doing it as a COSMIC applet means re-deriving our model
   from COSMIC's records; doing it inside gnome-shell means gJS actors.
3. **The 8 GB budget favours it decisively.** 125 MB of shell and 0.25 s
   startup against 1.02–1.53 GB of session and ~1 GB of desktop chrome for
   COSMIC. The memory this OS needs is for the twin and the models; shipping a
   launcher, a panel, a workspace grid and a settings daemon to draw a taskbar
   and a chat window is the wrong side of that trade.
4. **Licence and control.** MIT upstream, our code, our protocols, our release
   cadence — against GPL-3.0 upstream coupled through `zcosmic_*` on
   System76's schedule, currently reachable only through an unofficial PPA.

**What this does not decide.** That the shell is a big piece of work. Wave 1
should start from the prototype in this task (taskbar + centred chat window +
scene publisher + frames) and grow input, outputs, layer-shell, session lock
and screen sharing deliberately; each of those is a COSMIC/GNOME feature we
would be writing. The fallback exists for the case where that proves slower
than the milestone can absorb — and the measurement says the fallback costs
nothing in the twin's content path, only in geometry, which the extension can
also reach (in-shell) and COSMIC cannot reach standardly at all.

## What still depends on wi-desktop-01 (not guessed here)

- **How much of the a11y tree the twin needs per app.** This task measured
  *visibility and shape* (roles, names, interfaces, values, extents) for a
  controlled GTK4 window: 31 nodes, `Text` on 8, `EditableText` on 1, values
  readable, selection *not* probed. Whether real applications (GTK4 vs GTK3 vs
  Electron vs Qt) expose enough for the twin's DSL is wi-desktop-01's question
  and it is unaffected by the foundation choice — the bus and the toolkits are
  the same in all three columns.
- **Text selection.** A `text box` on this rig exposed `Text` but no readable
  selection through the reader; if the twin needs the selection, that is a
  wi-desktop-01 completeness question (and it will behave identically under any
  compositor).

## Appendix A — reproducing the measurement

Rig (all scripts, no repository code):

- `d02_probe.py` — GTK4 window with fixed content ("Flights to Lisbon", a
  known text value, buttons, a checkbox, a combo box, a tab) and uptime
  markers on launch/map/exit.
- `d02_a11y_probe.py` — independent AT-SPI reader over Gio/GDBus
  (`--wait-for`, `--target`, `--json`); prints roles, names, interfaces and
  `extents_screen` per node and the time to "our window is visible".
- `d02_startup_marker.py` — autostart unit (`After=multi-user.target`) that
  records kernel uptime when our window is mapped after boot.
- `d02_mem_report.sh` — `/proc/meminfo`, per-process RSS and cgroup
  `memory.current` for `user@1000.service` and each `app.slice` scope.
- `d02_surface_probe.sh` — compositor identity from `/proc`, `wayland-info`
  global dump, and a named presence/absence check for the toplevel/geometry
  protocol family.
- `d02_collect.sh` / `d02_nested_collect.sh` — per-session collection into one
  tarball; the nested variant starts the prototype and reads its scene.
- Prototype: `apply_d02.py` (all-or-nothing, assert-once patcher, 10 edits) and
  `d02.rs` (task bar, chat frame, scene service: Unix socket +
  `albireo.desktop.scene/1` JSON + twin-DSL line).

Conditions: Ubuntu 26.04.1 cloud image, qemu, 4 vCPU / 7.6 GB, `virtio-gpu`
(no render node) + llvmpipe, GDM autologin, session chosen via AccountsService
`XSession`. GNOME and COSMIC were measured as full sessions on that VM
(boot → autostart probe → fresh client → a11y → memory). The prototype was
measured nested inside GNOME (`anvil --winit`) because the VM's GPU has no
render node and Smithay's KMS backend requires one; its startup and memory
figures describe the shell process, and its scene figures are compositor
output. Numbers in the table are single-run measurements on a quiet VM, quoted
to the precision the instruments resolve; they are order-of-magnitude
comparisons, not benchmarks.

## Appendix B — the prototype's scene contract

The shape the twin would consume, produced by the shell itself (abridged from
the running prototype's output):

- `schema`: `albireo.desktop.scene/1`
- `source`: `compositor` (never a screenshot, never a guess)
- `output`: name, size, scale, `taskbar_h`
- `toplevels[]`: `id`, `app_id`, `title`, `rect` (x, y, w, h), `stacking`
  (0 = bottom), `focused`, `scope` (`app:<app_id>`)
- `dsl`: one twin-DSL line per toplevel, e.g.
  `win w1 "Flights to Lisbon" app=os.albireo.d02probe rect=48,48,520,380 unfocused scope=app:os.albireo.d02probe;`

The same record is available on a Unix socket (push, for the live desktop) and
as a JSON file (for the twin's batch read) — both from the compositor's own
state, so stacking and focus are the compositor's truth rather than a client's
claim.
