//! Parser: Twin DSL text → [`Message`].
//!
//! Strict where the spec demands (unknown roles, malformed IDs, broken
//! indentation, non-JSON strings, `masked` fields carrying a value) and
//! tolerant where rule 10 demands (unknown attributes and unknown bare
//! flags are kept and ignored semantically). Blank lines between lines
//! are tolerated; every other line belongs to the message.

use crate::error::TwinError;
use crate::jsonstr;
use crate::model::{
    is_flag_shaped, is_valid_bare, is_valid_id, Attr, AttrValue, Change, Message, Node, Role, Scope,
};

/// Parses one complete message (snapshot or delta).
///
/// One call parses exactly one message; trailing content after the
/// message is an error.
pub fn parse(text: &str) -> Result<Message, TwinError> {
    let mut lines = LineFeeder::new(text);
    let header = lines.next_nonblank().ok_or(TwinError::MissingHeader)?;
    let message = if header.text.starts_with("@twin ") {
        parse_snapshot(header, &mut lines)?
    } else if header.text.starts_with("@delta ") {
        parse_delta(header, &mut lines)?
    } else {
        return Err(TwinError::MissingHeader);
    };
    if let Some(extra) = lines.next_nonblank() {
        return Err(TwinError::UnexpectedLine { line: extra.no });
    }
    Ok(message)
}

/// Parses a DSL **fragment**: node lines only, no header — the form an
/// app adapter emits for one window's content (`page …`, `term …`, …).
/// The same strictness applies: valid roles, valid IDs, JSON strings,
/// two-space indents that never skip a level.
pub fn parse_nodes(text: &str) -> Result<Vec<Node>, TwinError> {
    let mut lines = LineFeeder::new(text);
    let mut roots = Vec::new();
    let mut stack: Vec<Node> = Vec::new();
    let mut last_level: Option<usize> = None;
    while let Some(line) = lines.next_raw() {
        let level = indent_level(&line).ok_or(TwinError::BadIndent { line: line.no })?;
        check_level(level, last_level, line.no)?;
        let node = parse_node(&line, level)?;
        last_level = Some(level);
        push_node(node, level, &mut stack, &mut roots);
    }
    close_all(&mut stack, &mut roots);
    Ok(roots)
}

// ── line feeder ───────────────────────────────────────────────────────

/// A line with its 1-based number (for error messages).
struct Line<'a> {
    no: usize,
    text: &'a str,
}

struct LineFeeder<'a> {
    lines: std::str::Lines<'a>,
    pending: Option<Line<'a>>,
    no: usize,
}

impl<'a> LineFeeder<'a> {
    fn new(text: &'a str) -> Self {
        LineFeeder {
            lines: text.lines(),
            pending: None,
            no: 0,
        }
    }

    /// Next line, skipping fully-blank lines (`""` only).
    fn next_raw(&mut self) -> Option<Line<'a>> {
        if let Some(line) = self.pending.take() {
            return Some(line);
        }
        for text in self.lines.by_ref() {
            self.no += 1;
            if !text.is_empty() {
                return Some(Line { no: self.no, text });
            }
        }
        None
    }

    /// Next line, skipping blank and whitespace-only lines.
    fn next_nonblank(&mut self) -> Option<Line<'a>> {
        if let Some(line) = self.pending.take() {
            return Some(line);
        }
        for text in self.lines.by_ref() {
            self.no += 1;
            if !text.trim().is_empty() {
                return Some(Line { no: self.no, text });
            }
        }
        None
    }

    fn put_back(&mut self, line: Line<'a>) {
        self.pending = Some(line);
    }
}

// ── tree building ────────────────────────────────────────────────────

/// Stack of open nodes. Seeing a node at `level` closes everything
/// deeper than `level`, attaches the closed subtrees to their parents
/// (or to the roots), and opens the new node.
fn push_node(node: Node, level: usize, stack: &mut Vec<Node>, roots: &mut Vec<Node>) {
    close_to(level, stack, roots);
    stack.push(node);
}

fn close_to(level: usize, stack: &mut Vec<Node>, roots: &mut Vec<Node>) {
    while stack.len() > level {
        let finished = stack.pop().expect("guarded by stack.len() > level");
        match stack.last_mut() {
            None => roots.push(finished),
            Some(parent) => parent.children.push(finished),
        }
    }
}

fn close_all(stack: &mut Vec<Node>, roots: &mut Vec<Node>) {
    close_to(0, stack, roots);
}

/// Two spaces per level, never skipping a level.
fn indent_level(line: &Line) -> Option<usize> {
    let spaces = line.text.len() - line.text.trim_start_matches(' ').len();
    if !spaces.is_multiple_of(2) {
        return None;
    }
    Some(spaces / 2)
}

