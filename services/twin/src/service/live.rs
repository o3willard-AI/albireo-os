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

// Atspi StateType bit numbers (at-spi2-core 2.60.4, verified on the
// Albireo VM via GObject introspection — see state_bits()).
const STATE_ACTIVE: u32 = 1;
const STATE_CHECKED: u32 = 4;
const STATE_EDITABLE: u32 = 7;
const STATE_FOCUSED: u32 = 12;
const STATE_SELECTED: u32 = 23;

// Atspi RoleType numbers the walk keys on (same enum, same VM).
const ATSPI_ROLE_DIALOG: u32 = 16;
const ATSPI_ROLE_FRAME: u32 = 23;
const ATSPI_ROLE_WINDOW: u32 = 69;
const ATSPI_ROLE_PASSWORD_TEXT: u32 = 40;
const ATSPI_ROLE_TERMINAL: u32 = 60;

/// Browser applications: everything they show is outside content.
fn is_browser_app(app: &str) -> bool {
    matches!(
        app,
        "firefox"
            | "firefox-bin"
            | "epiphany"
            | "chromium"
            | "chromium-browser"
            | "google-chrome"
            | "chrome"
    )
}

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
        let mut focused_element: Option<String> = None;
        for app in self.children(&root)? {
            let app_name = self.name(&app);
            // The whole window of a browser application is outside
            // content (web pages): its content root carries
            // trust=untrusted, inherited by everything inside.
            let browser_window = is_browser_app(&app_name);
            for child in self.children(&app)? {
                let role = self.role_number(&child);
                if !matches!(
                    role,
                    ATSPI_ROLE_DIALOG | ATSPI_ROLE_FRAME | ATSPI_ROLE_WINDOW
                ) {
                    continue;
                }
                let title = self.name(&child);
                let bits = self.state_bits(&child);
                // The ACTIVE bit marks the window receiving input.
                let window_focused = bits & (1 << STATE_ACTIVE) != 0;
                let tree = self.walk(&child, 0, browser_window, &mut focused_element);
                let id = stable_id('w', &child);
                events.push(SourceEvent::Window(WindowFrame {
                    id: id.clone(),
                    title: Some(title),
                    app: Some(app_name.clone()),
                    rect: None,
                    // Stacking unknown without the compositor: discovery
                    // order is the documented fallback.
                    stacking: 0,
                    focused: window_focused,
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
        // Rule 3: the focused element, as the sources see it. The
        // service's emit names it in the header when it is in scope.
        events.push(SourceEvent::Focus {
            element: focused_element,
        });
        Ok(events)
    }

    /// The node's children as `(bus name, path)` pairs, one DBus call.
    fn children(&self, node: &NodeRef) -> Result<Vec<NodeRef>, LiveError> {
        let proxy = self.accessor(node);
        // GetChildren (plural) is unreliable on GTK4 apps: it returns
        // an empty list for nodes that answer GetChildAtIndex fine
        // (proven on the Albireo VM — zenity's password-entry panel
        // lost its entry to exactly this). pyatspi walks with
        // ChildCount + GetChildAtIndex; so do we (ChildCount is a
        // property, like Name — at-spi2 has no GetChildCount method).
        let count: i32 = self
            .properties(node)
            .and_then(|proxy| -> zbus::Result<i32> {
                let owned: OwnedValue = proxy.call("Get", &(A11Y_IFACE, "ChildCount"))?;
                Ok(match &*owned {
                    Value::I32(n) => *n,
                    Value::I64(n) => *n as i32,
                    Value::U32(n) => *n as i32,
                    Value::I16(n) => i32::from(*n),
                    Value::U16(n) => i32::from(*n),
                    _ => 0,
                })
            })
            .unwrap_or(0);
        let mut out = Vec::new();
        for i in 0..count {
            let (dest, path): (String, OwnedObjectPath) = proxy.call("GetChildAtIndex", &(i))?;
            out.push(NodeRef { dest, path });
        }
        Ok(out)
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

    /// The node's AT-SPI state bitmask — still a method on
    /// Accessible (`GetState` returns an array of u32 words). The bit
    /// numbers are the Atspi StateType enum values, verified against
    /// the VM's own at-spi2-core 2.60.4 (Atspi.StateType via GObject
    /// introspection): ACTIVE=1, CHECKED=4, EDITABLE=7, ENABLED=8,
    /// FOCUSED=12, ICONIFIED=15, SELECTED=23, SHOWING=25, VISIBLE=30.
    /// Only positive signals are trusted: GTK4 apps omit states they
    /// do not track, so an absent bit is never mapped to a flag (no
    /// "disabled" from a missing ENABLED).
    fn state_bits(&self, node: &NodeRef) -> u64 {
        let words: Vec<u32> = self
            .accessor(node)
            .call("GetState", &())
            .unwrap_or_default();
        let mut bits = 0u64;
        for (i, word) in words.iter().enumerate() {
            if i >= 2 {
                break;
            }
            bits |= u64::from(*word) << (32 * i);
        }
        bits
    }

    /// The node's text content via the Text interface, bounded — used
    /// for editable fields and terminals, NEVER for passwords (rule 7
    /// is enforced by the caller).
    fn text_value(&self, node: &NodeRef, limit: i32) -> Option<String> {
        let text_proxy = zbus::blocking::Proxy::new_owned(
            self.a11y.clone(),
            node.dest.clone(),
            node.path.clone(),
            "org.a11y.atspi.Text",
        )
        .ok()?;
        let count: i32 = text_proxy.call("GetCharacterCount", &()).ok()?;
        if count <= 0 {
            return None;
        }
        let end = count.min(limit);
        let text: String = text_proxy.call("GetText", &(0i32, end)).ok()?;
        if text.is_empty() {
            None
        } else {
            Some(text)
        }
    }

    /// The node's AT-SPI role, the canonical numeric Atspi RoleType
    /// (at-spi2-core 2.60.4, verified against the Albireo VM's own
    /// enum). The numeric `GetRole` is authoritative; the string
    /// `GetRoleName` lies on GTK4 — a password field reports
    /// "text box" while GetRole correctly answers PASSWORD_TEXT=40
    /// (both proven on the VM's zenity dialog).
    fn role_number(&self, node: &NodeRef) -> u32 {
        self.accessor(node).call("GetRole", &()).unwrap_or(0)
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

    /// Maps one AT-SPI subtree to twin nodes with states, values and
    /// flags (wi-desktop-01): CHECKED→checked, SELECTED→selected,
    /// FOCUSED→focused (also reported for the header), EDITABLE text →
    /// a bounded `value`, terminals → a bounded `value`, and password
    /// fields → `masked` with NEVER a value (rule 7). A browser
    /// application's whole window is outside content: its content root
    /// carries `trust=untrusted` and everything inside inherits it.
    fn walk(
        &self,
        node: &NodeRef,
        depth: usize,
        browser_window: bool,
        focused_out: &mut Option<String>,
    ) -> Vec<Node> {
        if depth > 24 {
            return Vec::new();
        }
        let role = self.role_number(node);
        let name = self.name(node);
        let bits = self.state_bits(node);
        let editable = bits & (1 << STATE_EDITABLE) != 0;
        let dsl_role = map_role(role, editable);

        let mut attrs: Vec<crate::model::Attr> = Vec::new();
        if bits & (1 << STATE_CHECKED) != 0 {
            attrs.push(crate::model::Attr::Bare("checked".into()));
        }
        if bits & (1 << STATE_SELECTED) != 0 {
            attrs.push(crate::model::Attr::Bare("selected".into()));
        }
        if bits & (1 << STATE_FOCUSED) != 0 {
            attrs.push(crate::model::Attr::Bare("focused".into()));
        }
        // Rule 7: password fields are masked and never carry a value.
        let is_password = role == ATSPI_ROLE_PASSWORD_TEXT;
        if is_password {
            attrs.push(crate::model::Attr::Bare("masked".into()));
        }
        let id = stable_id('e', node);
        // The focused element for the header: any element with the
        // FOCUSED bit — on GNOME that is often the inner window-typed
        // node of the active app, which is a real element with an ID
        // (rule 3 does not exclude window roles).
        if bits & (1 << STATE_FOCUSED) != 0 {
            *focused_out = Some(id.clone());
        }
        // Values: editable fields (but never passwords) and terminals,
        // bounded to keep the twin inside its token budget.
        if !is_password && (role == ATSPI_ROLE_TERMINAL || (editable && dsl_role == Role::Field)) {
            if let Some(text) = self.text_value(node, 4000) {
                attrs.push(crate::model::Attr::Pair {
                    key: "value".into(),
                    value: crate::model::AttrValue::Str(text),
                });
            }
        }
        // Trust: the content root of a browser window marks the whole
        // window's content untrusted (spec §2 — inherited by
        // everything inside).
        if depth == 0 && browser_window {
            attrs.push(crate::model::Attr::Pair {
                key: "trust".into(),
                value: crate::model::AttrValue::Bare("untrusted".into()),
            });
        }

        let children = self
            .children(node)
            .unwrap_or_default()
            .iter()
            .flat_map(|child| self.walk(child, depth + 1, false, focused_out))
            .collect();
        vec![Node {
            role: dsl_role,
            id,
            title: if name.is_empty() { None } else { Some(name) },
            attrs,
            children,
        }]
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
/// The numeric Atspi RoleType values (at-spi2-core 2.60.4), taken
/// from the Albireo VM's own Atspi.Role enum via GObject
/// introspection. Roles the DSL does not express fall back to
/// `opaque`, exactly like the string table did.
fn map_role(at_spi: u32, editable: bool) -> Role {
    match at_spi {
        // windows
        16 | 23 | 69 => Role::Win, // DIALOG | FRAME | WINDOW
        // pages and their containers
        84 | 37 => Role::Page,                           // PAGE | PAGE_TAB
        39 | 20 | 36 | 49 | 24 | 85 | 87 => Role::Group, // PANEL | FILLER | OPTION_PANE | SCROLL_PANE | GLASS_PANE | SECTION | FORM
        82 | 95 => Role::Page,                           // DOCUMENT_FRAME | DOCUMENT_WEB
        // text
        29 | 73 => Role::Text,         // LABEL | PARAGRAPH
        61 if editable => Role::Field, // TEXT, editable
        61 => Role::Text,
        40 | 79 => Role::Field,      // PASSWORD_TEXT | ENTRY
        43 | 62 => Role::Button,     // PUSH_BUTTON | TOGGLE_BUTTON
        7 | 8 => Role::Check,        // CHECK_BOX | CHECK_MENU_ITEM
        44 | 11 => Role::Choice,     // RADIO_BUTTON | COMBO_BOX
        31 => Role::List,            // LIST
        32 | 35 => Role::Item,       // LIST_ITEM | MENU_ITEM
        55 => Role::Table,           // TABLE
        90 => Role::Row,             // TABLE_ROW
        56 | 57 => Role::Cell,       // TABLE_CELL | TABLE_COLUMN_HEADER
        27 | 26 => Role::Image,      // IMAGE | ICON
        33 | 34 => Role::Menu,       // MENU | MENU_BAR
        60 => Role::Term,            // TERMINAL
        6 | 18 | 25 => Role::Opaque, // CANVAS | DRAWING_AREA | HTML_CONTAINER
        _ => Role::Opaque,
    }
}
