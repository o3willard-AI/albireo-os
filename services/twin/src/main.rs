//! Thin CLI: parse a Twin DSL message and report what it is.
//!
//! Reads a file given as the single argument, or stdin when no argument
//! is passed. Exits 0 and prints a one-line summary on success; exits 1
//! and prints the error on invalid input. Intended for shell-level
//! test kits (spec §6: "saved screens that the test kit replays").

use std::io::Read;

fn main() {
    let text = match std::env::args().nth(1) {
        Some(path) => std::fs::read_to_string(&path).unwrap_or_else(|e| {
            eprintln!("twin: cannot read {path}: {e}");
            std::process::exit(2);
        }),
        None => {
            let mut buf = String::new();
            std::io::stdin()
                .read_to_string(&mut buf)
                .unwrap_or_else(|e| {
                    eprintln!("twin: cannot read stdin: {e}");
                    std::process::exit(2);
                });
            buf
        }
    };

    match twin::parse(&text) {
        Ok(message) => {
            let summary = match &message {
                twin::Message::Snapshot {
                    rev,
                    scope,
                    focus,
                    nodes,
                } => {
                    let count: usize = count_nodes(nodes);
                    let focus = focus
                        .as_deref()
                        .map(|f| format!(" focus={f}"))
                        .unwrap_or_default();
                    format!("snapshot rev={rev} scope={scope}{focus} nodes={count}")
                }
                twin::Message::Delta {
                    base,
                    rev,
                    scope,
                    focus,
                    changes,
                } => {
                    let focus = focus
                        .as_deref()
                        .map(|f| format!(" focus={f}"))
                        .unwrap_or_default();
                    format!(
                        "delta base={base} rev={rev} scope={scope}{focus} changes={}",
                        changes.len()
                    )
                }
            };
            println!("{summary}");
        }
        Err(e) => {
            eprintln!("twin: invalid message: {e}");
            std::process::exit(1);
        }
    }
}

fn count_nodes(nodes: &[twin::Node]) -> usize {
    nodes.iter().map(|n| 1 + count_nodes(&n.children)).sum()
}
