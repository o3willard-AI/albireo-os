//! Setups (wi-desktop-10) — a named arrangement of windows, saved from
//! the compositor's own state and started again later.
//!
//! A setup is *geometry*, not content: it records which apps were open,
//! where each window sat and which one had focus. Starting a setup is
//! therefore an arrangement, not a restore of anybody's unsaved work —
//! the apps are opened fresh at the recorded rectangles.
//!
//! Everything in this module is plain data and plain arithmetic, so a
//! test can save a setup, start it, and check the arrangement without a
//! Wayland session. `state.rs` supplies the compositor side (the real
//! windows) through the `Windows` trait in `window_actions.rs`.

use std::collections::BTreeMap;

use serde::{Deserialize, Serialize};

use crate::scene::ToplevelInfo;

/// A screen rectangle in pixels, per the Twin DSL §2.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
}

impl Rect {
    pub fn new(x: i32, y: i32, w: i32, h: i32) -> Self {
        Rect { x, y, w, h }
    }

    /// A rectangle a client can actually be shown in: a window with no
    /// width or height is not an arrangement, it is a mistake.
    pub fn is_usable(&self) -> bool {
        self.w > 0 && self.h > 0
    }

    pub fn as_array(&self) -> [i32; 4] {
        [self.x, self.y, self.w, self.h]
    }

    pub fn from_array(rect: [i32; 4]) -> Self {
        Rect::new(rect[0], rect[1], rect[2], rect[3])
    }

    pub fn label(&self) -> String {
        format!("{},{} {}x{}", self.x, self.y, self.w, self.h)
    }
}

/// One window as the compositor sees it right now. This is the input to
/// saving a setup and the input to planning a start.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WindowSnapshot {
    /// The compositor's own window id (`w1`, `w2`, …).
    pub id: String,
    pub app_id: String,
    pub title: String,
    pub rect: Rect,
    pub focused: bool,
}

impl WindowSnapshot {
    /// Reads a snapshot from the published scene record — the same
    /// truth the twin sees, so a setup and the scene cannot disagree
    /// about where a window was.
    pub fn from_toplevel(toplevel: &ToplevelInfo) -> Self {
        WindowSnapshot {
            id: toplevel.id.clone(),
            app_id: toplevel.app_id.clone(),
            title: toplevel.title.clone(),
            rect: Rect::from_array(toplevel.rect),
            focused: toplevel.focused,
        }
    }
}

/// One app in a setup: which app, and where its window sat.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SetupApp {
    pub app_id: String,
    pub rect: Rect,
    #[serde(default)]
    pub focused: bool,
}

/// A named arrangement.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Setup {
    pub name: String,
    /// In the saved stacking order, bottom first.
    pub apps: Vec<SetupApp>,
}

impl Setup {
    /// Reads the current arrangement as a setup. Shell-owned surfaces
    /// (the chat frame) are not part of an arrangement the user asked
    /// for, and a window with no app id cannot be started again by
    /// name, so neither is recorded.
    pub fn capture(name: &str, windows: &[WindowSnapshot]) -> Setup {
        let mut apps = Vec::new();
        for window in windows {
            if window.app_id.is_empty() || window.app_id == crate::ui::CHAT_APP_ID {
                continue;
            }
            if !window.rect.is_usable() {
                continue;
            }
            apps.push(SetupApp {
                app_id: window.app_id.clone(),
                rect: window.rect,
                focused: window.focused,
            });
        }
        Setup {
            name: name.to_string(),
            apps,
        }
    }

    pub fn is_empty(&self) -> bool {
        self.apps.is_empty()
    }

    pub fn app_ids(&self) -> Vec<&str> {
        self.apps.iter().map(|a| a.app_id.as_str()).collect()
    }

    pub fn entry(&self, app_id: &str) -> Option<&SetupApp> {
        self.apps.iter().find(|a| a.app_id == app_id)
    }

    pub fn focused_app(&self) -> Option<&SetupApp> {
        self.apps.iter().find(|a| a.focused)
    }

    pub fn to_json(&self) -> String {
        serde_json::to_string(self).unwrap_or_else(|_| "{}".into())
    }

    pub fn from_json(text: &str) -> Result<Setup, String> {
        serde_json::from_str(text).map_err(|err| format!("the setup is not readable: {err}"))
    }

    /// A line for the chat: what this setup arranges.
    pub fn summary(&self) -> String {
        let mut parts = Vec::new();
        for app in &self.apps {
            parts.push(format!("{} at {}", app.app_id, app.rect.label()));
        }
        format!("{}: {}", self.name, parts.join("; "))
    }
}

