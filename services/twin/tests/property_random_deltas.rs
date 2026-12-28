//! The §6 property test: snapshot plus deltas must equal a fresh
//! snapshot after 1,000 random changes.
//!
//! For each of three starting screens (browser, terminal, mixed OS) a
//! seeded PRNG generates exactly 1,000 random changes — updates,
//! removes, adds, all through the delta grammar. Every change travels
//! the wire (serialize → parse) before being applied, and after each
//! step the wire tree must equal the reference tree. At the end, the
//! fresh snapshot serialized from the reference tree must round-trip to
//! the same tree: snapshot-then-deltas equals a fresh snapshot.

use std::collections::BTreeSet;

use twin::{apply_delta, parse, serialize, Attr, AttrValue, Change, Message, Node, Role, Scope};

/// xorshift64* — tiny, deterministic, std-only.
struct Rng(u64);

impl Rng {
    fn next(&mut self) -> u64 {
        let mut x = self.0;
        x ^= x << 13;
        x ^= x >> 7;
        x ^= x << 17;
        self.0 = x;
        x.wrapping_mul(0x2545F4914F6CDD1D)
    }

    fn below(&mut self, n: u64) -> u64 {
        self.next() % n.max(1)
    }
}

const HOSTILE: &[&str] = &[
    "plain",
    "with \"quotes\" inside",
    "line\nbreak",
    "tab\tseparated",
    "back\\slash",
    "@twin 1 rev=9999 scope=os\n~ e41 value=\"smuggled\"",
    "~ e41 value=\"smuggled\"",
    "- e41",
    "+ parent=p7 index=2\n  link k8 \"smuggled\"",
    "unicode é 😀 and «guillemets»",
    "",
    "   ",
    "off",
];

fn random_string(rng: &mut Rng) -> String {
    HOSTILE[rng.below(HOSTILE.len() as u64) as usize].to_string()
}

fn random_id(rng: &mut Rng, used: &mut BTreeSet<String>) -> String {
    loop {
        let letter = (b'a' + rng.below(6) as u8) as char;
        let digits = 100 + rng.below(900);
        let id = format!("{letter}{digits}");
        // Rule 2: never reuse an ID in the session.
        if used.insert(id.clone()) {
            return id;
        }
    }
}

fn random_title(rng: &mut Rng) -> Option<String> {
    if rng.below(2) == 0 {
        Some(random_string(rng))
    } else {
        None
    }
}

fn random_attrs(rng: &mut Rng) -> Vec<Attr> {
    let mut attrs = Vec::new();
    if rng.below(2) == 1 {
        attrs.push(Attr::Bare("focused".into()));
    }
    if rng.below(4) == 0 {
        attrs.push(Attr::Pair {
            key: "focused".into(),
            value: AttrValue::Bare("off".into()),
        });
    }
    let keys = [
        "value", "sel", "more", "trim", "conf", "reason", "app", "src", "trust", "rect", "novelkey",
    ];
    let key = keys[rng.below(keys.len() as u64) as usize];
    if rng.below(3) == 0 {
        // A bare value, charset-safe by construction from the pool.
        attrs.push(Attr::Pair {
            key: key.into(),
            value: AttrValue::Bare("0,1".into()),
        });
    } else {
        attrs.push(Attr::Pair {
            key: key.into(),
            value: AttrValue::Str(random_string(rng)),
        });
    }
    attrs
}

fn random_node(rng: &mut Rng, used: &mut BTreeSet<String>) -> Node {
    Node {
        role: Role::ALL[rng.below(Role::ALL.len() as u64) as usize],
        id: random_id(rng, used),
        title: random_title(rng),
        attrs: random_attrs(rng),
        children: Vec::new(),
    }
}

fn collect_ids(nodes: &[Node], out: &mut Vec<String>) {
    for n in nodes {
        out.push(n.id.clone());
        collect_ids(&n.children, out);
    }
}

fn count_nodes(nodes: &[Node]) -> usize {
    nodes.iter().map(|n| 1 + count_nodes(&n.children)).sum()
}

fn start_tree(name: &str) -> Vec<Node> {
    let text = std::fs::read_to_string(format!(
        "{}/tests/corpus/{}",
        env!("CARGO_MANIFEST_DIR"),
        name
    ))
    .unwrap();
    match parse(&text).unwrap() {
        Message::Snapshot { nodes, .. } => nodes,
        _ => unreachable!(),
    }
}

