use std::{ffi::OsString, sync::Arc};

use smithay::{
    desktop::{PopupManager, Space, Window, WindowSurfaceType},
    input::{Seat, SeatState},
    reexports::{
        calloop::{generic::Generic, EventLoop, Interest, LoopSignal, Mode, PostAction},
        wayland_server::{
            backend::{ClientData, ClientId, DisconnectReason},
            protocol::wl_surface::WlSurface,
            Display, DisplayHandle,
        },
    },
    utils::{Logical, Point},
    wayland::{
        compositor::{CompositorClientState, CompositorState},
        fractional_scale::FractionalScaleManagerState,
        output::OutputManagerState,
        selection::data_device::DataDeviceState,
        shell::xdg::XdgShellState,
        shm::ShmState,
        socket::ListeningSocketSource,
        viewporter::ViewporterState,
        xdg_activation::XdgActivationState,
    },
};

use crate::chat::ChatSet;
use crate::setups::{Placements, Rect, Setup, Setups, WindowSnapshot};
use crate::window_actions::{Outcome, Request, Windows};
use crate::{apps::AppRegistry, ui, CalloopData};

use crate::scene::{OutputInfo, PublishPaths, ScenePublisher, ToplevelInfo};

/// The compositor's own per-toplevel record.
#[derive(Debug, Clone)]
pub struct ToplevelMeta {
    pub id: String,
    pub app_id: String,
    pub title: String,
    pub z: u32,
}

pub struct AlbireoShell {
    pub start_time: std::time::Instant,
    pub socket_name: OsString,
    pub display_handle: DisplayHandle,

    pub space: Space<Window>,
    pub loop_signal: LoopSignal,

    // Smithay State
    pub compositor_state: CompositorState,
    pub xdg_shell_state: XdgShellState,
    pub shm_state: ShmState,
    pub output_manager_state: OutputManagerState,
    pub seat_state: SeatState<AlbireoShell>,
    pub data_device_state: DataDeviceState,
    pub popups: PopupManager,

    // The GTK4-required protocols (wi-desktop-15): wp_viewporter is
    // hard-required by GTK4's Wayland backend; fractional-scale-v1 and
    // xdg-activation-v1 it wants next. Each is added because a real
    // client required it — see docs/shell-bring-up.md.
    pub viewporter_state: ViewporterState,
    pub fractional_scale_state: FractionalScaleManagerState,
    pub xdg_activation_state: XdgActivationState,

    pub seat: Seat<Self>,

    // Albireo state
    /// Every managed toplevel's registry entry.
    pub toplevels: std::collections::HashMap<Window, ToplevelMeta>,
    /// Bottom-first stacking order (the compositor's truth).
    pub stacking: Vec<Window>,
    /// The window with keyboard focus.
    pub focused: Option<Window>,
    /// Next window id (w1, w2, ...).
    pub next_window: u64,
    /// Output logical size.
    pub output_size: (u32, u32),
    /// The scene publisher (socket + file).
    pub publisher: Option<ScenePublisher>,
    /// The desktop's chats (OS, topics, one per app).
    pub chats: ChatSet,
    /// The app chat's scoped twin subscription for the selection
    /// (wi-desktop-11); None unless --twin-stream wires it.
    pub selection_tracker: Option<crate::selection::SelectionTracker>,
    /// The setups the desktop knows (wi-desktop-10), by name.
    pub setups: Setups,
    /// The app registry: which command opens which app. Filled from the
    /// desktop's registry file; the shell never guesses one.
    pub apps: AppRegistry,
    /// Saved geometry for clients that have not mapped yet.
    pub placements: Placements,
}

