//! Structural diff of two node trees → a delta change list.
//!
//! The output is exactly what [`crate::apply::apply_delta`] needs so
//! that old + changes == new (proven by the end-to-end service tests
//! and the §6 property test). Nodes match by ID when their title and
//! attribute delta are expressible in the delta grammar; anything else
//! (a retitled node, a vanished value attribute, a moved node) is
//! removed and re-added. Root-level **adds** (a new window) cannot be
//! expressed at all — [`Diff::root_adds`] tells the service to emit a
//! fresh snapshot instead, which is exactly rule 1's escape hatch.

use crate::model::{Attr, AttrValue, Change, Node};

/// The diff between two trees.
#[derive(Debug, Clone, Default)]
pub struct Diff {
    /// Changes that transform old into new (rule 5: apply top to
    /// bottom, all or none).
    pub changes: Vec<Change>,
    /// True when the diff contains a root-level addition that the
    /// delta grammar cannot express: the caller must send a snapshot.
    pub root_adds: bool,
}

impl Diff {
    pub fn is_empty(&self) -> bool {
        self.changes.is_empty() && !self.root_adds
    }
}

/// Diffs `old` against `new`.
pub fn diff(old: &[Node], new: &[Node]) -> Diff {
    let mut out = Diff::default();
    diff_level(old, new, None, &mut out);
    out
}

/// True when the pair can be updated in place (same ID, same title, no
/// inexpressible attribute loss).
fn compatible(old: &Node, new: &Node) -> bool {
    if old.title != new.title {
        return false;
    }
    // A non-flag attribute that vanished cannot be expressed by an
    // update (the grammar only replaces values).
    old.attrs.iter().all(|a| match a {
        Attr::Pair { key, .. } => crate::model::is_flag_name(key) || new.attr(key).is_some(),
        Attr::Bare(_) => true,
    })
}

/// Longest common subsequence of IDs that are present in both lists
/// **and** compatible, respecting order.
fn lcs_ids(old: &[Node], new: &[Node]) -> Vec<String> {
    let old_ok: Vec<&Node> = old
        .iter()
        .filter(|o| new.iter().any(|n| n.id == o.id && compatible(o, n)))
        .collect();
    let new_ok: Vec<&Node> = new
        .iter()
        .filter(|n| old.iter().any(|o| o.id == n.id && compatible(o, n)))
        .collect();
    // Classic LCS over the filtered sequences, by ID.
    let n = old_ok.len();
    let m = new_ok.len();
    let mut table = vec![vec![0usize; m + 1]; n + 1];
    for i in (0..n).rev() {
        for j in (0..m).rev() {
            table[i][j] = if old_ok[i].id == new_ok[j].id {
                table[i + 1][j + 1] + 1
            } else {
                table[i + 1][j].max(table[i][j + 1])
            };
        }
    }
    let mut ids = Vec::new();
    let (mut i, mut j) = (0, 0);
    while i < n && j < m {
        if old_ok[i].id == new_ok[j].id {
            ids.push(old_ok[i].id.clone());
            i += 1;
            j += 1;
        } else if table[i + 1][j] >= table[i][j + 1] {
            i += 1;
        } else {
            j += 1;
        }
    }
    ids
}