/// The setups the desktop knows, by name.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Setups {
    by_name: BTreeMap<String, Setup>,
}

impl Setups {
    pub fn new() -> Self {
        Setups::default()
    }

    /// Saves a setup under its name, replacing an older one of the same
    /// name. An empty name is refused, and so is a setup with no apps:
    /// "start this" would have nothing to do.
    pub fn save(&mut self, setup: Setup) -> Result<Setup, String> {
        let name = setup.name.trim().to_string();
        if name.is_empty() {
            return Err("a setup needs a name".into());
        }
        if setup.is_empty() {
            return Err(format!("nothing on screen to save as {name}"));
        }
        let mut setup = setup;
        setup.name = name;
        self.by_name.insert(setup.name.clone(), setup.clone());
        Ok(setup)
    }

    pub fn get(&self, name: &str) -> Option<&Setup> {
        self.by_name.get(name)
    }

    pub fn names(&self) -> Vec<&str> {
        self.by_name.keys().map(|k| k.as_str()).collect()
    }

    pub fn len(&self) -> usize {
        self.by_name.len()
    }

    pub fn is_empty(&self) -> bool {
        self.by_name.is_empty()
    }
}

/// Where a window that is being opened should land.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Pending {
    pub rect: Rect,
    pub focus: bool,
}

/// Placement for clients that are not on screen yet.
///
/// `window.open` starts a process; the window appears when the client
/// maps it, which is later, and its app id arrives later still (GTK
/// sets it after the first configure). So the saved geometry waits here
/// and is consumed by the first window that turns up with that app id.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Placements {
    pending: BTreeMap<String, Pending>,
}

impl Placements {
    pub fn new() -> Self {
        Placements::default()
    }

    pub fn queue(&mut self, app_id: &str, rect: Rect, focus: bool) {
        self.pending
            .insert(app_id.to_string(), Pending { rect, focus });
    }

    /// Takes the placement for an app, if one is waiting.
    pub fn take(&mut self, app_id: &str) -> Option<Pending> {
        self.pending.remove(app_id)
    }

    pub fn peek(&self, app_id: &str) -> Option<&Pending> {
        self.pending.get(app_id)
    }

    pub fn len(&self) -> usize {
        self.pending.len()
    }

    pub fn is_empty(&self) -> bool {
        self.pending.is_empty()
    }
}

/// One step of an arrangement, in the order the compositor performs it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum WindowOp {
    /// Open an app that is not running and place it when it appears.
    Open {
        app_id: String,
        rect: Rect,
        focus: bool,
    },
    /// Move an existing window.
    Move { window_id: String, rect: Rect },
    /// Resize an existing window.
    Resize { window_id: String, rect: Rect },
    /// Give an existing window focus.
    Focus { window_id: String },
}

impl WindowOp {
    pub fn describe(&self) -> String {
        match self {
            // Focus is not part of the sentence: either the op is a
            // focus op of its own, or the app is being opened focused
            // and the caller says so.
            WindowOp::Open { app_id, rect, .. } => format!("open {app_id} at {}", rect.label()),
            WindowOp::Move { window_id, rect } => {
                format!("move {window_id} to {},{}", rect.x, rect.y)
            }
            WindowOp::Resize { window_id, rect } => {
                format!("resize {window_id} to {}x{}", rect.w, rect.h)
            }
            WindowOp::Focus { window_id } => format!("focus {window_id}"),
        }
    }
}

/// The arrangement a setup asks for, given what is on screen now.
///
/// A window of an app the setup names is moved and resized rather than
/// closed and reopened — the user's window is the thing being arranged.
/// Windows the setup does not name are left alone: a setup arranges, it
/// does not tidy up, and closing somebody's window is `window.close`,
/// which asks first.
pub fn plan_start(windows: &[WindowSnapshot], setup: &Setup) -> Vec<WindowOp> {
    let mut ops = Vec::new();
    let mut used: Vec<&str> = Vec::new();
    for app in &setup.apps {
        let existing = windows
            .iter()
            .find(|w| w.app_id == app.app_id && !used.contains(&w.id.as_str()));
        match existing {
            Some(window) => {
                used.push(window.id.as_str());
                if window.rect.x != app.rect.x || window.rect.y != app.rect.y {
                    ops.push(WindowOp::Move {
                        window_id: window.id.clone(),
                        rect: app.rect,
                    });
                }
                if window.rect.w != app.rect.w || window.rect.h != app.rect.h {
                    ops.push(WindowOp::Resize {
                        window_id: window.id.clone(),
                        rect: app.rect,
                    });
                }
                if app.focused && !window.focused {
                    ops.push(WindowOp::Focus {
                        window_id: window.id.clone(),
                    });
                }
            }
            None => ops.push(WindowOp::Open {
                app_id: app.app_id.clone(),
                rect: app.rect,
                focus: app.focused,
            }),
        }
    }
    ops
}

