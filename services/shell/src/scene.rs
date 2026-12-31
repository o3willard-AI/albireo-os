//! The scene publisher — the compositor's own toplevel state, per
//! `docs/planning/desktop-foundation.md` Appendix B.
//!
//! The record is the compositor's truth: `stacking` and `focused`
//! come from the compositor's own window management, never from a
//! client's claim. It is published on a Unix socket (push, for the
//! live desktop) and as a JSON file (for the twin's batch read).

use std::{
    io::Write,
    os::unix::net::{UnixListener, UnixStream},
    path::PathBuf,
    sync::{Arc, Mutex},
    thread,
};

use serde::{Deserialize, Serialize};

/// The scene schema this compositor publishes.
pub const SCENE_SCHEMA: &str = "albireo.desktop.scene/1";

/// One compositor-managed toplevel in the scene record.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ToplevelInfo {
    pub id: String,
    pub app_id: String,
    pub title: String,
    /// Screen pixels, per the Twin DSL §2.
    pub rect: [i32; 4],
    /// 0 = bottom.
    pub stacking: u32,
    pub focused: bool,
    pub scope: String,
}

/// The output description (Appendix B).
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct OutputInfo {
    pub name: String,
    pub size: [u32; 2],
    pub scale: u32,
    pub taskbar_h: u32,
}

/// The whole scene record.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct SceneRecord {
    pub schema: String,
    pub source: String,
    pub output: OutputInfo,
    /// Bottom-first stacking order.
    pub toplevels: Vec<ToplevelInfo>,
    /// One twin-DSL line per toplevel, exactly as the prototype's
    /// record carried (Appendix B).
    #[serde(default)]
    pub dsl: Vec<String>,
}

impl SceneRecord {
    /// Builds the record from the compositor's own state and the
    /// toplevels in bottom-first stacking order.
    pub fn build(output: OutputInfo, toplevels: Vec<ToplevelInfo>) -> Self {
        let mut record = SceneRecord {
            schema: SCENE_SCHEMA.into(),
            source: "compositor".into(),
            output,
            dsl: Vec::new(),
            toplevels,
        };
        record.dsl = record
            .toplevels
            .iter()
            .map(|t| {
                format!(
                    "win {} \"{}\" app={} rect={},{},{},{} {} scope={};",
                    t.id,
                    t.title.replace('"', "'"),
                    t.app_id,
                    t.rect[0],
                    t.rect[1],
                    t.rect[2],
                    t.rect[3],
                    if t.focused { "focused" } else { "unfocused" },
                    t.scope
                )
            })
            .collect();
        record
    }

    pub fn to_json(&self) -> serde_json::Result<String> {
        serde_json::to_string_pretty(self)
    }
}

/// Where the scene is published. The socket pushes a JSON record per
/// change (newline-terminated); the file always holds the latest.
#[derive(Debug, Clone)]
pub struct PublishPaths {
    pub socket: PathBuf,
    pub file: PathBuf,
}

/// The publisher: one accept thread, one fan-out list of subscribers.
/// Publishing is change-detected — an unchanged scene is not re-sent.
pub struct ScenePublisher {
    paths: PublishPaths,
    subscribers: Arc<Mutex<Vec<UnixStream>>>,
    last: Arc<Mutex<String>>,
}

impl ScenePublisher {
    pub fn new(paths: PublishPaths) -> std::io::Result<Self> {
        let _ = std::fs::remove_file(&paths.socket);
        let listener = UnixListener::bind(&paths.socket)?;
        let subscribers: Arc<Mutex<Vec<UnixStream>>> = Arc::new(Mutex::new(Vec::new()));
        let subs = Arc::clone(&subscribers);
        thread::spawn(move || {
            for stream in listener.incoming() {
                match stream {
                    Ok(stream) => {
                        stream.set_nonblocking(false).ok();
                        subs.lock().unwrap().push(stream);
                    }
                    Err(_) => break,
                }
            }
        });
        Ok(ScenePublisher {
            paths,
            subscribers,
            last: Arc::new(Mutex::new(String::new())),
        })
    }

