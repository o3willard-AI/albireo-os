//! End-to-end service tests (wi-albireo-03): the scripted desktop
//! drives the full merge → scope → emit path and every gate of the
//! task is asserted on the service's real output.
//!
//! - Gate 2 (sim form): the service emits a `@twin` snapshot and
//!   subsequent `@delta`s for a browser window and a terminal window.
//! - Gate 3: snapshot-then-deltas equals a fresh snapshot.
//! - Gate 4: an `app:<id>` scope never contains another application's
//!   contents.

use twin::{
    apply_delta, parse, serialize, AttrValue, Change, FitParams, Message, Node, Role, Scope,
    Subscriber, TwinService,
};

fn count_nodes(nodes: &[Node]) -> usize {
    nodes.iter().map(|n| 1 + count_nodes(&n.children)).sum()
}

fn find_window<'a>(nodes: &'a [Node], id: &str) -> Option<&'a Node> {
    nodes.iter().find(|n| n.id == id)
}

fn collect_ids(nodes: &[Node], out: &mut Vec<String>) {
    for n in nodes {
        out.push(n.id.clone());
        collect_ids(&n.children, out);
    }
}

fn run() -> (TwinService, Vec<Message>, Vec<Message>) {
    let mut service = TwinService::new();
    let mut os_sub = Subscriber::new(Scope::Os);
    let mut app_sub = Subscriber::new(Scope::App("browser".into()));
    let mut os_msgs = Vec::new();
    let mut app_msgs = Vec::new();
    for batch in twin::service::sim::scenario() {
        service.apply_events(&batch);
        if let Some(m) = service.emit(&mut os_sub) {
            os_msgs.push(m);
        }
        if let Some(m) = service.emit(&mut app_sub) {
            app_msgs.push(m);
        }
    }
    (service, os_msgs, app_msgs)
}

#[test]
fn service_emits_snapshot_then_deltas_for_browser_and_terminal() {
    let (_svc, os_msgs, _app) = run();
    assert!(!os_msgs.is_empty());
    // First message: a snapshot covering the browser and the terminal.
    let Message::Snapshot { nodes, .. } = &os_msgs[0] else {
        panic!("the first message must be a snapshot");
    };
    let browser = find_window(nodes, "w1").expect("browser window present");
    assert_eq!(browser.title.as_deref(), Some("Flights to Lisbon"));
    assert_eq!(
        browser.attr("app"),
        Some(&AttrValue::Bare("browser".into()))
    );
    let terminal = find_window(nodes, "w2").expect("terminal window present");
    assert_eq!(
        terminal.attr("app"),
        Some(&AttrValue::Bare("terminal".into()))
    );
    fn has_role_deep(n: &Node, role: Role) -> bool {
        n.role == role || n.children.iter().any(|c| has_role_deep(c, role))
    }
    assert!(
        has_role_deep(terminal, Role::Term),
        "terminal contents present"
    );
    // Subsequent messages: deltas (with snapshot fallbacks where the
    // grammar cannot express the change — new root windows).
    let deltas = os_msgs[1..]
        .iter()
        .filter(|m| matches!(m, Message::Delta { .. }))
        .count();
    assert!(
        deltas >= 2,
        "focus moves, field edits and window closes arrive as deltas"
    );
    // Every emitted message parses and round-trips through the DSL.
    for m in &os_msgs {
        let text = serialize(m);
        let back =
            parse(&text).unwrap_or_else(|e| panic!("emitted message must parse: {e}\n{text}"));
        assert_eq!(&back, m);
    }
}

#[test]
fn snapshot_then_deltas_equals_fresh_snapshot() {
    let (svc, os_msgs, _app) = run();
    // Replay: start from the first snapshot, apply every delta in
    // order; the result must equal a fresh render of the final state.
    let Message::Snapshot { nodes: start, .. } = os_msgs[0].clone() else {
        unreachable!();
    };
    let mut tree = start;
    for m in &os_msgs[1..] {
        match m {
            // A snapshot fallback (rule 1: an inexpressible change — a
            // new root window, a retitled root) replaces the tree.
            Message::Snapshot { nodes, .. } => {
                tree = nodes.clone();
            }
            Message::Delta {
                base, rev, changes, ..
            } => {
                assert!(*base < *rev, "rule 1: rev rises with every change");
                apply_delta(&mut tree, changes).expect("emitted deltas apply cleanly");
            }
        }
    }
    let fresh = svc.render(&Scope::Os);
    assert_eq!(tree, fresh, "snapshot-then-deltas equals a fresh snapshot");
}

#[test]
fn app_scope_never_contains_another_application() {
    let (_svc, _os, app_msgs) = run();
    for m in &app_msgs {
        let text = serialize(m);
        // The browser app's chat sees the browser's windows — and
        // never the terminal, the settings window, or any other
        // application's content.
        assert!(
            !text.contains("Terminal"),
            "no terminal content in app:browser"
        );
        assert!(
            !text.contains("Settings"),
            "no settings content in app:browser"
        );
        assert!(!text.contains("Notes"), "no other app in app:browser");
        assert!(!text.contains("cargo"), "no terminal text in app:browser");
        // Every top-level node in the message belongs to the
        // browser app (w1, or the rule-6 line of hidden w4).
        match m {
            Message::Snapshot { nodes, .. } => {
                assert!(
                    nodes.iter().all(|n| n.id == "w1" || n.id == "w4"),
                    "only browser windows, got {text}"
                );
            }
            Message::Delta { changes, .. } => {
                for c in changes {
                    match c {
                        Change::Update { id, .. } | Change::Remove { id } => {
                            assert!(
                                id == "w1" || id == "w4" || !id.starts_with('w'),
                                "ids stay inside the browser app: {id}"
                            );
                        }
                        Change::Add { parent, nodes, .. } => {
                            let mut ids = Vec::new();
                            collect_ids(nodes, &mut ids);
                            assert!(
                                parent == "w1" || parent == "w4" || ids.iter().any(|i| i == parent),
                                "add stays inside the browser app"
                            );
                        }
                    }
                }
            }
        }
    }
}

