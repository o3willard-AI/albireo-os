//! The twin service binary. Runs the live twin and prints the stream it
//! would push to each subscribed chat.
//!
//! `twin-service --sim` (default): replays the scripted browser +
//! terminal desktop — the same merge, scoping, fit and emission code
//! paths the live sources feed.
//!
//! `twin-service --live` (requires `--features live`): attaches to the
//! real session's accessibility bus and emits the actual desktop.
//!
//! Nothing is written to disk: the twin is held in memory only.

use std::io::Write;

use twin::{serialize, FitParams, Message, Scope, Subscriber, TwinService};

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let live = args.iter().any(|a| a == "--live");

    let mut service = TwinService::new();
    let mut os_sub = Subscriber::new(Scope::Os);
    let mut browser_sub = Subscriber::new(Scope::App("w1".into()));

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

fn print_message(out: &mut impl Write, m: &Message, who: &str) {
    let _ = writeln!(out, "── {who} receives ──");
    let _ = writeln!(out, "{}", serialize(m));
}