#[cfg(test)]
mod tests {
    use super::*;

    fn window(id: &str, app: &str, rect: [i32; 4], focused: bool) -> WindowSnapshot {
        WindowSnapshot {
            id: id.into(),
            app_id: app.into(),
            title: format!("{app} window"),
            rect: Rect::from_array(rect),
            focused,
        }
    }

    /// The Lisbon-trip arrangement from the spec's example: the browser,
    /// notes and the budget, already placed.
    fn trip_windows() -> Vec<WindowSnapshot> {
        vec![
            window("w1", "os.albireo.browser", [48, 48, 640, 480], false),
            window("w2", "os.albireo.notes", [700, 48, 320, 480], true),
            window("w3", "os.albireo.budget", [700, 540, 320, 200], false),
        ]
    }

    #[test]
    fn a_setup_records_the_current_arrangement() {
        let setup = Setup::capture("lisbon-trip", &trip_windows());
        assert_eq!(setup.name, "lisbon-trip");
        assert_eq!(
            setup.app_ids(),
            vec![
                "os.albireo.browser",
                "os.albireo.notes",
                "os.albireo.budget"
            ]
        );
        assert_eq!(
            setup.entry("os.albireo.notes").unwrap().rect,
            Rect::new(700, 48, 320, 480)
        );
        assert_eq!(setup.focused_app().unwrap().app_id, "os.albireo.notes");
        assert_eq!(
            setup.summary(),
            "lisbon-trip: os.albireo.browser at 48,48 640x480; \
             os.albireo.notes at 700,48 320x480; os.albireo.budget at 700,540 320x200"
        );
    }

    #[test]
    fn a_setup_skips_the_shells_own_surfaces_and_unnamed_windows() {
        let mut windows = trip_windows();
        windows.push(WindowSnapshot {
            id: "chat".into(),
            app_id: crate::ui::CHAT_APP_ID.into(),
            title: "Chat".into(),
            rect: Rect::new(0, 600, 1024, 168),
            focused: false,
        });
        windows.push(window("w9", "", [0, 0, 100, 100], false));
        windows.push(window("w8", "os.albireo.browser", [0, 0, 0, 0], false));

        let setup = Setup::capture("tripped", &windows);
        // The chat frame, the window with no app id, and the zero-sized
        // window are not part of an arrangement.
        assert_eq!(setup.apps.len(), 3);
        assert!(!setup.app_ids().contains(&crate::ui::CHAT_APP_ID));
        assert!(!setup.app_ids().contains(&""));
        assert_eq!(setup.to_json().matches("os.albireo.browser").count(), 1);
    }

    #[test]
    fn a_setup_round_trips_through_json() {
        let setup = Setup::capture("lisbon-trip", &trip_windows());
        let back = Setup::from_json(&setup.to_json()).unwrap();
        assert_eq!(setup, back);
        assert!(Setup::from_json("{nope").is_err());
    }

    #[test]
    fn setups_are_named_and_an_empty_one_is_refused() {
        let mut setups = Setups::new();
        assert!(setups.is_empty());

        let saved = setups
            .save(Setup::capture("  lisbon-trip  ", &trip_windows()))
            .unwrap();
        assert_eq!(saved.name, "lisbon-trip", "the name is trimmed");
        assert_eq!(setups.names(), vec!["lisbon-trip"]);
        assert_eq!(setups.get("lisbon-trip").unwrap().apps.len(), 3);

        assert!(setups
            .save(Setup {
                name: "".into(),
                apps: vec![]
            })
            .is_err());
        assert!(setups.save(Setup::capture("", &trip_windows())).is_err());
        assert!(setups.save(Setup::capture("empty", &[])).is_err());

        // Saving the same name again replaces the arrangement.
        let mut changed = trip_windows();
        changed[0].rect = Rect::new(10, 10, 300, 300);
        setups
            .save(Setup::capture("lisbon-trip", &changed))
            .unwrap();
        assert_eq!(setups.len(), 1);
        assert_eq!(
            setups
                .get("lisbon-trip")
                .unwrap()
                .entry("os.albireo.browser")
                .unwrap()
                .rect,
            Rect::new(10, 10, 300, 300)
        );
    }

