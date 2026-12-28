//! The saved-screen corpus (technical specification §6): every file in
//! `tests/corpus/` must parse, serialize byte-identically, and round
//! trip to the same tree. Together the 50 screens cover every role and
//! every supported app, and the corpus-wide invariants (rules 6 and 7)
//! are asserted directly.

use std::collections::BTreeSet;
use std::fs;

use twin::{parse, serialize, Message, Node, Role, Scope};

const CORPUS: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/corpus");

fn corpus_files() -> Vec<(String, String)> {
    let mut files: Vec<(String, String)> = fs::read_dir(CORPUS)
        .expect("tests/corpus must exist")
        .map(|e| e.unwrap().path())
        .filter(|p| p.is_file() && p.extension().is_some_and(|e| e == "twin"))
        .map(|p| {
            let name = p.file_name().unwrap().to_string_lossy().into_owned();
            let text = fs::read_to_string(&p).unwrap();
            (name, text)
        })
        .collect();
    files.sort();
    assert_eq!(
        files.len(),
        50,
        "the corpus must contain exactly 50 saved screens"
    );
    files
}

#[test]
fn every_screen_round_trips_byte_identically() {
    for (name, text) in corpus_files() {
        let first = parse(&text).unwrap_or_else(|e| panic!("{name}: {e}"));
        let out = serialize(&first);
        assert_eq!(out, text, "{name}: corpus files must be in canonical form");
        let second = parse(&out).unwrap();
        assert_eq!(first, second, "{name}: parse → serialize → parse identity");
    }
}

#[test]
fn corpus_covers_every_role_and_both_apps() {
    let mut roles = BTreeSet::new();
    let mut apps = BTreeSet::new();
    let mut scopes = BTreeSet::new();
    let mut masked_without_value = 0;
    let mut hidden_windows = 0;

    for (_name, text) in corpus_files() {
        let m = parse(&text).unwrap();
        let Message::Snapshot { scope, nodes, .. } = m else {
            panic!("corpus files are snapshots");
        };
        match &scope {
            Scope::Os => {
                scopes.insert("os".to_string());
            }
            Scope::App(_) => {
                scopes.insert("app".to_string());
            }
        }
        walk(&nodes, &mut |n| {
            roles.insert(n.role);
            if let Some(twin::AttrValue::Bare(app)) = n.attr("app") {
                apps.insert(app.clone());
            }
            if n.role == Role::Field && n.has_flag("masked") {
                assert!(
                    n.attr("value").is_none(),
                    "rule 7: masked fields never carry a value"
                );
                masked_without_value += 1;
            }
            if n.role == Role::Win && n.has_flag("hidden") {
                // Rule 6: a hidden window is only an ID with `hidden`,
                // no title.
                assert!(n.title.is_none(), "rule 6: hidden windows have no title");
                hidden_windows += 1;
            }
        });
    }

    let missing: Vec<&str> = Role::ALL
        .iter()
        .filter(|r| !roles.contains(r))
        .map(|r| r.name())
        .collect();
    assert!(
        missing.is_empty(),
        "roles missing from the corpus: {missing:?}"
    );
    assert!(
        apps.contains("browser"),
        "the browser app must be represented"
    );
    assert!(
        apps.contains("terminal"),
        "the terminal app must be represented"
    );
    assert_eq!(
        apps.len(),
        2,
        "only browser and terminal are supported apps in M1"
    );
    assert!(
        scopes.contains("os") && scopes.contains("app"),
        "both scopes must be represented"
    );
    assert!(
        masked_without_value >= 5,
        "several masked password fields expected"
    );
    assert!(
        hidden_windows >= 1,
        "at least one rule-6 hidden window expected"
    );
}

#[test]
fn no_duplicate_ids_within_a_snapshot() {
    // Rule 2: an ID keeps its meaning while the element exists and is
    // not reused in that session — at minimum, never twice in one tree.
    for (name, text) in corpus_files() {
        let m = parse(&text).unwrap();
        let Message::Snapshot { nodes, .. } = m else {
            unreachable!()
        };
        let mut seen = BTreeSet::new();
        walk(&nodes, &mut |n| {
            assert!(seen.insert(n.id.clone()), "{name}: duplicate id {}", n.id);
        });
    }
}

fn walk<'a>(nodes: &'a [Node], f: &mut impl FnMut(&'a Node)) {
    for n in nodes {
        f(n);
        walk(&n.children, f);
    }
}
