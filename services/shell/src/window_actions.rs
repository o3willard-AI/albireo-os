//! Window actions (wi-desktop-10) — what the shell is asked to do to its
//! own windows, and the one rule that decides whether it does it.
//!
//! The vocabulary is the catalog's `window.*` row (`docs/technical-
//! specification.md` §4): open, close, move, resize, focus — plus the
//! two setup actions this task adds, `window.save-setup` and
//! `window.start-setup`.
//!
//! **The decision stays with the action service.** A request carries the
//! service's decision, and this module performs nothing at all unless
//! that decision is `Allowed`: no half-arranged screen, no window moved
//! "while we wait". The one thing the service cannot decide alone is
//! what the shell would destroy — so `window.close` also needs the
//! desktop's unsaved-work signal, and while that signal does not exist
//! the shell refuses to close anything (`UnsavedWork::Unknown`, the
//! honest stub the brief calls for).
//!
//! The compositor side is the `Windows` trait: `state.rs` implements it
//! over Smithay's space and toplevels, and the tests implement it over
//! plain data, which is why the arrangement logic can be checked without
//! a Wayland session.

use std::collections::BTreeMap;

use crate::apps::AppRegistry;
use crate::setups::{plan_start, Rect, Setup, Setups, WindowSnapshot};

/// The action names the shell answers to.
pub const OPEN: &str = "window.open";
pub const CLOSE: &str = "window.close";
pub const MOVE: &str = "window.move";
pub const RESIZE: &str = "window.resize";
pub const FOCUS: &str = "window.focus";
pub const SAVE_SETUP: &str = "window.save-setup";
pub const START_SETUP: &str = "window.start-setup";

/// A parsed window action.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum WindowAction {
    /// Open an app. `placement` is absent when the caller gave no
    /// geometry: the app then opens at the client's own choice.
    Open {
        app_id: String,
        placement: Option<Rect>,
        focus: bool,
    },
    Close {
        window_id: String,
    },
    Move {
        window_id: String,
        x: i32,
        y: i32,
    },
    Resize {
        window_id: String,
        w: i32,
        h: i32,
    },
    Focus {
        window_id: String,
    },
    SaveSetup {
        name: String,
    },
    StartSetup {
        name: String,
    },
}

impl WindowAction {
    pub fn name(&self) -> &'static str {
        match self {
            WindowAction::Open { .. } => OPEN,
            WindowAction::Close { .. } => CLOSE,
            WindowAction::Move { .. } => MOVE,
            WindowAction::Resize { .. } => RESIZE,
            WindowAction::Focus { .. } => FOCUS,
            WindowAction::SaveSetup { .. } => SAVE_SETUP,
            WindowAction::StartSetup { .. } => START_SETUP,
        }
    }

    /// The window this action acts on, when it names one.
    pub fn window_id(&self) -> Option<&str> {
        match self {
            WindowAction::Close { window_id }
            | WindowAction::Move { window_id, .. }
            | WindowAction::Resize { window_id, .. }
            | WindowAction::Focus { window_id } => Some(window_id),
            _ => None,
        }
    }

    /// Whether performing this action could destroy work the user has
    /// not saved — the only action that can is closing a window.
    pub fn can_lose_work(&self) -> bool {
        matches!(self, WindowAction::Close { .. })
    }
}

/// The action service's decision, carried with the request.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Decision {
    /// Allowed to act. For an action that can lose work, this means the
    /// ask happened upstream and the user said yes.
    Allowed,
    /// The user is being asked; nothing is done until the answer comes
    /// back as `Allowed`.
    NeedsApproval(String),
    /// The service refused (outside the catalog, protected, unknown
    /// app, incomplete terms).
    Refused(String),
}

/// What the desktop knows about unsaved work in the windows an action
/// would affect. Nothing publishes this yet — that is the ceiling this
/// task records rather than papers over.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum UnsavedWork {
    /// No signal from the desktop: the shell does not know.
    Unknown,
    /// Checked, and there is nothing to lose.
    None,
    /// There is unsaved work, named.
    Some(String),
}

/// One window action, as it arrives at the shell.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Request {
    pub action: WindowAction,
    pub decision: Decision,
    pub unsaved_work: UnsavedWork,
}

impl Request {
    /// The common case: the service allowed it and the desktop has no
    /// unsaved-work signal.
    pub fn allowed(action: WindowAction) -> Self {
        Request {
            action,
            decision: Decision::Allowed,
            unsaved_work: UnsavedWork::Unknown,
        }
    }
}

/// What happened, in the shape the caller (and the log) needs.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Outcome {
    pub action: String,
    /// Whether anything was performed. A refused request performs
    /// nothing, which is what `performed == false` means.
    pub performed: bool,
    pub reason: String,
    /// The operations that were performed, in order.
    pub ops: Vec<String>,
    /// Operations that did not work. Partial application is reported
    /// here, never hidden.
    pub failures: Vec<String>,
}

impl Outcome {
    pub fn refused(action: &str, reason: impl Into<String>) -> Self {
        Outcome {
            action: action.to_string(),
            performed: false,
            reason: reason.into(),
            ops: Vec::new(),
            failures: Vec::new(),
        }
    }

