//! The twin service: merges the four sources (product specification
//! "Where it comes from") into one live Twin DSL stream.
//!
//! Source precedence for a window's content, exactly per the product
//! spec table: **app adapters** (browser page structure, terminal
//! contents) win over the **AT-SPI** tree, and anything no source can
//! describe is `opaque` with a `reason` and `rect` — the goal is full
//! fidelity and honest gaps, never a guess.
//!
//! Enforced here, never by a prompt (AGENTS.md architecture limits):
//! - **Scoping by chat** — [`TwinService::render`] is the only way out,
//!   and an `app:<id>` scope carries only that window's subtree.
//! - **Pushed, not fetched** — [`TwinService::emit`] produces snapshot
//!   and delta messages; `rev` rises with every applied event.
//! - **In memory only** — no screen state is ever written to disk.
//!
//! The merge is source-agnostic: [`SourceEvent`]s feed it whether they
//! come from the simulated sources (`sim`) or the live desktop
//! (`live`, behind the `live` feature).

use crate::apply::apply_delta;
use crate::model::{Attr, AttrValue, Change, Message, Node, Role, Scope};

pub mod diff;
pub mod fit;
#[cfg(feature = "live")]
pub mod live;
#[cfg(feature = "socket")]
pub mod receive;
#[cfg(feature = "socket")]
pub mod scene;
pub mod sim;
pub mod stream;

/// The compositor layer: windows, position, stacking, focus.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WindowFrame {
    /// Service-assigned stable DSL ID (`w<N>`), kept while the window
    /// lives (rule 2).
    pub id: String,
    pub title: Option<String>,
    /// Application name (`app=`).
    pub app: Option<String>,
    /// `x,y,width,height` in screen pixels.
    pub rect: Option<(i64, i64, i64, i64)>,
    /// Stacking order, 0 = bottom.
    pub stacking: usize,
    pub focused: bool,
    /// Hidden from the AI (rule 6): appears as an ID with `hidden` and
    /// no title, no matter what the sources report.
    pub hidden: bool,
    pub minimized: bool,
    /// Fully covered by windows above it.
    pub covered: bool,
}

/// What the content sources say about one window.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Content {
    /// An app adapter owns this window (browser, terminal): the nodes
    /// are the adapter's page/terminal structure.
    Adapter(Vec<Node>),
    /// The AT-SPI accessibility tree for this window.
    A11y(Vec<Node>),
    /// Nothing could describe it: `opaque` with a reason.
    Opaque { reason: String },
}

impl Content {
    fn nodes(&self) -> &[Node] {
        match self {
            Content::Adapter(n) | Content::A11y(n) => n,
            Content::Opaque { .. } => &[],
        }
    }
}

/// One window as the service holds it: compositor frame + content.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WindowRecord {
    pub frame: WindowFrame,
    pub content: Content,
}

/// What a source reports. The service merges these into the live tree.
#[derive(Debug, Clone, PartialEq)]
pub enum SourceEvent {
    /// A window appeared or its compositor state changed.
    Window(WindowFrame),
    /// A window closed.
    WindowClosed { id: String },
    /// An app adapter delivered fresh content for its window.
    AdapterContent { window: String, nodes: Vec<Node> },
    /// AT-SPI delivered a fresh accessibility tree for a window.
    A11yContent { window: String, nodes: Vec<Node> },
    /// The OCR/vision stub: text recognized in a region, with a
    /// confidence (0..=1). Undescribed regions stay `opaque`.
    OcrText {
        window: String,
        text: String,
        conf: f32,
        rect: (i64, i64, i64, i64),
    },
    /// The element receiving input (rule 3) as the sources see it;
    /// `None` clears it. emit only names it when the element is in
    /// the rendered scope, so an application chat never sees another
    /// app's focus.
    Focus { element: Option<String> },
}

