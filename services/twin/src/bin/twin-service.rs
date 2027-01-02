//! The twin service binary. Runs the live twin and prints the stream it
//! would push to each subscribed chat.
//!
//! `twin-service --sim` — replays the scripted browser + terminal
//! desktop: the same merge, scoping, fit and emission code paths the
//! live sources feed.
//!
//! `twin-service --receive PATH [--window ID:APP:TITLE …]` — opens the
//! §3 merge slot: a local Unix socket where the app adapters deliver
//! NDJSON screen-change messages. Every accepted change is merged and
//! the pushed stream is printed to stdout.
//!
//! `twin-service --live` (requires `--features live`) — attaches to the
//! real session's accessibility bus and emits the actual desktop.
//!
//! `twin-service --watch --scene-file PATH --scope os|app:<id>
//! [--for-secs N]` — the wi-desktop-04 proof harness: polls the live
//! AT-SPI content source AND the compositor's scene record (the
//! geometry source), merges them per the §3 contract, and prints the
//! stream one chat receives — `--scope app:<app_id>` is the per-chat
//! Chat ID binding in action.
//!
//! Nothing is written to disk: the twin is held in memory only.

use std::io::Write;

use twin::{serialize, FitParams, Message, Scope, Subscriber, TwinService};

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.iter().any(|a| a == "--receive") {
        receive_mode(&args);
        return;
    }
    if args.iter().any(|a| a == "--live") && args.iter().any(|a| a == "--stream") {
        live_stream_mode(&args);
        return;
    }
    if args.iter().any(|a| a == "--stream") {
        stream_mode(&args);
        return;
    }
    if args.iter().any(|a| a == "--watch") {
        watch_mode(&args);
        return;
    }
    let live = args.iter().any(|a| a == "--live");

    let mut service = TwinService::new();
    let mut os_sub = Subscriber::new(Scope::Os);
    let mut browser_sub = Subscriber::new(Scope::App("browser".into()));

    let batches: Vec<Vec<twin::SourceEvent>> = if live {
        #[cfg(feature = "live")]
        {
            match twin::service::live::LiveSources::connect() {
                Ok(sources) => match sources.poll() {
                    Ok(events) => vec![events],
                    Err(e) => {
                        eprintln!("twin-service: live poll failed: {e}");
                        std::process::exit(1);
                    }
                },
                Err(e) => {
                    eprintln!("twin-service: {e}");
                    eprintln!("(no desktop session on this machine — try --sim)");
                    std::process::exit(1);
                }
            }
        }
        #[cfg(not(feature = "live"))]
        {
            eprintln!("twin-service: --live needs `cargo build --features live`");
            std::process::exit(2);
        }
    } else {
        twin::service::sim::scenario()
    };

    let stdout = std::io::stdout();
    let mut out = std::io::BufWriter::new(stdout.lock());
    for (i, batch) in batches.iter().enumerate() {
        let rev = service.apply_events(batch);
        let _ = writeln!(out, "── batch {i} → rev {rev} ──");
        if let Some(m) = service.emit(&mut os_sub) {
            print_message(&mut out, &m, "os chat");
        }
        if let Some(m) = service.emit(&mut browser_sub) {
            print_message(&mut out, &m, "browser chat (app:w1)");
        }
    }

    // Fitted render for the LLM budget (§2), as a final demonstration.
    let _ = writeln!(
        out,
        "── fitted os snapshot (budget {}) ──",
        FitParams::default().budget
    );
    let fitted = service.render_fitted(&Scope::Os, &FitParams::default());
    let msg = Message::Snapshot {
        rev: service.rev(),
        scope: Scope::Os,
        focus: None,
        nodes: fitted,
    };
    let _ = writeln!(out, "{}", serialize(&msg));
    let _ = out.flush();
}

