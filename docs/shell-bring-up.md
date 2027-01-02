# Shell bring-up — hosting a GTK4 app (wi-desktop-15)

How to boot the Albireo shell nested on a machine with no host Wayland
session, put a real GTK4 app inside it, and read the evidence from the
scene (`albireo.desktop.scene/1`). No screenshots anywhere — the scene +
the twin are the evidence.

## What was missing

The shell registered six core protocols (`wl_compositor`, `xdg-shell`,
`wl_shm`, `wl_output`, `wl_seat`, `wl_data_device`). Plain-libwayland
clients mapped fine. GTK4 did not: its Wayland backend **hard-requires
`wp_viewporter`** (a GTK4 client connects, finds no `wp_viewporter`, and
never commits a surface), and wants `fractional-scale-v1` and
`xdg-activation-v1` next.

All three are added (Smithay 0.7 ships all three — no new dependency),
each because a real client required it, verified empirically:

| Protocol | Added because | Where |
| --- | --- | --- |
| `wp_viewporter` | hard-required by GTK4's Wayland backend — without it GTK never commits | `state.rs` + `handlers/gtk_protocols.rs` |
| `fractional-scale-v1` | GTK binds it immediately after viewporter and asks for the preferred scale | same, handler answers 1.0 (llvmpipe output is 1:1) |
| `xdg-activation-v1` | GTK binds it and requests activation with a token on map | same, handler focuses the window for known tokens |

The unit suite cannot see any of this (it exercises the compositor behind
the `Windows` trait, never against a real GTK client) — only the live boot
proves it. The new unit test
(`state::tests::the_shell_registers_the_gtk4_protocol_states`) pins that
the three states exist at startup; the proof below is live.

## Boot commands (verified, 2027-01-01)

On a box with no host Wayland session, winit needs a host display — Xvfb
works, with software rendering throughout:

```sh
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
export LIBGL_ALWAYS_SOFTWARE=1 GALLIUM_DRIVER=llvmpipe WGPU_BACKEND=gl

# 1. A host X display for the winit backend.
Xvfb :17 -screen 0 1280x800x24 &
sleep 1.5
export DISPLAY=:17

# 2. The shell (its scene publisher; both paths can be overridden):
export ALBIREO_SCENE_FILE=/tmp/scene.json
export ALBIREO_SCENE_SOCK=/tmp/scene.sock
/home/sblanken/workspace/albireo-os/target/debug/albireo-shell &

# 3. Wait for the shell's wayland socket (ListeningSocketSource::new_auto
#    picks the next free name), then run a REAL GTK4 app inside:
WAYLAND_DISPLAY=wayland-1 gtk4-demo &
```

Prerequisites found by the bring-up itself:

- `gtk-4-examples` (provides `gtk4-demo`; `gnome-text-editor` works the
  same way).
- `libxkbcommon-x11-dev` — the shell panicked on boot with
  `Library libxkbcommon-x11.so could not be loaded`: winit's X11 backend
  dlopens the unversioned `.so`, which only the -dev package provides on
  this Ubuntu.

## Evidence — the scene

About 30–40 s after launch (GTK renders its theme first; llvmpipe is
slow), the scene records the app's toplevel — `app_id`, `title`,
non-zero `rect`:

```json
{
    "schema": "albireo.desktop.scene/1",
    "source": "compositor",
    "toplevels": [
        {
            "id": "w1",
            "app_id": "org.gtk.Demo4",
            "title": "GTK Demo",
            "rect": [512, 360, 800, 600],
            "stacking": 0,
            "focused": true,
            "scope": "app:org.gtk.Demo4"
        },
        {
            "id": "chat",
            "app_id": "os.albireo.chat",
            "title": "Albireo",
            "rect": [232, 160, 560, 400],
            "stacking": 2,
            "focused": false,
            "scope": "app:os.albireo.chat"
        }
    ]
}
```

The protocol trace (`WAYLAND_DEBUG=1 gtk4-demo`) shows the client binding
each added global — `wp_viewporter`, `wp_fractional_scale_manager_v1`,
`xdg_activation_v1` — then `get_viewport`, `get_fractional_scale`,
`get_activation_token` … `commit`. Before the fix, the trace stopped at
the registry: no viewporter, no surface.

## The scoping check — attempted, and its honest result

With the app mapped:

```sh
twin-service --watch --scene-file /tmp/scene.json \
    --scope app:org.gtk.Demo4 --for-secs 10
```

Output (verbatim):

```
── app:org.gtk.Demo4 receives ──
@twin 1 rev=1 scope=app:org.gtk.Demo4
win w1 "GTK Demo" app=org.gtk.Demo4 rect=512,360,800,600 focused
  opaque o653 reason=no-content-source rect=512,360,800,600
```

The geometry binds and the scope is right — the app's chat receives only
its own window. **The content binding is the next gap, stated plainly:**
the window is `opaque reason=no-content-source`, because the twin's AT-SPI
source found no accessibility content for the app. This box has no
accessibility bus (no `at-spi2` registry in the headless Xvfb session), so
GTK exports nothing to read. On the target desktop (a real session with the
a11y bus), the same `--watch` should bind the AT-SPI content to this
window — that is the next bring-up step, not claimed here.

## The frame cadence (wi-desktop-17)

