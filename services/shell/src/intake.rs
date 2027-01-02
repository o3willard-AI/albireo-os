//! The window-action intake (wi-desktop-10) — how an approved action
//! reaches the compositor.
//!
//! The action service decides, the desktop carries the decision, and the
//! compositor performs. This module is the last hop: a Unix socket
//! (newline-delimited JSON, one request per line, one answer per line)
//! whose requests are handed to the event loop, where they are applied
//! against the live windows.
//!
//! Request line:
//!
//! ```json
//! {"action": "window.start-setup", "args": {"setup": "lisbon-trip"}}
//! {"action": "window.move", "args": {"window": "w2", "x": "700", "y": "48"},
//!  "decision": "allowed", "unsaved_work": "none"}
//! ```
//!
//! `decision` is `"allowed"`, `{"needs_approval": "why"}` or
//! `{"refused": "why"}`, and `unsaved_work` is `"unknown"`, `"none"` or
//! `{"some": "what"}`. **A request with no decision is refused**: the
//! shell acts only on an action the action service allowed, so a caller
//! that forgets the field gets a refusal, not a window that moved.
//!
//! Answer line: the outcome, as `{"action", "performed", "reason",
//! "ops", "failures"}` — or `{"ok": false, "error": "..."}` when the
//! line could not be read at all.

use std::{
    io::{BufRead, BufReader, Write},
    os::unix::net::{UnixListener, UnixStream},
    path::{Path, PathBuf},
    sync::mpsc::Sender as ReplySender,
    thread,
    time::Duration,
};

use smithay::reexports::calloop::channel::{channel, Channel, Sender as ChannelSender};

use crate::window_actions::{self, Decision, Outcome, ParseError, Request, UnsavedWork};

/// Where the shell listens. The desktop is told by the same variable.
pub const SOCKET_ENV: &str = "ALBIREO_WINDOW_SOCK";
pub const DEFAULT_SOCKET: &str = "/tmp/albireo-window.sock";

/// How long a connection waits for the compositor's answer. The shell
/// always answers; a timeout means the compositor itself stopped, and
/// the caller must not treat silence as success.
const REPLY_TIMEOUT: Duration = Duration::from_secs(10);

/// One request on its way to the event loop, with the channel its
/// answer travels back on.
pub struct Incoming {
    pub request: Request,
    /// The channel the compositor's answer travels back on.
    pub reply: ReplySender<Outcome>,
}

/// The running intake: the shell hangs `channel` on its event loop and
/// keeps `sender` alive for as long as it wants to accept requests.
pub struct Intake {
    pub channel: Channel<Incoming>,
    /// The bound socket's path. The bin itself never re-reads it (the
    /// channel is the live surface); the record is kept for operators and
    /// asserted by the tests.
    #[allow(dead_code)]
    pub socket: PathBuf,
}

impl Intake {
    /// Binds the socket and starts accepting. A stale socket file (a
    /// previous shell that died) is removed first; anything else is an
    /// error, because binding over a live socket would be a lie.
    pub fn start(path: &Path) -> Result<Intake, String> {
        if path.exists() {
            // Probe it: a live listener refuses the connection and we
            // must not steal its socket.
            match UnixStream::connect(path) {
                Ok(_) => {
                    return Err(format!(
                        "{} already has a listener: another shell is taking window actions",
                        path.display()
                    ))
                }
                Err(_) => {
                    std::fs::remove_file(path)
                        .map_err(|err| format!("{}: {err}", path.display()))?;
                }
            }
        }
        let listener = UnixListener::bind(path)
            .map_err(|err| format!("cannot listen on {}: {err}", path.display()))?;

        let (sender, channel) = channel::<Incoming>();

        thread::Builder::new()
            .name("albireo-window-intake".into())
            .spawn(move || {
                for stream in listener.incoming() {
                    match stream {
                        Ok(stream) => {
                            let sender = sender.clone();
                            thread::spawn(move || serve(stream, sender));
                        }
                        Err(err) => eprintln!("window intake: {err}"),
                    }
                }
            })
            .map_err(|err| format!("cannot start the intake thread: {err}"))?;

        Ok(Intake {
            channel,
            socket: path.to_path_buf(),
        })
    }
}

/// Reads one connection's lines and answers each of them.
fn serve(stream: UnixStream, sender: ChannelSender<Incoming>) {
    let mut writer = match stream.try_clone() {
        Ok(clone) => clone,
        Err(err) => {
            eprintln!("window intake: {err}");
            return;
        }
    };
    let reader = BufReader::new(stream);
    for line in reader.lines() {
        let line = match line {
            Ok(line) => line,
            Err(err) => {
                eprintln!("window intake: {err}");
                return;
            }
        };
        if line.trim().is_empty() {
            continue;
        }
        let answer = match read_request(&line) {
            Ok(request) => {
                let (reply_tx, reply_rx) = std::sync::mpsc::channel::<Outcome>();
                if sender
                    .send(Incoming {
                        request: request.clone(),
                        reply: reply_tx,
                    })
                    .is_err()
                {
                    error_json("the compositor is not taking window actions")
                } else {
                    match reply_rx.recv_timeout(REPLY_TIMEOUT) {
                        Ok(outcome) => outcome_json(&outcome),
                        Err(_) => error_json("the compositor did not answer"),
                    }
                }
            }
            Err(err) => error_json(&err),
        };
        if writeln!(writer, "{answer}").is_err() || writer.flush().is_err() {
            return;
        }
    }
}

