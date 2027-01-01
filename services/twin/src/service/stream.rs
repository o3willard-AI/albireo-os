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

use std::io::{BufRead as _, BufReader, Write};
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
    scope: Scope,
    chat: Option<String>,
}

/// What a connection asked for on its first line (the §3 "Chat ID, scope"
/// subscription). A silent client — every M1 consumer — gets the os scope.
/// A garbled line is REFUSED, never downgraded: a misread scope could leak
/// every application into one application's chat.
enum Handshake {
    Silent,
    Scoped { scope: Scope, chat: Option<String> },
    Garbled,
}

const HANDSHAKE_WAIT: std::time::Duration = std::time::Duration::from_millis(150);

/// Reads the connection's optional first line before the first snapshot is
/// pushed. Runs without the state lock so a silent client never stalls the
/// timeline.
fn read_handshake(stream: &UnixStream) -> Handshake {
    let _ = stream.set_read_timeout(Some(HANDSHAKE_WAIT));
    let mut line = String::new();
    let read = BufReader::new(stream.try_clone().expect("clone stream")).read_line(&mut line);
    let _ = stream.set_read_timeout(None);
    match read {
        Ok(0) => Handshake::Silent, // closed without a word: the os default
        Ok(_) => parse_handshake(&line),
        Err(_) => Handshake::Silent, // timed out — a silent M1-style client
    }
}

/// Parses one handshake line: {"schema":1,"chat":"c-9","scope":"app:zenity"}.
fn parse_handshake(line: &str) -> Handshake {
    let value: serde_json::Value = match serde_json::from_str(line.trim()) {
        Ok(value) => value,
        Err(_) => return Handshake::Garbled,
    };
    if value.get("schema").and_then(|v| v.as_i64()) != Some(1) {
        return Handshake::Garbled;
    }
    let scope_text = value.get("scope").and_then(|v| v.as_str()).unwrap_or("");
    let scope = match scope_text {
        "os" => Scope::Os,
        text if text.starts_with("app:") && text.len() > 4 => Scope::App(text[4..].to_string()),
        _ => return Handshake::Garbled,
    };
    let chat = value
        .get("chat")
        .and_then(|v| v.as_str())
        .map(|text| text.to_string());
    Handshake::Scoped { scope, chat }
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
                let (scope, chat) = match read_handshake(&stream) {
                    Handshake::Silent => (Scope::Os, None),
                    Handshake::Scoped { scope, chat } => (scope, chat),
                    Handshake::Garbled => {
                        eprintln!("twin-service: stream refused a garbled handshake");
                        continue;
                    }
                };
                let subscriber = Subscriber::new(scope.clone());
                let mut guard = state.lock().expect("twin state lock");
                let SharedState {
                    service,
                    connections,
                } = &mut *guard;
                let mut connection = Connection {
                    writer: stream,
                    subscriber,
                    scope,
                    chat,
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
        write_envelope(
            &mut connection.writer,
            &message,
            &connection.scope,
            connection.chat.as_deref(),
        )
    } else {
        Ok(())
    }
}

/// One NDJSON line: `{"schema":1,"kind":"snapshot"|"delta","scope":…,"chat":…,"rev":…,"twin":…}`.
fn write_envelope(
    writer: &mut UnixStream,
    message: &Message,
    scope: &Scope,
    chat: Option<&str>,
) -> std::io::Result<()> {
    let (kind, rev, twin) = match message {
        Message::Snapshot { rev, nodes, .. } => {
            ("snapshot", *rev, serialize_nodes_for_stream(nodes, scope))
        }
        Message::Delta { rev, changes, .. } => {
            ("delta", *rev, serialize_changes_for_stream(changes, scope))
        }
    };
    let scope_text = match scope {
        Scope::Os => "os".to_string(),
        Scope::App(id) => format!("app:{id}"),
    };
    let chat_text = match chat {
        Some(id) => json_string(id),
        None => "null".to_string(),
    };
    let line = format!(
        "{{\"schema\":1,\"kind\":\"{kind}\",\"scope\":\"{scope_text}\",\"chat\":{chat_text},\"rev\":{rev},\"twin\":{}}}\n",
        json_string(&twin)
    );
    writer.write_all(line.as_bytes())
}