/// One subscribed chat.
#[derive(Debug, Clone)]
pub struct Subscriber {
    /// What this chat may see — enforced by the service, never the
    /// prompt.
    pub scope: Scope,
    /// The `rev` of the last message this subscriber successfully
    /// received (the delta `base` we may build on).
    last_rev: u64,
    last_tree: Vec<Node>,
    /// Set when the subscriber reports it lost state (rule 1): the
    /// next emit is a fresh snapshot.
    resync: bool,
}

impl Subscriber {
    pub fn new(scope: Scope) -> Subscriber {
        Subscriber {
            scope,
            last_rev: 0,
            last_tree: Vec::new(),
            resync: true,
        }
    }

    /// The subscriber lost its held snapshot: the next emit must be a
    /// fresh `@twin` snapshot, not a delta (rule 1).
    pub fn force_resync(&mut self) {
        self.resync = true;
    }

    /// The revision this subscriber currently holds (0 = nothing).
    pub fn held_rev(&self) -> u64 {
        self.last_rev
    }
}

/// The live twin: one merged tree per desktop, in memory only.
#[derive(Debug, Clone, Default)]
pub struct TwinService {
    /// Windows in stacking order (bottom first).
    windows: Vec<WindowRecord>,
    rev: u64,
    next_window: u64,
    /// The element receiving input (rule 3), set by sources.
    focus: Option<String>,
}

impl TwinService {
    pub fn new() -> TwinService {
        TwinService::default()
    }

    /// The current revision. Rises by at least one with every applied
    /// event batch (rule 1).
    pub fn rev(&self) -> u64 {
        self.rev
    }

    /// Applies one batch of source events and bumps the revision once.
    /// Events in a batch merge atomically.
    pub fn apply_events(&mut self, events: &[SourceEvent]) -> u64 {
        for event in events {
            self.apply_one(event);
        }
        self.rev += 1;
        self.rev
    }

    fn apply_one(&mut self, event: &SourceEvent) {
        match event {
            SourceEvent::Window(frame) => {
                match self.windows.iter_mut().find(|w| w.frame.id == frame.id) {
                    Some(record) => {
                        let keep_content = record.content.clone();
                        record.frame = frame.clone();
                        record.content = keep_content;
                    }
                    None => {
                        let mut frame = frame.clone();
                        if frame.id.is_empty() {
                            frame.id = self.alloc_window_id();
                        }
                        self.windows.push(WindowRecord {
                            frame,
                            content: Content::Opaque {
                                reason: "no-source".into(),
                            },
                        });
                    }
                }
            }
            SourceEvent::WindowClosed { id } => {
                self.windows.retain(|w| &w.frame.id != id);
            }
            SourceEvent::AdapterContent { window, nodes } => {
                if let Some(record) = self.windows.iter_mut().find(|w| &w.frame.id == window) {
                    record.content = Content::Adapter(nodes.clone());
                }
            }
            SourceEvent::A11yContent { window, nodes } => {
                if let Some(record) = self.windows.iter_mut().find(|w| &w.frame.id == window) {
                    // Adapters win over AT-SPI (source precedence).
                    if !matches!(record.content, Content::Adapter(_)) {
                        record.content = Content::A11y(nodes.clone());
                    }
                }
            }
            SourceEvent::Focus { element } => {
                self.focus = element.clone();
            }
            SourceEvent::OcrText {
                window,
                text,
                conf,
                rect,
            } => {
                if let Some(record) = self.windows.iter_mut().find(|w| &w.frame.id == window) {
                    if matches!(record.content, Content::Opaque { .. }) {
                        let node = Node {
                            role: Role::Text,
                            id: alloc_node_id(record, Role::Text),
                            title: None,
                            attrs: vec![
                                Attr::Pair {
                                    key: "src".into(),
                                    value: AttrValue::Bare("ocr".into()),
                                },
                                Attr::Pair {
                                    key: "conf".into(),
                                    value: AttrValue::Bare(format!("{:.2}", conf)),
                                },
                                Attr::Pair {
                                    key: "rect".into(),
                                    value: AttrValue::Bare(rect_string(*rect)),
                                },
                            ],
                            children: Vec::new(),
                        };
                        // OCR text becomes the node's title: it is
                        // recognized content, not an attribute.
                        let mut node = node;
                        node.title = Some(text.clone());
                        record.content = Content::A11y(vec![node]);
                    }
                }
            }
        }
        self.windows.sort_by_key(|w| w.frame.stacking);
    }