fn check_level(level: usize, last: Option<usize>, line: usize) -> Result<(), TwinError> {
    match last {
        None if level != 0 => Err(TwinError::BadIndent { line }),
        Some(prev) if level > prev + 1 => Err(TwinError::BadIndent { line }),
        _ => Ok(()),
    }
}

// ── snapshot ─────────────────────────────────────────────────────────

fn parse_snapshot<'a>(header: Line<'a>, lines: &mut LineFeeder<'a>) -> Result<Message, TwinError> {
    let mut cur = HeaderCursor::new(header.text, "@twin 1 rev=", header.no)?;
    let rev = cur.int(header.no)?;
    cur.literal(" scope=", header.no)?;
    let scope = cur.scope(header.no)?;
    let focus = cur.focus_opt(header.no)?;
    cur.end(header.no)?;

    let mut roots = Vec::new();
    let mut stack: Vec<Node> = Vec::new();
    let mut last_level: Option<usize> = None;
    while let Some(line) = lines.next_raw() {
        let level = indent_level(&line).ok_or(TwinError::BadIndent { line: line.no })?;
        check_level(level, last_level, line.no)?;
        let node = parse_node(&line, level)?;
        last_level = Some(level);
        push_node(node, level, &mut stack, &mut roots);
    }
    close_all(&mut stack, &mut roots);
    Ok(Message::Snapshot {
        rev,
        scope,
        focus,
        nodes: roots,
    })
}

// ── delta ────────────────────────────────────────────────────────────

fn parse_delta<'a>(header: Line<'a>, lines: &mut LineFeeder<'a>) -> Result<Message, TwinError> {
    let mut cur = HeaderCursor::new(header.text, "@delta 1 base=", header.no)?;
    let base = cur.int(header.no)?;
    cur.literal(" rev=", header.no)?;
    let rev = cur.int(header.no)?;
    cur.literal(" scope=", header.no)?;
    let scope = cur.scope(header.no)?;
    let focus = cur.focus_opt(header.no)?;
    cur.end(header.no)?;

    let mut changes = Vec::new();
    while let Some(line) = lines.next_raw() {
        changes.push(parse_change(&line, lines)?);
    }
    Ok(Message::Delta {
        base,
        rev,
        scope,
        focus,
        changes,
    })
}

fn parse_change<'a>(line: &Line<'a>, lines: &mut LineFeeder<'a>) -> Result<Change, TwinError> {
    if let Some(rest) = line.text.strip_prefix("~ ") {
        let mut c = LineCursor::new(rest, line.no);
        let id = c.id()?;
        let attrs = c.attrs_after_space()?;
        c.end()?;
        if attrs.is_empty() {
            return Err(TwinError::BadChange {
                line: line.no,
                why: "update has no attributes",
            });
        }
        return Ok(Change::Update { id, attrs });
    }
    if let Some(rest) = line.text.strip_prefix("- ") {
        let mut c = LineCursor::new(rest, line.no);
        let id = c.id()?;
        c.end()?;
        return Ok(Change::Remove { id });
    }
    if let Some(rest) = line.text.strip_prefix("+ parent=") {
        let mut c = LineCursor::new(rest, line.no);
        let parent = c.id()?;
        if !c.take_literal(" index=") {
            return Err(TwinError::BadChange {
                line: line.no,
                why: "expected index=",
            });
        }
        let index = c.int(line.no)?;
        c.end()?;

        // The added subtree follows as node lines, indented under the `+`
        // line (the spec's own sample indents them). The first node line
        // fixes the subtree's base level; deeper lines nest, shallower
        // lines or any change line (`~ `, `- `, `+ `) end the add.
        let mut roots = Vec::new();
        let mut stack: Vec<Node> = Vec::new();
        let mut base: Option<usize> = None;
        let mut last_level: Option<usize> = None;
        while let Some(next) = lines.next_raw() {
            if is_change_line(next.text) {
                lines.put_back(next);
                break;
            }
            let level = indent_level(&next).ok_or(TwinError::BadIndent { line: next.no })?;
            let base = *base.get_or_insert(level);
            if level < base {
                lines.put_back(next);
                break;
            }
            let rel = level - base;
            check_level(rel, last_level, next.no)?;
            let node = parse_node(&next, level)?;
            last_level = Some(rel);
            push_node(node, rel, &mut stack, &mut roots);
        }
        close_all(&mut stack, &mut roots);
        if roots.is_empty() {
            return Err(TwinError::BadChange {
                line: line.no,
                why: "add has no nodes",
            });
        }
        return Ok(Change::Add {
            parent,
            index,
            nodes: roots,
        });
    }
    Err(TwinError::BadChange {
        line: line.no,
        why: "changes start with ~, - or +",
    })
}

fn is_change_line(text: &str) -> bool {
    text.starts_with("~ ")
        || text.starts_with("- ")
        || text.starts_with("+ ")
        || text.starts_with("@twin ")
        || text.starts_with("@delta ")
}