struct SharedState {
    service: TwinService,
    connections: Vec<Connection>,
}

fn serialize_nodes_for_stream(nodes: &[crate::model::Node], scope: &Scope) -> String {
    serialize(&Message::Snapshot {
        rev: 0,
        scope: scope.clone(),
        focus: None,
        nodes: nodes.to_vec(),
    })
    .split_once('\n')
    .map(|(_, rest)| rest.to_string())
    .unwrap_or_default()
}

fn serialize_changes_for_stream(changes: &[crate::model::Change], scope: &Scope) -> String {
    serialize(&Message::Delta {
        base: 0,
        rev: 0,
        scope: scope.clone(),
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
        early
            .write_all(b"{\"schema\":1,\"scope\":\"os\"}\n")
            .unwrap();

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

        // The early connection saw the empty pre-batch state first — read
        // it BEFORE the batch is sent, so the timing is explicit.
        let (kind, twin) = read_envelope(&mut early);
        assert_eq!(kind, "snapshot", "a fresh connection gets a snapshot first");
        assert!(
            !twin.contains("Flights to Lisbon"),
            "before the batch the desktop is empty"
        );

        tx.send(sim::scenario().remove(0)).unwrap();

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

    #[test]
    fn a_scoped_handshake_limits_the_stream_to_that_app() {
        let dir = std::env::temp_dir().join(format!("twin-stream-test-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(format!("handshake{}.sock", std::process::id()));
        let (tx, rx) = mpsc::channel();

        std::thread::spawn({
            let path = path.clone();
            move || {
                let _ = serve_gated(&path, rx);
            }
        });
        for _ in 0..100 {
            if let Ok(s) = UnixStream::connect(&path) {
                drop(s);
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }

        // The full desktop: browser, terminal, settings.
        tx.send(sim::scenario().remove(0)).unwrap();
        std::thread::sleep(std::time::Duration::from_millis(300));

        // A connection that handshakes for one application's chat gets
        // ONLY that application's windows (the per-chat binding, §3's
        // "Chat ID, scope, Twin DSL text"), with the chat id and the
        // scope echoed on every envelope.
        let mut scoped = UnixStream::connect(&path).unwrap();
        scoped
            .write_all(b"{\"schema\":1,\"chat\":\"c-9\",\"scope\":\"app:terminal\"}\n")
            .unwrap();
        let mut line = String::new();
        let _ = scoped.set_read_timeout(Some(std::time::Duration::from_secs(5)));
        BufReader::new(scoped.try_clone().unwrap())
            .read_line(&mut line)
            .unwrap();
        let value: serde_json::Value = serde_json::from_str(&line).expect("valid envelope");
        assert_eq!(
            value["scope"], "app:terminal",
            "the envelope carries the subscribed scope"
        );
        assert_eq!(value["chat"], "c-9", "the envelope carries the chat id");
        let twin = value["twin"].as_str().unwrap_or_default();
        assert!(twin.contains("Terminal"), "the app's own window is there");
        assert!(
            !twin.contains("Flights to Lisbon"),
            "an application chat must never receive another application's contents"
        );
        assert!(!twin.contains("Settings"), "no other window leaks either");
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn a_garbled_handshake_is_refused_not_downgraded() {
        let dir = std::env::temp_dir().join(format!("twin-stream-test-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(format!("garble{}.sock", std::process::id()));
        let (_tx, rx) = mpsc::channel();
        std::thread::spawn({
            let path = path.clone();
            move || {
                let _ = serve_gated(&path, rx);
            }
        });
        for _ in 0..100 {
            if let Ok(s) = UnixStream::connect(&path) {
                drop(s);
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }

        // A garbled handshake must close the connection, never fall back
        // to the os scope — a misread scope could leak every app.
        let mut garbled = UnixStream::connect(&path).unwrap();
        garbled.write_all(b"hello there\n").unwrap();
        let _ = garbled.set_read_timeout(Some(std::time::Duration::from_secs(2)));
        let mut line = String::new();
        let read = BufReader::new(garbled.try_clone().unwrap())
            .read_line(&mut line)
            .unwrap_or(0);
        assert_eq!(read, 0, "a garbled handshake gets no stream at all");
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn an_app_chat_receives_only_its_apps_selection() {
        // "Point with words" (wi-desktop-11): the selection rides the twin
        // as the sel attribute, scoped per chat. The editor app's focused
        // window carries the selected paragraph; the browser app has its
        // own selection in its own window. An app-scoped subscription must
        // carry the editor's selection and never the browser's — the same
        // per-chat binding as the rest of the twin.
        let dir = std::env::temp_dir().join(format!("twin-stream-test-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(format!("selection{}.sock", std::process::id()));
        let (tx, rx) = mpsc::channel();
        std::thread::spawn({
            let path = path.clone();
            move || {
                let _ = serve_gated(&path, rx);
            }
        });
        for _ in 0..100 {
            if let Ok(s) = UnixStream::connect(&path) {
                drop(s);
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }

        let frame = |id: &str, title: &str, app: &str, stacking: usize, focused: bool| {
            crate::service::WindowFrame {
                id: id.into(),
                title: Some(title.into()),
                app: Some(app.into()),
                rect: Some((0, 0, 1400, 900)),
                stacking,
                focused,
                hidden: false,
                minimized: false,
                covered: false,
            }
        };
        let text = |id: &str, title: &str, sel: &str| crate::model::Node {
            role: crate::model::Role::Text,
            id: id.into(),
            title: Some(title.into()),
            attrs: vec![crate::model::Attr::Pair {
                key: "sel".into(),
                value: crate::model::AttrValue::Bare(sel.into()),
            }],
            children: vec![],
        };
        let batch = vec![
            crate::service::SourceEvent::Window(frame("w1", "Notes", "editor", 0, true)),
            crate::service::SourceEvent::AdapterContent {
                window: "w1".into(),
                nodes: vec![text("e1", "Dear sir, I am writing to inform you.", "0,9")],
            },
            crate::service::SourceEvent::Window(frame("w2", "Flights", "browser", 1, false)),
            crate::service::SourceEvent::AdapterContent {
                window: "w2".into(),
                nodes: vec![text("e9", "Depart 12 Mar selected in the browser", "7,13")],
            },
        ];
        tx.send(batch).unwrap();
        std::thread::sleep(std::time::Duration::from_millis(300));

        // The editor chat's scoped stream: its own selection, not the
        // browser's.
        let mut scoped = UnixStream::connect(&path).unwrap();
        scoped
            .write_all(b"{\"schema\":1,\"chat\":\"c-9\",\"scope\":\"app:editor\"}\n")
            .unwrap();
        let mut line = String::new();
        let _ = scoped.set_read_timeout(Some(std::time::Duration::from_secs(5)));
        BufReader::new(scoped.try_clone().unwrap())
            .read_line(&mut line)
            .unwrap();
        let value: serde_json::Value = serde_json::from_str(&line).expect("valid envelope");
        let twin = value["twin"].as_str().unwrap_or_default();
        assert!(
            twin.contains("sel=0,9"),
            "the editor chat must carry its own selection"
        );
        assert!(
            twin.contains("Dear sir"),
            "the selected text itself is there"
        );
        assert!(
            !twin.contains("Depart 12 Mar"),
            "an app chat must never receive another application's selection"
        );
        assert!(!twin.contains("sel=7,13"), "the browser's sel leaked");
        let _ = std::fs::remove_file(&path);
    }
}