    fn alloc_window_id(&mut self) -> String {
        loop {
            self.next_window += 1;
            let id = format!("w{}", self.next_window);
            if !self.windows.iter().any(|w| w.frame.id == id) {
                return id;
            }
        }
    }

    /// Renders the scoped tree — the ONLY path screen contents take to
    /// a chat, so scoping is enforced exactly here. An `os` scope
    /// carries every open window; an `app:<id>` scope carries only that
    /// application, never another application's contents.
    pub fn render(&self, scope: &Scope) -> Vec<Node> {
        match scope {
            Scope::Os => self.windows.iter().map(|r| self.render_window(r)).collect(),
            // The app scope's key is the application id (§2's
            // `scope=app:<app_id>`): every window of that app, never
            // another application's contents.
            Scope::App(id) => self
                .windows
                .iter()
                .filter(|r| r.frame.app.as_deref() == Some(id.as_str()))
                .map(|r| self.render_window(r))
                .collect(),
        }
    }

    fn render_window(&self, record: &WindowRecord) -> Node {
        let frame = &record.frame;
        // Rule 6: a window hidden from the AI is an ID with `hidden`,
        // nothing else — title, app, content all suppressed.
        if frame.hidden {
            return Node {
                role: Role::Win,
                id: frame.id.clone(),
                title: None,
                attrs: vec![Attr::Bare("hidden".into())],
                children: Vec::new(),
            };
        }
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
                value: AttrValue::Bare(rect_string((x, y, w, h))),
            });
        }
        if frame.focused {
            attrs.push(Attr::Bare("focused".into()));
        }
        let children = match &record.content {
            Content::Adapter(nodes) | Content::A11y(nodes) => nodes.clone(),
            Content::Opaque { reason } => vec![Node {
                role: Role::Opaque,
                id: format!("o{}", short_hash(&frame.id)),
                title: None,
                attrs: vec![
                    Attr::Pair {
                        key: "reason".into(),
                        value: AttrValue::Bare(reason.clone()),
                    },
                    frame
                        .rect
                        .map(|r| Attr::Pair {
                            key: "rect".into(),
                            value: AttrValue::Bare(rect_string(r)),
                        })
                        .unwrap_or(Attr::Bare("norect".into())),
                ],
                children: Vec::new(),
            }],
        };
        Node {
            role: Role::Win,
            id: frame.id.clone(),
            title: frame.title.clone(),
            attrs,
            children,
        }
    }

    /// The current window records (stacking order), for the fit pass
    /// and diagnostics.
    pub fn records(&self) -> Vec<WindowRecord> {
        self.windows.clone()
    }

    /// Renders the scoped tree fitted to the §2 budget: covered or
    /// minimized windows keep only their title, visible unfocused
    /// windows keep headings/fields/buttons/links, the focused window
    /// keeps detail with long lists shortened. Every cut carries
    /// `trim`.
    pub fn render_fitted(&self, scope: &Scope, params: &fit::FitParams) -> Vec<Node> {
        let records: Vec<&WindowRecord> = match scope {
            Scope::Os => self.windows.iter().collect(),
            Scope::App(id) => self
                .windows
                .iter()
                .filter(|r| r.frame.app.as_deref() == Some(id.as_str()))
                .collect(),
        };
        let focused_win = self
            .windows
            .iter()
            .find(|w| w.frame.focused)
            .map(|w| w.frame.id.clone());
        // Hidden windows are rule-6 lines no matter the tier.
        let mut windows: Vec<Node> = records
            .iter()
            .map(|r| {
                if r.frame.hidden {
                    self.render_window(r)
                } else {
                    fit::fit_window(r, r.frame.focused, params)
                }
            })
            .collect();
        fit::enforce_budget(&mut windows, focused_win.as_deref(), params.budget);
        windows
    }

    /// Emits what this subscriber should receive now: a fresh
    /// `@twin` snapshot (first time, after a resync, or when the
    /// change cannot be expressed as a delta — a new root window) or
    /// an `@delta` against what it holds.
    /// The header's `focus` (rule 3): the focused element, but only
    /// when it is actually in the rendered tree — an application chat
    /// must never see another app's focus.
    fn header_focus(&self, tree: &[Node]) -> Option<String> {
        self.focus
            .as_ref()
            .filter(|id| contains_id(tree, id))
            .cloned()
    }

    pub fn emit(&self, sub: &mut Subscriber) -> Option<Message> {
        let tree = self.render(&sub.scope);
        let focus = self.header_focus(&tree);
        let snapshot = |sub: &mut Subscriber, tree: Vec<Node>, focus: Option<String>| {
            sub.last_tree = tree;
            sub.last_rev = self.rev;
            sub.resync = false;
            Some(Message::Snapshot {
                rev: self.rev,
                scope: sub.scope.clone(),
                focus,
                nodes: sub.last_tree.clone(),
            })
        };
        if sub.resync || sub.last_rev == 0 {
            return snapshot(sub, tree, focus);
        }
        let d = diff::diff(&sub.last_tree, &tree);
        if d.root_adds {
            // A new top-level window cannot be a delta `+` (it needs a
            // parent) — rule 1's escape hatch: send a fresh snapshot.
            return snapshot(sub, tree, focus);
        }
        if d.changes.is_empty() {
            return None;
        }
        let base = sub.last_rev;
        sub.last_tree = tree;
        sub.last_rev = self.rev;
        Some(Message::Delta {
            base,
            rev: self.rev,
            scope: sub.scope.clone(),
            focus,
            changes: d.changes,
        })
    }

    /// Convenience for tests and the demo: apply a delta to a tree.
    pub fn apply_delta_to(
        nodes: &mut Vec<Node>,
        changes: &[Change],
    ) -> Result<(), crate::apply::ApplyError> {
        apply_delta(nodes, changes)
    }
}