// ── node lines ───────────────────────────────────────────────────────

fn parse_node(line: &Line, level: usize) -> Result<Node, TwinError> {
    let rest = &line.text[level * 2..];
    let mut c = LineCursor::new(rest, line.no);

    let role_word = c.word().ok_or(TwinError::UnknownRole {
        line: line.no,
        role: String::new(),
    })?;
    let role = Role::from_name(&role_word).ok_or(TwinError::UnknownRole {
        line: line.no,
        role: role_word,
    })?;
    c.space()?;

    let id = c.id()?;
    let mut title = None;
    let mut attrs = Vec::new();
    if c.space_if_present() {
        if c.peek_is(b'"') {
            title = Some(c.json_string()?);
            while c.space_if_present() {
                attrs.push(c.attr()?);
            }
        } else {
            attrs.push(c.attr()?);
            while c.space_if_present() {
                attrs.push(c.attr()?);
            }
        }
    }
    c.end()?;

    let node = Node {
        role,
        id,
        title,
        attrs,
        children: Vec::new(),
    };
    // Rule 7: password fields are masked and never carry a value.
    if node.role == Role::Field && node.has_flag("masked") && node.attr("value").is_some() {
        return Err(TwinError::MaskedWithValue {
            line: line.no,
            id: node.id.clone(),
        });
    }
    Ok(node)
}

// ── header cursor ────────────────────────────────────────────────────

struct HeaderCursor<'a> {
    text: &'a str,
    pos: usize,
}

impl<'a> HeaderCursor<'a> {
    fn new(text: &'a str, prefix: &str, line: usize) -> Result<Self, TwinError> {
        if !text.starts_with(prefix) {
            return Err(TwinError::BadHeader(format!(
                "line {line}: expected header to start with {prefix:?}"
            )));
        }
        Ok(HeaderCursor {
            text,
            pos: prefix.len(),
        })
    }

    fn literal(&mut self, lit: &str, line: usize) -> Result<(), TwinError> {
        if self.text[self.pos..].starts_with(lit) {
            self.pos += lit.len();
            Ok(())
        } else {
            Err(TwinError::BadHeader(format!(
                "line {line}: expected {lit:?} in header"
            )))
        }
    }

    fn int(&mut self, line: usize) -> Result<u64, TwinError> {
        let bytes = self.text.as_bytes();
        let start = self.pos;
        while self.pos < bytes.len() && bytes[self.pos].is_ascii_digit() {
            self.pos += 1;
        }
        let digits = &self.text[start..self.pos];
        if digits.is_empty() || (digits.starts_with('0') && digits.len() > 1) {
            return Err(TwinError::BadInt {
                line,
                text: digits.to_owned(),
            });
        }
        digits.parse().map_err(|_| TwinError::BadInt {
            line,
            text: digits.to_owned(),
        })
    }

    fn scope(&mut self, line: usize) -> Result<Scope, TwinError> {
        if self.text[self.pos..].starts_with("os") {
            self.pos += 2;
            return Ok(Scope::Os);
        }
        if let Some(id) = self.text[self.pos..].strip_prefix("app:") {
            // The ID runs to the end of the header or to " focus=".
            let id = id.split(' ').next().unwrap_or("");
            if !is_valid_id(id) {
                return Err(TwinError::BadId {
                    line,
                    id: id.to_owned(),
                });
            }
            self.pos += "app:".len() + id.len();
            return Ok(Scope::App(id.to_owned()));
        }
        Err(TwinError::BadHeader(format!(
            "line {line}: expected scope=os or scope=app:<id>"
        )))
    }

    fn focus_opt(&mut self, line: usize) -> Result<Option<String>, TwinError> {
        if self.pos == self.text.len() {
            return Ok(None);
        }
        self.literal(" focus=", line)?;
        let id = &self.text[self.pos..];
        if !is_valid_id(id) {
            return Err(TwinError::BadId {
                line,
                id: id.to_owned(),
            });
        }
        self.pos = self.text.len();
        Ok(Some(id.to_owned()))
    }

    fn end(&mut self, line: usize) -> Result<(), TwinError> {
        if self.pos == self.text.len() {
            Ok(())
        } else {
            Err(TwinError::BadHeader(format!(
                "line {line}: unexpected {:?} after header",
                &self.text[self.pos..]
            )))
        }
    }
}

// ── per-line token cursor ────────────────────────────────────────────

/// Scans the part of a line after its fixed prefix.
struct LineCursor<'a> {
    bytes: &'a [u8],
    pos: usize,
    line: usize,
}

impl<'a> LineCursor<'a> {
    fn new(text: &'a str, line: usize) -> Self {
        LineCursor {
            bytes: text.as_bytes(),
            pos: 0,
            line,
        }
    }