/// `--watch --scene-file PATH --scope os|app:<id> [--for-secs N]` —
/// poll the live a11y source and the compositor's scene file, merge
/// them, and print the stream the given chat receives. The proof
/// harness for the per-chat Chat ID binding: `--scope app:zenity`
/// shows exactly the zenity app's windows and content.
fn watch_mode(args: &[String]) {
    let value_of = |flag: &str| -> Option<String> {
        args.iter()
            .position(|a| a == flag)
            .and_then(|i| args.get(i + 1).cloned())
    };
    let scene_file = value_of("--scene-file");
    if scene_file.is_none() {
        eprintln!("twin-service: --watch needs --scene-file PATH");
        std::process::exit(2);
    }
    let scope_str = value_of("--scope").unwrap_or_else(|| "os".into());
    let scope = match scope_str.strip_prefix("app:") {
        Some(app) => Scope::App(app.to_string()),
        None if scope_str == "os" => Scope::Os,
        None => {
            eprintln!("twin-service: --scope must be `os` or `app:<app_id>`");
            std::process::exit(2);
        }
    };
    let secs: u64 = value_of("--for-secs")
        .and_then(|v| v.parse().ok())
        .unwrap_or(10);

    let mut service = TwinService::new();
    let mut sub = Subscriber::new(scope.clone());

    #[cfg(feature = "live")]
    let live_sources = twin::service::live::LiveSources::connect().ok();
    #[cfg(not(feature = "live"))]
    let _live_sources: Option<()> = None;

    let stdout = std::io::stdout();
    let mut out = std::io::BufWriter::new(stdout.lock());
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(secs);
    while std::time::Instant::now() < deadline {
        // The content source: the session's accessibility bus.
        #[cfg(feature = "live")]
        if let Some(sources) = &live_sources {
            match sources.poll() {
                Ok(events) => {
                    service.apply_events(&events);
                }
                Err(e) => {
                    let _ = writeln!(out, "── a11y poll failed: {e} ──");
                }
            }
        }
        // The geometry source: the compositor's scene record —
        // applied EVERY poll: the a11y source re-creates its window
        // records on each poll, and only the merge drops them again.
        if let Some(path) = &scene_file {
            if let Ok(text) = std::fs::read_to_string(path) {
                if !text.is_empty() {
                    if let Ok(record) = twin::service::scene::SceneRecord::parse(&text) {
                        service.apply_scene(&record);
                    }
                }
            }
        }
        // emit() is change-detected: it returns None when the
        // subscriber is already current.
        if let Some(m) = service.emit(&mut sub) {
            print_message(&mut out, &m, &scope_str);
        }
        let _ = out.flush();
        std::thread::sleep(std::time::Duration::from_millis(400));
    }
    eprintln!("twin-service: watch window closed");
}

/// `--receive PATH [--window w1:browser:Flights]` — serve the §3
/// adapter contract and print the pushed stream.
fn receive_mode(args: &[String]) {
    #[cfg(not(feature = "socket"))]
    {
        let _ = args;
        eprintln!("twin-service: --receive needs the `socket` feature");
        std::process::exit(2);
    }
    #[cfg(feature = "socket")]
    {
        let path = match args.iter().position(|a| a == "--receive") {
            Some(i) => args.get(i + 1).cloned().unwrap_or_else(|| {
                eprintln!("twin-service: --receive needs a socket path");
                std::process::exit(2);
            }),
            None => unreachable!(),
        };
        let mut service = TwinService::new();
        for spec in args.iter().filter(|a| a.starts_with("--window=")) {
            // --window=w1:browser:Flights to Lisbon
            let value = &spec["--window=".len()..];
            let mut parts = value.splitn(3, ':');
            let id = parts.next().unwrap_or_default();
            let app = parts.next().unwrap_or_default();
            let title = parts.next().unwrap_or_default();
            let app = if app.is_empty() {
                None
            } else {
                Some(app.to_string())
            };
            let title = if title.is_empty() {
                None
            } else {
                Some(title.to_string())
            };
            twin::service::receive::register_window(
                &mut service,
                twin::WindowFrame {
                    id: id.to_string(),
                    title,
                    app,
                    rect: None,
                    stacking: 0,
                    focused: false,
                    hidden: false,
                    minimized: false,
                    covered: false,
                },
            );
        }
        let mut sub = Subscriber::new(Scope::Os);
        if let Err(e) =
            twin::service::receive::serve(&mut service, &mut sub, std::path::Path::new(&path))
        {
            eprintln!("twin-service: receive failed: {e}");
            std::process::exit(1);
        }
    }
}

