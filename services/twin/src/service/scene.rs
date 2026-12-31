//! The compositor scene source (wi-desktop-03): the shell publishes
//! its own toplevel state — real `rect`, real `stacking` (z-order),
//! real `focused` — as an `albireo.desktop.scene/1` record
//! (`docs/planning/desktop-foundation.md` Appendix B). This module
//! ingests that record into the service: the scene is the GEOMETRY
//! source, AT-SPI stays the CONTENT source, and the two merge per
//! the §3 "Desktop and adapters → Twin" contract — never one
//! clobbering the other.
//!
//! This replaces wi-desktop-01's documented fallbacks (discovery-
//! order stacking, `stacking: 0`, no `rect`): when a scene is
//! present the compositor's truth wins.

use serde::Deserialize;

use super::{Content, TwinService, WindowFrame};

/// The scene schema the shell publishes.
pub const SCENE_SCHEMA: &str = "albireo.desktop.scene/1";

/// One compositor-managed toplevel in the scene record.
#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct ToplevelInfo {
    pub id: String,
    pub app_id: String,
    pub title: String,
    /// `x, y, w, h` in screen pixels (§2).
    pub rect: [i64; 4],
    /// 0 = bottom.
    pub stacking: u32,
    pub focused: bool,
    /// `app:<app_id>`.
    pub scope: String,
}

/// The output description (Appendix B).
#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct OutputInfo {
    pub name: String,
    pub size: [u32; 2],
    pub scale: u32,
    pub taskbar_h: u32,
}

/// The whole scene record.
#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct SceneRecord {
    pub schema: String,
    pub source: String,
    pub output: OutputInfo,
    /// Bottom-first stacking order.
    pub toplevels: Vec<ToplevelInfo>,
    /// One twin-DSL line per toplevel; carried, not trusted — the
    /// frames are built from the fields, not this text.
    #[serde(default)]
    pub dsl: Vec<String>,
}

#[derive(Debug)]
pub enum SceneError {
    /// Not valid JSON, or the wrong shape.
    Parse(String),
    /// Not a record this twin understands.
    Schema(String),
}

impl std::fmt::Display for SceneError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            SceneError::Parse(e) => write!(f, "scene parse: {e}"),
            SceneError::Schema(e) => write!(f, "scene schema: {e}"),
        }
    }
}

impl std::error::Error for SceneError {}

impl SceneRecord {
    /// Parses a scene record, rejecting unknown fields (the service
    /// contracts' strictness) and any schema other than
    /// `albireo.desktop.scene/1`.
    pub fn parse(text: &str) -> Result<Self, SceneError> {
        let record: SceneRecord =
            serde_json::from_str(text).map_err(|e| SceneError::Parse(e.to_string()))?;
        if record.schema != SCENE_SCHEMA {
            return Err(SceneError::Schema(format!(
                "expected {SCENE_SCHEMA}, got {}",
                record.schema
            )));
        }
        if record.source != "compositor" {
            return Err(SceneError::Schema(format!(
                "source must be \"compositor\", got {:?}",
                record.source
            )));
        }
        Ok(record)
    }

    /// The scene's toplevels as window frames, in stacking order.
    /// Every frame carries the compositor's truth: `rect`,
    /// `stacking`, `focused`, and the app that defines
    /// `scope=app:<app_id>`.
    pub fn window_frames(&self) -> Vec<WindowFrame> {
        let mut frames: Vec<WindowFrame> = self
            .toplevels
            .iter()
            .map(|t| WindowFrame {
                id: t.id.clone(),
                title: Some(t.title.clone()),
                app: Some(t.app_id.clone()),
                rect: Some((t.rect[0], t.rect[1], t.rect[2], t.rect[3])),
                stacking: t.stacking as usize,
                focused: t.focused,
                hidden: false,
                minimized: false,
                covered: false,
            })
            .collect();
        // The record's order IS the stacking order; the per-window
        // `stacking` number must agree with it.
        frames.sort_by_key(|f| f.stacking);
        frames
    }
}

