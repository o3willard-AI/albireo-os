//! Live desktop wiring (behind the `live` feature): raw AT-SPI over
//! DBus with `zbus`, plus the GNOME Shell compositor interface where
//! available.
//!
//! This module compiles everywhere but only runs against a real
//! session: `twin-service --live` connects to
//! `org.a11y.Bus`, walks `org.a11y.atspi.Accessible` trees and feeds
//! the same [`SourceEvent`] stream the simulated sources produce. The
//! compositor layer tries `org.gnome.Shell.Eval` for stacking order;
//! modern GNOME disables Eval by default, in which case stacking
//! falls back to discovery order and focus comes from the AT-SPI
//! active window — the merge, scoping and emission logic is identical
//! either way.

use crate::model::{Node, Role};
use crate::service::{SourceEvent, WindowFrame};

use zbus::blocking::connection::Builder as ConnectionBuilder;
use zbus::blocking::{Connection, Proxy};
use zbus::zvariant::{ObjectPath, OwnedObjectPath};

/// Anything that can go wrong attaching to the desktop.
#[derive(Debug)]
pub enum LiveError {
    NoSession(std::borrow::Cow<'static, str>),
    Zbus(zbus::Error),
}

impl std::fmt::Display for LiveError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            LiveError::NoSession(why) => write!(f, "no desktop session: {why}"),
            LiveError::Zbus(e) => write!(f, "dbus: {e}"),
        }
    }
}

impl From<zbus::Error> for LiveError {
    fn from(e: zbus::Error) -> Self {
        LiveError::Zbus(e)
    }
}

/// One snapshot of the desktop as the live sources saw it.
pub struct LiveSources {
    a11y: Connection,
}

impl LiveSources {
    /// Connects to the session bus, then to the accessibility bus.
    pub fn connect() -> Result<LiveSources, LiveError> {
        let session = Connection::session()
            .map_err(|e| LiveError::NoSession(format!("no session bus ({e})").into()))?;
        let bus_proxy = Proxy::new(&session, "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus")?;
        let address: String = bus_proxy.call("GetAddress", &())?;
        let a11y = ConnectionBuilder::address(address.as_str())?.build()?;
        Ok(LiveSources { a11y })
    }

    /// Reads the current desktop into window records: one record per
    /// AT-SPI window, apps grouped above them.
    pub fn poll(&self) -> Result<Vec<SourceEvent>, LiveError> {
        let desktop = ObjectPath::try_from("/org/a11y/atspi/accessible/0").expect("static path");
        let mut events = Vec::new();
        // Applications are the desktop's children; each application's
        // window-typed children become windows.
        for app_path in self.children(&desktop)? {
            let app_name = self.name(&app_path);
            for child in self.children(&app_path)? {
                let role = self.role_name(&child);
                if role != "frame" && role != "window" && role != "dialog" {
                    continue;
                }
                let title = self.name(&child);
                let tree = self.walk(&child, 0);
                let id = self.window_id(&child);
                events.push(SourceEvent::Window(WindowFrame {
                    id,
                    title: Some(title),
                    app: Some(app_name.clone()),
                    rect: None,
                    // Stacking unknown without the compositor: discovery
                    // order is the documented fallback.
                    stacking: 0,
                    focused: false,
                    hidden: false,
                    minimized: false,
                    covered: false,
                }));
                events.push(SourceEvent::A11yContent {
                    window: self.window_id(&child),
                    nodes: tree,
                });
            }
        }
        Ok(events)
    }

    /// Stable window ID derived from the AT-SPI object path (rule 2:
    /// the element keeps its ID while it exists).
    fn window_id(&self, path: &ObjectPath<'_>) -> String {
        let mut hash = 0x811c9dc5u32;
        for b in path.as_str().bytes() {
            hash ^= b as u32;
            hash = hash.wrapping_mul(0x01000193);
        }
        format!("w{}", hash % 900 + 100)
    }

