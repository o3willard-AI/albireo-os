//! Serializer: [`Message`] → Twin DSL text.
//!
//! Canonical output: headers exactly as the grammar spells them, two
//! spaces per nesting level, JSON-escaped strings, one line per node
//! with a single space between tokens, and a trailing newline after the
//! last line. `parse(serialize(m)) == m` for any parsed `m`.

use crate::jsonstr;
use crate::model::{Attr, AttrValue, Change, Message, Node};

/// Serializes one message to Twin DSL text.
pub fn serialize(message: &Message) -> String {
    let mut out = String::new();
    match message {
        Message::Snapshot {
            rev,
            scope,
            focus,
            nodes,
        } => {
            out.push_str(&format!("@twin 1 rev={rev} scope={scope}"));
            if let Some(id) = focus {
                out.push_str(&format!(" focus={id}"));
            }
            out.push('\n');
            for node in nodes {
                write_node(&mut out, node, 0);
            }
        }
        Message::Delta {
            base,
            rev,
            scope,
            focus,
            changes,
        } => {
            out.push_str(&format!("@delta 1 base={base} rev={rev} scope={scope}"));
            if let Some(id) = focus {
                out.push_str(&format!(" focus={id}"));
            }
            out.push('\n');
            for change in changes {
                write_change(&mut out, change);
            }
        }
    }
    out
}

/// Serializes a **fragment**: node lines only, no header — the form an
/// app adapter emits for one window's content. Inverse of
/// [`crate::parse_nodes`].
pub fn serialize_nodes(nodes: &[Node]) -> String {
    let mut out = String::new();
    for node in nodes {
        write_node(&mut out, node, 0);
    }
    out
}

fn write_change(out: &mut String, change: &Change) {
    match change {
        Change::Update { id, attrs } => {
            out.push_str(&format!("~ {id}"));
            for attr in attrs {
                write_attr(out, attr);
            }
            out.push('\n');
        }
        Change::Remove { id } => {
            out.push_str(&format!("- {id}\n"));
        }
        Change::Add {
            parent,
            index,
            nodes,
        } => {
            out.push_str(&format!("+ parent={parent} index={index}\n"));
            // Added nodes sit one level under the `+` line (the spec's
            // own sample indents them).
            for node in nodes {
                write_node(out, node, 1);
            }
        }
    }
}

fn write_node(out: &mut String, node: &Node, level: usize) {
    for _ in 0..level {
        out.push_str("  ");
    }
    out.push_str(node.role.name());
    out.push(' ');
    out.push_str(&node.id);
    if let Some(title) = &node.title {
        out.push(' ');
        out.push_str(&jsonstr::escape(title));
    }
    for attr in &node.attrs {
        write_attr(out, attr);
    }
    out.push('\n');
    for child in &node.children {
        write_node(out, child, level + 1);
    }
}

fn write_attr(out: &mut String, attr: &Attr) {
    match attr {
        Attr::Bare(word) => {
            out.push(' ');
            out.push_str(word);
        }
        Attr::Pair { key, value } => {
            out.push(' ');
            out.push_str(key);
            out.push('=');
            match value {
                AttrValue::Str(s) => out.push_str(&jsonstr::escape(s)),
                AttrValue::Bare(b) => out.push_str(b),
            }
        }
    }
}
