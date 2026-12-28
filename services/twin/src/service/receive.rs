//! The adapter→twin receiver (behind the `socket` feature): the merge
//! slot app adapters feed, per the technical specification §3 service
//! contract — JSON messages over a local Unix socket, each carrying a
//! `schema` version. Unknown fields are **rejected** (AGENTS.md), and
//! the DSL fragment in `twin` is validated by the twin crate's own
//! parser before it is allowed into the live tree.

use std::io::{BufRead, BufReader};
use std::os::unix::net::{UnixListener, UnixStream};

use serde::Deserialize;

use crate::model::{is_valid_id, Node};
use crate::service::{SourceEvent, TwinService, WindowFrame};
use crate::Message;

/// The contract's schema version.
pub const SCHEMA: u32 = 1;

/// Why a message was refused.
#[derive(Debug, Clone, PartialEq)]
pub struct ReceiveError(pub String);

impl std::fmt::Display for ReceiveError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "refused: {}", self.0)
    }
}

fn refused(why: &str) -> ReceiveError {
    ReceiveError(why.to_string())
}

/// One JSON line from an adapter. `deny_unknown_fields` implements the
/// AGENTS.md rule: reject unknown fields in requests.
#[derive(Deserialize, Debug)]
#[serde(deny_unknown_fields)]
struct ScreenChange {
    schema: u32,
    #[serde(rename = "type")]
    kind: Kind,
    window: String,
    source: String,
    trust: String,
    twin: String,
}

#[derive(Deserialize, Debug, PartialEq)]
#[serde(rename_all = "snake_case")]
enum Kind {
    AdapterContent,
}

/// Handles one NDJSON line: validates, parses the DSL fragment, merges
/// it into the live tree. Returns the events applied (for tests and the
/// caller's logging).
pub fn handle_line(
    service: &mut TwinService,
    line: &str,
) -> Result<Vec<SourceEvent>, ReceiveError> {
    let change: ScreenChange =
        serde_json::from_str(line).map_err(|e| refused(&format!("invalid message: {e}")))?;
    if change.schema != SCHEMA {
        return Err(refused("unknown schema version"));
    }
    if change.kind != Kind::AdapterContent {
        return Err(refused("unsupported message type"));
    }
    if !is_valid_id(&change.window) {
        return Err(refused("window is not a valid ID"));
    }
    if change.source != "adapter" {
        return Err(refused("source must be adapter for this message type"));
    }
    if change.trust != "untrusted" && change.trust != "trusted" {
        return Err(refused("trust must be untrusted or trusted"));
    }
    let nodes: Vec<Node> = crate::parse_nodes(&change.twin)
        .map_err(|e| refused(&format!("invalid twin fragment: {e}")))?;
    if nodes.is_empty() {
        return Err(refused("empty twin fragment"));
    }
    let event = SourceEvent::AdapterContent {
        window: change.window,
        nodes,
    };
    let events = vec![event];
    service.apply_events(&events);
    Ok(events)
}

/// Serves adapters on `path`: one NDJSON `ScreenChange` per line, each
/// merged and immediately pushed to the subscriber (the messages are
/// returned to the caller for delivery — the bin prints them). Errors
/// are printed to stderr and the connection continues — a bad adapter
/// never kills the twin.
pub fn serve(
    service: &mut TwinService,
    subscriber: &mut crate::service::Subscriber,
    path: &std::path::Path,
) -> std::io::Result<()> {
    let _ = std::fs::remove_file(path);
    let listener = UnixListener::bind(path)?;
    eprintln!("twin-service: receiving on {}", path.display());
    for stream in listener.incoming() {
        let stream: UnixStream = match stream {
            Ok(s) => s,
            Err(e) => {
                eprintln!("twin-service: accept failed: {e}");
                continue;
            }
        };
        let reader = BufReader::new(stream);
        for line in reader.lines() {
            let line = match line {
                Ok(l) => l,
                Err(e) => {
                    eprintln!("twin-service: read failed: {e}");
                    break;
                }
            };
            if line.trim().is_empty() {
                continue;
            }
            match handle_line(service, &line) {
                Ok(_) => {
                    if let Some(m) = service.emit(subscriber) {
                        println!("{}", crate::serialize(&m));
                    }
                }
                Err(e) => eprintln!("twin-service: {e}"),
            }
        }
    }
    Ok(())
}

/// A window registration from the desktop side (also §3 "screen
/// change"): the compositor layer introducing a window the adapters
/// will attach to.
pub fn register_window(service: &mut TwinService, frame: WindowFrame) -> Vec<SourceEvent> {
    let events = vec![SourceEvent::Window(frame)];
    service.apply_events(&events);
    events
}

// `Message` is used by the bin's emit loop after each applied line.
#[allow(dead_code)]
fn _message_type_witness(_: &Message) {}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::service::TwinService;
    use crate::Scope::Os;

    const GOOD: &str = r#"{"schema":1,"type":"adapter_content","window":"w2","source":"adapter","trust":"untrusted","twin":"page q1 src=adapter\n  term r1 \"hello\"\n"}"#;

    #[test]
    fn valid_message_merges_into_the_tree() {
        let mut svc = TwinService::new();
        register_window(
            &mut svc,
            WindowFrame {
                id: "w2".into(),
                title: Some("Terminal".into()),
                app: Some("terminal".into()),
                rect: None,
                stacking: 0,
                focused: false,
                hidden: false,
                minimized: false,
                covered: false,
            },
        );
        handle_line(&mut svc, GOOD).expect("valid message accepted");
        let tree = svc.render(&Os);
        assert_eq!(tree.len(), 1);
        assert!(tree[0].children[0].id == "q1");
    }

    #[test]
    fn unknown_fields_are_rejected() {
        let mut svc = TwinService::new();
        let bad = r#"{"schema":1,"type":"adapter_content","window":"w2","source":"adapter","trust":"untrusted","twin":"page q1\n","extra":"nope"}"#;
        assert!(
            handle_line(&mut svc, bad).is_err(),
            "unknown fields must be refused"
        );
    }

    #[test]
    fn wrong_schema_and_bad_fragment_are_rejected() {
        let mut svc = TwinService::new();
        let old_schema = r#"{"schema":99,"type":"adapter_content","window":"w2","source":"adapter","trust":"untrusted","twin":"page q1\n"}"#;
        assert!(handle_line(&mut svc, old_schema).is_err());
        let bad_fragment = r#"{"schema":1,"type":"adapter_content","window":"w2","source":"adapter","trust":"untrusted","twin":"notarole q1\n"}"#;
        assert!(
            handle_line(&mut svc, bad_fragment).is_err(),
            "invalid DSL must be refused"
        );
        let masked = r#"{"schema":1,"type":"adapter_content","window":"w2","source":"adapter","trust":"untrusted","twin":"field e1 masked value=x\n"}"#;
        assert!(
            handle_line(&mut svc, masked).is_err(),
            "rule 7 enforced at the contract edge"
        );
    }

    #[test]
    fn fragment_round_trips_through_the_parser() {
        let fragment = "page p1 src=adapter trust=untrusted\n  heading h1 \"Hi\"\n    link k1 \"Go\" selected\n";
        let nodes = crate::parse_nodes(fragment).unwrap();
        assert_eq!(crate::serialize_nodes(&nodes), fragment);
    }
}