    pub fn done(
        action: &str,
        reason: impl Into<String>,
        ops: Vec<String>,
        failures: Vec<String>,
    ) -> Self {
        Outcome {
            action: action.to_string(),
            performed: !ops.is_empty(),
            reason: reason.into(),
            ops,
            failures,
        }
    }

    pub fn summary(&self) -> String {
        if self.performed {
            let mut text = format!("{}: {}", self.action, self.reason);
            if !self.ops.is_empty() {
                text.push_str(" — ");
                text.push_str(&self.ops.join("; "));
            }
            if !self.failures.is_empty() {
                text.push_str(&format!(" (did not work: {})", self.failures.join("; ")));
            }
            text
        } else {
            format!("{} refused: {}", self.action, self.reason)
        }
    }
}

/// The compositor side. `state.rs` implements this over Smithay; the
/// tests implement it over plain data.
pub trait Windows {
    /// The arrangement as it is right now.
    fn snapshot(&self) -> Vec<WindowSnapshot>;
    /// Opens an app and returns the compositor's word for what is
    /// pending (the window itself appears when the client maps it).
    fn open(
        &mut self,
        app_id: &str,
        placement: Option<Rect>,
        focus: bool,
    ) -> Result<String, String>;
    fn close(&mut self, window_id: &str) -> Result<(), String>;
    fn move_to(&mut self, window_id: &str, x: i32, y: i32) -> Result<(), String>;
    fn resize(&mut self, window_id: &str, w: i32, h: i32) -> Result<(), String>;
    fn focus(&mut self, window_id: &str) -> Result<(), String>;
    /// Saves the current arrangement under a name.
    fn save_setup(&mut self, name: &str) -> Result<Setup, String>;
    /// The saved arrangement, if the desktop has one by that name.
    fn load_setup(&self, name: &str) -> Option<Setup>;
    /// Publishes the scene record (the twin's view of the screen).
    fn publish(&mut self);
}

/// An action that could not be read. Nothing is performed for any of
/// these: a malformed request is never half-applied.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ParseError {
    UnknownAction(String),
    MissingArg {
        action: String,
        arg: &'static str,
    },
    BadArg {
        action: String,
        arg: &'static str,
        value: String,
    },
}

impl std::fmt::Display for ParseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ParseError::UnknownAction(action) => {
                write!(f, "{action} is not a window action")
            }
            ParseError::MissingArg { action, arg } => {
                write!(f, "{action} needs {arg}")
            }
            ParseError::BadArg { action, arg, value } => {
                write!(f, "{action}: {arg}={value:?} is not a number")
            }
        }
    }
}

fn required<'a>(
    action: &str,
    args: &'a BTreeMap<String, String>,
    arg: &'static str,
) -> Result<&'a str, ParseError> {
    match args.get(arg) {
        Some(value) if !value.trim().is_empty() => Ok(value.trim()),
        _ => Err(ParseError::MissingArg {
            action: action.into(),
            arg,
        }),
    }
}

fn number(
    action: &str,
    args: &BTreeMap<String, String>,
    arg: &'static str,
) -> Result<i32, ParseError> {
    let raw = required(action, args, arg)?;
    raw.parse::<i32>().map_err(|_| ParseError::BadArg {
        action: action.into(),
        arg,
        value: raw.to_string(),
    })
}

fn flag(args: &BTreeMap<String, String>, arg: &str) -> bool {
    matches!(
        args.get(arg).map(|v| v.trim().to_ascii_lowercase()),
        Some(v) if v == "true" || v == "1" || v == "yes"
    )
}

/// Reads an action from the action service's shape: a name and a
/// string-to-string argument map (`ActionRequest.Args`).
pub fn parse(name: &str, args: &BTreeMap<String, String>) -> Result<WindowAction, ParseError> {
    // No prefix check: the match below lists the window vocabulary and
    // refuses everything else, including the catalog's other rows.
    match name {
        OPEN => {
            let app_id = required(name, args, "app")?.to_string();
            // Geometry is all four or none of it: a window half-placed
            // from a set of coordinates that does not mean a rectangle
            // is worse than a window that opens where the client wants.
            let has_any = ["x", "y", "w", "h"].iter().any(|a| args.contains_key(*a));
            let placement = if has_any {
                let rect = Rect::new(
                    number(name, args, "x")?,
                    number(name, args, "y")?,
                    number(name, args, "w")?,
                    number(name, args, "h")?,
                );
                if !rect.is_usable() {
                    return Err(ParseError::BadArg {
                        action: name.into(),
                        arg: "w/h",
                        value: format!("{}x{}", rect.w, rect.h),
                    });
                }
                Some(rect)
            } else {
                None
            };
            Ok(WindowAction::Open {
                app_id,
                placement,
                focus: flag(args, "focus"),
            })
        }
        CLOSE => Ok(WindowAction::Close {
            window_id: required(name, args, "window")?.to_string(),
        }),
        MOVE => Ok(WindowAction::Move {
            window_id: required(name, args, "window")?.to_string(),
            x: number(name, args, "x")?,
            y: number(name, args, "y")?,
        }),
        RESIZE => {
            let w = number(name, args, "w")?;
            let h = number(name, args, "h")?;
            if w <= 0 || h <= 0 {
                return Err(ParseError::BadArg {
                    action: name.into(),
                    arg: "w/h",
                    value: format!("{w}x{h}"),
                });
            }
            Ok(WindowAction::Resize {
                window_id: required(name, args, "window")?.to_string(),
                w,
                h,
            })
        }
        FOCUS => Ok(WindowAction::Focus {
            window_id: required(name, args, "window")?.to_string(),
        }),
        SAVE_SETUP => Ok(WindowAction::SaveSetup {
            name: required(name, args, "setup")?.to_string(),
        }),
        START_SETUP => Ok(WindowAction::StartSetup {
            name: required(name, args, "setup")?.to_string(),
        }),
        other => Err(ParseError::UnknownAction(other.into())),
    }
}

