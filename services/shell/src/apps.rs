//! The app registry (wi-desktop-10) — the bridge between the name an
//! app has on the desktop and the command the compositor runs to open
//! it.
//!
//! A setup names apps, not processes: `window.start-setup` has to open
//! an app that is not running yet, and a compositor cannot invent a
//! command line. The registry is that mapping. It is *data*, written by
//! the desktop (the installer seeds it from the images it ships) and
//! read here; the shell never guesses an executable name from an app id.
//!
//! The file is trusted configuration, which is why a command may carry
//! arguments and is run through `/bin/sh -c`: the registry is the same
//! trust class as the desktop's own service files.

use std::collections::BTreeMap;
use std::path::Path;

use serde::Deserialize;

/// One app the desktop knows how to open.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct AppEntry {
    pub app_id: String,
    pub command: String,
}

/// The registry: app id → command, one entry per app.
///
/// Empty by default. An app that is not in the registry cannot be
/// opened by name, and that is a refusal, not a guess.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct AppRegistry {
    apps: BTreeMap<String, String>,
}

/// The registry file format (`ALBIREO_APPS_FILE`, default
/// `/etc/albireo/apps.json`). Both shapes are accepted:
///
/// ```json
/// {"apps": [{"app_id": "org.gnome.Calculator", "command": "gnome-calculator"}]}
/// {"apps": {"org.gnome.Calculator": "gnome-calculator"}}
/// ```
#[derive(Debug, Deserialize)]
struct RegistryFile {
    apps: AppsShape,
}

#[derive(Debug, Deserialize)]
#[serde(untagged)]
enum AppsShape {
    List(Vec<AppEntry>),
    Map(BTreeMap<String, String>),
}

impl AppRegistry {
    pub fn new() -> Self {
        AppRegistry::default()
    }

    /// Registers (or replaces) the command for an app id.
    pub fn register(&mut self, app_id: &str, command: &str) -> Result<(), String> {
        let app_id = app_id.trim();
        let command = command.trim();
        if app_id.is_empty() {
            return Err("an app id cannot be empty".into());
        }
        if command.is_empty() {
            return Err(format!("no command given for {app_id}"));
        }
        self.apps.insert(app_id.to_string(), command.to_string());
        Ok(())
    }

    /// The command that opens an app, if the desktop registered one.
    pub fn command_for(&self, app_id: &str) -> Option<&str> {
        self.apps.get(app_id).map(|c| c.as_str())
    }

    pub fn contains(&self, app_id: &str) -> bool {
        self.apps.contains_key(app_id)
    }

    pub fn len(&self) -> usize {
        self.apps.len()
    }

    pub fn is_empty(&self) -> bool {
        self.apps.is_empty()
    }

    pub fn app_ids(&self) -> Vec<&str> {
        self.apps.keys().map(|k| k.as_str()).collect()
    }

    /// Reads a registry from a JSON file. A missing file is an empty
    /// registry (a desktop that has seeded nothing yet), not an error;
    /// a malformed file is an error and is reported, never ignored.
    pub fn load(path: &Path) -> Result<Self, String> {
        let text = match std::fs::read_to_string(path) {
            Ok(text) => text,
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => return Ok(Self::new()),
            Err(err) => return Err(format!("{}: {err}", path.display())),
        };
        AppRegistry::from_json(&text).map_err(|err| format!("{}: {err}", path.display()))
    }

    pub fn from_json(text: &str) -> Result<Self, String> {
        let file: RegistryFile = serde_json::from_str(text)
            .map_err(|err| format!("the registry is not readable: {err}"))?;
        let mut registry = AppRegistry::new();
        match file.apps {
            AppsShape::List(entries) => {
                for entry in entries {
                    registry.register(&entry.app_id, &entry.command)?;
                }
            }
            AppsShape::Map(map) => {
                for (app_id, command) in map {
                    registry.register(&app_id, &command)?;
                }
            }
        }
        Ok(registry)
    }
}

/// An app the shell started.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Launch {
    pub pid: u32,
    pub command: String,
}