/// Reads a request line. Anything unreadable — or a request that
/// carries no decision — is an error, and nothing is performed.
pub fn read_request(line: &str) -> Result<Request, String> {
    let value: serde_json::Value =
        serde_json::from_str(line).map_err(|err| format!("not JSON: {err}"))?;
    let object = value
        .as_object()
        .ok_or_else(|| "a window action is a JSON object".to_string())?;

    let name = object
        .get("action")
        .and_then(|v| v.as_str())
        .ok_or_else(|| "a window action needs an \"action\" name".to_string())?;

    let mut args = std::collections::BTreeMap::new();
    if let Some(given) = object.get("args") {
        let map = given
            .as_object()
            .ok_or_else(|| "\"args\" is a map of strings".to_string())?;
        for (key, value) in map {
            let text = match value {
                serde_json::Value::String(text) => text.clone(),
                // A model may send a number where the catalog says
                // string; reading it as its decimal form loses nothing.
                serde_json::Value::Number(number) => number.to_string(),
                serde_json::Value::Bool(flag) => flag.to_string(),
                other => return Err(format!("arg {key} is not a value: {other}")),
            };
            args.insert(key.clone(), text);
        }
    }

    let action = window_actions::parse(name, &args).map_err(|err: ParseError| err.to_string())?;
    let decision = match object.get("decision") {
        None => Decision::Refused(
            "the request carried no decision, and the shell only acts on an action the action \
             service allowed"
                .into(),
        ),
        Some(serde_json::Value::String(word)) if word == "allowed" => Decision::Allowed,
        Some(serde_json::Value::String(word)) => {
            Decision::Refused(format!("unknown decision {word:?}"))
        }
        Some(serde_json::Value::Object(map)) => {
            if let Some(why) = map.get("needs_approval").and_then(|v| v.as_str()) {
                Decision::NeedsApproval(why.into())
            } else if let Some(why) = map.get("refused").and_then(|v| v.as_str()) {
                Decision::Refused(why.into())
            } else {
                Decision::Refused("the decision is neither an approval nor a refusal".into())
            }
        }
        Some(other) => Decision::Refused(format!("unknown decision {other}")),
    };

    let unsaved_work = match object.get("unsaved_work") {
        None => UnsavedWork::Unknown,
        Some(serde_json::Value::String(word)) if word == "unknown" => UnsavedWork::Unknown,
        Some(serde_json::Value::String(word)) if word == "none" => UnsavedWork::None,
        Some(serde_json::Value::Object(map)) => match map.get("some").and_then(|v| v.as_str()) {
            Some(what) => UnsavedWork::Some(what.into()),
            None => UnsavedWork::Unknown,
        },
        Some(_) => UnsavedWork::Unknown,
    };

    Ok(Request {
        action,
        decision,
        unsaved_work,
    })
}

fn outcome_json(outcome: &Outcome) -> String {
    serde_json::json!({
        "action": outcome.action,
        "performed": outcome.performed,
        "reason": outcome.reason,
        "ops": outcome.ops,
        "failures": outcome.failures,
    })
    .to_string()
}