impl AlbireoShell {
    pub fn new(
        event_loop: &mut EventLoop<CalloopData>,
        display: Display<Self>,
        output_size: (u32, u32),
        publish: Option<PublishPaths>,
    ) -> Self {
        let start_time = std::time::Instant::now();

        let dh = display.handle();

        let compositor_state = CompositorState::new::<Self>(&dh);
        let xdg_shell_state = XdgShellState::new::<Self>(&dh);
        let shm_state = ShmState::new::<Self>(&dh, vec![]);
        let output_manager_state = OutputManagerState::new_with_xdg_output::<Self>(&dh);
        let mut seat_state = SeatState::new();
        let data_device_state = DataDeviceState::new::<Self>(&dh);
        let popups = PopupManager::default();

        // The GTK4-required protocols (wi-desktop-15).
        let viewporter_state = ViewporterState::new::<Self>(&dh);
        let fractional_scale_state = FractionalScaleManagerState::new::<Self>(&dh);
        let xdg_activation_state = XdgActivationState::new::<Self>(&dh);

        // A seat is a group of keyboards, pointer and touch devices.
        // A seat typically has a pointer and maintains a keyboard focus and a pointer focus.
        let mut seat: Seat<Self> = seat_state.new_wl_seat(&dh, "winit");

        // Notify clients that we have a keyboard, for the sake of the example we assume that keyboard is always present.
        // You may want to track keyboard hot-plug in real compositor.
        seat.add_keyboard(Default::default(), 200, 25).unwrap();

        // Notify clients that we have a pointer (mouse)
        // Here we assume that there is always pointer plugged in
        seat.add_pointer();

        // A space represents a two-dimensional plane. Windows and Outputs can be mapped onto it.
        //
        // Windows get a position and stacking order through mapping.
        // Outputs become views of a part of the Space and can be rendered via Space::render_output.
        let space = Space::default();

        let socket_name = Self::init_wayland_listener(display, event_loop);

        // Get the loop signal, used to stop the event loop
        let loop_signal = event_loop.get_signal();

        let publisher = publish.map(|paths| ScenePublisher::new(paths).expect("scene publisher"));

        Self {
            start_time,
            display_handle: dh,

            space,
            loop_signal,
            socket_name,

            compositor_state,
            xdg_shell_state,
            shm_state,
            output_manager_state,
            seat_state,
            data_device_state,
            popups,
            viewporter_state,
            fractional_scale_state,
            xdg_activation_state,
            seat,

            toplevels: std::collections::HashMap::new(),
            stacking: Vec::new(),
            focused: None,
            next_window: 0,
            output_size,
            publisher,
            chats: ChatSet::new(),
            selection_tracker: None,
            setups: Setups::new(),
            apps: AppRegistry::new(),
            placements: Placements::new(),
        }
    }

    /// The compositor's per-toplevel registry operations.
    pub fn register(&mut self, window: &Window, app_id: String, title: String) {
        // Every application on the desktop has a chat.
        self.chats.ensure_app_chat(&app_id);
        self.next_window += 1;
        let id = format!("w{}", self.next_window);
        let opened_by = app_id.clone();
        self.toplevels.insert(
            window.clone(),
            ToplevelMeta {
                id,
                app_id,
                title,
                z: 0,
            },
        );
        self.restack();
        // A window opened by a setup lands where the setup put it: the
        // placement was waiting for exactly this client (wi-desktop-10).
        self.place_pending(window, &opened_by);
    }

    pub fn unregister(&mut self, window: &Window) {
        self.toplevels.remove(window);
        self.restack();
        if self.focused.as_ref() == Some(window) {
            self.focused = None;
            if let Some(top) = self.stacking.last() {
                self.focused = Some(top.clone());
            }
        }
    }

    /// The stacking truth: `space.elements()` iterates z-order back
    /// to front (verified against Smithay 0.7's desktop::space).
    pub fn restack(&mut self) {
        self.stacking = self.space.elements().cloned().collect();
        for (z, window) in self.stacking.iter().enumerate() {
            if let Some(meta) = self.toplevels.get_mut(window) {
                meta.z = z as u32;
            }
        }
    }

    /// Raises a window (map_element with activate re-stacks it).
    pub fn raise(&mut self, window: &Window) {
        self.space.raise_element(window, false);
        self.restack();
    }

    /// Focuses a window: a compositor decision.
    pub fn focus(&mut self, window: &Window) {
        self.raise(window);
        self.focused = Some(window.clone());
        if let Some(keyboard) = self.seat.get_keyboard() {
            keyboard.set_focus(
                self,
                window.toplevel().map(|t| t.wl_surface().clone()),
                smithay::utils::SERIAL_COUNTER.next_serial(),
            );
        }
    }

    /// Refreshes a toplevel's title/app_id from its current state
    /// (the registry caches what the scene publishes).
    pub fn refresh_metadata(&mut self, window: &Window) -> bool {
        let Some(toplevel) = window.toplevel() else {
            return false;
        };
        let (app_id, title) = window_metadata(toplevel);
        let mut changed = false;
        if let Some(meta) = self.toplevels.get_mut(window) {
            if meta.app_id != app_id || meta.title != title {
                // GTK sends SetTitle/SetAppId after the first
                // configure: the app id lands HERE, possibly long
                // after map — so the app chat is ensured from the
                // LATE value too, not only at register time.
                if !app_id.is_empty() {
                    self.chats.ensure_app_chat(&app_id);
                }
                meta.app_id = app_id.clone();
                meta.title = title;
                changed = true;
            }
        }
        if changed {
            // The same late app id is what a waiting placement needed:
            // a client that named itself after mapping still lands at
            // its saved geometry (wi-desktop-10).
            self.place_pending(window, &app_id);
        }
        changed
    }

