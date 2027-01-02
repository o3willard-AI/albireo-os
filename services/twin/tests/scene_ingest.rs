// wi-desktop-03, gate 4: given a compositor scene, the twin renders
// `win` nodes carrying real `rect` + `stacking` + `focused` +
// `scope=app:<app_id>` — and moving/raising a window in the scene
// is reflected in the twin's snapshot.

use twin::service::{
    scene::{SceneError, SceneRecord},
    Subscriber, TwinService,
};
use twin::{Message, Node, Role, Scope, SourceEvent, WindowFrame};

const SCENE_JSON: &str = r#"{
  "schema": "albireo.desktop.scene/1",
  "source": "compositor",
  "output": { "name": "winit", "size": [1024, 768], "scale": 1, "taskbar_h": 48 },
  "toplevels": [
    {
      "id": "w1",
      "app_id": "zenity",
      "title": "Flights to Lisbon",
      "rect": [48, 48, 520, 380],
      "stacking": 0,
      "focused": false,
      "scope": "app:zenity"
    },
    {
      "id": "w2",
      "app_id": "zenity",
      "title": "Notes",
      "rect": [100, 100, 300, 200],
      "stacking": 1,
      "focused": true,
      "scope": "app:zenity"
    },
    {
      "id": "chat",
      "app_id": "os.albireo.chat",
      "title": "Chat",
      "rect": [232, 160, 560, 400],
      "stacking": 3,
      "focused": false,
      "scope": "app:os.albireo.chat"
    }
  ],
  "dsl": [
    "win w1 \"Flights to Lisbon\" app=zenity rect=48,48,520,380 unfocused scope=app:zenity;"
  ]
}"#;

fn snapshot_text(svc: &TwinService, sub: &mut Subscriber) -> String {
    let msg = svc.emit(sub).expect("emit");
    let Message::Snapshot { nodes, .. } = msg else {
        panic!("expected snapshot");
    };
    twin::serialize_nodes(&nodes)
}

#[test]
fn scene_parses_strictly() {
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    assert_eq!(record.schema, "albireo.desktop.scene/1");
    assert_eq!(record.toplevels.len(), 3);
    assert_eq!(record.toplevels[0].rect, [48, 48, 520, 380]);
}

#[test]
fn unknown_fields_are_rejected() {
    let bad = SCENE_JSON.replace(
        "\"taskbar_h\": 48",
        "\"taskbar_h\": 48, \"screenshot\": \"no\"",
    );
    assert!(matches!(
        SceneRecord::parse(&bad),
        Err(SceneError::Parse(_))
    ));
}

#[test]
fn wrong_schema_is_rejected() {
    let bad = SCENE_JSON.replace("albireo.desktop.scene/1", "albireo.desktop.scene/2");
    let err = SceneRecord::parse(&bad);
    assert!(matches!(err, Err(SceneError::Schema(_))));
}

#[test]
fn windows_carry_rect_stacking_focus_and_scope() {
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    let mut svc = TwinService::new();
    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);

    // Rect, app and focus — straight from the scene.
    assert!(
        text.contains("win w1 \"Flights to Lisbon\" app=zenity rect=48,48,520,380"),
        "{text}"
    );
    assert!(
        text.contains("win w2 \"Notes\" app=zenity rect=100,100,300,200 focused"),
        "{text}"
    );
    assert!(
        text.contains("win chat \"Chat\" app=os.albireo.chat"),
        "{text}"
    );

    // Stacking: the scene's order is the render order (w1 before w2
    // before chat).
    let w1 = text.find("win w1").unwrap();
    let w2 = text.find("win w2").unwrap();
    let chat = text.find("win chat").unwrap();
    assert!(
        w1 < w2 && w2 < chat,
        "stacking order must be w1, w2, chat:\n{text}"
    );

    // Scope: an application chat is keyed by the APP — both zenity
    // windows are the zenity app's chat, and another app's window
    // never leaks in.
    let mut z_sub = Subscriber::new(Scope::App("zenity".into()));
    let z_text = snapshot_text(&svc, &mut z_sub);
    assert!(
        z_text.contains("win w1") && z_text.contains("win w2"),
        "{z_text}"
    );
    assert!(
        !z_text.contains("win chat"),
        "the app chat must not leak another app's window:\n{z_text}"
    );
    let mut chat_sub = Subscriber::new(Scope::App("os.albireo.chat".into()));
    let chat_text = snapshot_text(&svc, &mut chat_sub);
    assert!(chat_text.contains("win chat"), "{chat_text}");
    assert!(
        !chat_text.contains("win w1"),
        "the chat app's scope must not leak zenity's windows:\n{chat_text}"
    );
}

