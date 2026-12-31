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
    /// AT-SPI content survives the merge — windows whose title
    /// matches keep their content under the compositor's id; the
    /// a11y path's own geometry-only window records are dropped so
    /// no window is ever rendered twice.
    pub fn apply_scene(&mut self, record: &SceneRecord) {
        let frames = record.window_frames();

        // Content by title, from the current windows (either source).
        use std::collections::HashMap;
        let mut content_by_title: HashMap<String, Content> = HashMap::new();
        for record in &self.windows {
            if let Some(title) = &record.frame.title {
                content_by_title
                    .entry(title.clone())
                    .or_insert_with(|| record.content.clone());
            }
        }

        // Windows the scene does not name are gone (the a11y
        // geometry-only records); windows it names are updated in
        // place, keeping whatever content they hold.
        let scene_ids: Vec<&str> = frames.iter().map(|f| f.id.as_str()).collect();
        self.windows
            .retain(|w| scene_ids.contains(&w.frame.id.as_str()));

        for frame in frames {
            match self.windows.iter_mut().find(|w| w.frame.id == frame.id) {
                Some(record) => {
                    let keep = record.content.clone();
                    record.frame = frame;
                    record.content = keep;
                }
                None => {
                    let content = frame
                        .title
                        .as_ref()
                        .and_then(|t| content_by_title.get(t))
                        .cloned()
                        .unwrap_or(Content::Opaque {
                            reason: "no-content-source".into(),
                        });
                    self.windows.push(super::WindowRecord { frame, content });
                }
            }
        }

        // The render order is the compositor's stacking order.
        self.windows.sort_by_key(|w| w.frame.stacking);
        self.rev += 1;
    }
}