fn error_json(error: &str) -> String {
    serde_json::json!({"ok": false, "error": error}).to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::setups::Rect;
    use crate::window_actions::WindowAction;

    #[test]
    fn a_request_line_reads_into_the_services_own_shape() {
        let request = read_request(
            r#"{"action": "window.start-setup", "args": {"setup": "lisbon-trip"}, "decision": "allowed"}"#,
        )
        .unwrap();
        assert_eq!(
            request.action,
            WindowAction::StartSetup {
                name: "lisbon-trip".into()
            }
        );
        assert_eq!(request.decision, Decision::Allowed);
        assert_eq!(
            request.unsaved_work,
            UnsavedWork::Unknown,
            "no signal is the default"
        );

        let request = read_request(
            r#"{"action": "window.open", "args": {"app": "os.albireo.notes", "x": 700, "y": "48", "w": 320, "h": 480},
                "decision": {"needs_approval": "the user is being asked"}, "unsaved_work": {"some": "an unsaved note"}}"#,
        )
        .unwrap();
        assert_eq!(
            request.action,
            WindowAction::Open {
                app_id: "os.albireo.notes".into(),
                placement: Some(Rect::new(700, 48, 320, 480)),
                focus: false
            },
            "a number where the catalog says string loses nothing"
        );
        assert_eq!(
            request.decision,
            Decision::NeedsApproval("the user is being asked".into())
        );
        assert_eq!(
            request.unsaved_work,
            UnsavedWork::Some("an unsaved note".into())
        );
    }

    #[test]
    fn a_request_with_no_decision_is_refused_not_performed() {
        // Fail closed on the wire, like everywhere else: the missing
        // field is a refusal, not an approval.
        let request = read_request(
            r#"{"action": "window.move", "args": {"window": "w1", "x": "0", "y": "0"}}"#,
        )
        .unwrap();
        assert!(matches!(request.decision, Decision::Refused(_)));
        assert!(matches!(
            request.decision,
            Decision::Refused(ref why) if why.contains("carried no decision")
        ));

        let request = read_request(
            r#"{"action": "window.close", "args": {"window": "w1"}, "decision": "sure"}"#,
        )
        .unwrap();
        assert!(matches!(request.decision, Decision::Refused(_)));
    }

    #[test]
    fn an_unreadable_line_performs_nothing() {
        assert!(read_request("{oops").is_err());
        assert!(read_request("[1,2,3]").is_err());
        assert!(read_request(r#"{"args": {}}"#).is_err(), "no action name");
        assert!(read_request(r#"{"action": "twin.read", "args": {}}"#).is_err());
        assert!(read_request(
            r#"{"action": "window.move", "args": {"window": "w1", "x": "soon", "y": "0"}}"#
        )
        .is_err());
        assert!(read_request(r#"{"action": "window.move", "args": []}"#).is_err());
    }

    #[test]
    fn the_intake_answers_a_real_socket_connection() {
        // A fake shell on the other side of the channel: this is the
        // wire contract, exercised over a real Unix socket.
        let path = std::env::temp_dir().join(format!("alb10-intake-{}.sock", std::process::id()));
        let _ = std::fs::remove_file(&path);

        let intake = Intake::start(&path).unwrap();
        assert_eq!(intake.socket, path);

        // The connection runs on its own thread, so the requests are
        // read here while it waits for the answer.
        let client = thread::spawn({
            let path = path.clone();
            move || {
                let mut stream = UnixStream::connect(&path).unwrap();
                stream
                    .write_all(b"{\"action\": \"window.focus\", \"args\": {\"window\": \"w2\"}, \"decision\": \"allowed\"}\n")
                    .unwrap();
                stream.flush().unwrap();
                let mut reader = BufReader::new(stream);
                let mut line = String::new();
                reader.read_line(&mut line).unwrap();
                line
            }
        });

        // The shell side: take the request off the channel and answer it.
        let mut incoming = None;
        for _ in 0..200 {
            if let Ok(request) = intake.channel.try_recv() {
                incoming = Some(request);
                break;
            }
            thread::sleep(Duration::from_millis(10));
        }
        let incoming = incoming.expect("the intake handed the request to the shell");
        assert_eq!(
            incoming.request.action,
            WindowAction::Focus {
                window_id: "w2".into()
            }
        );
        assert_eq!(incoming.request.decision, Decision::Allowed);
        incoming
            .reply
            .send(Outcome::done(
                "window.focus",
                "done",
                vec!["focus w2".into()],
                Vec::new(),
            ))
            .unwrap();

        let answer: serde_json::Value =
            serde_json::from_str(client.join().unwrap().trim()).unwrap();
        assert_eq!(answer["action"], "window.focus");
        assert_eq!(answer["performed"], true);
        assert_eq!(answer["ops"][0], "focus w2");
        assert_eq!(answer["failures"].as_array().unwrap().len(), 0);

        // A line that cannot be read is answered with an error, and the
        // shell is never asked to perform anything.
        let mut stream = UnixStream::connect(&path).unwrap();
        stream
            .write_all(b"{\"action\": \"window.dance\"}\n")
            .unwrap();
        stream.flush().unwrap();
        let mut reader = BufReader::new(stream);
        let mut line = String::new();
        reader.read_line(&mut line).unwrap();
        let answer: serde_json::Value = serde_json::from_str(line.trim()).unwrap();
        assert_eq!(answer["ok"], false);
        assert!(answer["error"]
            .as_str()
            .unwrap()
            .contains("not a window action"));

        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn a_second_shell_is_refused_the_socket() {
        let path = std::env::temp_dir().join(format!("alb10-live-{}.sock", std::process::id()));
        let _ = std::fs::remove_file(&path);

        let first = Intake::start(&path).expect("the first shell takes the socket");
        let err = match Intake::start(&path) {
            Ok(_) => panic!("a second shell must not take the same socket"),
            Err(err) => err,
        };
        assert!(err.contains("already has a listener"), "{err}");

        // A stale socket file, on the other hand, is replaced: a shell
        // that died must not keep the desktop from talking to this one.
        drop(first);
        let _ = std::fs::remove_file(&path);
        std::fs::write(&path, b"").unwrap();
        assert!(Intake::start(&path).is_ok());

        let _ = std::fs::remove_file(&path);
    }
}