/// `--live --stream PATH [--scene-file PATH] [--poll-interval SECS]`
/// — the §3 Twin → Hermes channel fed by the **live** AT-SPI source:
/// attach to the real accessibility session, poll it every interval
/// (default 2s, clamped to ≥ 1s), and push each poll's events through
/// the same gated channel the simulator mode uses — so a subscriber
/// connecting at any moment gets the current snapshot first, then
/// live deltas.
///
/// `--scene-file PATH` (wi-desktop-18) merges the compositor's scene
/// into the stream: every poll also reads + parses the scene record
/// and applies it after the a11y events — the same order `--watch`
/// uses — so the streamed twin is the merged record (the scene's
/// rect/stacking/focused/`app_id` bound to the a11y content), scoped
/// per chat exactly as before. Without it the stream stays a11y-only.
fn live_stream_mode(args: &[String]) {
    let path = match args.iter().position(|a| a == "--stream") {
        Some(i) => args.get(i + 1).cloned().unwrap_or_else(|| {
            eprintln!("twin-service: --stream needs a socket path");
            std::process::exit(2);
        }),
        None => unreachable!(),
    };
    let interval = args
        .iter()
        .position(|a| a == "--poll-interval")
        .and_then(|i| args.get(i + 1))
        .and_then(|v| v.parse::<f64>().ok())
        .unwrap_or(2.0)
        .max(1.0);
    let scene_file = args
        .iter()
        .position(|a| a == "--scene-file")
        .and_then(|i| args.get(i + 1))
        .cloned();

    #[cfg(feature = "live")]
    {
        use std::sync::mpsc;
        use std::time::Duration;
        let sources = match twin::service::live::LiveSources::connect() {
            Ok(sources) => sources,
            Err(e) => {
                eprintln!("twin-service: {e}");
                eprintln!("(no desktop session on this machine — try --sim)");
                std::process::exit(1);
            }
        };
        let (tx, rx) = mpsc::channel();
        // The compositor scene rides a second channel: applied every
        // poll inside the stream server, after the a11y events — the
        // merged twin, not a11y-only (wi-desktop-18).
        let (scene_tx, scene_rx) = mpsc::channel::<twin::service::scene::SceneRecord>();
        let scene_batches = if scene_file.is_some() {
            Some(scene_rx)
        } else {
            None
        };
        let server = std::thread::spawn(move || {
            if let Err(e) = twin::service::stream::serve_gated_with_scene(
                std::path::Path::new(&path),
                rx,
                scene_batches,
            ) {
                eprintln!("twin-service: stream failed: {e}");
                std::process::exit(1);
            }
        });
        eprintln!(
            "twin-service: live source → stream, polling every {interval}s{}",
            if scene_file.is_some() {
                " (+ scene merge)"
            } else {
                ""
            }
        );
        loop {
            std::thread::sleep(Duration::from_secs_f64(interval));
            // The geometry source: the compositor's scene record —
            // read + parsed fresh every poll, exactly as --watch does;
            // a bad read or parse skips this poll (the previous
            // geometry stands) and is never a guess.
            if let Some(scene_path) = &scene_file {
                if let Ok(text) = std::fs::read_to_string(scene_path) {
                    if !text.is_empty() {
                        if let Ok(record) = twin::service::scene::SceneRecord::parse(&text) {
                            let _ = scene_tx.send(record);
                        }
                    }
                }
            }
            match sources.poll() {
                Ok(events) => {
                    if tx.send(events).is_err() {
                        break; // the channel closed; the server has ended
                    }
                }
                Err(e) => {
                    eprintln!("twin-service: live poll failed: {e}");
                    std::process::exit(1);
                }
            }
        }
        let _ = server.join();
    }
    #[cfg(not(feature = "live"))]
    {
        let _ = path;
        let _ = interval;
        let _ = scene_file;
        eprintln!("twin-service: --live needs `cargo build --features live`");
        std::process::exit(2);
    }
}

/// `--stream PATH` — the §3 Twin → Hermes channel: each connection is
/// one subscribed chat receiving the current snapshot, then deltas, as
/// NDJSON envelopes. The desktop timeline is gated by stdin: one line
/// ("next") applies the next scripted batch, so a demo (or a desktop
/// event source) controls exactly when the screen changes.
fn stream_mode(args: &[String]) {
    let path = match args.iter().position(|a| a == "--stream") {
        Some(i) => args.get(i + 1).cloned().unwrap_or_else(|| {
            eprintln!("twin-service: --stream needs a socket path");
            std::process::exit(2);
        }),
        None => unreachable!(),
    };
    use std::io::BufRead;
    use std::sync::mpsc;
    let (tx, rx) = mpsc::channel();
    let batches = std::thread::spawn(move || {
        let mut scenario = twin::service::sim::scenario().into_iter();
        let stdin = std::io::stdin();
        for line in stdin.lock().lines() {
            let line = match line {
                Ok(l) => l,
                Err(_) => break,
            };
            if line.trim() == "quit" {
                break;
            }
            match scenario.next() {
                Some(batch) => {
                    if tx.send(batch).is_err() {
                        break;
                    }
                }
                None => break, // the scripted desktop is exhausted
            }
        }
    });
    if let Err(e) = twin::service::stream::serve_gated(std::path::Path::new(&path), rx) {
        eprintln!("twin-service: stream failed: {e}");
        std::process::exit(1);
    }
    let _ = batches.join();
}

fn print_message(out: &mut impl Write, m: &Message, who: &str) {
    let _ = writeln!(out, "── {who} receives ──");
    let _ = writeln!(out, "{}", serialize(m));
}