The whole frame cadence used to live inside `WinitEvent::Redraw`: render →
`publish_scene` → `send_frame` → `request_redraw`. The shell was therefore
correct only while its own window was on screen — during bring-up it is
nested, and a nested shell's host window can be occluded or off screen.

It now lives on a calloop timer (`FRAME_TICK`, 16 ms) inserted next to the
winit source: the tick sends the frame callbacks (still carrying
`start_time.elapsed()` as the presentation time), refreshes the space and the
popups, republishes the scene, flushes the clients, and requests a redraw.
`Redraw` is back to rendering only (bind → render → submit). `unregister`,
`raise` and `focus` publish the moment they change the scene, instead of
waiting for a redraw that may never come.

`state::tests::a_frame_tick_publishes_the_scene_without_a_redraw` is the
instrument that does not depend on a host: a unit suite has no window and
therefore no `Redraw` at all — exactly the state an occluded shell is in — and
the tick still writes the scene. With the timer removed (i.e. the old shape)
that test fails and the scene file is never created.

### The nested boot, with the shell's window occluded

Xvfb hosts the winit backend; a viewable X window is unmapped with
python-xlib (Xvfb runs no window manager, so the shell's window is a direct
child of the root); then a real GTK4 app is started inside the shell:

```sh
export XDG_RUNTIME_DIR=/run/user/$(id -u)
export LIBGL_ALWAYS_SOFTWARE=1 GALLIUM_DRIVER=llvmpipe
Xvfb :17 -screen 0 1280x800x24 &        # host display for the winit backend
export DISPLAY=:17
export ALBIREO_SCENE_FILE=/tmp/scene.json ALBIREO_SCENE_SOCK=/tmp/scene.sock
./target/debug/albireo-shell &          # the binary under test
# … wait for $XDG_RUNTIME_DIR/wayland-1, then occlude the shell's own window:
python3 occlude.py unmap                # XUnmapWindow on the shell's X window
WAYLAND_DISPLAY=wayland-1 gtk4-demo &   # a real GTK4 app, inside the shell
```

Result — the shell's window is **unmapped** (`map_state = 0`) and the app is
still mapped and recorded, about a second after it starts:

```
win=0x200002 map_state=2 geom=1280x800+0+0 name='Smithay'
unmapping 0x200002
after: unmap map_state = 0
```

```json
{
  "schema": "albireo.desktop.scene/1",
  "toplevels": [
    {
      "id": "w1",
      "app_id": "org.gtk.Demo4",
      "title": "GTK Demo",
      "rect": [512, 360, 800, 600],
      "stacking": 0,
      "focused": true,
      "scope": "app:org.gtk.Demo4"
    },
    {
      "id": "chat",
      "app_id": "os.albireo.chat",
      "title": "Albireo",
      "rect": [232, 160, 560, 400],
      "stacking": 2,
      "focused": false,
      "scope": "app:os.albireo.chat"
    }
  ]
}
```

### What this rig does *not* reproduce — measured, not assumed

The same rig was run with the pre-change binary (`git stash`, rebuild, same
rig): the app also maps, and it receives the same 12 frame callbacks. The
unmap does not starve the old code on this host, and that is a property of
winit, not a guess about it — winit 0.30's X11 `request_redraw` only sends the
window id into a channel (`platform_impl/linux/x11/window.rs`), with no
visibility gate, and the shell's own `request_redraw` at the end of `Redraw`
therefore keeps the loop fed even while the window is unmapped.

The Wayland backend *is* gated: it withholds `RedrawRequested` while a frame
callback is outstanding —

```rust
// winit 0.30.13, platform_impl/linux/wayland/event_loop/mod.rs
if window.frame_callback_state() == FrameCallbackState::Requested {
    return None;
}
```

— and Smithay's winit backend requests that frame callback on every
`submit()` (`backend/winit/mod.rs`, `self.window.pre_present_notify()`). So
the starvation is a **Wayland-host** property: a compositor that withholds
frame callbacks from an occluded surface stops the shell's cadence. A real
Wayland host that does exactly that was measured here (weston 13, headless +
kiosk shell: an ordinary client's frame callbacks dropped from 11 to **0**
once a second client covered it), but that host crashed (SIGSEGV) as soon as
the nested shell was hidden by the kiosk shell, so the end-to-end nested
reproduction is **not** claimed. What is claimed is the change itself, its
unit instrument above, and the occluded-boot evidence.

### The rig scripts

The occluding step is four lines and is the whole trick on X11 (a window
manager would normally own this; Xvfb runs none):

```python
from Xlib import display
d = display.Display()
win = [w for w in d.screen().root.query_tree().children
       if w.get_attributes().map_state == 2][0]
win.unmap(); d.sync()
```

Box-local drivers, kept outside the repo: `~/d17-rig/rig.py` (Xvfb boot →
occlude → spawn the app → dump the scene and the client's protocol trace),
`~/d17-rig/cull_test.py` (does a host cull frame callbacks for an occluded
client — the weston measurement above), `~/d17-rig/rig_weston.py` (the weston
host attempt). This box has no root and had no Xvfb, no `xkbcomp` and no GTK4
packages: they were extracted from `.deb`s into `~/d17-rig/` (`apt-get
download` + `dpkg -x`), and the X server's absolute `/usr/bin/xkbcomp` was
redirected with a small `LD_PRELOAD` shim so Xvfb could compile a keymap.