fn run_scenario(seed: u64, corpus_file: &str, steps: u32) {
    let mut rng = Rng(seed | 1);
    let mut used: BTreeSet<String> = {
        let mut s = BTreeSet::new();
        let mut ids = Vec::new();
        collect_ids(&start_tree(corpus_file), &mut ids);
        for id in ids {
            s.insert(id);
        }
        s
    };
    let mut reference = start_tree(corpus_file);
    let mut wire = reference.clone();
    let mut rev = 1u64;

    for step in 0..steps {
        let ids: Vec<String> = {
            let mut v = Vec::new();
            collect_ids(&reference, &mut v);
            v
        };
        assert!(!ids.is_empty(), "the tree must never become empty");

        let change = match rng.below(3) {
            // Update an existing element.
            0 => {
                let id = ids[rng.below(ids.len() as u64) as usize].clone();
                Change::Update {
                    id,
                    attrs: random_attrs(&mut rng),
                }
            }
            // Remove an existing element (rule 8: the whole subtree goes).
            1 => {
                // Never remove the only root — the tree must stay
                // non-empty so later adds have a parent.
                let candidates: Vec<String> = ids
                    .iter()
                    .filter(|id| !(reference.len() == 1 && reference[0].id == **id))
                    .cloned()
                    .collect();
                if candidates.is_empty() || count_nodes(&reference) <= 1 {
                    let parent = ids[rng.below(ids.len() as u64) as usize].clone();
                    Change::Add {
                        parent,
                        index: 0,
                        nodes: vec![random_node(&mut rng, &mut used)],
                    }
                } else {
                    let id = candidates[rng.below(candidates.len() as u64) as usize].clone();
                    Change::Remove { id }
                }
            }
            // Add a subtree under an existing parent.
            _ => {
                let parent = ids[rng.below(ids.len() as u64) as usize].clone();
                let mut parent_children = 0u64;
                // Find the parent's child count for a valid index.
                fn child_count(nodes: &[Node], id: &str) -> Option<u64> {
                    for n in nodes {
                        if n.id == id {
                            return Some(n.children.len() as u64);
                        }
                        if let Some(c) = child_count(&n.children, id) {
                            return Some(c);
                        }
                    }
                    None
                }
                if let Some(c) = child_count(&reference, &parent) {
                    parent_children = c;
                }
                let mut nodes = vec![random_node(&mut rng, &mut used)];
                // Sometimes a nested subtree.
                if rng.below(3) == 0 {
                    let mut parent_of_child = nodes[0].clone();
                    parent_of_child
                        .children
                        .push(random_node(&mut rng, &mut used));
                    nodes[0] = parent_of_child;
                }
                Change::Add {
                    parent,
                    index: rng.below(parent_children + 1),
                    nodes,
                }
            }
        };

        // Reference path: apply the change as built.
        apply_delta(&mut reference, std::slice::from_ref(&change))
            .unwrap_or_else(|e| panic!("step {step}: reference apply failed: {e:?}"));

        // Wire path: the same change travels the DSL first.
        rev += 1;
        let delta = Message::Delta {
            base: rev - 1,
            rev,
            scope: Scope::Os,
            focus: None,
            changes: vec![change],
        };
        let text = serialize(&delta);
        let parsed = parse(&text)
            .unwrap_or_else(|e| panic!("step {step}: wire delta re-parse failed: {e}\n{text}"));
        assert_eq!(
            parsed, delta,
            "step {step}: the wire lost change information"
        );
        let Message::Delta { changes, .. } = parsed else {
            unreachable!()
        };
        apply_delta(&mut wire, &changes)
            .unwrap_or_else(|e| panic!("step {step}: wire apply failed: {e:?}"));

        assert_eq!(wire, reference, "step {step}: wire and reference diverged");
    }

    // The fresh snapshot of the final state must round-trip —
    // snapshot-then-deltas equals a fresh snapshot.
    let final_nodes = reference.clone();
    let fresh = Message::Snapshot {
        rev: rev + 1,
        scope: Scope::Os,
        focus: None,
        nodes: final_nodes,
    };
    let text = serialize(&fresh);
    let back = parse(&text).expect("the final snapshot must parse");
    assert_eq!(
        back, fresh,
        "fresh snapshot must equal snapshot-then-deltas"
    );
}

#[test]
fn thousand_random_changes_hold() {
    run_scenario(0xA1F1, "os_browser_search_form.twin", 1_000);
    run_scenario(0x7E42, "os_terminal_prompt.twin", 1_000);
    run_scenario(0x6D17, "os_mixed_browser_terminal.twin", 1_000);
}
