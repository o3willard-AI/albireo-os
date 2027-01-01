#![allow(irrefutable_let_patterns)]

mod apps;
mod chat;
mod grabs;
mod handlers;
mod input;
mod intake;
mod scene;
mod selection;
mod setups;
mod state;
mod ui;
mod window_actions;
mod winit;

use std::path::Path;

use apps::AppRegistry;
use scene::PublishPaths;
use smithay::reexports::{
    calloop::{channel::Event as ChannelEvent, EventLoop},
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
    let mut state = AlbireoShell::new(&mut event_loop, display, (1024, 768), Some(publish));

    // The app registry (wi-desktop-10): which command opens which app.
    // The desktop seeds this file. A shell with no registry can still
    // arrange the windows that are already open, and says so plainly
    // when it is asked to open an app it does not know.
    let registry_path =
        std::env::var("ALBIREO_APPS_FILE").unwrap_or_else(|_| "/etc/albireo/apps.json".into());
    match AppRegistry::load(Path::new(&registry_path)) {
        Ok(registry) => {
            eprintln!(
                "app registry: {} app(s) from {registry_path}",
                registry.len()
            );
            state.apps = registry;
        }
        Err(err) => eprintln!("app registry: refused ({err})"),
    }

    let mut data = CalloopData {
        state,
        display_handle,
    };

    crate::winit::init_winit(&mut event_loop, &mut data)?;

    // Window actions (wi-desktop-10): the desktop pushes an approved
    // action, the shell performs it here, on the event loop, where its
    // windows live.
    let window_socket =
        std::env::var(intake::SOCKET_ENV).unwrap_or_else(|_| intake::DEFAULT_SOCKET.into());
    match intake::Intake::start(Path::new(&window_socket)) {
        Ok(intake) => {
            event_loop
                .handle()
                .insert_source(intake.channel, |event, _, data| {
                    if let ChannelEvent::Msg(incoming) = event {
                        let outcome = data.state.apply_window_action(&incoming.request);
                        // A caller that has gone away is not an error.
                        let _ = incoming.reply.send(outcome);
                    }
                })
                .expect("window action intake");
            eprintln!("window actions: listening on {window_socket}");
        }
        Err(err) => eprintln!("window actions: not listening ({err})"),
    }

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
