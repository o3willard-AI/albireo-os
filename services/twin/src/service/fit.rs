//! Fitting a large screen into an LLM (technical specification §2):
//! when the text would exceed the budget, detail is removed in this
//! order:
//!
//! 1. Windows that are fully covered or minimized keep only their
//!    title (every cut shown with `trim`).
//! 2. Visible windows without focus keep headings, fields, buttons and
//!    links.
//! 3. The focused window keeps everything near the focus, and long
//!    lists are shortened.
//!
//! The focused element, selected text and permission requests are never
//! cut. Every cut is shown with `trim`, so the AI knows to ask for
//! more.

use crate::model::{Attr, AttrValue, Node, Role};

/// Fitting knobs.
#[derive(Debug, Clone, Copy)]
pub struct FitParams {
    /// Target maximum node count for a rendered scope.
    pub budget: usize,
    /// How many list items a focused window's long lists keep.
    pub max_list: usize,
}

impl Default for FitParams {
    fn default() -> Self {
        FitParams {
            budget: 400,
            max_list: 12,
        }
    }
}

/// Roles a visible unfocused window keeps (tier 2).
const KEEP_UNFOCUSED: &[Role] = &[Role::Heading, Role::Field, Role::Button, Role::Link];

/// Renders one window fitted to its tier.
///
/// `focused` is whether this window holds the desktop focus. The
/// hidden case is handled by the caller (rule 6).
pub fn fit_window(
    record: &crate::service::WindowRecord,
    focused: bool,
    params: &FitParams,
) -> Node {
    let frame = &record.frame;
    let mut attrs: Vec<Attr> = Vec::new();
    if let Some(app) = &frame.app {
        attrs.push(Attr::Pair {
            key: "app".into(),
            value: AttrValue::Bare(app.clone()),
        });
    }
    if let Some((x, y, w, h)) = frame.rect {
        attrs.push(Attr::Pair {
            key: "rect".into(),
            value: AttrValue::Bare(format!("{x},{y},{w},{h}")),
        });
    }
    if frame.focused {
        attrs.push(Attr::Bare("focused".into()));
    }

    // Tier 1: fully covered or minimized — only the title survives.
    if frame.covered || frame.minimized {
        let children: &[Node] = match &record.content {
            crate::service::Content::Adapter(n) | crate::service::Content::A11y(n) => n.as_slice(),
            crate::service::Content::Opaque { .. } => &[],
        };
        let omitted = count_nodes(children);
        if omitted > 0 {
            attrs.push(Attr::Pair {
                key: "trim".into(),
                value: AttrValue::Bare(format!("{omitted}")),
            });
        }
        return Node {
            role: Role::Win,
            id: frame.id.clone(),
            title: frame.title.clone(),
            attrs,
            children: Vec::new(),
        };
    }

    let children = match &record.content {
        crate::service::Content::Adapter(n) | crate::service::Content::A11y(n) => n.clone(),
        crate::service::Content::Opaque { reason } => {
            return Node {
                role: Role::Win,
                id: frame.id.clone(),
                title: frame.title.clone(),
                attrs,
                children: vec![opaque_node(&frame.id, reason, frame.rect)],
            };
        }
    };

    let fitted_children = if focused {
        // Tier 3: everything, but long lists are shortened.
        shorten_lists(children, params.max_list)
    } else {
        // Tier 2: headings, fields, buttons, links only.
        let mut trim = 0usize;
        let kept = prune_roles(&children, KEEP_UNFOCUSED, &mut trim);
        if trim > 0 {
            attrs.push(Attr::Pair {
                key: "trim".into(),
                value: AttrValue::Bare(format!("{trim}")),
            });
        }
        kept
    };

    Node {
        role: Role::Win,
        id: frame.id.clone(),
        title: frame.title.clone(),
        attrs,
        children: fitted_children,
    }
}

/// Escalation when the tiered render still exceeds the budget:
/// unfocused windows drop to title-only. The focused window and the
/// focused path are never cut.
pub fn enforce_budget(windows: &mut [Node], focused_win: Option<&str>, budget: usize) {
    let total = count_nodes(windows);
    if total <= budget {
        return;
    }
    // Escalate unfocused windows to title-only, one by one (bottom of
    // the stack first), until within budget or only the focused window
    // has children.
    for win in windows.iter_mut() {
        if total <= budget {
            break;
        }
        if Some(win.id.as_str()) == focused_win || carries_sel(win) {
            continue;
        }
        let omitted = count_nodes(&win.children);
        if omitted == 0 {
            continue;
        }
        win.attrs.push(Attr::Pair {
            key: "trim".into(),
            value: AttrValue::Bare(format!("{omitted}")),
        });
        win.children.clear();
    }
}

fn opaque_node(win_id: &str, reason: &str, rect: Option<(i64, i64, i64, i64)>) -> Node {
    let mut attrs = vec![Attr::Pair {
        key: "reason".into(),
        value: AttrValue::Bare(reason.to_owned()),
    }];
    if let Some((x, y, w, h)) = rect {
        attrs.push(Attr::Pair {
            key: "rect".into(),
            value: AttrValue::Bare(format!("{x},{y},{w},{h}")),
        });
    }
    Node {
        role: Role::Opaque,
        id: format!("o{}", short_hash(win_id)),
        title: None,
        attrs,
        children: Vec::new(),
    }
}