fn rect_string((x, y, w, h): (i64, i64, i64, i64)) -> String {
    format!("{x},{y},{w},{h}")
}

fn short_hash(seed: &str) -> u32 {
    // FNV-1a: a stable short discriminator for service-generated ids.
    let mut hash = 0x811c9dc5u32;
    for b in seed.bytes() {
        hash ^= b as u32;
        hash = hash.wrapping_mul(0x01000193);
    }
    hash % 900 + 100
}

fn alloc_node_id(record: &WindowRecord, role: Role) -> String {
    // Stable-ish id for service-generated nodes: role letter + hash of
    // the window id, collision-checked against the content.
    let letter = match role {
        Role::Text => 't',
        Role::Opaque => 'o',
        _ => 'x',
    };
    let base = format!("{letter}{}", short_hash(&record.frame.id));
    let taken = |id: &str| contains_id(record.content.nodes(), id);
    let mut id = base.clone();
    let mut n = 0;
    while taken(&id) {
        n += 1;
        id = format!("{base}{n}");
    }
    id
}

fn contains_id(nodes: &[Node], id: &str) -> bool {
    nodes
        .iter()
        .any(|n| n.id == id || contains_id(&n.children, id))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn focus_event_names_the_element_in_the_header() {
        let mut svc = TwinService::new();
        let frame = WindowFrame {
            id: "w1".into(),
            title: Some("A".into()),
            app: None,
            rect: None,
            stacking: 0,
            focused: true,
            hidden: false,
            minimized: false,
            covered: false,
        };
        svc.apply_events(&[
            SourceEvent::Window(frame),
            SourceEvent::A11yContent {
                window: "w1".into(),
                nodes: vec![Node {
                    role: Role::Field,
                    id: "e9".into(),
                    title: None,
                    attrs: vec![Attr::Bare("focused".into())],
                    children: vec![],
                }],
            },
            SourceEvent::Focus {
                element: Some("e9".into()),
            },
        ]);
        let mut sub = Subscriber::new(Scope::Os);
        let Message::Snapshot { focus, .. } = svc.emit(&mut sub).unwrap() else {
            panic!("expected a snapshot");
        };
        assert_eq!(
            focus.as_deref(),
            Some("e9"),
            "rule 3: the header names the focused element"
        );
    }

    #[test]
    fn focus_stays_none_when_nothing_is_focused() {
        let mut svc = TwinService::new();
        svc.apply_events(&[SourceEvent::Focus { element: None }]);
        let mut sub = Subscriber::new(Scope::Os);
        let Message::Snapshot { focus, .. } = svc.emit(&mut sub).unwrap() else {
            panic!("expected a snapshot");
        };
        assert_eq!(focus, None);
    }

    #[test]
    fn focus_is_never_leaked_across_app_scopes() {
        // The focused element lives in w2; an app chat scoped to w1
        // must not see another application's focus (rule 3 + the
        // scoping architecture limit).
        let mut svc = TwinService::new();
        for (id, app) in [("w1", "browser"), ("w2", "terminal")] {
            svc.apply_events(&[
                SourceEvent::Window(WindowFrame {
                    id: id.into(),
                    title: Some(id.into()),
                    app: Some(app.into()),
                    rect: None,
                    stacking: 0,
                    focused: id == "w2",
                    hidden: false,
                    minimized: false,
                    covered: false,
                }),
                SourceEvent::A11yContent {
                    window: id.into(),
                    nodes: vec![Node {
                        role: Role::Field,
                        id: format!("{id}e9"),
                        title: None,
                        attrs: vec![Attr::Bare("focused".into())],
                        children: vec![],
                    }],
                },
            ]);
        }
        svc.apply_events(&[SourceEvent::Focus {
            element: Some("w2e9".into()),
        }]);

        let mut browser_sub = Subscriber::new(Scope::App("browser".into()));
        let Message::Snapshot { focus, .. } = svc.emit(&mut browser_sub).unwrap() else {
            panic!()
        };
        assert_eq!(
            focus, None,
            "the browser app's scope must not name the terminal app's focused element"
        );

        let mut term_sub = Subscriber::new(Scope::App("terminal".into()));
        let Message::Snapshot { focus, .. } = svc.emit(&mut term_sub).unwrap() else {
            panic!()
        };
        assert_eq!(
            focus.as_deref(),
            Some("w2e9"),
            "the app that holds focus names it"
        );
    }

    #[test]
    fn window_ids_are_stable_across_content_changes() {
        let mut svc = TwinService::new();
        svc.apply_events(&[SourceEvent::Window(WindowFrame {
            id: String::new(),
            title: Some("A".into()),
            app: Some("browser".into()),
            rect: Some((0, 0, 100, 100)),
            stacking: 0,
            focused: false,
            hidden: false,
            minimized: false,
            covered: false,
        })]);
        let id = svc.render(&Scope::Os)[0].id.clone();
        svc.apply_events(&[SourceEvent::AdapterContent {
            window: id.clone(),
            nodes: vec![Node {
                role: Role::Button,
                id: "b1".into(),
                title: Some("Go".into()),
                attrs: vec![],
                children: vec![],
            }],
        }]);
        let tree = svc.render(&Scope::Os);
        assert_eq!(tree[0].id, id, "rule 2: the window keeps its ID");
        assert_eq!(tree[0].children[0].id, "b1");
    }

    #[test]
    fn rev_rises_with_every_batch() {
        let mut svc = TwinService::new();
        assert_eq!(svc.rev(), 0);
        svc.apply_events(&[]);
        assert_eq!(svc.rev(), 1);
        svc.apply_events(&[SourceEvent::WindowClosed { id: "w1".into() }]);
        assert_eq!(svc.rev(), 2);
    }
}