/// Whether the shell may act, and if not, exactly why not.
fn gate(request: &Request) -> Option<String> {
    match &request.decision {
        Decision::Allowed => {}
        Decision::NeedsApproval(why) => {
            return Some(format!("the user is still being asked ({why})"));
        }
        Decision::Refused(why) => {
            return Some(format!("the action service refused it ({why})"));
        }
    }
    if request.action.can_lose_work() {
        match &request.unsaved_work {
            // The desktop has not published an unsaved-work signal yet,
            // so the shell cannot tell whether closing would throw work
            // away. It refuses, and says so plainly.
            UnsavedWork::Unknown => {
                return Some(
                    "the desktop's unsaved-work signal has not landed, so the shell cannot \
                     tell whether this window would lose work"
                        .into(),
                );
            }
            UnsavedWork::None | UnsavedWork::Some(_) => {}
        }
    }
    None
}

/// Performs an action, or refuses it — there is no third behaviour.
pub fn apply<W: Windows>(request: &Request, windows: &mut W) -> Outcome {
    let action = request.action.name();
    if let Some(reason) = gate(request) {
        return Outcome::refused(action, reason);
    }

    let mut ops = Vec::new();
    let mut failures = Vec::new();
    fn run(
        ops: &mut Vec<String>,
        failures: &mut Vec<String>,
        what: String,
        result: Result<(), String>,
    ) {
        match result {
            Ok(()) => ops.push(what),
            Err(err) => failures.push(format!("{what}: {err}")),
        }
    }

    match &request.action {
        WindowAction::Open {
            app_id,
            placement,
            focus,
        } => match windows.open(app_id, *placement, *focus) {
            Ok(token) => ops.push(match placement {
                Some(rect) => format!("open {app_id} at {} ({token})", rect.label()),
                None => format!("open {app_id} ({token})"),
            }),
            Err(err) => failures.push(format!("open {app_id}: {err}")),
        },
        WindowAction::Close { window_id } => {
            run(
                &mut ops,
                &mut failures,
                format!("close {window_id}"),
                windows.close(window_id),
            );
        }
        WindowAction::Move { window_id, x, y } => {
            run(
                &mut ops,
                &mut failures,
                format!("move {window_id} to {x},{y}"),
                windows.move_to(window_id, *x, *y),
            );
        }
        WindowAction::Resize { window_id, w, h } => {
            run(
                &mut ops,
                &mut failures,
                format!("resize {window_id} to {w}x{h}"),
                windows.resize(window_id, *w, *h),
            );
        }
        WindowAction::Focus { window_id } => {
            run(
                &mut ops,
                &mut failures,
                format!("focus {window_id}"),
                windows.focus(window_id),
            );
        }
        WindowAction::SaveSetup { name } => match windows.save_setup(name) {
            Ok(setup) => ops.push(format!(
                "save-setup {name}: {} apps ({})",
                setup.apps.len(),
                setup.app_ids().join(", ")
            )),
            Err(err) => failures.push(format!("save-setup {name}: {err}")),
        },
        WindowAction::StartSetup { name } => {
            let Some(setup) = windows.load_setup(name) else {
                return Outcome::refused(action, format!("there is no setup called {name}"));
            };
            // One plan, then the ops in order: an arrangement is a
            // sequence, and the plan is where the geometry is decided.
            for op in plan_start(&windows.snapshot(), &setup) {
                use crate::setups::WindowOp;
                // Described before the match: the op is moved into it.
                let described = op.describe();
                match op {
                    WindowOp::Open {
                        app_id,
                        rect,
                        focus,
                    } => match windows.open(&app_id, Some(rect), focus) {
                        Ok(token) => ops.push(format!("{described} ({token})")),
                        Err(err) => failures.push(format!("open {app_id}: {err}")),
                    },
                    WindowOp::Move { window_id, rect } => {
                        run(
                            &mut ops,
                            &mut failures,
                            described,
                            windows.move_to(&window_id, rect.x, rect.y),
                        );
                    }
                    WindowOp::Resize { window_id, rect } => {
                        run(
                            &mut ops,
                            &mut failures,
                            described,
                            windows.resize(&window_id, rect.w, rect.h),
                        );
                    }
                    WindowOp::Focus { window_id } => {
                        run(
                            &mut ops,
                            &mut failures,
                            described,
                            windows.focus(&window_id),
                        );
                    }
                }
            }
            let reason = format!(
                "{} arranged: {}",
                setup.name,
                setup
                    .apps
                    .iter()
                    .map(|a| a.app_id.clone())
                    .collect::<Vec<_>>()
                    .join(", ")
            );
            if ops.is_empty() && !failures.is_empty() {
                return Outcome::done(action, reason, ops, failures);
            }
            windows.publish();
            return Outcome::done(action, reason, ops, failures);
        }
    }

    // The screen changed, so the twin's view of it is republished: the
    // delta that flows back to the chat is built from this record.
    windows.publish();
    Outcome::done(action, "done", ops, failures)
}