    /// The chat input region (screen coords): clicking it activates
    /// the chat input; clicking the chat frame outside it releases.
    /// The active chat's selection snippet, when a scoped twin
    /// subscription is tracking it (wi-desktop-11).
    pub fn selection_snippet(&self) -> Option<String> {
        let tracker = self.selection_tracker.as_ref()?;
        let chat = self.chats.active_chat();
        chat.twin_scope().as_ref()?;
        let selection = tracker.latest()?;
        let snippet: String = selection.selected_text.chars().take(48).collect();
        if snippet.is_empty() {
            None
        } else {
            Some(snippet)
        }
    }

    pub fn chat_input_rect(&self) -> (i32, i32, i32, i32) {
        ui::CHAT_FRAME.input_rect(self.output_size)
    }

    /// Whether a point lies in a rect.
    pub fn in_rect(pos: (f64, f64), rect: (i32, i32, i32, i32)) -> bool {
        let (x, y, w, h) = rect;
        pos.0 >= x as f64 && pos.0 < (x + w) as f64 && pos.1 >= y as f64 && pos.1 < (y + h) as f64
    }

    /// The app-chat whose frame strip a point hits (topmost first):
    /// clicking a window's app frame shows that app's chat.
    pub fn app_frame_hit(&self, pos: (f64, f64)) -> Option<String> {
        const STRIP_W: i32 = 10;
        for window in self.stacking.iter().rev() {
            let Some(meta) = self.toplevels.get(window) else {
                continue;
            };
            let Some(app_id) = self.app_id_of(meta) else {
                continue;
            };
            if self.chats.app_chat(&app_id).is_none() {
                continue;
            }
            let Some(loc) = self.space.element_location(window) else {
                continue;
            };
            let size = window.geometry().size;
            let rect = (loc.x, loc.y, size.w, size.h);
            let strip = (rect.0 + rect.2 - STRIP_W, rect.1, STRIP_W, rect.3);
            if Self::in_rect(pos, strip) {
                return Some(format!("app-{app_id}"));
            }
        }
        None
    }

    fn app_id_of(&self, meta: &ToplevelMeta) -> Option<String> {
        let app = meta.app_id.clone();
        if app.is_empty() {
            None
        } else {
            Some(app)
        }
    }

    /// Builds the scene record from the compositor's own state.
    pub fn scene_record(&self) -> crate::scene::SceneRecord {
        let taskbar_h = ui::taskbar_h_for(self.output_size);
        let output = OutputInfo {
            name: "winit".into(),
            size: [self.output_size.0, self.output_size.1],
            scale: 1,
            taskbar_h,
        };
        let chat = ui::CHAT_FRAME.frame_rect(self.output_size);
        let mut toplevels: Vec<ToplevelInfo> = Vec::new();
        for window in &self.stacking {
            let Some(meta) = self.toplevels.get(window) else {
                continue;
            };
            let loc = self.space.element_location(window).unwrap_or_default();
            let size = window.geometry().size;
            toplevels.push(ToplevelInfo {
                id: meta.id.clone(),
                app_id: meta.app_id.clone(),
                title: meta.title.clone(),
                rect: [loc.x, loc.y, size.w, size.h],
                stacking: meta.z,
                focused: self.focused.as_ref() == Some(window),
                scope: format!("app:{}", meta.app_id),
            });
        }
        // The chat frame is a shell-owned surface: part of the scene
        // like any other toplevel, drawn by the compositor.
        toplevels.push(ToplevelInfo {
            id: "chat".into(),
            app_id: ui::CHAT_APP_ID.into(),
            // The window shows one chat: publishing that chat's own title
            // is how a file thread (wi-desktop-09) is visible to the twin —
            // the conversation on screen names the user's thing.
            title: self.chats.active_chat().title.clone(),
            rect: [chat.0, chat.1, chat.2, chat.3],
            stacking: toplevels.len() as u32 + 1,
            focused: false,
            scope: "app:os.albireo.chat".into(),
        });
        crate::scene::SceneRecord::build(output, toplevels)
    }