fn short_hash(seed: &str) -> u32 {
    let mut hash = 0x811c9dc5u32;
    for b in seed.bytes() {
        hash ^= b as u32;
        hash = hash.wrapping_mul(0x01000193);
    }
    hash % 900 + 100
}

pub(crate) fn count_nodes(nodes: &[Node]) -> usize {
    nodes.iter().map(|n| 1 + count_nodes(&n.children)).sum()
}

/// Tier 2 pruning: keep only `keep` roles plus structural containers
/// that still carry kept content, count everything dropped in `trim`.
/// Selected and focused nodes are never dropped.
/// A node carrying the sel attribute, itself or in its subtree — selected
/// text is never cut (spec §2), whatever tier its window is fitted to.
fn carries_sel(n: &Node) -> bool {
    n.attrs
        .iter()
        .any(|attr| matches!(attr, Attr::Pair { key, .. } if key == "sel"))
        || n.children.iter().any(carries_sel)
}

fn prune_roles(nodes: &[Node], keep: &[Role], trim: &mut usize) -> Vec<Node> {
    let mut out = Vec::new();
    for n in nodes {
        let protected = n.has_flag("selected") || n.has_flag("focused") || carries_sel(n);
        if keep.contains(&n.role) || protected {
            let children = prune_roles(&n.children, keep, trim);
            out.push(Node {
                children,
                ..n.clone()
            });
        } else if is_container(n.role) {
            let children = prune_roles(&n.children, keep, trim);
            if children.is_empty() {
                *trim += 1; // the emptied container itself is cut
            } else {
                out.push(Node {
                    children,
                    ..n.clone()
                });
            }
        } else {
            *trim += 1 + count_nodes(&n.children);
        }
    }
    out
}

/// Structural roles that carry content rather than being content.
fn is_container(role: Role) -> bool {
    matches!(
        role,
        Role::Win
            | Role::Page
            | Role::Group
            | Role::List
            | Role::Table
            | Role::Row
            | Role::Menu
            | Role::Tab
    )
}

