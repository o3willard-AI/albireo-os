//! The selection surfaced to an app chat (wi-desktop-11, "Point with
//! words"): the shell subscribes to the twin service's stream with the
//! chat's own scope — the twin service itself filters what the chat
//! receives — and tracks the selected element (the `sel` attribute) so
//! the chat frame can show the selected text snippet. The user's "make
//! this friendlier" is then unambiguously about that text.
//!
//! Structured text only: the selection arrives as the twin's `sel`
//! attribute over the §3 stream; there are no screenshots anywhere.

use std::io::{BufRead, BufReader};
use std::os::unix::net::UnixStream;
use std::path::PathBuf;
use std::sync::mpsc::{self, Receiver};
use std::thread;

/// What the tracker reports about the current selection.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Selection {
    /// The selected element's id — the `ui.*` action's target.
    pub element: String,
    /// The selection range (start, end) into the element's text.
    pub range: (usize, usize),
    /// The selected text itself.
    pub selected_text: String,
}

/// One app chat's scoped twin subscription.
pub struct SelectionTracker {
    selection: Receiver<Option<Selection>>,
}

impl SelectionTracker {
    /// Subscribe to the twin stream for one chat's scope. The handshake
    /// carries the chat and its scope so the twin service filters
    /// everything else out.
    pub fn subscribe(stream_path: PathBuf, chat: &str, scope: &str) -> SelectionTracker {
        let (tx, rx) = mpsc::channel();
        let chat = chat.to_string();
        let scope = scope.to_string();
        thread::spawn(move || {
            let mut connection = match connect(&stream_path, &chat, &scope) {
                Some(connection) => connection,
                None => return,
            };
            loop {
                let mut line = String::new();
                match connection.read_line(&mut line) {
                    Ok(0) | Err(_) => return, // the twin went away
                    Ok(_) => {}
                }
                if let Some(selection) = parse_selection(&line) {
                    if tx.send(Some(selection)).is_err() {
                        return;
                    }
                }
            }
        });
        SelectionTracker { selection: rx }
    }

    /// The newest selection seen on the scoped stream, if any.
    pub fn latest(&self) -> Option<Selection> {
        let mut newest: Option<Option<Selection>> = None;
        while let Ok(seen) = self.selection.try_recv() {
            newest = Some(seen);
        }
        newest.flatten()
    }
}

fn connect(path: &PathBuf, chat: &str, scope: &str) -> Option<BufReader<UnixStream>> {
    let mut stream = UnixStream::connect(path).ok()?;
    let handshake = format!(
        "{{\"schema\":1,\"chat\":{},\"scope\":{}}}\n",
        json_string(chat),
        json_string(scope)
    );
    use std::io::Write;
    stream.write_all(handshake.as_bytes()).ok()?;
    Some(BufReader::new(stream))
}

/// Finds the selected element in one envelope and extracts the selected
/// text: the element carrying `sel=start,end`, the range indexing its
/// title string.
pub fn parse_selection(envelope: &str) -> Option<Selection> {
    let mut twin = None;
    // One envelope line is JSON; the twin text lives under "twin".
    if let Some(start) = envelope.find("\"twin\":\"") {
        let rest = &envelope[start + "\"twin\":\"".len()..];
        if let Some(end) = rest.rfind("\"}") {
            twin = Some(unescape(&rest.as_bytes()[..end]));
        } else if let Some(end) = rest.find("\"\n") {
            twin = Some(unescape(&rest.as_bytes()[..end]));
        }
    }
    let twin = twin?;
    for line in twin.lines() {
        let trimmed = line.trim_start();
        // An element line: <role> <id> ["title"] [attrs…]; find sel=a,b.
        let mut fields = trimmed.splitn(3, ' ');
        let _role = fields.next()?;
        let id = fields.next()?.to_string();
        let rest = fields.next()?;
        let (title, attrs) = split_title(rest);
        for attr in attrs.split_whitespace() {
            if let Some(range) = attr.strip_prefix("sel=") {
                if let Some((start, end)) = parse_range(range) {
                    let bytes = title.as_bytes();
                    if end <= bytes.len() && start <= end {
                        let selected = String::from_utf8_lossy(&bytes[start..end]).into_owned();
                        return Some(Selection {
                            element: id,
                            range: (start, end),
                            selected_text: selected,
                        });
                    }
                }
            }
        }
    }
    None
}

