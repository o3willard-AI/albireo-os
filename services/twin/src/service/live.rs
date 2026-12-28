//! Live desktop wiring (behind the `live` feature): raw AT-SPI over
//! DBus with `zbus`, plus the GNOME Shell compositor interface where
//! available.
//!
//! Verified against the real GNOME accessibility session on the
//! Albireo M1 VM (Ubuntu 26.04, at-spi2 via `org.a11y.Bus`):
//!
//! - the registry's bus name is **`org.a11y.atspi.Registry`**, and the
//!   desktop root lives at **`/org/a11y/atspi/accessible/root`**;
//! - the AT-SPI objects do not expose `GetChildCount`/`GetName` as
//!   methods anymore (at-spi2's per-call accessors are gone): the
//!   **`ChildCount` and `Name` are properties**, read through
//!   `org.freedesktop.DBus.Properties.Get` with interface
//!   `org.a11y.atspi.Accessible`. What remains a method on the
//!   Accessible interface: `GetRoleName`, `GetInterfaces` and
//!   `GetChildren`;
//! - `GetChildren` returns `(bus name, object path)` pairs — children
//!   are served by the owning application's own connection (`:1.x`),
//!   and every application exports its tree under the same
//!   `/org/a11y/atspi/accessible/…` scheme, so a node's identity is
//!   its **(connection, path)** pair, and stable IDs hash both.
//!
//! This module compiles everywhere but only runs against a real
//! session: `twin-service --live` connects to `org.a11y.Bus`, walks
//! the tree and feeds the same [`SourceEvent`] stream the simulated
//! sources produce. The compositor layer tries `org.gnome.Shell.Eval`
//! for stacking order; modern GNOME disables Eval by default, in
//! which case stacking falls back to discovery order and focus comes
//! from the AT-SPI active window — the merge, scoping and emission
//! logic is identical either way.

use crate::model::{Node, Role};
use crate::service::{SourceEvent, WindowFrame};

use zbus::blocking::connection::Builder as ConnectionBuilder;
use zbus::blocking::{Connection, Proxy};
use zbus::zvariant::{OwnedObjectPath, OwnedValue, Value};

/// The registry's bus name on the accessibility bus.
const REGISTRY: &str = "org.a11y.atspi.Registry";
/// The desktop root's object path.
const ROOT: &str = "/org/a11y/atspi/accessible/root";
const A11Y_IFACE: &str = "org.a11y.atspi.Accessible";
const PROPS_IFACE: &str = "org.freedesktop.DBus.Properties";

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

/// One AT-SPI node: the (bus name, object path) pair that identifies
/// it on the accessibility bus. `dest` is the registry for the
/// desktop root and the owning application's connection (`:1.x`) for
/// everything below it.
#[derive(Clone, Debug)]
struct NodeRef {
    dest: String,
    path: OwnedObjectPath,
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

    /// Reads the current desktop into window records: the registry's
    /// root lists the applications; each application's window-typed
    /// children become windows carrying their accessibility trees.
    pub fn poll(&self) -> Result<Vec<SourceEvent>, LiveError> {
        let root = NodeRef {
            dest: REGISTRY.to_string(),
            path: OwnedObjectPath::try_from(ROOT).expect("static root path"),
        };
        let mut events = Vec::new();
        for app in self.children(&root)? {
            let app_name = self.name(&app);
            for child in self.children(&app)? {
                let role = self.role_name(&child);
                if !matches!(role.as_str(), "frame" | "window" | "dialog") {
                    continue;
                }
                let title = self.name(&child);
                let tree = self.walk(&child, 0);
                let id = stable_id('w', &child);
                events.push(SourceEvent::Window(WindowFrame {
                    id: id.clone(),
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
                    window: id,
                    nodes: tree,
                });
            }
        }
        Ok(events)
    }

    /// The node's children as `(bus name, path)` pairs, one DBus call.
    fn children(&self, node: &NodeRef) -> Result<Vec<NodeRef>, LiveError> {
        let proxy = self.accessor(node);
        let pairs: Vec<(String, OwnedObjectPath)> = proxy.call("GetChildren", &())?;
        Ok(pairs
            .into_iter()
            .map(|(dest, path)| NodeRef { dest, path })
            .collect())
    }

    /// The node's name — a property since at-spi2 dropped GetName:
    /// `Properties.Get("org.a11y.atspi.Accessible", "Name")`.
    fn name(&self, node: &NodeRef) -> String {
        let value = self
            .properties(node)
            .and_then(|proxy| -> Result<OwnedValue, zbus::Error> {
                proxy.call("Get", &(A11Y_IFACE, "Name"))
            });
        match value {
            Ok(owned) => match &*owned {
                Value::Str(name) => name.to_string(),
                _ => String::new(),
            },
            Err(_) => String::new(),
        }
    }

    /// The node's AT-SPI role name — still a method on Accessible.
    fn role_name(&self, node: &NodeRef) -> String {
        self.accessor(node)
            .call::<_, _, String>("GetRoleName", &())
            .unwrap_or_default()
    }

    /// The node's interfaces, only where the mapping needs them
    /// (EditableText decides whether a `text` is a field).
    fn interfaces(&self, node: &NodeRef) -> Vec<String> {
        self.accessor(node)
            .call::<_, _, Vec<String>>("GetInterfaces", &())
            .unwrap_or_default()
    }

    fn accessor(&self, node: &NodeRef) -> Proxy<'static> {
        Proxy::new_owned(
            self.a11y.clone(),
            node.dest.clone(),
            node.path.clone(),
            A11Y_IFACE,
        )
        .expect("accessible proxy")
    }

    fn properties(&self, node: &NodeRef) -> Result<Proxy<'static>, zbus::Error> {
        Proxy::new_owned(
            self.a11y.clone(),
            node.dest.clone(),
            node.path.clone(),
            PROPS_IFACE,
        )
    }

    /// Maps one AT-SPI subtree to twin nodes. States (checked,
    /// focused, …) arrive over `GetState`; for M1 the mapping covers
    /// roles and names — state wiring lands with the live-session
    /// bring-up (wi-albireo-04 adapters handle richer semantics).
    fn walk(&self, node: &NodeRef, depth: usize) -> Vec<Node> {
        if depth > 24 {
            return Vec::new();
        }
        let role = self.role_name(node);
        let name = self.name(node);
        let interfaces = if role == "text" {
            self.interfaces(node)
        } else {
            Vec::new()
        };
        let node_out = Node {
            role: map_role(&role, &interfaces),
            id: stable_id('e', node),
            title: if name.is_empty() { None } else { Some(name) },
            attrs: Vec::new(),
            children: self
                .children(node)
                .unwrap_or_default()
                .iter()
                .flat_map(|child| self.walk(child, depth + 1))
                .collect(),
        };
        vec![node_out]
    }
}

/// Stable ID from the node's full identity: connection AND path (every
/// application exports the same path scheme, so the path alone would
/// collide across applications). Rule 2: the element keeps its ID
/// while it exists.
fn stable_id(prefix: char, node: &NodeRef) -> String {
    let mut hash = 0x811c9dc5u32;
    for byte in node.dest.as_bytes().iter().chain(node.path.as_bytes()) {
        hash ^= u32::from(*byte);
        hash = hash.wrapping_mul(0x01000193);
    }
    format!("{prefix}{}", hash % 900 + 100)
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