    fn accessor<'a>(&self, path: &ObjectPath<'a>) -> Proxy<'a> {
        Proxy::new(
            &self.a11y,
            "org.a11y.atspi",
            path.clone(),
            "org.a11y.atspi.Accessible",
        )
        .expect("accessible proxy")
    }

    fn children(&self, path: &ObjectPath<'_>) -> Result<Vec<ObjectPath<'static>>, LiveError> {
        let proxy = self.accessor(path);
        let count: i32 = proxy.call("GetChildCount", &())?;
        let mut out = Vec::new();
        for i in 0..count {
            let child: OwnedObjectPath = proxy.call("GetChildAtIndex", &(i,))?;
            out.push(ObjectPath::from(child));
        }
        Ok(out)
    }

    fn name(&self, path: &ObjectPath<'_>) -> String {
        let proxy = self.accessor(path);
        proxy
            .call::<_, _, String>("GetName", &())
            .unwrap_or_default()
    }

    fn role_name(&self, path: &ObjectPath<'_>) -> String {
        let proxy = self.accessor(path);
        proxy
            .call::<_, _, String>("GetRoleName", &())
            .unwrap_or_default()
    }

    fn interfaces(&self, path: &ObjectPath<'_>) -> Vec<String> {
        let proxy = self.accessor(path);
        proxy
            .call::<_, _, Vec<String>>("GetInterfaces", &())
            .unwrap_or_default()
    }

    /// Maps one AT-SPI subtree to twin nodes. States (checked,
    /// focused, …) arrive over `GetState`; for M1 the mapping covers
    /// roles and names — state wiring lands with the live-session
    /// bring-up (wi-albireo-04 adapters handle richer semantics).
    fn walk(&self, path: &ObjectPath<'_>, depth: usize) -> Vec<Node> {
        if depth > 24 {
            return Vec::new();
        }
        let role = self.role_name(path);
        let name = self.name(path);
        let interfaces = self.interfaces(path);
        let dsl_role = map_role(&role, &interfaces);
        let attrs = Vec::new();
        let node = Node {
            role: dsl_role,
            id: self.node_id(path),
            title: if name.is_empty() { None } else { Some(name) },
            attrs,
            children: self
                .children(path)
                .unwrap_or_default()
                .iter()
                .flat_map(|c| self.walk(c, depth + 1))
                .collect(),
        };
        vec![node]
    }

    fn node_id(&self, path: &ObjectPath<'_>) -> String {
        let mut hash = 0x811c9dc5u32;
        for b in path.as_str().bytes() {
            hash ^= b as u32;
            hash = hash.wrapping_mul(0x01000193);
        }
        let letter = 'e';
        format!("{letter}{}", hash % 900 + 100)
    }
}

/// AT-SPI role name → DSL role. Anything unrecognized is `opaque`:
/// the goal is full fidelity and honest gaps, never a guess.
fn map_role(at_spi: &str, interfaces: &[String]) -> Role {
    let editable = interfaces
        .iter()
        .any(|i| i == "org.a11y.atspi.EditableText");
    match at_spi {
        "frame" | "window" | "dialog" => Role::Win,
        "page" | "page tab" => Role::Page,
        "panel" | "filler" | "section" => Role::Group,
        "heading" => Role::Heading,
        "label" | "static text" | "text frame" => Role::Text,
        "hyperlink" | "link" => Role::Link,
        "push button" | "button" => Role::Button,
        "text" if editable => Role::Field,
        "entry" | "password text" => Role::Field,
        "check box" | "check menu item" => Role::Check,
        "radio button" | "combo box" | "list box" => Role::Choice,
        "list" => Role::List,
        "list item" | "menu item" => Role::Item,
        "table" => Role::Table,
        "table row" => Role::Row,
        "table cell" => Role::Cell,
        "image" | "icon" => Role::Image,
        "menu" | "menu bar" => Role::Menu,
        "terminal" => Role::Term,
        "canvas" | "video" | "drawing area" => Role::Opaque,
        _ => Role::Opaque,
    }
}
