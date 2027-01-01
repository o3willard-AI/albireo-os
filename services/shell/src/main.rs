#![allow(irrefutable_let_patterns)]

mod chat;
mod grabs;
mod handlers;
mod input;
mod scene;
mod selection;
mod state;
mod ui;
mod winit;

use scene::PublishPaths;
use smithay::reexports::{
    calloop::EventLoop,
    wayland_server::{Display, DisplayHandle},
};
pub use state::AlbireoShell;

pub struct CalloopData {
    state: AlbireoShell,
    display_handle: DisplayHandle,
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    if let Ok(env_filter) = tracing_subscriber::EnvFilter::try_from_default_env() {
        tracing_subscriber::fmt().with_env_filter(env_filter).init();
    } else {
        tracing_subscriber::fmt().init();
    }

    let mut event_loop: EventLoop<CalloopData> = EventLoop::try_new()?;

    let display: Display<AlbireoShell> = Display::new()?;
    let display_handle = display.handle();

    // The scene publisher paths (Appendix B): Unix socket (push) +
    // JSON file (batch read).
    let publish = PublishPaths {
        socket: std::env::var("ALBIREO_SCENE_SOCK")
            .unwrap_or_else(|_| "/tmp/albireo-scene.sock".into())
            .into(),
        file: std::env::var("ALBIREO_SCENE_FILE")
            .unwrap_or_else(|_| "/tmp/albireo-scene.json".into())
            .into(),
    };

    // The output size comes from the winit window; the initial value
    // is corrected on the first resize event.
    let state = AlbireoShell::new(&mut event_loop, display, (1024, 768), Some(publish));

    let mut data = CalloopData {
        state,
        display_handle,
    };

    crate::winit::init_winit(&mut event_loop, &mut data)?;

    // The desktop's chats at startup (live evidence for the chat
    // model; app chats join as windows map).
    for chat in &data.state.chats.chats {
        // eprintln: unbuffered, so the live log shows chats the
        // moment they exist.
        eprintln!(
            "chat ready: id={} title={:?} kind={:?} scope={:?}",
            chat.id,
            chat.title,
            chat.kind,
            chat.twin_scope()
        );
    }

    let mut args = std::env::args().skip(1);
    let flag = args.next();
    let arg = args.next();

    match (flag.as_deref(), arg) {
        (Some("-c") | Some("--command"), Some(command)) => {
            std::process::Command::new(command).spawn().ok();
        }
        _ => {
            std::process::Command::new("weston-terminal").spawn().ok();
        }
    }

    event_loop.run(None, &mut data, move |_| {
        // AlbireoShell is running
    })?;

    Ok(())
}
