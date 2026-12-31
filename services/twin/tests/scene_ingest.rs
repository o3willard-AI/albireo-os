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

    // Scope: an application chat sees exactly its own window.
    let mut app_sub = Subscriber::new(Scope::App("w1".into()));
    let app_text = snapshot_text(&svc, &mut app_sub);
    assert!(app_text.contains("win w1"));
    assert!(
        !app_text.contains("win w2"),
        "app scope must not leak other windows:\n{app_text}"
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

    let mut sub = Subscriber::new(Scope::App("w2".into()));
    let text = snapshot_text(&svc, &mut sub);
    assert!(text.contains("win w2 \"Notes\""), "{text}");
    assert!(
        text.contains("opaque"),
        "undescribed content stays opaque:\n{text}"
    );
}