    #[test]
    fn starting_a_setup_arranges_what_is_there_and_opens_what_is_missing() {
        // The user is looking at the browser only, and starts the setup
        // saved from the full trip.
        let setup = Setup::capture("lisbon-trip", &trip_windows());
        let now = vec![window("w1", "os.albireo.browser", [0, 0, 1024, 700], true)];

        let ops = plan_start(&now, &setup);
        assert_eq!(
            ops,
            vec![
                WindowOp::Move {
                    window_id: "w1".into(),
                    rect: Rect::new(48, 48, 640, 480)
                },
                WindowOp::Resize {
                    window_id: "w1".into(),
                    rect: Rect::new(48, 48, 640, 480)
                },
                WindowOp::Open {
                    app_id: "os.albireo.notes".into(),
                    rect: Rect::new(700, 48, 320, 480),
                    focus: true
                },
                WindowOp::Open {
                    app_id: "os.albireo.budget".into(),
                    rect: Rect::new(700, 540, 320, 200),
                    focus: false
                },
            ]
        );
    }

    #[test]
    fn starting_a_setup_again_moves_nothing_and_leaves_other_windows_alone() {
        let setup = Setup::capture("lisbon-trip", &trip_windows());
        // Same arrangement, plus a window the setup does not name.
        let mut now = trip_windows();
        now.push(window(
            "w5",
            "org.gnome.Calculator",
            [10, 10, 100, 100],
            false,
        ));

        let ops = plan_start(&now, &setup);
        assert!(
            ops.is_empty(),
            "an arrangement that already matches is no work: {ops:?}"
        );
    }

    #[test]
    fn a_second_window_of_a_named_app_gets_its_own_entry() {
        // Two windows of the same app: the setup arranges the first and
        // opens the second rather than moving one window twice.
        let mut windows = trip_windows();
        windows.push(window("w4", "os.albireo.browser", [0, 0, 200, 200], false));
        let setup = Setup::capture("two-browsers", &windows);
        assert_eq!(
            setup.app_ids(),
            vec![
                "os.albireo.browser",
                "os.albireo.notes",
                "os.albireo.budget",
                "os.albireo.browser"
            ]
        );

        let now = vec![window("w1", "os.albireo.browser", [0, 0, 1024, 700], true)];
        let ops = plan_start(&now, &setup);
        let moves = ops
            .iter()
            .filter(|op| matches!(op, WindowOp::Move { .. }))
            .count();
        let opens = ops
            .iter()
            .filter(|op| matches!(op, WindowOp::Open { .. }))
            .count();
        assert_eq!(moves, 1, "the window on screen is moved once");
        assert_eq!(opens, 3, "the rest of the arrangement is opened");

        // The auto-created empty setup is a separate, honest case — the
        // planner is not asked to break a tie.
        assert_eq!(
            plan_start(
                &[],
                &Setup {
                    name: "none".into(),
                    apps: vec![]
                }
            ),
            vec![]
        );
    }

    #[test]
    fn a_clients_placement_waits_until_the_window_shows_up() {
        let mut placements = Placements::new();
        assert!(placements.is_empty());
        assert_eq!(placements.take("os.albireo.budget"), None);

        placements.queue("os.albireo.budget", Rect::new(700, 540, 320, 200), true);
        assert_eq!(placements.len(), 1);
        assert_eq!(
            placements.peek("os.albireo.budget"),
            Some(&Pending {
                rect: Rect::new(700, 540, 320, 200),
                focus: true
            })
        );
        assert_eq!(placements.take("os.albireo.budget").unwrap().rect.x, 700);
        assert!(placements.is_empty(), "a placement is used once");
    }

    #[test]
    fn a_rectangle_a_client_could_not_be_shown_in_is_not_usable() {
        assert!(!Rect::new(0, 0, 0, 480).is_usable());
        assert!(!Rect::new(0, 0, 640, 0).is_usable());
        assert!(!Rect::new(0, 0, -1, 10).is_usable());
        assert!(Rect::new(0, 0, 640, 480).is_usable());
        assert_eq!(Rect::new(1, 2, 3, 4).as_array(), [1, 2, 3, 4]);
        assert_eq!(Rect::from_array([1, 2, 3, 4]), Rect::new(1, 2, 3, 4));
    }
}