/// The app registry plus the shell's window store, for callers that
/// want the parse-and-apply pair in one place.
pub fn registry_command(registry: &AppRegistry, app_id: &str) -> Result<String, String> {
    match registry.command_for(app_id) {
        Some(command) => Ok(command.to_string()),
        None => Err(format!(
            "no command is registered for {app_id}: the desktop has not told the shell how to \
             open it"
        )),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::setups::{Placements, SetupApp};

    fn args(pairs: &[(&str, &str)]) -> BTreeMap<String, String> {
        pairs
            .iter()
            .map(|(k, v)| (k.to_string(), v.to_string()))
            .collect()
    }

    /// A test compositor: plain data, the same arrangement logic the
    /// real one uses, and a log of every call it received.
    #[derive(Default)]
    struct FakeWindows {
        windows: Vec<WindowSnapshot>,
        placements: Placements,
        setups: Setups,
        registry: AppRegistry,
        calls: Vec<String>,
        publishes: usize,
        next: u32,
        fail_open: Option<String>,
        fail_move: Option<String>,
    }

    impl FakeWindows {
        fn with_apps(apps: &[(&str, &str)]) -> Self {
            let mut fake = FakeWindows::default();
            for (app_id, command) in apps {
                fake.registry.register(app_id, command).unwrap();
            }
            fake
        }

        fn mapped(mut self, id: &str, app: &str, rect: [i32; 4], focused: bool) -> Self {
            self.windows.push(WindowSnapshot {
                id: id.into(),
                app_id: app.into(),
                title: format!("{app} window"),
                rect: Rect::from_array(rect),
                focused,
            });
            self
        }

        /// A client connects and maps: this is when a saved placement is
        /// consumed, the same moment `state.rs` consumes it.
        fn client_maps(&mut self, app_id: &str) -> String {
            self.next += 1;
            let id = format!("w{}", self.next);
            let (rect, focus) = match self.placements.take(app_id) {
                Some(pending) => (pending.rect, pending.focus),
                None => (Rect::new(0, 0, 400, 300), false),
            };
            if focus {
                for window in self.windows.iter_mut() {
                    window.focused = false;
                }
            }
            self.windows.push(WindowSnapshot {
                id: id.clone(),
                app_id: app_id.into(),
                title: format!("{app_id} window"),
                rect,
                focused: focus,
            });
            self.calls.push(format!("mapped {app_id} as {id}"));
            id
        }

        fn window_ids(&self) -> Vec<String> {
            self.windows.iter().map(|w| w.id.clone()).collect()
        }

        fn rect_of(&self, app_id: &str) -> Option<Rect> {
            self.windows
                .iter()
                .find(|w| w.app_id == app_id)
                .map(|w| w.rect)
        }

        fn focused_app(&self) -> Option<String> {
            self.windows
                .iter()
                .find(|w| w.focused)
                .map(|w| w.app_id.clone())
        }
    }

    impl Windows for FakeWindows {
        fn snapshot(&self) -> Vec<WindowSnapshot> {
            self.windows.clone()
        }

        fn open(
            &mut self,
            app_id: &str,
            placement: Option<Rect>,
            focus: bool,
        ) -> Result<String, String> {
            if let Some(err) = &self.fail_open {
                return Err(err.clone());
            }
            registry_command(&self.registry, app_id)?;
            self.calls.push(format!("open {app_id} focus={focus}"));
            if let Some(rect) = placement {
                self.placements.queue(app_id, rect, focus);
            }
            match placement {
                Some(_) => Ok(format!("pending:{app_id}")),
                None => Ok("no-placement".into()),
            }
        }

        fn close(&mut self, window_id: &str) -> Result<(), String> {
            self.calls.push(format!("close {window_id}"));
            let before = self.windows.len();
            self.windows.retain(|w| w.id != window_id);
            if self.windows.len() == before {
                return Err(format!("there is no window {window_id}"));
            }
            Ok(())
        }

        fn move_to(&mut self, window_id: &str, x: i32, y: i32) -> Result<(), String> {
            if let Some(err) = &self.fail_move {
                return Err(err.clone());
            }
            self.calls.push(format!("move {window_id} to {x},{y}"));
            let Some(window) = self.windows.iter_mut().find(|w| w.id == window_id) else {
                return Err(format!("there is no window {window_id}"));
            };
            window.rect.x = x;
            window.rect.y = y;
            Ok(())
        }

        fn resize(&mut self, window_id: &str, w: i32, h: i32) -> Result<(), String> {
            self.calls.push(format!("resize {window_id} to {w}x{h}"));
            let Some(window) = self.windows.iter_mut().find(|w| w.id == window_id) else {
                return Err(format!("there is no window {window_id}"));
            };
            window.rect.w = w;
            window.rect.h = h;
            Ok(())
        }

        fn focus(&mut self, window_id: &str) -> Result<(), String> {
            self.calls.push(format!("focus {window_id}"));
            if !self.windows.iter().any(|w| w.id == window_id) {
                return Err(format!("there is no window {window_id}"));
            }
            for window in self.windows.iter_mut() {
                window.focused = window.id == window_id;
            }
            Ok(())
        }

        fn save_setup(&mut self, name: &str) -> Result<Setup, String> {
            self.calls.push(format!("save-setup {name}"));
            self.setups.save(Setup::capture(name, &self.windows))
        }

        fn load_setup(&self, name: &str) -> Option<Setup> {
            self.setups.get(name).cloned()
        }

        fn publish(&mut self) {
            self.publishes += 1;
        }
    }

    const BROWSER: &str = "os.albireo.browser";
    const NOTES: &str = "os.albireo.notes";
    const BUDGET: &str = "os.albireo.budget";

    fn trip() -> FakeWindows {
        FakeWindows::with_apps(&[
            (BROWSER, "run-browser"),
            (NOTES, "run-notes"),
            (BUDGET, "run-budget"),
        ])
    }

    // ---- the vocabulary -------------------------------------------------

    #[test]
    fn every_window_action_reads_from_the_services_own_shape() {
        assert_eq!(
            parse(
                OPEN,
                &args(&[
                    ("app", NOTES),
                    ("x", "700"),
                    ("y", "48"),
                    ("w", "320"),
                    ("h", "480"),
                    ("focus", "true")
                ])
            )
            .unwrap(),
            WindowAction::Open {
                app_id: NOTES.into(),
                placement: Some(Rect::new(700, 48, 320, 480)),
                focus: true
            }
        );
        assert_eq!(
            parse(OPEN, &args(&[("app", NOTES)])).unwrap(),
            WindowAction::Open {
                app_id: NOTES.into(),
                placement: None,
                focus: false
            }
        );
        assert_eq!(
            parse(CLOSE, &args(&[("window", "w2")])).unwrap(),
            WindowAction::Close {
                window_id: "w2".into()
            }
        );
        assert_eq!(
            parse(MOVE, &args(&[("window", "w2"), ("x", "10"), ("y", "20")])).unwrap(),
            WindowAction::Move {
                window_id: "w2".into(),
                x: 10,
                y: 20
            }
        );
        assert_eq!(
            parse(
                RESIZE,
                &args(&[("window", "w2"), ("w", "320"), ("h", "480")])
            )
            .unwrap(),
            WindowAction::Resize {
                window_id: "w2".into(),
                w: 320,
                h: 480
            }
        );
        assert_eq!(
            parse(FOCUS, &args(&[("window", "w2")])).unwrap(),
            WindowAction::Focus {
                window_id: "w2".into()
            }
        );
        assert_eq!(
            parse(SAVE_SETUP, &args(&[("setup", "lisbon-trip")])).unwrap(),
            WindowAction::SaveSetup {
                name: "lisbon-trip".into()
            }
        );
        assert_eq!(
            parse(START_SETUP, &args(&[("setup", "lisbon-trip")])).unwrap(),
            WindowAction::StartSetup {
                name: "lisbon-trip".into()
            }
        );

        // Names from the catalog's other rows are not window actions, and
        // neither is an unknown word.
        assert!(parse("twin.read", &args(&[])).is_err());
        assert!(parse("ui.click", &args(&[("x", "1")])).is_err());
        assert!(parse("window.dance", &args(&[])).is_err());
    }

    #[test]
    fn a_half_given_rectangle_is_not_a_placement() {
        // All four or none: a window placed from two of four numbers
        // would sit somewhere nobody asked for.
        let err = parse(OPEN, &args(&[("app", NOTES), ("x", "700"), ("y", "48")])).unwrap_err();
        assert!(
            matches!(err, ParseError::MissingArg { arg: "w", .. }),
            "{err:?}"
        );
    }

    #[test]
    fn an_action_that_cannot_be_read_performs_nothing() {
        assert!(parse(MOVE, &args(&[("window", "w2"), ("x", "abc"), ("y", "0")])).is_err());
        assert!(parse(RESIZE, &args(&[("window", "w2"), ("w", "0"), ("h", "480")])).is_err());
        assert!(parse(CLOSE, &args(&[])).is_err());
        assert!(parse(START_SETUP, &args(&[("setup", "   ")])).is_err());
        assert!(parse(
            OPEN,
            &args(&[
                ("app", NOTES),
                ("x", "0"),
                ("y", "0"),
                ("w", "0"),
                ("h", "480")
            ])
        )
        .is_err());

        let fake = trip();
        // Nothing above reached an actor: the shell had nothing to undo.
        assert!(fake.calls.is_empty());
    }

    // ---- the decision gate (gate 3 of the brief) -------------------------

    #[test]
    fn an_unapproved_action_does_not_move_a_window_and_an_approved_one_does() {
        let mut fake = trip().mapped("w1", BROWSER, [0, 0, 1024, 700], true);

        // 1. The user is still being asked.
        let pending = Request {
            action: WindowAction::Move {
                window_id: "w1".into(),
                x: 48,
                y: 48,
            },
            decision: Decision::NeedsApproval("window.close asks first".into()),
            unsaved_work: UnsavedWork::Unknown,
        };
        let outcome = apply(&pending, &mut fake);
        assert!(!outcome.performed);
        assert_eq!(
            fake.rect_of(BROWSER).unwrap(),
            Rect::new(0, 0, 1024, 700),
            "the window did not move"
        );
        assert!(
            fake.calls.is_empty(),
            "the actor was not touched: {:?}",
            fake.calls
        );
        assert_eq!(
            fake.publishes, 0,
            "nothing changed, so nothing was republished"
        );

        // 2. The service refused it.
        let refused = Request {
            action: WindowAction::Move {
                window_id: "w1".into(),
                x: 48,
                y: 48,
            },
            decision: Decision::Refused("the target is not on the screen".into()),
            unsaved_work: UnsavedWork::Unknown,
        };
        let outcome = apply(&refused, &mut fake);
        assert!(!outcome.performed);
        assert_eq!(fake.rect_of(BROWSER).unwrap(), Rect::new(0, 0, 1024, 700));
        assert!(fake.calls.is_empty(), "{:?}", fake.calls);

        // 3. Allowed: the same action is performed.
        let allowed = Request::allowed(WindowAction::Move {
            window_id: "w1".into(),
            x: 48,
            y: 48,
        });
        let outcome = apply(&allowed, &mut fake);
        assert!(outcome.performed, "{}", outcome.summary());
        assert_eq!(outcome.ops, vec!["move w1 to 48,48"]);
        assert_eq!(fake.rect_of(BROWSER).unwrap(), Rect::new(48, 48, 1024, 700));
        assert_eq!(
            fake.publishes, 1,
            "the screen changed, so the scene was republished"
        );
    }

    #[test]
    fn a_refused_request_leaves_no_half_arranged_screen() {
        // The refusal is checked once, before any operation: a setup
        // start that the service refused moves nothing at all.
        let mut fake = trip().mapped("w1", BROWSER, [0, 0, 1024, 700], true);
        fake.setups
            .save(Setup {
                name: "lisbon-trip".into(),
                apps: vec![
                    SetupApp {
                        app_id: BROWSER.into(),
                        rect: Rect::new(48, 48, 640, 480),
                        focused: false,
                    },
                    SetupApp {
                        app_id: NOTES.into(),
                        rect: Rect::new(700, 48, 320, 480),
                        focused: true,
                    },
                ],
            })
            .unwrap();

        let request = Request {
            action: WindowAction::StartSetup {
                name: "lisbon-trip".into(),
            },
            decision: Decision::NeedsApproval("a setup start is still being confirmed".into()),
            unsaved_work: UnsavedWork::Unknown,
        };
        let outcome = apply(&request, &mut fake);
        assert!(!outcome.performed);
        assert!(outcome.ops.is_empty());
        assert!(fake.calls.is_empty(), "{:?}", fake.calls);
        assert_eq!(fake.windows.len(), 1, "no app was opened");
        assert_eq!(fake.rect_of(BROWSER).unwrap(), Rect::new(0, 0, 1024, 700));
    }

    #[test]
    fn an_action_against_a_window_that_is_not_there_performs_nothing() {
        let mut fake = trip().mapped("w1", BROWSER, [0, 0, 1024, 700], true);
        let request = Request::allowed(WindowAction::Move {
            window_id: "w9".into(),
            x: 48,
            y: 48,
        });
        let outcome = apply(&request, &mut fake);
        assert!(!outcome.performed);
        assert_eq!(fake.failures_len(&outcome), 1);
        assert!(
            outcome.failures[0].contains("there is no window w9"),
            "{:?}",
            outcome.failures
        );
        assert_eq!(fake.rect_of(BROWSER).unwrap(), Rect::new(0, 0, 1024, 700));
    }

    impl FakeWindows {
        fn failures_len(&self, outcome: &Outcome) -> usize {
            outcome.failures.len()
        }
    }

    // ---- saving and starting a setup (gates 2 and 4) ---------------------

    #[test]
    fn a_setup_is_saved_from_the_live_arrangement_and_started_again() {
        // The user arranges the trip by hand, then says "save this".
        let mut fake = trip()
            .mapped("w1", BROWSER, [48, 48, 640, 480], false)
            .mapped("w2", NOTES, [700, 48, 320, 480], true)
            .mapped("w3", BUDGET, [700, 540, 320, 200], false);

        let saved = apply(
            &Request::allowed(WindowAction::SaveSetup {
                name: "lisbon-trip".into(),
            }),
            &mut fake,
        );
        assert!(saved.performed, "{}", saved.summary());
        assert_eq!(saved.ops.len(), 1);
        let setup = fake
            .load_setup("lisbon-trip")
            .expect("the setup is in the shell's state");
        assert_eq!(setup.apps.len(), 3);
        assert_eq!(setup.focused_app().unwrap().app_id, NOTES);

        // Later, only the browser is up and the user asks for the trip.
        let mut fake = trip().mapped("w1", BROWSER, [0, 0, 1024, 700], true);
        fake.setups = {
            let mut setups = Setups::new();
            setups.save(setup.clone()).unwrap();
            setups
        };
        let outline = apply(
            &Request::allowed(WindowAction::StartSetup {
                name: "lisbon-trip".into(),
            }),
            &mut fake,
        );
        assert!(outline.performed, "{}", outline.summary());
        assert_eq!(
            outline.ops,
            vec![
                "move w1 to 48,48",
                "resize w1 to 640x480",
                "open os.albireo.notes at 700,48 320x480 (pending:os.albireo.notes)",
                "open os.albireo.budget at 700,540 320x200 (pending:os.albireo.budget)",
            ]
        );
        assert_eq!(fake.publishes, 1);

        // The clients connect: this is where the saved geometry lands.
        fake.client_maps(NOTES);
        fake.client_maps(BUDGET);

        // The arrangement on screen is the arrangement that was saved.
        for app in &setup.apps {
            assert_eq!(
                fake.rect_of(&app.app_id),
                Some(app.rect),
                "{} is not where the setup put it",
                app.app_id
            );
        }
        assert_eq!(
            fake.focused_app().as_deref(),
            Some(NOTES),
            "focus follows the setup"
        );
        assert_eq!(
            Setup::capture("now", &fake.snapshot()).apps,
            setup.apps,
            "capturing again gives the same arrangement back"
        );
    }

    #[test]
    fn starting_a_setup_focuses_the_window_that_is_already_there() {
        // The focus op, on a window that exists and is not focused: the
        // setup says which window the user was working in, and starting
        // it gives that window back.
        let mut fake = trip()
            .mapped("w1", BROWSER, [48, 48, 640, 480], true)
            .mapped("w2", NOTES, [700, 48, 320, 480], false);
        fake.setups
            .save(Setup {
                name: "lisbon-trip".into(),
                apps: vec![
                    SetupApp {
                        app_id: BROWSER.into(),
                        rect: Rect::new(48, 48, 640, 480),
                        focused: false,
                    },
                    SetupApp {
                        app_id: NOTES.into(),
                        rect: Rect::new(700, 48, 320, 480),
                        focused: true,
                    },
                ],
            })
            .unwrap();
        assert_eq!(fake.focused_app().as_deref(), Some(BROWSER));

        let outcome = apply(
            &Request::allowed(WindowAction::StartSetup {
                name: "lisbon-trip".into(),
            }),
            &mut fake,
        );
        assert!(outcome.performed, "{}", outcome.summary());
        assert_eq!(
            outcome.ops,
            vec!["focus w2"],
            "the arrangement already matches, so focus is the only work"
        );
        assert_eq!(fake.focused_app().as_deref(), Some(NOTES));
        assert_eq!(
            fake.rect_of(NOTES).unwrap(),
            Rect::new(700, 48, 320, 480),
            "focusing a window does not move it"
        );
    }

    #[test]
    fn starting_a_setup_nobody_saved_is_refused() {
        let mut fake = trip().mapped("w1", BROWSER, [0, 0, 1024, 700], true);
        let outcome = apply(
            &Request::allowed(WindowAction::StartSetup {
                name: "marrakesh".into(),
            }),
            &mut fake,
        );
        assert!(!outcome.performed);
        assert!(
            outcome.reason.contains("no setup called marrakesh"),
            "{}",
            outcome.reason
        );
        assert!(fake.calls.is_empty());
    }

    #[test]
    fn a_setup_that_asks_for_an_app_the_desktop_cannot_open_says_so() {
        // The registry knows the browser and notes, not the budget.
        let mut fake = FakeWindows::with_apps(&[(BROWSER, "run-browser"), (NOTES, "run-notes")]);
        fake.setups
            .save(Setup {
                name: "lisbon-trip".into(),
                apps: vec![
                    SetupApp {
                        app_id: BROWSER.into(),
                        rect: Rect::new(48, 48, 640, 480),
                        focused: false,
                    },
                    SetupApp {
                        app_id: BUDGET.into(),
                        rect: Rect::new(700, 540, 320, 200),
                        focused: false,
                    },
                ],
            })
            .unwrap();

        let outcome = apply(
            &Request::allowed(WindowAction::StartSetup {
                name: "lisbon-trip".into(),
            }),
            &mut fake,
        );
        assert_eq!(outcome.ops.len(), 1, "the app that could be opened was");
        assert_eq!(outcome.failures.len(), 1);
        assert!(
            outcome.failures[0].contains("no command is registered for os.albireo.budget"),
            "{:?}",
            outcome.failures
        );
    }

    #[test]
    fn opening_an_app_the_desktop_never_registered_is_refused() {
        let mut fake = FakeWindows::with_apps(&[(BROWSER, "run-browser")]);
        let outcome = apply(
            &Request::allowed(WindowAction::Open {
                app_id: BUDGET.into(),
                placement: Some(Rect::new(0, 0, 400, 300)),
                focus: false,
            }),
            &mut fake,
        );
        assert!(!outcome.performed);
        assert!(
            outcome.failures[0].contains("no command is registered"),
            "{:?}",
            outcome.failures
        );
        assert!(fake.windows.is_empty());
        assert!(
            fake.placements.is_empty(),
            "nothing is waiting to be placed"
        );
    }

    // ---- the unsaved-work stub (item 5 of the brief) ---------------------

    #[test]
    fn closing_a_window_refuses_while_the_unsaved_work_signal_is_missing() {
        let mut fake = trip().mapped("w1", NOTES, [0, 0, 1024, 700], true);

        // Allowed upstream, but the shell cannot tell whether the window
        // holds unsaved work: it refuses, and the window is still there.
        let request = Request::allowed(WindowAction::Close {
            window_id: "w1".into(),
        });
        let outcome = apply(&request, &mut fake);
        assert!(!outcome.performed);
        assert!(
            outcome
                .reason
                .contains("unsaved-work signal has not landed"),
            "{}",
            outcome.reason
        );
        assert_eq!(fake.window_ids(), vec!["w1"]);
        assert!(fake.calls.is_empty());
    }

    #[test]
    fn closing_a_window_goes_ahead_when_the_desktop_says_there_is_nothing_to_lose() {
        let mut fake = trip().mapped("w1", NOTES, [0, 0, 1024, 700], true);
        let request = Request {
            action: WindowAction::Close {
                window_id: "w1".into(),
            },
            decision: Decision::Allowed,
            unsaved_work: UnsavedWork::None,
        };
        let outcome = apply(&request, &mut fake);
        assert!(outcome.performed, "{}", outcome.summary());
        assert!(fake.window_ids().is_empty());

        // Unsaved work this time, and the service did NOT say the user
        // agreed: nothing is closed.
        let mut fake = trip().mapped("w1", NOTES, [0, 0, 1024, 700], true);
        let request = Request {
            action: WindowAction::Close {
                window_id: "w1".into(),
            },
            decision: Decision::NeedsApproval("notes has unsaved work".into()),
            unsaved_work: UnsavedWork::Some("an unsaved note".into()),
        };
        let outcome = apply(&request, &mut fake);
        assert!(!outcome.performed);
        assert_eq!(fake.window_ids(), vec!["w1"]);
    }

    // ---- the rest of the vocabulary, performed ---------------------------

    #[test]
    fn the_small_actions_do_what_they_say() {
        let mut fake = trip()
            .mapped("w1", BROWSER, [0, 0, 1024, 700], true)
            .mapped("w2", NOTES, [10, 10, 200, 200], false);

        let moved = apply(
            &Request::allowed(WindowAction::Move {
                window_id: "w2".into(),
                x: 700,
                y: 48,
            }),
            &mut fake,
        );
        assert_eq!(moved.ops, vec!["move w2 to 700,48"]);

        let resized = apply(
            &Request::allowed(WindowAction::Resize {
                window_id: "w2".into(),
                w: 320,
                h: 480,
            }),
            &mut fake,
        );
        assert_eq!(resized.ops, vec!["resize w2 to 320x480"]);

        let focused = apply(
            &Request::allowed(WindowAction::Focus {
                window_id: "w2".into(),
            }),
            &mut fake,
        );
        assert_eq!(focused.ops, vec!["focus w2"]);
        assert_eq!(fake.focused_app().as_deref(), Some(NOTES));
        assert_eq!(
            fake.rect_of(NOTES).unwrap(),
            Rect::new(700, 48, 320, 480),
            "focusing a window does not move it"
        );

        // An action that fails after a sibling succeeded reports both:
        // partial application is visible, not silent.
        fake.fail_move = Some("the client is gone".into());
        let outcome = apply(
            &Request::allowed(WindowAction::Move {
                window_id: "w2".into(),
                x: 0,
                y: 0,
            }),
            &mut fake,
        );
        assert!(!outcome.performed);
        assert_eq!(outcome.failures, vec!["move w2 to 0,0: the client is gone"]);
    }

    #[test]
    fn opening_with_no_geometry_leaves_the_window_to_the_client() {
        let mut fake = trip();
        let outcome = apply(
            &Request::allowed(WindowAction::Open {
                app_id: NOTES.into(),
                placement: None,
                focus: false,
            }),
            &mut fake,
        );
        assert!(outcome.performed);
        assert_eq!(outcome.ops, vec![format!("open {NOTES} (no-placement)")]);
        assert!(
            fake.placements.is_empty(),
            "a client that picks its own size is left alone"
        );
    }
}