    fn peek_is(&self, b: u8) -> bool {
        self.bytes.get(self.pos) == Some(&b)
    }

    fn space(&mut self) -> Result<(), TwinError> {
        if self.space_if_present() {
            Ok(())
        } else {
            Err(TwinError::BadAttr {
                line: self.line,
                why: "expected a single space",
            })
        }
    }

    fn space_if_present(&mut self) -> bool {
        if self.peek_is(b' ') {
            self.pos += 1;
            true
        } else {
            false
        }
    }

    fn end(&mut self) -> Result<(), TwinError> {
        if self.pos == self.bytes.len() {
            Ok(())
        } else {
            Err(TwinError::BadAttr {
                line: self.line,
                why: "unexpected trailing characters",
            })
        }
    }

    /// A lowercase/digit word (roles, ids, integers in changes).
    fn word(&mut self) -> Option<String> {
        let start = self.pos;
        while let Some(&b) = self.bytes.get(self.pos) {
            if b.is_ascii_lowercase() || b.is_ascii_digit() {
                self.pos += 1;
            } else {
                break;
            }
        }
        if self.pos == start {
            return None;
        }
        Some(String::from_utf8_lossy(&self.bytes[start..self.pos]).into_owned())
    }

    fn id(&mut self) -> Result<String, TwinError> {
        let id = self.word().ok_or(TwinError::BadAttr {
            line: self.line,
            why: "expected an id",
        })?;
        if !is_valid_id(&id) {
            return Err(TwinError::BadId {
                line: self.line,
                id,
            });
        }
        Ok(id)
    }

    fn int(&mut self, line: usize) -> Result<u64, TwinError> {
        let text = self.word().ok_or(TwinError::BadInt {
            line,
            text: String::new(),
        })?;
        text.parse().map_err(|_| TwinError::BadInt { line, text })
    }

    fn take_literal(&mut self, lit: &str) -> bool {
        if self.bytes[self.pos..].starts_with(lit.as_bytes()) {
            self.pos += lit.len();
            true
        } else {
            false
        }
    }

    fn json_string(&mut self) -> Result<String, TwinError> {
        let (s, end) = jsonstr::unescape(self.bytes, self.pos)
            .map_err(|_| TwinError::BadString { line: self.line })?;
        self.pos = end;
        Ok(s)
    }

    /// One attribute: a bare flag word or `key=VALUE`.
    fn attr(&mut self) -> Result<Attr, TwinError> {
        if self.peek_is(b'"') {
            return Err(TwinError::BadAttr {
                line: self.line,
                why: "attribute cannot start with a quote",
            });
        }
        let key = self.attr_word().ok_or(TwinError::BadAttr {
            line: self.line,
            why: "empty attribute",
        })?;
        if self.peek_is(b'=') {
            self.pos += 1;
            let value = if self.peek_is(b'"') {
                AttrValue::Str(self.json_string()?)
            } else {
                let start = self.pos;
                while let Some(&b) = self.bytes.get(self.pos) {
                    if b == b' ' {
                        break;
                    }
                    self.pos += 1;
                }
                let bare = String::from_utf8_lossy(&self.bytes[start..self.pos]).into_owned();
                if !is_valid_bare(&bare) {
                    return Err(TwinError::BadAttr {
                        line: self.line,
                        why: "value is not a valid bare token",
                    });
                }
                AttrValue::Bare(bare)
            };
            Ok(Attr::Pair { key, value })
        } else {
            // A bare word: one of the six flags, or an unknown one
            // tolerated per rule 10 — but it must look like a flag word,
            // never a stray unquoted title.
            if !is_flag_shaped(&key) {
                return Err(TwinError::BadAttr {
                    line: self.line,
                    why: "a bare attribute is a flag word; unquoted text must be a JSON string",
                });
            }
            Ok(Attr::Bare(key))
        }
    }

    /// An attribute key / flag word: lowercase letters, digits, underscore.
    fn attr_word(&mut self) -> Option<String> {
        let start = self.pos;
        while let Some(&b) = self.bytes.get(self.pos) {
            if b == b' ' || b == b'=' {
                break;
            }
            if b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_' {
                self.pos += 1;
            } else {
                return None; // characters outside a key end the word with an error
            }
        }
        if self.pos == start {
            return None;
        }
        Some(String::from_utf8_lossy(&self.bytes[start..self.pos]).into_owned())
    }

    /// The attributes that follow an id: `<space> attr <space> attr …`.
    fn attrs_after_space(&mut self) -> Result<Vec<Attr>, TwinError> {
        let mut attrs = Vec::new();
        if self.space_if_present() {
            attrs.push(self.attr()?);
            while self.space_if_present() {
                attrs.push(self.attr()?);
            }
        }
        Ok(attrs)
    }
}
