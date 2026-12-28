//! The Twin → Hermes channel (technical specification §3: "Twin →
//! Hermes adapter: snapshot or delta"). A local Unix socket where each
//! connection is one subscribed chat: it immediately receives the
//! current state as a full `@twin` snapshot, then `@delta`s as the
//! desktop changes — NDJSON envelopes carrying the Twin DSL text.
//!
//! The timeline is **gated by the caller**: batches are applied only
//! when the owning process says so (one line on stdin per batch in the
//! `twin-service --stream` mode, a channel in-process). A connection
//! opened at any moment gets the newest state right away — the push
//! semantics the adapter needs, with none of the wall-clock racing a
//! scripted replay would have.

use std::io::Write;
use std::os::unix::net::{UnixListener, UnixStream};
use std::path::Path;
use std::sync::mpsc::Receiver;
use std::sync::{Arc, Mutex};

use crate::model::{Message, Scope};
use crate::serialize;
use crate::service::{Subscriber, TwinService};

/// One subscribed chat: its stream socket and its own subscriber state.
struct Connection {
    writer: UnixStream,
    subscriber: Subscriber,
}

/// Serves the channel until the batch control channel closes. Each
/// line written to a connection is one envelope; connections opened
/// later start from the current state, not the beginning.
pub fn serve_gated(
    path: &Path,
    batches: Receiver<Vec<crate::service::SourceEvent>>,
) -> std::io::Result<()> {
    let _ = std::fs::remove_file(path);
    let listener = UnixListener::bind(path)?;
    eprintln!("twin-service: streaming the twin on {}", path.display());

    let state = Arc::new(Mutex::new(SharedState {
        service: TwinService::new(),
        connections: Vec::new(),
    }));

    // The acceptor: every new connection immediately gets the current
    // state as a snapshot.
    {
        let state = Arc::clone(&state);
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let stream: UnixStream = match stream {
                    Ok(s) => s,
                    Err(e) => {
                        eprintln!("twin-service: stream accept failed: {e}");
                        continue;
                    }
                };
                let mut guard = state.lock().expect("twin state lock");
                let SharedState {
                    service,
                    connections,
                } = &mut *guard;
                let mut connection = Connection {
                    writer: stream,
                    subscriber: Subscriber::new(Scope::Os),
                };
                if let Err(e) = emit_current(service, &mut connection) {
                    eprintln!("twin-service: stream write failed: {e}");
                    continue;
                }
                connections.push(connection);
            }
        });
    }

    // The timeline: apply each gated batch, push what changed to every
    // subscriber.
    for batch in batches {
        let mut guard = state.lock().expect("twin state lock");
        guard.service.apply_events(&batch);
        let SharedState {
            service,
            connections,
        } = &mut *guard;
        let mut dead = Vec::new();
        for (index, connection) in connections.iter_mut().enumerate() {
            if let Err(e) = emit_current(service, connection) {
                eprintln!("twin-service: stream write failed: {e}");
                dead.push(index);
            }
        }
        for index in dead.iter().rev() {
            connections.remove(*index);
        }
    }
    Ok(())
}

/// Emits what this subscriber should receive now and writes it as one
/// NDJSON envelope (snapshot or delta).
fn emit_current(service: &TwinService, connection: &mut Connection) -> std::io::Result<()> {
    if let Some(message) = service.emit(&mut connection.subscriber) {
        write_envelope(&mut connection.writer, &message)
    } else {
        Ok(())
    }
}

/// One NDJSON line: `{"schema":1,"kind":"snapshot"|"delta",…,"twin":…}`.
fn write_envelope(writer: &mut UnixStream, message: &Message) -> std::io::Result<()> {
    let (kind, rev, twin) = match message {
        Message::Snapshot { rev, nodes, .. } => {
            ("snapshot", *rev, serialize_nodes_for_stream(nodes))
        }
        Message::Delta { rev, changes, .. } => {
            ("delta", *rev, serialize_changes_for_stream(changes))
        }
    };
    let line = format!(
        "{{\"schema\":1,\"kind\":\"{kind}\",\"scope\":\"os\",\"rev\":{rev},\"twin\":{}}}\n",
        json_string(&twin)
    );
    writer.write_all(line.as_bytes())
}

struct SharedState {
    service: TwinService,
    connections: Vec<Connection>,
}

fn serialize_nodes_for_stream(nodes: &[crate::model::Node]) -> String {
    serialize(&Message::Snapshot {
        rev: 0,
        scope: Scope::Os,
        focus: None,
        nodes: nodes.to_vec(),
    })
    .split_once('\n')
    .map(|(_, rest)| rest.to_string())
    .unwrap_or_default()
}

fn serialize_changes_for_stream(changes: &[crate::model::Change]) -> String {
    serialize(&Message::Delta {
        base: 0,
        rev: 0,
        scope: Scope::Os,
        focus: None,
        changes: changes.to_vec(),
    })
    .split_once('\n')
    .map(|(_, rest)| rest.to_string())
    .unwrap_or_default()
}

/// Minimal JSON string escaping for the envelope (the DSL text itself
/// already escapes its own strings).
fn json_string(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

#[cfg(all(test, feature = "socket"))]
mod tests {
    use super::*;
    use crate::service::sim;
    use std::io::{BufRead as _, BufReader};
    use std::sync::mpsc;

    #[test]
    fn a_late_connection_starts_from_the_current_state() {
        let dir = std::env::temp_dir().join(format!("twin-stream-test-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(format!("gate{}.sock", std::process::id()));
        let (tx, rx) = mpsc::channel();

        std::thread::spawn({
            let path = path.clone();
            move || {
                let _ = serve_gated(&path, rx);
            }
        });

        // Wait for the socket, then advance the desktop one batch.
        let mut connected = None;
        for _ in 0..100 {
            if let Ok(s) = UnixStream::connect(&path) {
                connected = Some(s);
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        let mut early = connected.expect("the stream socket must come up");
        tx.send(sim::scenario().remove(0)).unwrap();

        let read_envelope = |stream: &mut UnixStream| -> (String, String) {
            let mut line = String::new();
            let _ = stream.set_read_timeout(Some(std::time::Duration::from_secs(5)));
            BufReader::new(stream.try_clone().unwrap())
                .read_line(&mut line)
                .unwrap();
            let value: serde_json::Value = serde_json::from_str(&line).expect("valid envelope");
            (
                value["kind"].as_str().unwrap_or_default().to_string(),
                value["twin"].as_str().unwrap_or_default().to_string(),
            )
        };

        // The early connection saw the empty pre-batch state first.
        let (kind, twin) = read_envelope(&mut early);
        assert_eq!(kind, "snapshot", "a fresh connection gets a snapshot first");
        assert!(
            !twin.contains("Flights to Lisbon"),
            "before the batch the desktop is empty"
        );
        // Batch 1 creates root windows — inexpressible as a delta — so
        // rule 1's escape hatch makes it a fresh snapshot.
        let (kind, twin) = read_envelope(&mut early);
        assert_eq!(
            kind, "snapshot",
            "a root-window change is a resync snapshot"
        );
        assert!(twin.contains("Flights to Lisbon"));

        // A late connection starts from the CURRENT state: a snapshot
        // that already carries the desktop, no replay of history.
        let mut late = UnixStream::connect(&path).unwrap();
        let (kind, twin) = read_envelope(&mut late);
        assert_eq!(kind, "snapshot", "late joiners get the current state");
        assert!(
            twin.contains("Flights to Lisbon"),
            "the current state carries the desktop"
        );
        let _ = std::fs::remove_file(&path);
    }
}