/// Tier 3 list shortening: a `list` with more than `max` children keeps
/// the first `max`, with `trim` counting the rest. Selected items are
/// never cut.
fn shorten_lists(nodes: Vec<Node>, max: usize) -> Vec<Node> {
    nodes
        .into_iter()
        .map(|mut n| {
            n.children = shorten_lists(n.children, max);
            if n.role == Role::List && n.children.len() > max {
                let total = n.children.len();
                let kept_selected = n
                    .children
                    .iter()
                    .skip(max)
                    .filter(|c| c.has_flag("selected"))
                    .count();
                n.attrs.push(Attr::Pair {
                    key: "trim".into(),
                    value: AttrValue::Bare(format!("{}", total - max - kept_selected)),
                });
                let children = std::mem::take(&mut n.children);
                let mut iter = children.into_iter();
                let mut kept: Vec<Node> = iter.by_ref().take(max).collect();
                kept.extend(iter.filter(|c| c.has_flag("selected")));
                n.children = kept;
            }
            n
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::parse;

    fn record(
        text_nodes: &str,
        covered: bool,
        minimized: bool,
        focused: bool,
    ) -> crate::service::WindowRecord {
        let nodes = match parse(text_nodes).unwrap() {
            crate::Message::Snapshot { nodes, .. } => nodes,
            _ => unreachable!(),
        };
        crate::service::WindowRecord {
            frame: crate::service::WindowFrame {
                id: "w1".into(),
                title: Some("Win".into()),
                app: Some("browser".into()),
                rect: Some((0, 0, 100, 100)),
                stacking: 0,
                focused,
                hidden: false,
                minimized,
                covered,
            },
            content: crate::service::Content::Adapter(nodes),
        }
    }

    #[test]
    fn tier1_covered_window_keeps_only_title_with_trim() {
        let rec = record(
            "@twin 1 rev=1 scope=os\npage p1\n  text t1 \"a\"\n  text t2 \"b\"\n",
            true,
            false,
            false,
        );
        let fitted = fit_window(&rec, false, &FitParams::default());
        assert!(fitted.children.is_empty(), "covered window: title only");
        assert_eq!(
            fitted.attr("trim"),
            Some(&AttrValue::Bare("3".into())),
            "p1+t1+t2 omitted"
        );
    }

    #[test]
    fn tier2_unfocused_window_keeps_only_key_roles() {
        let rec = record(
            "@twin 1 rev=1 scope=os\npage p1\n  heading h1 \"H\"\n  text t1 \"prose\"\n  button b1 \"Go\"\n  field e1 \"Name\"\n  link k1 \"Next\"\n  image i1 \"pic\"\n",
            false, false, false,
        );
        let fitted = fit_window(&rec, false, &FitParams::default());
        let roles: Vec<Role> = walk_roles(&fitted);
        assert!(roles.contains(&Role::Heading));
        assert!(roles.contains(&Role::Button));
        assert!(roles.contains(&Role::Field));
        assert!(roles.contains(&Role::Link));
        assert!(
            !roles.contains(&Role::Text),
            "prose dropped in unfocused windows"
        );
        assert!(!roles.contains(&Role::Image));
        assert_eq!(
            fitted.attr("trim"),
            Some(&AttrValue::Bare("2".into())),
            "t1 and i1 dropped, the page keeps its kept children"
        );
    }

    #[test]
    fn tier3_focused_window_keeps_everything_and_shortens_lists() {
        let mut long = String::from("@twin 1 rev=1 scope=os\nlist l1\n");
        for i in 0..20 {
            long.push_str(&format!("  item i{i} \"row {i}\"\n"));
        }
        let rec = record(&long, false, false, true);
        let fitted = fit_window(
            &rec,
            true,
            &FitParams {
                budget: 400,
                max_list: 12,
            },
        );
        let list = find_list(&fitted).unwrap();
        assert_eq!(list.children.len(), 12, "long list shortened");
        assert_eq!(list.attr("trim"), Some(&AttrValue::Bare("8".into())));
    }

    #[test]
    fn budget_escalation_never_cuts_the_focused_window() {
        let mut wins = Vec::new();
        for i in 0..5 {
            wins.push(Node {
                role: Role::Win,
                id: format!("w{i}"),
                title: Some(format!("Win {i}")),
                attrs: vec![],
                children: (0..30)
                    .map(|j| Node {
                        role: Role::Text,
                        id: format!("t{i}{j}"),
                        title: Some(format!("line {j}")),
                        attrs: vec![],
                        children: vec![],
                    })
                    .collect(),
            });
        }
        let focused: Vec<Node> = vec![Node {
            role: Role::Win,
            id: "wf".into(),
            title: Some("Focused".into()),
            attrs: vec![Attr::Bare("focused".into())],
            children: (0..10)
                .map(|j| Node {
                    role: Role::Field,
                    id: format!("ef{j}"),
                    title: Some(format!("field {j}")),
                    attrs: vec![],
                    children: vec![],
                })
                .collect(),
        }];
        wins.extend(focused);
        let before = count_nodes(&wins);
        enforce_budget(&mut wins, Some("wf"), 50);
        assert!(
            count_nodes(&wins) <= 50,
            "within budget or focused-only remains"
        );
        let wf = wins.iter().find(|w| w.id == "wf").unwrap();
        assert_eq!(wf.children.len(), 10, "the focused window is never cut");
        assert!(count_nodes(&wins) < before);
    }

    fn walk_roles(n: &Node) -> Vec<Role> {
        let mut out = vec![n.role];
        for c in &n.children {
            out.extend(walk_roles(c));
        }
        out
    }

    fn find_list(n: &Node) -> Option<&Node> {
        if n.role == Role::List {
            return Some(n);
        }
        n.children.iter().find_map(find_list)
    }

    #[test]
    fn a_selection_survives_the_unfocused_window_tier() {
        // Spec §2: "The focused element, selected text and permission
        // requests are never cut." A text element carrying sel is kept
        // even when its window is not focused and the tier would prune
        // its role.
        let mut content = Node {
            role: Role::Text,
            id: "e1".into(),
            title: Some("Dear sir,".into()),
            attrs: vec![crate::model::Attr::Pair {
                key: "sel".into(),
                value: crate::model::AttrValue::Bare("0,5".into()),
            }],
            children: vec![],
        };
        // A role that tier 2 would normally cut, to prove the sel keeps it.
        let record = crate::service::WindowRecord {
            frame: crate::service::WindowFrame {
                id: "w2".into(),
                title: Some("Editor".into()),
                app: Some("editor".into()),
                rect: Some((0, 0, 100, 100)),
                stacking: 1,
                focused: false,
                hidden: false,
                minimized: false,
                covered: false,
            },
            content: crate::service::Content::Adapter(vec![content.clone()]),
        };
        let fitted = fit_window(&record, false, &FitParams::default());
        let kept: Vec<&Node> = fitted
            .children
            .iter()
            .filter(|child| child.id == "e1")
            .collect();
        assert_eq!(
            kept.len(),
            1,
            "the selected element was cut from an unfocused window"
        );
        assert!(
            kept[0].attrs.iter().any(|attr| matches!(
                attr,
                crate::model::Attr::Pair { key, .. } if key == "sel"
            )),
            "the sel attribute itself was lost"
        );
        content.attrs.clear();
        let record = crate::service::WindowRecord {
            frame: crate::service::WindowFrame {
                id: "w2".into(),
                title: Some("Editor".into()),
                app: Some("editor".into()),
                rect: Some((0, 0, 100, 100)),
                stacking: 1,
                focused: false,
                hidden: false,
                minimized: false,
                covered: false,
            },
            content: crate::service::Content::Adapter(vec![content]),
        };
        let fitted = fit_window(&record, false, &FitParams::default());
        assert!(
            fitted.children.iter().all(|child| child.id != "e1"),
            "without a selection the tier prunes as usual"
        );
    }
}