    /// Publishes the scene if it changed (socket push + file).
    pub fn publish_scene(&mut self) {
        if let Some(publisher) = &self.publisher {
            let record = self.scene_record();
            publisher.publish(&record).ok();
        }
    }

    fn init_wayland_listener(
        display: Display<AlbireoShell>,
        event_loop: &mut EventLoop<CalloopData>,
    ) -> OsString {
        // Creates a new listening socket, automatically choosing the next available `wayland` socket name.
        let listening_socket = ListeningSocketSource::new_auto().unwrap();

        // Get the name of the listening socket.
        // Clients will connect to this socket.
        let socket_name = listening_socket.socket_name().to_os_string();

        let loop_handle = event_loop.handle();

        loop_handle
            .insert_source(listening_socket, move |client_stream, _, state| {
                // Inside the callback, you should insert the client into the display.
                //
                // You may also associate some data with the client when inserting the client.
                state
                    .display_handle
                    .insert_client(client_stream, Arc::new(ClientState::default()))
                    .unwrap();
            })
            .expect("Failed to init the wayland event source.");

        // You also need to add the display itself to the event loop, so that client events will be processed by wayland-server.
        loop_handle
            .insert_source(
                Generic::new(display, Interest::READ, Mode::Level),
                |_, display, state| {
                    // Safety: we don't drop the display
                    unsafe {
                        display
                            .get_mut()
                            .dispatch_clients(&mut state.state)
                            .unwrap();
                    }
                    Ok(PostAction::Continue)
                },
            )
            .unwrap();

        socket_name
    }

    pub fn surface_under(
        &self,
        pos: Point<f64, Logical>,
    ) -> Option<(WlSurface, Point<f64, Logical>)> {
        self.space
            .element_under(pos)
            .and_then(|(window, location)| {
                window
                    .surface_under(pos - location.to_f64(), WindowSurfaceType::ALL)
                    .map(|(s, p)| (s, (p + location).to_f64()))
            })
    }

    // ---- window actions and setups (wi-desktop-10) ----------------------

    /// The compositor's window with this id (`w1`, `w2`, …), if it is
    /// still on screen.
    pub fn window_by_id(&self, window_id: &str) -> Option<Window> {
        self.toplevels
            .iter()
            .find(|(_, meta)| meta.id == window_id)
            .map(|(window, _)| window.clone())
    }

    /// Places a window whose geometry was saved before it existed.
    ///
    /// The placement is consumed here, once, at the moment the client
    /// maps (or names itself) — a client that is slow to connect still
    /// lands where the setup put it, and no later window of the same app
    /// inherits the placement.
    pub fn place_pending(&mut self, window: &Window, app_id: &str) -> bool {
        if app_id.is_empty() {
            return false;
        }
        let Some(pending) = self.placements.take(app_id) else {
            return false;
        };
        self.space.map_element(
            window.clone(),
            (pending.rect.x, pending.rect.y),
            pending.focus,
        );
        if let Some(toplevel) = window.toplevel() {
            if pending.rect.is_usable() {
                toplevel.with_pending_state(|state| {
                    state.size = Some((pending.rect.w, pending.rect.h).into());
                });
                toplevel.send_pending_configure();
            }
        }
        if pending.focus {
            AlbireoShell::focus(self, window);
        }
        self.restack();
        self.publish_scene();
        eprintln!(
            "placement: {app_id} at {} (saved before it mapped)",
            pending.rect.label()
        );
        true
    }

    /// Performs an approved window action.
    ///
    /// The decision belongs to the action service and arrives with the
    /// request: everything that is not allowed performs nothing at all.
    pub fn apply_window_action(&mut self, request: &Request) -> Outcome {
        let outcome = crate::window_actions::apply(request, self);
        eprintln!(
            "window action: {} performed={} reason={:?} ops={:?} failures={:?}",
            outcome.action, outcome.performed, outcome.reason, outcome.ops, outcome.failures
        );
        outcome
    }
}

/// The compositor as the window-action code sees it: Smithay's space,
/// its toplevel registry and its focus, behind the same trait the tests
/// implement over plain data (see `window_actions.rs`).
impl Windows for AlbireoShell {
    fn snapshot(&self) -> Vec<WindowSnapshot> {
        // The scene record is the compositor's own truth, so a setup and
        // the twin never disagree about where a window was.
        self.scene_record()
            .toplevels
            .iter()
            .map(WindowSnapshot::from_toplevel)
            .collect()
    }

