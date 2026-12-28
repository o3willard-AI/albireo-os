//! Scriptable simulated sources: the same [`SourceEvent`] stream a live
//! desktop produces, without needing a session. This is what the
//! end-to-end tests and the `twin-service --sim` demo run — it drives
//! the exact merge, scoping, fit and emit code paths the live sources
//! feed.

use crate::model::{Attr, AttrValue, Node, Role};
use crate::service::{SourceEvent, WindowFrame};

fn node(role: Role, id: &str, title: Option<&str>, attrs: Vec<Attr>) -> Node {
    Node {
        role,
        id: id.into(),
        title: title.map(Into::into),
        attrs,
        children: Vec::new(),
    }
}

fn frame(
    id: &str,
    title: Option<&str>,
    app: Option<&str>,
    stacking: usize,
    focused: bool,
    hidden: bool,
) -> WindowFrame {
    WindowFrame {
        id: id.into(),
        title: title.map(Into::into),
        app: app.map(Into::into),
        rect: Some((0, 0, 1400, 900)),
        stacking,
        focused,
        hidden,
        minimized: false,
        covered: false,
    }
}

fn browser_page(depart: &str) -> Vec<Node> {
    let mut page = node(
        Role::Page,
        "p1",
        None,
        vec![
            Attr::Pair {
                key: "src".into(),
                value: AttrValue::Bare("adapter".into()),
            },
            Attr::Pair {
                key: "trust".into(),
                value: AttrValue::Bare("untrusted".into()),
            },
        ],
    );
    page.children = vec![
        node(Role::Heading, "h1", Some("Flights to Lisbon"), vec![]),
        node(
            Role::Field,
            "e1",
            Some("Depart"),
            vec![Attr::Pair {
                key: "value".into(),
                value: AttrValue::Str(depart.into()),
            }],
        ),
        node(
            Role::Field,
            "e2",
            Some("Return"),
            vec![Attr::Pair {
                key: "value".into(),
                value: AttrValue::Str("19 Mar".into()),
            }],
        ),
        node(
            Role::Field,
            "e3",
            Some("Password"),
            vec![Attr::Bare("masked".into())],
        ),
        node(Role::Button, "b1", Some("Search flights"), vec![]),
        node(Role::Link, "k1", Some("Advanced options"), vec![]),
    ];
    vec![page]
}

fn terminal_page(lines: &[&str]) -> Vec<Node> {
    let mut page = node(
        Role::Page,
        "q1",
        None,
        vec![Attr::Pair {
            key: "src".into(),
            value: AttrValue::Bare("adapter".into()),
        }],
    );
    let mut children: Vec<Node> = lines
        .iter()
        .enumerate()
        .map(|(i, line)| node(Role::Term, &format!("r{}", i + 1), Some(line), vec![]))
        .collect();
    children.push(node(
        Role::Field,
        "e9",
        None,
        vec![Attr::Bare("focused".into())],
    ));
    page.children = children;
    vec![page]
}

fn settings_tree(volume: u32) -> Vec<Node> {
    let mut page = node(
        Role::Page,
        "s1",
        None,
        vec![Attr::Pair {
            key: "src".into(),
            value: AttrValue::Bare("a11y".into()),
        }],
    );
    page.children = vec![
        node(Role::Heading, "h2", Some("Sound"), vec![]),
        node(
            Role::Check,
            "c1",
            Some("Volume"),
            vec![
                Attr::Pair {
                    key: "value".into(),
                    value: AttrValue::Bare(format!("{volume}")),
                },
                Attr::Bare("checked".into()),
            ],
        ),
        node(
            Role::Choice,
            "d1",
            Some("Output device"),
            vec![Attr::Pair {
                key: "sel".into(),
                value: AttrValue::Bare("0,1".into()),
            }],
        ),
    ];
    vec![page]
}

