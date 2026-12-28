//! Applying delta changes to a held snapshot tree.
//!
//! The wire format itself only carries instructions; this module is the
//! reference semantics for what the three change forms do to a tree
//! (technical specification §2 rules 4–8). The twin service will layer
//! revision bookkeeping (rule 1), scoping, and discard-on-missing-base
//! on top of these primitives.

use crate::model::{Attr, AttrValue, Change, Node};

/// Why a change could not be applied.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ApplyError {
    /// No element with this ID exists in the tree (rule 5: the delta is
    /// then discarded whole).
    MissingNode { id: String },
    /// The parent exists but `index` points past its children.
    BadIndex { parent: String, index: u64 },
}

/// Applies one change in place: rule 4 for updates (`~`), rule 8 for
/// removes (`-`), and insertion for adds (`+`).
pub fn apply_change(nodes: &mut Vec<Node>, change: &Change) -> Result<(), ApplyError> {
    match change {
        Change::Update { id, attrs } => {
            let node =
                find_mut(nodes, id).ok_or_else(|| ApplyError::MissingNode { id: id.clone() })?;
            apply_attrs(node, attrs);
            Ok(())
        }
        Change::Remove { id } => {
            remove(nodes, id).ok_or_else(|| ApplyError::MissingNode { id: id.clone() })
        }
        Change::Add {
            parent,
            index,
            nodes: added,
        } => {
            let parent_node = find_mut(nodes, parent)
                .ok_or_else(|| ApplyError::MissingNode { id: parent.clone() })?;
            let len = parent_node.children.len() as u64;
            if *index > len {
                return Err(ApplyError::BadIndex {
                    parent: parent.clone(),
                    index: *index,
                });
            }
            let at = *index as usize;
            for (offset, node) in added.iter().enumerate() {
                parent_node.children.insert(at + offset, node.clone());
            }
            Ok(())
        }
    }
}

/// Applies a whole delta. Rule 5 — "changes apply from top to bottom,
/// all or none": every change is applied to a scratch copy first; only
/// if all succeed is the tree replaced.
pub fn apply_delta(nodes: &mut Vec<Node>, changes: &[Change]) -> Result<(), ApplyError> {
    let mut scratch = nodes.clone();
    for change in changes {
        apply_change(&mut scratch, change)?;
    }
    *nodes = scratch;
    Ok(())
}

/// Rule 4: a flag turns the state on; `flag=off` turns it off; other
/// values replace (existing keys keep their position, new keys append).
fn apply_attrs(node: &mut Node, attrs: &[Attr]) {
    for attr in attrs {
        match attr {
            Attr::Bare(word) => {
                if !node.has_flag(word) {
                    node.attrs.push(Attr::Bare(word.clone()));
                }
            }
            Attr::Pair { key, value } => {
                // `flag=off` clears a flag (rule 4).
                if let AttrValue::Bare(b) = value {
                    if b == "off" && crate::model::is_flag_name(key) {
                        node.attrs
                            .retain(|a| !matches!(a, Attr::Bare(w) if w == key));
                        continue;
                    }
                }
                match node
                    .attrs
                    .iter_mut()
                    .find(|a| matches!(a, Attr::Pair { key: k, .. } if k == key))
                {
                    Some(existing) => {
                        *existing = Attr::Pair {
                            key: key.clone(),
                            value: value.clone(),
                        }
                    }
                    None => node.attrs.push(Attr::Pair {
                        key: key.clone(),
                        value: value.clone(),
                    }),
                }
            }
        }
    }
}

fn find_mut<'a>(nodes: &'a mut [Node], id: &str) -> Option<&'a mut Node> {
    for node in nodes.iter_mut() {
        if node.id == id {
            return Some(node);
        }
        if let Some(found) = find_mut(&mut node.children, id) {
            return Some(found);
        }
    }
    None
}

fn remove(nodes: &mut Vec<Node>, id: &str) -> Option<()> {
    let before = nodes.len();
    nodes.retain(|n| n.id != id);
    if nodes.len() != before {
        return Some(());
    }
    for node in nodes.iter_mut() {
        if remove(&mut node.children, id).is_some() {
            return Some(());
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::is_flag_name;
    use crate::parse;

    fn tree() -> Vec<Node> {
        let m = parse(
            "@twin 1 rev=1 scope=os\n\
             win w1 \"One\"\n\
             \x20 page p1\n\
             \x20\x20\x20\x20field e1 \"Name\" value=old focused\n",
        )
        .unwrap();
        match m {
            crate::Message::Snapshot { nodes, .. } => nodes,
            _ => unreachable!(),
        }
    }

    #[test]
    fn update_replaces_values_and_toggles_flags() {
        let mut t = tree();
        let delta =
            parse("@delta 1 base=1 rev=2 scope=os\n~ e1 value=new focused=off selected\n").unwrap();
        let crate::Message::Delta { changes, .. } = delta else {
            unreachable!()
        };
        apply_delta(&mut t, &changes).unwrap();
        let e1 = find_mut(&mut t, "e1").unwrap();
        assert_eq!(e1.attr("value"), Some(&AttrValue::Bare("new".into())));
        assert!(!e1.has_flag("focused"), "flag=off cleared it");
        assert!(e1.has_flag("selected"));
    }

    #[test]
    fn update_on_missing_id_fails_whole_delta() {
        let mut t = tree();
        let before = t.clone();
        let delta =
            parse("@delta 1 base=1 rev=2 scope=os\n~ e1 value=new\n~ z9 value=x\n").unwrap();
        let crate::Message::Delta { changes, .. } = delta else {
            unreachable!()
        };
        assert_eq!(
            apply_delta(&mut t, &changes),
            Err(ApplyError::MissingNode { id: "z9".into() })
        );
        assert_eq!(t, before, "rule 5: all or none — nothing applied");
    }

    #[test]
    fn add_inserts_at_index_and_remove_deletes_subtree() {
        let mut t = tree();
        let delta =
            parse("@delta 1 base=1 rev=2 scope=os\n+ parent=p1 index=0\n  link k1 \"Hi\"\n")
                .unwrap();
        let crate::Message::Delta { changes, .. } = delta else {
            unreachable!()
        };
        apply_delta(&mut t, &changes).unwrap();
        assert!(find_mut(&mut t, "k1").is_some());
        let delta = parse("@delta 1 base=1 rev=3 scope=os\n- p1\n").unwrap();
        let crate::Message::Delta { changes, .. } = delta else {
            unreachable!()
        };
        apply_delta(&mut t, &changes).unwrap();
        assert!(
            find_mut(&mut t, "e1").is_none(),
            "the whole subtree is gone"
        );
        assert!(find_mut(&mut t, "k1").is_none());
        assert!(find_mut(&mut t, "w1").is_some());
    }

    #[test]
    fn add_with_bad_index_changes_nothing() {
        let mut t = tree();
        let before = t.clone();
        let delta =
            parse("@delta 1 base=1 rev=2 scope=os\n+ parent=p1 index=9\n  link k1 \"Hi\"\n")
                .unwrap();
        let crate::Message::Delta { changes, .. } = delta else {
            unreachable!()
        };
        assert_eq!(
            apply_delta(&mut t, &changes),
            Err(ApplyError::BadIndex {
                parent: "p1".into(),
                index: 9
            })
        );
        assert_eq!(t, before);
    }

    #[test]
    fn flag_names() {
        assert!(is_flag_name("focused") && is_flag_name("hidden"));
        assert!(!is_flag_name("value"));
    }
}