    /// Publishes the record to the file and every subscriber. The
    /// `stacking`/`focused` truth is baked in by the caller (the
    /// compositor's own window management); this only serializes.
    pub fn publish(&self, record: &SceneRecord) -> serde_json::Result<()> {
        let json = record.to_json()?;
        {
            let mut last = self.last.lock().unwrap();
            if *last == json {
                return Ok(());
            }
            *last = json.clone();
        }
        std::fs::write(&self.paths.file, json.as_bytes()).ok();
        // The wire format is COMPACT (one record per newline); the
        // file is pretty for human reading.
        let wire = serde_json::to_string(record)?;
        let mut subs = self.subscribers.lock().unwrap();
        let mut dead: Vec<usize> = Vec::new();
        for (i, stream) in subs.iter_mut().enumerate() {
            let payload = wire.clone() + "\n";
            if stream.write_all(payload.as_bytes()).is_err() {
                dead.push(i);
            }
        }
        for i in dead.into_iter().rev() {
            subs.remove(i);
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sample_record() -> SceneRecord {
        let output = OutputInfo {
            name: "winit".into(),
            size: [1024, 768],
            scale: 1,
            taskbar_h: 48,
        };
        SceneRecord::build(
            output,
            vec![
                ToplevelInfo {
                    id: "w1".into(),
                    app_id: "org.gnome.Calculator".into(),
                    title: "Calculator".into(),
                    rect: [48, 48, 520, 380],
                    stacking: 0,
                    focused: false,
                    scope: "app:org.gnome.Calculator".into(),
                },
                ToplevelInfo {
                    id: "w2".into(),
                    app_id: "org.gnome.TextEditor".into(),
                    title: "Untitled".into(),
                    rect: [100, 100, 600, 400],
                    stacking: 1,
                    focused: true,
                    scope: "app:org.gnome.TextEditor".into(),
                },
            ],
        )
    }

    #[test]
    fn record_shape_matches_appendix_b() {
        let record = sample_record();
        assert_eq!(record.schema, SCENE_SCHEMA);
        assert_eq!(record.source, "compositor");
        assert_eq!(record.output.taskbar_h, 48);
        assert_eq!(record.toplevels.len(), 2);
        let w2 = &record.toplevels[1];
        assert_eq!(w2.stacking, 1);
        assert!(w2.focused);
        assert_eq!(w2.scope, "app:org.gnome.TextEditor");
    }

    #[test]
    fn dsl_lines_carry_geometry_and_scope() {
        let record = sample_record();
        assert_eq!(
            record.dsl[0],
            "win w1 \"Calculator\" app=org.gnome.Calculator rect=48,48,520,380 unfocused scope=app:org.gnome.Calculator;"
        );
        assert!(record.dsl[1].contains("focused scope=app:org.gnome.TextEditor;"));
    }

    #[test]
    fn moving_a_window_moves_its_rect() {
        let mut record = sample_record();
        record.toplevels[0].rect = [200, 300, 520, 380];
        let rebuilt = SceneRecord::build(record.output, record.toplevels);
        assert!(rebuilt.dsl[0].contains("rect=200,300,520,380"));
    }

    #[test]
    fn json_round_trips_through_the_record_type() {
        let record = sample_record();
        let json = record.to_json().unwrap();
        let parsed: SceneRecord = serde_json::from_str(&json).unwrap();
        assert_eq!(parsed, record);
    }

    #[test]
    fn publisher_pushes_to_socket_subscribers() {
        let dir = std::env::temp_dir().join(format!("albireo-scene-sock-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let paths = PublishPaths {
            socket: dir.join("s.sock"),
            file: dir.join("scene.json"),
        };
        let publisher = ScenePublisher::new(paths.clone()).unwrap();
        // Connect a subscriber.
        let mut sub = UnixStream::connect(&paths.socket).unwrap();
        sub.set_read_timeout(Some(std::time::Duration::from_secs(5)))
            .unwrap();
        // Give the accept thread a moment.
        thread::sleep(std::time::Duration::from_millis(200));
        let record = sample_record();
        publisher.publish(&record).unwrap();
        // Same scene again: no re-push (change detection).
        publisher.publish(&record).unwrap();
        use std::io::BufRead;
        let mut sub = std::io::BufReader::new(sub);
        let mut line = String::new();
        sub.read_line(&mut line).expect("first push arrives");
        assert!(line.contains("\"source\":\"compositor\""), "got: {line}");
        // Identical scene again: no second push. A short read window
        // proves silence — change-detection, not timing luck.
        sub.get_ref()
            .set_read_timeout(Some(std::time::Duration::from_millis(300)))
            .unwrap();
        let mut second = String::new();
        let res = sub.read_line(&mut second);
        assert!(
            res.is_err(),
            "change-detect: identical scenes are not re-pushed (got {second:?})"
        );
        std::fs::remove_dir_all(&dir).ok();
    }
}