#[test]
fn moving_a_window_moves_the_rect() {
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    let mut svc = TwinService::new();
    svc.apply_scene(&record);

    // The same scene with w1 moved.
    let moved = SCENE_JSON.replace("[48, 48, 520, 380]", "[200, 300, 520, 380]");
    let moved = SceneRecord::parse(&moved).unwrap();
    svc.apply_scene(&moved);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    assert!(
        text.contains("rect=200,300,520,380"),
        "moved rect must show:\n{text}"
    );
    assert!(
        !text.contains("rect=48,48"),
        "old rect must be gone:\n{text}"
    );
}

#[test]
fn raising_a_window_restacks_and_moves_focus() {
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    let mut svc = TwinService::new();
    svc.apply_scene(&record);

    // w1 raised above w2: stacking swaps, focus follows.
    let raised = SCENE_JSON
        .replace(
            "\"rect\": [48, 48, 520, 380],\n      \"stacking\": 0,\n      \"focused\": false",
            "\"rect\": [48, 48, 520, 380],\n      \"stacking\": 2,\n      \"focused\": true",
        )
        .replace(
            "\"rect\": [100, 100, 300, 200],\n      \"stacking\": 1,\n      \"focused\": true",
            "\"rect\": [100, 100, 300, 200],\n      \"stacking\": 1,\n      \"focused\": false",
        );
    let raised = SceneRecord::parse(&raised).unwrap();
    svc.apply_scene(&raised);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    // w1 is focused now, w2 is not.
    assert!(
        text.contains("win w1 \"Flights to Lisbon\" app=zenity rect=48,48,520,380 focused"),
        "{text}"
    );
    assert!(
        text.contains("win w2 \"Notes\" app=zenity rect=100,100,300,200\n"),
        "w2 must render without the focused attr:\n{text}"
    );
    // w2 renders before w1 (stacking 1 < 2).
    let w1 = text.find("win w1").unwrap();
    let w2 = text.find("win w2").unwrap();
    assert!(w2 < w1, "raised w1 must render after w2:\n{text}");
}

#[test]
fn a11y_content_binds_to_scene_windows_by_title() {
    // The AT-SPI walk created its own window (hashed id) with the
    // a11y content for "Flights to Lisbon". The scene must adopt
    // that content under the compositor's id and drop the a11y
    // record so the window is not rendered twice.
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    let mut svc = TwinService::new();

    use twin::Attr;
    svc.apply_events(&[
        SourceEvent::Window(WindowFrame {
            id: "e891".into(),
            title: Some("Flights to Lisbon".into()),
            app: Some("zenity".into()),
            rect: None,
            stacking: 0,
            focused: false,
            hidden: false,
            minimized: false,
            covered: false,
        }),
        SourceEvent::A11yContent {
            window: "e891".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e5".into(),
                title: Some("OK".into()),
                attrs: vec![Attr::Bare("focused".into())],
                children: vec![],
            }],
        },
    ]);

    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    assert!(text.contains("win w1"), "scene window w1:\n{text}");
    assert!(
        text.contains("button e5 \"OK\""),
        "a11y content survives the merge:\n{text}"
    );
    assert!(
        !text.contains("e891"),
        "the a11y geometry-only record must be dropped:\n{text}"
    );
    let w1 = text.find("win w1").unwrap();
    let button = text.find("button e5").unwrap();
    assert!(w1 < button, "content nests under its scene window:\n{text}");
}