/// Runs a registered command and returns the child's pid.
///
/// The child is *not* waited for: a Wayland client connects to the
/// compositor's socket on its own schedule, and the compositor learns
/// about the window when the client maps it (see `Placements` — the
/// saved geometry is held until that moment).
pub fn launch(command: &str) -> Result<Launch, String> {
    let child = std::process::Command::new("/bin/sh")
        .arg("-c")
        .arg(command)
        .stdin(std::process::Stdio::null())
        .spawn()
        .map_err(|err| format!("{command}: {err}"))?;
    Ok(Launch {
        pid: child.id(),
        command: command.to_string(),
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_empty_registry_opens_nothing_by_name() {
        let registry = AppRegistry::new();
        assert!(registry.is_empty());
        assert_eq!(registry.command_for("org.gnome.Calculator"), None);
        assert!(!registry.contains("org.gnome.Calculator"));
    }

    #[test]
    fn the_shell_never_guesses_a_command_from_an_app_id() {
        // There is no unit that turns `org.gnome.Calculator` into
        // `gnome-calculator` anywhere in this module: an app the
        // desktop did not register has no command, whatever it is
        // called.
        let mut registry = AppRegistry::new();
        registry
            .register("org.gnome.Calculator", "gnome-calculator")
            .unwrap();
        assert_eq!(
            registry.command_for("org.gnome.Calculator"),
            Some("gnome-calculator")
        );
        assert_eq!(registry.command_for("gnome-calculator"), None);
        assert_eq!(registry.command_for("org.gnome.Calculator.desktop"), None);
    }

    #[test]
    fn a_registry_reads_both_shapes_and_refuses_junk() {
        let list = r#"{"apps": [{"app_id": "a", "command": "run-a"}, {"app_id": "b", "command": "run-b"}]}"#;
        let registry = AppRegistry::from_json(list).unwrap();
        assert_eq!(registry.len(), 2);
        assert_eq!(registry.command_for("b"), Some("run-b"));

        let map = r#"{"apps": {"a": "run-a"}}"#;
        assert_eq!(
            AppRegistry::from_json(map).unwrap().command_for("a"),
            Some("run-a")
        );

        assert!(AppRegistry::from_json("not json").is_err());
        assert!(AppRegistry::from_json(r#"{"apps": [{"app_id": "", "command": "x"}]}"#).is_err());
        assert!(AppRegistry::from_json(r#"{"apps": [{"app_id": "x", "command": "  "}]}"#).is_err());
    }

    #[test]
    fn a_missing_registry_file_is_empty_and_a_malformed_one_is_an_error() {
        let dir = std::env::temp_dir().join(format!("alb10-apps-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();

        let missing = dir.join("not-there.json");
        let _ = std::fs::remove_file(&missing);
        assert_eq!(AppRegistry::load(&missing).unwrap().len(), 0);

        let broken = dir.join("broken.json");
        std::fs::write(&broken, "{oops").unwrap();
        assert!(AppRegistry::load(&broken).is_err());

        let good = dir.join("apps.json");
        std::fs::write(&good, r#"{"apps": {"os.albireo.browser": "/bin/true"}}"#).unwrap();
        assert_eq!(
            AppRegistry::load(&good)
                .unwrap()
                .command_for("os.albireo.browser"),
            Some("/bin/true")
        );

        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn a_registered_command_really_runs_under_this_compositor() {
        // The one thing this box can prove without a Wayland session:
        // `window.open` is a real process, started with the registered
        // command. The Wayland client itself needs a session (see
        // docs/window-setups.md — limits).
        let dir = std::env::temp_dir().join(format!("alb10-launch-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let stamp = dir.join("opened");

        let mut registry = AppRegistry::new();
        registry
            .register(
                "test.app",
                &format!("/bin/sh -c 'echo opened > {}'", stamp.display()),
            )
            .unwrap();

        let command = registry.command_for("test.app").unwrap().to_string();
        let launch = launch(&command).unwrap();
        assert!(launch.pid > 0);
        assert_eq!(launch.command, command);

        // Wait for the child (bounded), then read what it wrote.
        for _ in 0..100 {
            if stamp.exists() {
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        assert!(stamp.exists(), "the registered command did not run");
        assert_eq!(std::fs::read_to_string(&stamp).unwrap().trim(), "opened");

        std::fs::remove_dir_all(&dir).ok();
    }
}