    fn open(
        &mut self,
        app_id: &str,
        placement: Option<Rect>,
        focus: bool,
    ) -> Result<String, String> {
        let command = crate::window_actions::registry_command(&self.apps, app_id)?;
        let launch = crate::apps::launch(&command)?;
        if let Some(rect) = placement {
            self.placements.queue(app_id, rect, focus);
        }
        eprintln!(
            "open: {app_id} (pid {}){}",
            launch.pid,
            match placement {
                Some(rect) => format!(", waiting for it at {}", rect.label()),
                None => String::new(),
            }
        );
        match placement {
            Some(_) => Ok(format!("pending:{app_id}")),
            None => Ok("no-placement".into()),
        }
    }

    fn close(&mut self, window_id: &str) -> Result<(), String> {
        let window = self
            .window_by_id(window_id)
            .ok_or_else(|| format!("there is no window {window_id}"))?;
        match window.toplevel() {
            Some(toplevel) => {
                toplevel.send_close();
                Ok(())
            }
            None => Err(format!("{window_id} is not a toplevel")),
        }
    }

    fn move_to(&mut self, window_id: &str, x: i32, y: i32) -> Result<(), String> {
        let window = self
            .window_by_id(window_id)
            .ok_or_else(|| format!("there is no window {window_id}"))?;
        // Re-mapping is how Smithay moves a window (the same idiom the
        // move grab uses).
        self.space.map_element(window, (x, y), false);
        self.restack();
        Ok(())
    }

    fn resize(&mut self, window_id: &str, w: i32, h: i32) -> Result<(), String> {
        let window = self
            .window_by_id(window_id)
            .ok_or_else(|| format!("there is no window {window_id}"))?;
        let toplevel = window
            .toplevel()
            .ok_or_else(|| format!("{window_id} is not a toplevel"))?;
        // A Wayland client is resized by a configure with the new size,
        // exactly as the resize grab does it.
        toplevel.with_pending_state(|state| {
            state.size = Some((w, h).into());
        });
        toplevel.send_pending_configure();
        Ok(())
    }

    fn focus(&mut self, window_id: &str) -> Result<(), String> {
        let window = self
            .window_by_id(window_id)
            .ok_or_else(|| format!("there is no window {window_id}"))?;
        AlbireoShell::focus(self, &window);
        Ok(())
    }

    fn save_setup(&mut self, name: &str) -> Result<Setup, String> {
        let setup = Setup::capture(name, &self.snapshot());
        self.setups.save(setup)
    }

    fn load_setup(&self, name: &str) -> Option<Setup> {
        self.setups.get(name).cloned()
    }

    fn publish(&mut self) {
        self.publish_scene();
    }
}

#[derive(Default)]
pub struct ClientState {
    pub compositor_state: CompositorClientState,
}

impl ClientData for ClientState {
    fn initialized(&self, _client_id: ClientId) {}
    fn disconnected(&self, _client_id: ClientId, _reason: DisconnectReason) {}
}

/// Reads a toplevel's title and app_id from its current state
/// (Smithay 0.7's `XdgToplevelSurfaceData`).
pub fn window_metadata(
    surface: &smithay::wayland::shell::xdg::ToplevelSurface,
) -> (String, String) {
    use smithay::wayland::compositor::with_states;
    use smithay::wayland::shell::xdg::XdgToplevelSurfaceData;
    with_states(surface.wl_surface(), |states| {
        let data = states
            .data_map
            .get::<XdgToplevelSurfaceData>()
            .map(|d| d.lock().unwrap());
        match data {
            Some(attrs) => (
                attrs.app_id.clone().unwrap_or_default(),
                attrs.title.clone().unwrap_or_default(),
            ),
            None => (String::new(), String::new()),
        }
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    /// wi-desktop-15: the GTK4-required protocols are registered as
    /// shell states at startup — wp_viewporter (hard-required by GTK4's
    /// Wayland backend), fractional-scale-v1, xdg-activation-v1. The
    /// unit suite cannot see what a real client binds; the live proof
    /// (a GTK4 toplevel mapping) is in docs/shell-bring-up.md.
    #[test]
    fn the_shell_registers_the_gtk4_protocol_states() {
        let mut event_loop =
            smithay::reexports::calloop::EventLoop::<crate::CalloopData>::try_new().unwrap();
        let display = Display::<AlbireoShell>::new().unwrap();
        let state = AlbireoShell::new(&mut event_loop, display, (1024, 768), None);
        let _ = &state.viewporter_state;
        let _ = &state.fractional_scale_state;
        let _ = &state.xdg_activation_state;
    }
}