#[test]
fn a_scene_without_a_match_leaves_content_fresh() {
    // The scene names a window no source described: it renders as a
    // win with `opaque` content and the honest reason.
    let record = SceneRecord::parse(SCENE_JSON).unwrap();
    let mut svc = TwinService::new();
    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::App("zenity".into()));
    let text = snapshot_text(&svc, &mut sub);
    assert!(text.contains("win w2 \"Notes\""), "{text}");
    assert!(
        text.contains("opaque"),
        "undescribed content stays opaque:\n{text}"
    );
}

// --------------------------------------------------------------------
// wi-desktop-04 gates: the per-chat Chat ID binding and the
// content-binding fix.
// --------------------------------------------------------------------

const TWO_APPS_SCENE: &str = r#"{
  "schema": "albireo.desktop.scene/1",
  "source": "compositor",
  "output": { "name": "winit", "size": [1024, 768], "scale": 1, "taskbar_h": 48 },
  "toplevels": [
    { "id": "w1", "app_id": "zenity", "title": "Dialog", "rect": [10, 10, 200, 100], "stacking": 0, "focused": false, "scope": "app:zenity" },
    { "id": "w2", "app_id": "org.gnome.TextEditor", "title": "Diary", "rect": [20, 20, 300, 200], "stacking": 1, "focused": true, "scope": "app:org.gnome.TextEditor" }
  ]
}"#;