fn diff_level(old: &[Node], new: &[Node], parent: Option<&str>, out: &mut Diff) {
    let keep = lcs_ids(old, new);
    let in_keep = |id: &str| keep.iter().any(|k| k == id);

    // Removes: old nodes that are gone, incompatible (retitled,
    // attribute loss), or moved out of order — the last two get
    // re-added by the add pass below.
    for o in old {
        if !in_keep(&o.id) {
            out.changes.push(Change::Remove { id: o.id.clone() });
        }
    }

    // Adds: new nodes that are absent, incompatible, or out of order,
    // batched by consecutive new-list position.
    let mut i = 0;
    while i < new.len() {
        let n = &new[i];
        let matched = old.iter().any(|o| o.id == n.id);
        let add_needed = !matched || !in_keep(&n.id);
        if !add_needed {
            i += 1;
            continue;
        }
        let start = i;
        let mut batch = Vec::new();
        while i < new.len() {
            let n = &new[i];
            let matched = old.iter().any(|o| o.id == n.id);
            if matched && in_keep(&n.id) {
                break;
            }
            batch.push(n.clone());
            i += 1;
        }
        match parent {
            Some(p) => out.changes.push(Change::Add {
                parent: p.to_string(),
                index: start as u64,
                nodes: batch,
            }),
            None => out.root_adds = true,
        }
    }

    // Updates: attr deltas and children recursion for kept nodes.
    for n in new {
        if !in_keep(&n.id) {
            continue;
        }
        let o = old.iter().find(|o| o.id == n.id).unwrap();
        let mut attrs: Vec<Attr> = Vec::new();
        for attr in &n.attrs {
            match attr {
                Attr::Bare(flag) => {
                    if !o.has_flag(flag) {
                        attrs.push(attr.clone());
                    }
                }
                Attr::Pair { key, value } => {
                    if o.attr(key) != Some(value) {
                        attrs.push(attr.clone());
                    }
                }
            }
        }
        for attr in &o.attrs {
            match attr {
                Attr::Bare(flag) => {
                    if !n.has_flag(flag) {
                        attrs.push(Attr::Pair {
                            key: flag.clone(),
                            value: AttrValue::Bare("off".into()),
                        });
                    }
                }
                Attr::Pair { key, .. } => {
                    if n.attr(key).is_none() && crate::model::is_flag_name(key) {
                        attrs.push(Attr::Pair {
                            key: key.clone(),
                            value: AttrValue::Bare("off".into()),
                        });
                    }
                    // Non-flag vanish already made the node incompatible.
                }
            }
        }
        if !attrs.is_empty() {
            out.changes.push(Change::Update {
                id: n.id.clone(),
                attrs,
            });
        }
        diff_level(&o.children, &n.children, Some(&n.id), out);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::apply::apply_delta;
    use crate::parse;

    fn tree(text: &str) -> Vec<Node> {
        match parse(text).unwrap() {
            crate::Message::Snapshot { nodes, .. } => nodes,
            _ => unreachable!(),
        }
    }

    fn assert_diff_applies(old_text: &str, new_text: &str) {
        let old = tree(old_text);
        let new = tree(new_text);
        let d = diff(&old, &new);
        assert!(!d.root_adds, "test cases here stay under a parent");
        let mut got = old.clone();
        apply_delta(&mut got, &d.changes).unwrap();
        assert_eq!(got, new, "old + changes must equal new");
    }

    #[test]
    fn value_and_flag_updates_apply() {
        assert_diff_applies(
            "@twin 1 rev=1 scope=os\nwin w1 \"A\"\n  page p1\n    field e1 value=old focused\n    button b1 \"Go\"\n",
            "@twin 1 rev=2 scope=os\nwin w1 \"A\"\n  page p1\n    field e1 value=new\n    link k9 \"Next\"\n",
        );
    }

    #[test]
    fn title_change_readds_the_node() {
        assert_diff_applies(
            "@twin 1 rev=1 scope=os\nwin w1 \"A\"\n  page p1\n    text t1 \"one\"\n",
            "@twin 1 rev=2 scope=os\nwin w1 \"A\"\n  page p1\n    text t1 \"ONE\"\n",
        );
    }

    #[test]
    fn reorder_is_expressed_as_remove_and_add() {
        assert_diff_applies(
            "@twin 1 rev=1 scope=os\nwin w1 \"A\"\n  page p1\n    text a1 \"1\"\n    text a2 \"2\"\n    text a3 \"3\"\n",
            "@twin 1 rev=2 scope=os\nwin w1 \"A\"\n  page p1\n    text a3 \"3\"\n    text a1 \"1\"\n    text a2 \"2\"\n",
        );
    }

    #[test]
    fn vanished_value_attribute_readds_the_node() {
        assert_diff_applies(
            "@twin 1 rev=1 scope=os\nwin w1 \"A\"\n  page p1\n    field e1 value=gone\n",
            "@twin 1 rev=2 scope=os\nwin w1 \"A\"\n  page p1\n    field e1\n",
        );
    }

    #[test]
    fn root_add_is_flagged() {
        let old = tree("@twin 1 rev=1 scope=os\nwin w1 \"A\"\n");
        let new = tree("@twin 1 rev=2 scope=os\nwin w1 \"A\"\nwin w2 \"B\"\n");
        let d = diff(&old, &new);
        assert!(d.root_adds, "a new root window cannot be a delta add");
        assert!(d.changes.is_empty());
    }
}