impl TwinService {
    /// Ingests a compositor scene: the scene becomes the geometry
    /// source for every window it names, in its own stacking order.
    /// AT-SPI content survives the merge, bound by (app, title) —
    /// and when two same-titled windows of one app exist, the only
    /// honest signals are used: the compositor's `focused` truth
    /// pairs with the a11y ACTIVE bit. If even focus cannot
    /// distinguish them, the binding REFUSES (opaque,
    /// `content-binding-ambiguous`) — never a silent misbind.
    /// Existing scene windows keep their content in place; a raise
    /// re-pairs nothing. A refused window retries on later scenes
    /// (focus may disambiguate then).
    pub fn apply_scene(&mut self, record: &SceneRecord) {
        let frames = record.window_frames();

        let scene_ids: Vec<String> = frames.iter().map(|f| f.id.clone()).collect();

        // The a11y-side content candidates: windows the scene does
        // not name — (app, title, focused, content), registry order.
        let mut candidates: Vec<(Option<String>, Option<String>, bool, Content)> = self
            .windows
            .iter()
            .filter(|w| !scene_ids.contains(&w.frame.id))
            .map(|w| {
                (
                    w.frame.app.clone(),
                    w.frame.title.clone(),
                    w.frame.focused,
                    w.content.clone(),
                )
            })
            .collect();

        // One pass, map order (w1 before w2) so duplicate bindings
        // consume candidates deterministically.
        let mut frames: Vec<WindowFrame> = frames;
        frames.sort_by_key(|f| map_order(&f.id));
        for frame in frames {
            let existing = self.windows.iter().position(|w| w.frame.id == frame.id);
            match existing {
                Some(i) => {
                    let keep = self.windows[i].content.clone();
                    self.windows[i].frame = frame;
                    self.windows[i].content = keep;
                    // A refused binding retries when a later scene
                    // can disambiguate it.
                    if let Content::Opaque { reason } = &self.windows[i].content {
                        if reason == AMBIGUOUS_BINDING {
                            if let Some(content) =
                                bind_content(&mut candidates, &self.windows[i].frame)
                            {
                                self.windows[i].content = content;
                            }
                        }
                    }
                }
                None => {
                    let content =
                        bind_content(&mut candidates, &frame).unwrap_or_else(|| Content::Opaque {
                            reason: if content_could_exist(&candidates, &frame) {
                                AMBIGUOUS_BINDING.into()
                            } else {
                                "no-content-source".into()
                            },
                        });
                    self.windows.push(super::WindowRecord { frame, content });
                }
            }
        }

        // The a11y geometry-only records are consumed or dropped.
        self.windows.retain(|w| scene_ids.contains(&w.frame.id));

        // The render order is the compositor's stacking order.
        self.windows.sort_by_key(|w| w.frame.stacking);
        self.rev += 1;
    }
}

/// The opaque reason when two same-titled same-app windows cannot be
/// told apart even by focus — an honest refusal, never a guess.
pub const AMBIGUOUS_BINDING: &str = "content-binding-ambiguous";

/// Map order for a scene id: the numeric part of `wN` (shell-owned
/// ids without a number sort last).
fn map_order(id: &str) -> u64 {
    id.trim_start_matches('w')
        .parse::<u64>()
        .unwrap_or(u64::MAX)
}

/// Whether any a11y candidate matches this frame's (app, title) at
/// all — distinguishes "no source described it" from "two same-
/// titled windows cannot be told apart".
fn content_could_exist(
    candidates: &[(Option<String>, Option<String>, bool, Content)],
    frame: &WindowFrame,
) -> bool {
    candidates.iter().any(|(a, t, _, _)| {
        a.as_deref() == frame.app.as_deref() && t.as_deref() == frame.title.as_deref()
    })
}

/// Binds one scene frame to the best a11y candidate: a unique
/// (app, title) match wins; among duplicates, the compositor's
/// `focused` truth pairs with the a11y ACTIVE bit — at most one
/// window is focused, so at most one candidate can match it.
/// Anything still ambiguous is refused (None) — the caller marks
/// the window honestly instead of guessing.
fn bind_content(
    candidates: &mut Vec<(Option<String>, Option<String>, bool, Content)>,
    frame: &WindowFrame,
) -> Option<Content> {
    let matches: Vec<usize> = candidates
        .iter()
        .enumerate()
        .filter(|(_, (a, t, _, _))| {
            a.as_deref() == frame.app.as_deref() && t.as_deref() == frame.title.as_deref()
        })
        .map(|(i, _)| i)
        .collect();
    let pick = match matches.len() {
        0 => return None,
        1 => matches[0],
        _ => {
            let focused: Vec<usize> = matches
                .iter()
                .copied()
                .filter(|&i| candidates[i].2 == frame.focused)
                .collect();
            match focused.len() {
                1 => focused[0],
                _ => return None, // focus cannot tell them apart: refuse
            }
        }
    };
    Some(candidates.swap_remove(pick).3)
}