#[test]
fn an_app_chat_receives_only_its_apps_windows_and_content() {
    // The architecture limit, proven end to end: a subscriber scoped
    // to one application chat receives that app's windows and never
    // another application's contents.
    let mut svc = TwinService::new();
    // The a11y source described both apps' content.
    svc.apply_events(&[
        SourceEvent::Window(WindowFrame {
            id: "a100".into(),
            title: Some("Dialog".into()),
            app: Some("zenity".into()),
            rect: None,
            stacking: 0,
            focused: false,
            hidden: false,
            minimized: false,
            covered: false,
        }),
        SourceEvent::A11yContent {
            window: "a100".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "z9".into(),
                title: Some("Open portal".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
        SourceEvent::Window(WindowFrame {
            id: "a200".into(),
            title: Some("Diary".into()),
            app: Some("org.gnome.TextEditor".into()),
            rect: None,
            stacking: 1,
            focused: false,
            hidden: false,
            minimized: false,
            covered: false,
        }),
        SourceEvent::A11yContent {
            window: "a200".into(),
            nodes: vec![Node {
                role: Role::Field,
                id: "t7".into(),
                title: Some("secret-diary-field".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
    ]);
    let record = SceneRecord::parse(TWO_APPS_SCENE).unwrap();
    svc.apply_scene(&record);

    // The zenity chat: zenity's window with zenity's content only.
    let mut z_sub = Subscriber::new(Scope::App("zenity".into()));
    let z_text = snapshot_text(&svc, &mut z_sub);
    assert!(z_text.contains("win w1"), "{z_text}");
    assert!(z_text.contains("button z9 \"Open portal\""), "{z_text}");
    assert!(
        !z_text.contains("Diary")
            && !z_text.contains("secret-diary-field")
            && !z_text.contains("win w2"),
        "the zenity chat must never see the editor's window or content:\n{z_text}"
    );

    // The editor chat: the editor's window and content only.
    let mut e_sub = Subscriber::new(Scope::App("org.gnome.TextEditor".into()));
    let e_text = snapshot_text(&svc, &mut e_sub);
    assert!(
        e_text.contains("win w2") && e_text.contains("field t7"),
        "{e_text}"
    );
    assert!(
        !e_text.contains("Open portal") && !e_text.contains("win w1"),
        "the editor chat must never see zenity's window or content:\n{e_text}"
    );
}

const SAME_TITLE_SCENE: &str = r#"{
  "schema": "albireo.desktop.scene/1",
  "source": "compositor",
  "output": { "name": "winit", "size": [1024, 768], "scale": 1, "taskbar_h": 48 },
  "toplevels": [
    { "id": "w1", "app_id": "zenity", "title": "Confirm", "rect": [10, 10, 200, 100], "stacking": 0, "focused": false, "scope": "app:zenity" },
    { "id": "w2", "app_id": "zenity", "title": "Confirm", "rect": [40, 40, 200, 100], "stacking": 1, "focused": true, "scope": "app:zenity" }
  ]
}"#;

#[test]
fn two_same_titled_same_app_windows_each_keep_their_own_content() {
    // The wi-desktop-03 bug: content joined scene geometry by
    // TITLE, so two same-titled windows of one app misbound — and
    // the LIVE run proved order-pairing guesses wrong too (the
    // registry registers in its own order, not map order). Binding
    // is now by (app, title), duplicates disambiguated by the
    // compositor's focus truth paired with the a11y ACTIVE bit —
    // and when even focus cannot tell them apart, the binding
    // refuses instead of guessing (see the refusal test below).
    let mut svc = TwinService::new();
    let frame = |id: &str, focused: bool| WindowFrame {
        id: id.into(),
        title: Some("Confirm".into()),
        app: Some("zenity".into()),
        rect: None,
        stacking: 0,
        focused,
        hidden: false,
        minimized: false,
        covered: false,
    };
    // The a11y source registered the two windows, each with
    // DIFFERENT content — and only the ACTIVE one carries the
    // focused bit (the a11y ACTIVE state).
    svc.apply_events(&[
        SourceEvent::Window(frame("a1", false)),
        SourceEvent::A11yContent {
            window: "a1".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "ok1".into(),
                title: Some("Delete file".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
        SourceEvent::Window(frame("a2", true)),
        SourceEvent::A11yContent {
            window: "a2".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "ok2".into(),
                title: Some("Keep file".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
    ]);

    let record = SceneRecord::parse(SAME_TITLE_SCENE).unwrap();
    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    // w1 (mapped first) carries the FIRST registered content; w2 the
    // second — not both showing the first window's content.
    let w1 = text.find("win w1").unwrap();
    let ok1 = text
        .find("button ok1 \"Delete file\"")
        .expect("ok1 content");
    let w2 = text.find("win w2").unwrap();
    let ok2 = text.find("button ok2 \"Keep file\"").expect("ok2 content");
    assert!(
        w1 < ok1 && ok1 < w2 && ok2 > w2,
        "each window nests its own content:\n{text}"
    );
    assert!(
        text.matches("button ok").count() == 2 && ok1 != ok2,
        "both contents present exactly once:\n{text}"
    );

    // Stability: raise w1 above w2 — the scene changes, the contents
    // must NOT follow the stacking swap (they stay with their ids).
    let raised = SAME_TITLE_SCENE
        .replace(
            "\"stacking\": 0, \"focused\": false",
            "\"stacking\": 5, \"focused\": true",
        )
        .replace(
            "\"stacking\": 1, \"focused\": true",
            "\"stacking\": 1, \"focused\": false",
        );
    let raised = SceneRecord::parse(&raised).unwrap();
    svc.apply_scene(&raised);

    let mut sub2 = Subscriber::new(Scope::Os);
    let text2 = snapshot_text(&svc, &mut sub2);
    let w1b = text2.find("win w1").unwrap();
    let ok1b = text2.find("button ok1 \"Delete file\"").unwrap();
    let w2b = text2.find("win w2").unwrap();
    let ok2b = text2.find("button ok2 \"Keep file\"").unwrap();
    assert!(
        (w1b < ok1b && ok1b < w2b) || (w2b < ok2b && ok2b < w1b),
        "content still nests under its window after the raise:\n{text2}"
    );
    // The raise swapped stacking, not content: w1 still nests ok1
    // ("Delete file") and w2 still nests ok2 ("Keep file") — each
    // window kept its own content through the geometry change.
    assert!(
        text2.contains("button ok1 \"Delete file\"") && text2.contains("button ok2 \"Keep file\""),
        "both windows keep their own distinct content after the raise:\n{text2}"
    );
}

#[test]
fn an_ambiguous_pair_without_a_focus_signal_is_refused_not_guessed() {
    // Two same-titled same-app windows where even focus cannot
    // tell them apart: the binding must refuse (opaque, named
    // reason) — never a silent misbind.
    let mut svc = TwinService::new();
    let frame = |id: &str| WindowFrame {
        id: id.into(),
        title: Some("Confirm".into()),
        app: Some("zenity".into()),
        rect: None,
        stacking: 0,
        focused: false,
        hidden: false,
        minimized: false,
        covered: false,
    };
    for (id, label) in [("a1", "First"), ("a2", "Second")] {
        svc.apply_events(&[
            SourceEvent::Window(frame(id)),
            SourceEvent::A11yContent {
                window: id.into(),
                nodes: vec![Node {
                    role: Role::Button,
                    id: format!("{id}b"),
                    title: Some(label.into()),
                    attrs: vec![],
                    children: vec![],
                }],
            },
        ]);
    }
    // Both scene windows unfocused: no signal can pair them.
    let unfocused = SAME_TITLE_SCENE.replace("\"focused\": true", "\"focused\": false");
    let record = SceneRecord::parse(&unfocused).unwrap();
    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    assert!(
        !text.contains("First") && !text.contains("Second"),
        "no guessed content leaks:\n{text}"
    );
    assert_eq!(
        text.matches("content-binding-ambiguous").count(),
        2,
        "both windows honestly refuse:\n{text}"
    );

    // Recovery: the user focuses one window. The a11y source's next
    // poll re-describes both windows with the NEW focus (the ACTIVE
    // bit follows the compositor's focus), and the scene carries the
    // same truth — the refused windows re-bind correctly.
    let frame_focused = |id: &str, focused: bool| WindowFrame {
        id: id.into(),
        title: Some("Confirm".into()),
        app: Some("zenity".into()),
        rect: None,
        stacking: 0,
        focused,
        hidden: false,
        minimized: false,
        covered: false,
    };
    for (id, label, focused) in [("a1", "First", false), ("a2", "Second", true)] {
        svc.apply_events(&[
            SourceEvent::Window(frame_focused(id, focused)),
            SourceEvent::A11yContent {
                window: id.into(),
                nodes: vec![Node {
                    role: Role::Button,
                    id: format!("{id}b"),
                    title: Some(label.into()),
                    attrs: vec![],
                    children: vec![],
                }],
            },
        ]);
    }
    let focused = SceneRecord::parse(SAME_TITLE_SCENE).unwrap();
    svc.apply_scene(&focused);
    let mut sub2 = Subscriber::new(Scope::Os);
    let text2 = snapshot_text(&svc, &mut sub2);
    assert!(
        text2.contains("First") && text2.contains("Second"),
        "focus disambiguates and both re-bind:\n{text2}"
    );
    let w1 = text2.find("win w1").unwrap();
    let w2 = text2.find("win w2").unwrap();
    let first = text2.find("button a1b \"First\"").unwrap();
    let second = text2.find("button a2b \"Second\"").unwrap();
    assert!(
        w1 < first && first < w2 && second > w2,
        "each nests its own:\n{text2}"
    );
}

// --------------------------------------------------------------------
// wi-desktop-16: bind content across the app-identity mismatch.
// The scene names the app by its Wayland id (org.gtk.Demo4); AT-SPI
// names it by its process name (gtk4-demo). The exact (app, title)
// match stays primary; a UNIQUE title may reconcile them; a shared
// title still refuses.
// --------------------------------------------------------------------

const MISMATCH_SCENE: &str = r#"{
  "schema": "albireo.desktop.scene/1",
  "source": "compositor",
  "output": { "name": "winit", "size": [1024, 768], "scale": 1, "taskbar_h": 48 },
  "toplevels": [
    { "id": "w1", "app_id": "org.gtk.Demo4", "title": "GTK Demo", "rect": [512, 360, 800, 600], "stacking": 0, "focused": true, "scope": "app:org.gtk.Demo4" }
  ]
}"#;

fn proc_frame(id: &str, title: &str, app: &str) -> WindowFrame {
    WindowFrame {
        id: id.into(),
        title: Some(title.into()),
        app: Some(app.into()),
        rect: None,
        stacking: 0,
        focused: false,
        hidden: false,
        minimized: false,
        covered: false,
    }
}

#[test]
fn a_unique_title_binds_across_the_app_identity_mismatch() {
    // The live bring-up's exact case: the scene says
    // org.gtk.Demo4, the a11y source says gtk4-demo, the title
    // "GTK Demo" matches — and is unique — so it reconciles them.
    let record = SceneRecord::parse(MISMATCH_SCENE).unwrap();
    let mut svc = TwinService::new();
    svc.apply_events(&[
        SourceEvent::Window(proc_frame("a300", "GTK Demo", "gtk4-demo")),
        SourceEvent::A11yContent {
            window: "a300".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e5".into(),
                title: Some("Aspect Frame".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
    ]);

    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::App("org.gtk.Demo4".into()));
    let text = snapshot_text(&svc, &mut sub);
    assert!(
        text.contains("win w1 \"GTK Demo\" app=org.gtk.Demo4"),
        "the scene window renders:\n{text}"
    );
    assert!(
        text.contains("button e5 \"Aspect Frame\""),
        "the a11y content binds across the app mismatch:\n{text}"
    );
    assert!(
        !text.contains("a300"),
        "the a11y geometry-only record is dropped, not rendered twice:\n{text}"
    );
}

#[test]
fn a_shared_title_across_apps_still_refuses_the_fallback() {
    // Two apps each showing "Untitled": the title is NOT unique, so
    // the fallback must not fire — both windows refuse honestly
    // (content-binding-ambiguous), never guess.
    let scene = MISMATCH_SCENE
        .replace("GTK Demo", "Untitled")
        .replace("org.gtk.Demo4", "org.example.One");
    let record = SceneRecord::parse(&scene).unwrap();
    let mut svc = TwinService::new();
    svc.apply_events(&[
        SourceEvent::Window(proc_frame("a300", "Untitled", "proc-one")),
        SourceEvent::A11yContent {
            window: "a300".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e5".into(),
                title: Some("First content".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
        SourceEvent::Window(proc_frame("a400", "Untitled", "proc-two")),
        SourceEvent::A11yContent {
            window: "a400".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e6".into(),
                title: Some("Second content".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
    ]);

    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::Os);
    let text = snapshot_text(&svc, &mut sub);
    assert!(
        !text.contains("First content") && !text.contains("Second content"),
        "no guessed content leaks:\n{text}"
    );
    assert!(
        text.contains("reason=content-binding-ambiguous"),
        "the refusal is the honest ambiguous one, not no-source:\n{text}"
    );
    assert!(
        !text.contains("no-content-source"),
        "a title match exists, so no-content-source would be a lie:\n{text}"
    );
}

#[test]
fn the_exact_app_and_title_match_wins_over_the_title_only_fallback() {
    // Both an exact (app, title) candidate and a same-title
    // different-app candidate exist: the exact match must win, not
    // whichever title match comes first.
    let scene = MISMATCH_SCENE.replace("zenity", "x"); // keep shape
    let scene = scene
        .replace("org.gtk.Demo4", "zenity")
        .replace("GTK Demo", "Dialog");
    let record = SceneRecord::parse(&scene).unwrap();
    let mut svc = TwinService::new();
    // Registry order: the WRONG (title-only) candidate first.
    svc.apply_events(&[
        SourceEvent::Window(proc_frame("a500", "Dialog", "some-other-proc")),
        SourceEvent::A11yContent {
            window: "a500".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e9".into(),
                title: Some("WRONG".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
        SourceEvent::Window(proc_frame("a600", "Dialog", "zenity")),
        SourceEvent::A11yContent {
            window: "a600".into(),
            nodes: vec![Node {
                role: Role::Button,
                id: "e7".into(),
                title: Some("RIGHT".into()),
                attrs: vec![],
                children: vec![],
            }],
        },
    ]);

    svc.apply_scene(&record);

    let mut sub = Subscriber::new(Scope::App("zenity".into()));
    let text = snapshot_text(&svc, &mut sub);
    assert!(
        text.contains("RIGHT"),
        "the exact (app, title) match wins:\n{text}"
    );
    assert!(
        !text.contains("WRONG"),
        "the title-only candidate must not steal the binding:\n{text}"
    );
}
