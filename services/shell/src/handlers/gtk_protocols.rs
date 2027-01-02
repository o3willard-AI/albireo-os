//! The GTK4-required protocol states (wi-desktop-15): `wp_viewporter`
//! (hard-required by GTK4's Wayland backend — without it a GTK4 client
//! connects and never commits a surface), `fractional-scale-v1` (the
//! preferred scale GTK asks for), and `xdg-activation-v1` (focus and
//! activation). Each is added because a real GTK4 client requires it —
//! the bring-up evidence lives in `docs/shell-bring-up.md`.
//!
//! Smithay ships all three modules; no new dependency.

use smithay::{
    delegate_fractional_scale, delegate_viewporter, delegate_xdg_activation,
    reexports::wayland_server::protocol::wl_surface::WlSurface,
    wayland::{
        fractional_scale::FractionalScaleHandler,
        xdg_activation::{XdgActivationHandler, XdgActivationToken, XdgActivationTokenData},
    },
};

use crate::state::AlbireoShell;

//
// Wp Viewporter — no handler beyond delegation: the state is double-buffered
// per surface (`ViewportCachedState`) and the render path reads it.
//
delegate_viewporter!(AlbireoShell);

//
// Fractional scale — when a client creates a scale object, tell it the
// preferred scale of the output. On the software-rendered bring-up
// (llvmpipe) the output is 1:1.
//
impl FractionalScaleHandler for AlbireoShell {
    fn new_fractional_scale(&mut self, surface: WlSurface) {
        smithay::wayland::compositor::with_states(&surface, |states| {
            if let Some(data) = states
                .data_map
                .get::<smithay::wayland::fractional_scale::FractionalScaleStateUserData>(
            ) {
                data.borrow_mut().set_preferred_scale(1.0);
            }
        });
    }
}
delegate_fractional_scale!(AlbireoShell);

//
// Xdg activation — a client asks to activate (focus) a surface, carrying a
// token it built. Only tokens the state knows (built by a client through
// the same protocol) are honored: the shell focuses the window, which
// republishes the scene. Unknown tokens are ignored, never a prompt.
//
impl XdgActivationHandler for AlbireoShell {
    fn activation_state(&mut self) -> &mut smithay::wayland::xdg_activation::XdgActivationState {
        &mut self.xdg_activation_state
    }

    fn token_created(&mut self, token: XdgActivationToken, _data: XdgActivationTokenData) -> bool {
        // The desktop knows what it launched; every client-built token is
        // accepted, and request_activation still checks the token is known.
        let _ = token;
        true
    }

    fn request_activation(
        &mut self,
        token: XdgActivationToken,
        _token_data: XdgActivationTokenData,
        surface: WlSurface,
    ) {
        let known = self
            .xdg_activation_state
            .tokens()
            .any(|(known_token, _)| *known_token == token);
        if !known {
            return;
        }
        let toplevel_matches = |window: &smithay::desktop::Window| {
            window
                .toplevel()
                .map(|toplevel| *toplevel.wl_surface() == surface)
                .unwrap_or(false)
        };
        let found = self.space.elements().find(|w| toplevel_matches(w)).cloned();
        if let Some(window) = found {
            self.raise(&window);
            self.focus(&window);
            self.publish_scene();
        }
    }
}
delegate_xdg_activation!(AlbireoShell);