/// The scripted desktop: a browser window, a terminal window, an
/// AT-SPI-only settings window, a hidden window — then live changes.
/// Every batch is one "screen changed" moment.
pub fn scenario() -> Vec<Vec<SourceEvent>> {
    vec![
        // Batch 1: initial desktop. Browser focused, terminal visible,
        // settings visible, one window hidden from the AI.
        vec![
            SourceEvent::Window(frame(
                "w1",
                Some("Flights to Lisbon"),
                Some("browser"),
                0,
                true,
                false,
            )),
            SourceEvent::Window(frame(
                "w2",
                Some("Terminal"),
                Some("terminal"),
                1,
                false,
                false,
            )),
            SourceEvent::Window(frame("w3", Some("Settings"), None, 2, false, false)),
            SourceEvent::Window(frame(
                "w4",
                Some("Banking"),
                Some("browser"),
                3,
                false,
                true,
            )),
            SourceEvent::AdapterContent {
                window: "w1".into(),
                nodes: browser_page("12 Mar"),
            },
            SourceEvent::AdapterContent {
                window: "w2".into(),
                nodes: terminal_page(&["$ cargo test", "test result: ok. 49 passed"]),
            },
            SourceEvent::A11yContent {
                window: "w3".into(),
                nodes: settings_tree(60),
            },
        ],
        // Batch 2: focus moves to the terminal; a new output line
        // arrives; the browser field gains the focused flag's context.
        vec![
            SourceEvent::Window(frame(
                "w1",
                Some("Flights to Lisbon"),
                Some("browser"),
                0,
                false,
                false,
            )),
            SourceEvent::Window(frame(
                "w2",
                Some("Terminal"),
                Some("terminal"),
                1,
                true,
                false,
            )),
            SourceEvent::AdapterContent {
                window: "w2".into(),
                nodes: terminal_page(&[
                    "$ cargo test",
                    "test result: ok. 49 passed",
                    "$ cargo build --release",
                ]),
            },
        ],
        // Batch 3: the user types a new departure date in the browser;
        // the settings volume changes (AT-SPI update).
        vec![
            SourceEvent::AdapterContent {
                window: "w1".into(),
                nodes: browser_page("14 Mar"),
            },
            SourceEvent::A11yContent {
                window: "w3".into(),
                nodes: settings_tree(80),
            },
        ],
        // Batch 4: the OCR stub recognizes text in the settings window
        // area; a new window opens (root add — snapshot territory).
        vec![
            SourceEvent::OcrText {
                window: "w3".into(),
                text: "Volume slider label".into(),
                conf: 0.9,
                rect: (100, 200, 300, 40),
            },
            SourceEvent::Window(frame("w5", Some("Notes"), Some("editor"), 4, false, false)),
        ],
        // Batch 5: the settings window closes; the browser retitles
        // (root title change — snapshot territory again).
        vec![
            SourceEvent::WindowClosed { id: "w3".into() },
            SourceEvent::Window(frame(
                "w1",
                Some("Lisbon — 212 results"),
                Some("browser"),
                0,
                false,
                false,
            )),
        ],
        // Batch 6: the hidden banking window stays hidden (rule 6) and
        // the terminal scrolls: old lines counted in `more`.
        vec![SourceEvent::AdapterContent {
            window: "w2".into(),
            nodes: {
                let mut page = node(
                    Role::Page,
                    "q1",
                    None,
                    vec![
                        Attr::Pair {
                            key: "src".into(),
                            value: AttrValue::Bare("adapter".into()),
                        },
                        Attr::Pair {
                            key: "more".into(),
                            value: AttrValue::Bare("240,0".into()),
                        },
                    ],
                );
                page.children = vec![
                    node(Role::Term, "r1", Some("test result: ok. 49 passed"), vec![]),
                    node(Role::Term, "r2", Some("$ "), vec![]),
                    node(Role::Field, "e9", None, vec![Attr::Bare("focused".into())]),
                ];
                vec![page]
            },
        }],
    ]
}