/// Splits an element line's remainder into its title string and attrs.
fn split_title(rest: &str) -> (String, &str) {
    if let Some(stripped) = rest.strip_prefix('"') {
        // The title is a JSON string: find its unescaped close.
        let mut end = None;
        let bytes = stripped.as_bytes();
        let mut index = 0;
        while index < bytes.len() {
            if bytes[index] == b'\\' {
                index += 2;
                continue;
            }
            if bytes[index] == b'"' {
                end = Some(index);
                break;
            }
            index += 1;
        }
        if let Some(end) = end {
            let title = unescape(&bytes[..end]);
            let attrs = &stripped[end + 1..];
            (title, attrs)
        } else {
            (String::new(), rest)
        }
    } else {
        (String::new(), rest)
    }
}

fn parse_range(range: &str) -> Option<(usize, usize)> {
    let (start, end) = range.split_once(',')?;
    let start = start.parse().ok()?;
    let end = end.parse().ok()?;
    Some((start, end))
}

/// Unescapes a JSON string body (the twin text rides inside the envelope).
fn unescape(raw: &[u8]) -> String {
    let mut out = Vec::with_capacity(raw.len());
    let mut index = 0;
    while index < raw.len() {
        if raw[index] == b'\\' && index + 1 < raw.len() {
            match raw[index + 1] {
                b'n' => out.push(b'\n'),
                b't' => out.push(b'\t'),
                b'"' => out.push(b'"'),
                b'\\' => out.push(b'\\'),
                byte => {
                    out.push(b'\\');
                    out.push(byte);
                }
            }
            index += 2;
        } else {
            out.push(raw[index]);
            index += 1;
        }
    }
    String::from_utf8_lossy(&out).into_owned()
}

fn json_string(value: &str) -> String {
    let mut out = String::with_capacity(value.len() + 2);
    out.push('"');
    for character in value.chars() {
        match character {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            other => out.push(other),
        }
    }
    out.push('"');
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    const ENVELOPE: &str = "{\"schema\":1,\"kind\":\"snapshot\",\"scope\":\"app:editor\",\"chat\":\"c-9\",\"rev\":3,\"twin\":\"win w1 \\\"Notes\\\" app=editor rect=0,0,1400,900 focused\\n  text e1 \\\"Dear sir, I am writing to inform you.\\\" sel=0,9\\n\"}";

    fn two_element_envelope() -> String {
        "{\"schema\":1,\"kind\":\"snapshot\",\"scope\":\"app:editor\",\"rev\":2,\"twin\":\"win w1 \\\"Notes\\\" app=editor focused\\n  text e2 \\\"No selection here\\\"\\n  field e3 \\\"selected field value\\\" sel=0,8\\n\"}".to_string()
    }

    #[test]
    fn the_selected_element_is_parsed_with_its_text() {
        let envelope = ENVELOPE.to_string();
        let selection = parse_selection(&envelope).expect("a selection");
        assert_eq!(selection.element, "e1");
        assert_eq!(selection.range, (0, 9));
        assert_eq!(selection.selected_text, "Dear sir,");
    }

    #[test]
    fn no_selection_yields_none() {
        let plain = concat!(
            r#"{"schema":1,"kind":"snapshot","scope":"app:editor","rev":1,"twin":"#,
            r#""win w1 \"Notes\" app=editor\n  text e1 \"Nothing selected\"\n""#,
            "}"
        );
        assert!(parse_selection(plain).is_none());
    }

    #[test]
    fn a_second_element_selection_wins_over_none() {
        // The chat's selection is the focused window's; whichever element
        // carries sel is the one reported.
        let envelope = two_element_envelope();
        let selection = parse_selection(&envelope).expect("a selection");
        assert_eq!(selection.element, "e3");
        assert_eq!(selection.selected_text, "selected");
    }
}