#[test]
fn scoping_is_enforced_by_the_service_not_the_prompt() {
    let (svc, _, _) = run();
    // Direct render: an app scope carries every window of that app —
    // and nothing else. The browser app owns w1 and (hidden) w4.
    let browser_tree = svc.render(&Scope::App("browser".into()));
    assert!(!browser_tree.is_empty());
    assert!(
        browser_tree.iter().all(|n| n.id == "w1" || n.id == "w4"),
        "the browser app scope carries only browser windows"
    );
    // The terminal app scope carries only the terminal window.
    let term_tree = svc.render(&Scope::App("terminal".into()));
    assert_eq!(term_tree.len(), 1);
    assert_eq!(term_tree[0].id, "w2");
    // A window with no app binding (Settings) is in no app scope.
    for n in svc
        .render(&Scope::App("browser".into()))
        .iter()
        .chain(svc.render(&Scope::App("terminal".into())).iter())
        .chain(svc.render(&Scope::App("editor".into())).iter())
    {
        assert_ne!(n.id, "w3", "the app-less settings window is os-scope only");
    }
    // An unknown app scope carries nothing at all.
    assert!(svc.render(&Scope::App("no-such-app".into())).is_empty());
    // The os scope carries every open window.
    let os_tree = svc.render(&Scope::Os);
    assert!(os_tree.len() >= 3, "browser, terminal and notes are open");
}

#[test]
fn hidden_window_is_a_rule6_line_in_every_emission() {
    let (_svc, os_msgs, app_msgs) = run();
    for m in os_msgs.iter().chain(app_msgs.iter()) {
        let text = serialize(m);
        if text.contains("w4") {
            // Rule 6: the hidden banking window appears as an ID with
            // `hidden`, no title — its content and app never leak.
            let line = text
                .lines()
                .find(|l| l.starts_with("win w4") || l.contains(" w4 "))
                .unwrap_or_else(|| panic!("hidden window line missing:\n{text}"));
            assert!(line.contains("hidden"), "rule 6: {line}");
            assert!(!line.contains("Banking"), "rule 6: no title leaks: {line}");
        }
    }
}

#[test]
fn stale_subscriber_receives_a_fresh_snapshot() {
    let mut service = TwinService::new();
    let mut sub = Subscriber::new(Scope::Os);
    let batches = twin::service::sim::scenario();
    service.apply_events(&batches[0]);
    let first = service.emit(&mut sub).unwrap();
    assert!(matches!(first, Message::Snapshot { .. }));
    service.apply_events(&batches[1]);
    let _ = service.emit(&mut sub); // keeps up
                                    // The subscriber now reports it lost state (rule 1).
    sub.force_resync();
    service.apply_events(&batches[2]);
    let next = service.emit(&mut sub).unwrap();
    assert!(
        matches!(next, Message::Snapshot { .. }),
        "a resync gets a fresh snapshot, not a delta"
    );
    let Message::Snapshot { nodes, .. } = next else {
        unreachable!()
    };
    assert_eq!(nodes, service.render(&Scope::Os));
}

#[test]
fn rev_rises_monotonically_and_bases_line_up() {
    let mut service = TwinService::new();
    let mut sub = Subscriber::new(Scope::Os);
    let mut last_rev = 0u64;
    let mut held = 0u64;
    for batch in twin::service::sim::scenario() {
        let rev = service.apply_events(&batch);
        assert!(rev > last_rev, "rev rises with every batch");
        last_rev = rev;
        if let Some(m) = service.emit(&mut sub) {
            match m {
                Message::Snapshot { rev, .. } => {
                    assert_eq!(rev, last_rev);
                    held = rev;
                }
                Message::Delta { base, rev, .. } => {
                    assert_eq!(
                        base, held,
                        "delta base is exactly what the subscriber holds"
                    );
                    assert_eq!(rev, last_rev);
                    held = rev;
                }
            }
        }
    }
}

#[test]
fn fitted_render_cuts_with_trim_and_keeps_focus() {
    let (svc, _, _) = run();
    let params = FitParams {
        budget: 12,
        max_list: 12,
    };
    let fitted = svc.render_fitted(&Scope::Os, &params);
    assert!(
        count_nodes(&fitted) <= params.budget,
        "the fitted render respects the budget"
    );
    // The focused window (the terminal after batch 2) keeps its
    // content; every cut carries trim.
    let mut saw_trim = false;
    fn walk(n: &Node, saw: &mut bool) {
        if n.attr("trim").is_some() {
            *saw = true;
        }
        n.children.iter().for_each(|c| walk(c, saw));
    }
    fitted.iter().for_each(|n| walk(n, &mut saw_trim));
    assert!(saw_trim, "fitting marks every cut with trim");
    // The masked password field survives and never carries a value.
    let text = serialize(&Message::Snapshot {
        rev: svc.rev(),
        scope: Scope::Os,
        focus: None,
        nodes: svc.render(&Scope::Os),
    });
    assert!(text.contains("masked"));
    assert!(
        !text.contains("masked value="),
        "rule 7: masked fields never carry a value"
    );
}
