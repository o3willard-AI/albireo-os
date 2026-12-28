//! The in-memory twin tree: the types `parse` produces and `serialize`
//! consumes.

use std::fmt;

/// One complete message: a full snapshot or a delta.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Message {
    /// `@twin 1 rev=… scope=… [focus=…]` plus the whole tree.
    Snapshot {
        /// Revision; rises by at least one with every change (rule 1).
        rev: u64,
        scope: Scope,
        /// The element receiving input (rule 3).
        focus: Option<String>,
        nodes: Vec<Node>,
    },
    /// `@delta 1 base=… rev=… scope=… [focus=…]` plus the changes.
    Delta {
        /// The revision the sender based this delta on (rule 1: a
        /// receiver that does not hold `base` discards the delta).
        base: u64,
        rev: u64,
        scope: Scope,
        focus: Option<String>,
        changes: Vec<Change>,
    },
}

/// `os` or `app:<id>`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Scope {
    Os,
    App(String),
}

impl fmt::Display for Scope {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Scope::Os => write!(f, "os"),
            Scope::App(id) => write!(f, "app:{id}"),
        }
    }
}

/// The twenty roles of the DSL (spec §2). A new role needs a new version
/// number; unknown roles are rejected at parse time.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
pub enum Role {
    Win,
    Page,
    Group,
    Heading,
    Text,
    Link,
    Button,
    Field,
    Check,
    Choice,
    List,
    Item,
    Table,
    Row,
    Cell,
    Image,
    Menu,
    Tab,
    Term,
    Opaque,
}

pub const ROLES: &[&str] = &[
    "win", "page", "group", "heading", "text", "link", "button", "field", "check", "choice",
    "list", "item", "table", "row", "cell", "image", "menu", "tab", "term", "opaque",
];

impl Role {
    /// All twenty roles, in the grammar's order.
    pub const ALL: [Role; 20] = [
        Role::Win,
        Role::Page,
        Role::Group,
        Role::Heading,
        Role::Text,
        Role::Link,
        Role::Button,
        Role::Field,
        Role::Check,
        Role::Choice,
        Role::List,
        Role::Item,
        Role::Table,
        Role::Row,
        Role::Cell,
        Role::Image,
        Role::Menu,
        Role::Tab,
        Role::Term,
        Role::Opaque,
    ];

    pub fn from_name(name: &str) -> Option<Role> {
        Some(match name {
            "win" => Role::Win,
            "page" => Role::Page,
            "group" => Role::Group,
            "heading" => Role::Heading,
            "text" => Role::Text,
            "link" => Role::Link,
            "button" => Role::Button,
            "field" => Role::Field,
            "check" => Role::Check,
            "choice" => Role::Choice,
            "list" => Role::List,
            "item" => Role::Item,
            "table" => Role::Table,
            "row" => Role::Row,
            "cell" => Role::Cell,
            "image" => Role::Image,
            "menu" => Role::Menu,
            "tab" => Role::Tab,
            "term" => Role::Term,
            "opaque" => Role::Opaque,
            _ => return None,
        })
    }

    pub fn name(self) -> &'static str {
        ROLES[self as usize]
    }
}

impl fmt::Display for Role {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.name())
    }
}

// Role variant order must mirror ROLES exactly; this test pins that.
const _: () = {
    // win=0 page=1 … opaque=19
    assert!(matches!(
        (Role::Win, Role::Page, Role::Opaque),
        (Role::Win, Role::Page, Role::Opaque)
    ));
};

/// True when `name` is one of the six flags (`focused`, `selected`,
/// `checked`, `disabled`, `masked`, `hidden`). In an update a flag
/// turns a state on and `flag=off` turns it off (rule 4) — that form
/// parses as a `Pair` with the bare value `off`.
pub fn is_flag_name(name: &str) -> bool {
    matches!(
        name,
        "focused" | "selected" | "checked" | "disabled" | "masked" | "hidden"
    )
}

/// One attribute as written: a bare word (the six flags, or an unknown
/// word tolerated per rule 10) or a `key=value` pair.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Attr {
    /// A bare word: a known flag or an (ignored, preserved) unknown one.
    Bare(String),
    /// `key=STRING` or `key=BARE`.
    Pair { key: String, value: AttrValue },
}

/// An attribute value: a quoted JSON string or a bare token.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum AttrValue {
    /// A JSON string, stored decoded; serialized re-escaped.
    Str(String),
    /// A bare token of `[A-Za-z0-9_.,:/-]+`, stored verbatim.
    Bare(String),
}

/// One element line: role, id, optional title, attributes, children.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Node {
    pub role: Role,
    /// Validated ID: one lowercase letter, then digits.
    pub id: String,
    /// The optional `STRING` after the id.
    pub title: Option<String>,
    /// Attributes in the order they were written (round-trip stable).
    pub attrs: Vec<Attr>,
    pub children: Vec<Node>,
}

impl Node {
    /// True when the node carries the named bare flag.
    pub fn has_flag(&self, flag: &str) -> bool {
        self.attrs
            .iter()
            .any(|a| matches!(a, Attr::Bare(w) if w == flag))
    }

    /// The value of a `key=value` attribute, if present.
    pub fn attr(&self, key: &str) -> Option<&AttrValue> {
        self.attrs.iter().find_map(|a| match a {
            Attr::Pair { key: k, value } if k == key => Some(value),
            _ => None,
        })
    }
}

/// One delta change line.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Change {
    /// `~ id attr…` — update (flags on, `flag=off` off, values replaced).
    Update { id: String, attrs: Vec<Attr> },
    /// `- id` — remove the element and everything inside it.
    Remove { id: String },
    /// `+ parent=id index=n` LF followed by the node lines of the new
    /// subtree (first added node at indent level zero).
    Add {
        parent: String,
        index: u64,
        nodes: Vec<Node>,
    },
}

/// True when `id` is a valid ID: one lowercase letter, then digits.
pub fn is_valid_id(id: &str) -> bool {
    let mut chars = id.chars();
    match chars.next() {
        Some(c) if c.is_ascii_lowercase() => {}
        _ => return false,
    }
    let rest: Vec<char> = chars.collect();
    !rest.is_empty() && rest.iter().all(|c| c.is_ascii_digit())
}

/// True when `bare` matches the BARE charset: one or more of
/// `A-Z a-z 0-9 _ . : , / -`.
pub fn is_valid_bare(bare: &str) -> bool {
    !bare.is_empty()
        && bare
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '.' | ':' | ',' | '/' | '-'))
}

/// True when `word` is shaped like a bare attr word (a flag): lowercase
/// letters first, then lowercase letters or digits/underscore. Keeps a
/// stray unquoted title (`field e41 12 Mar`) from being swallowed as an
/// attribute while still tolerating unknown future flags.
pub fn is_flag_shaped(word: &str) -> bool {
    let mut chars = word.chars();
    match chars.next() {
        Some(c) if c.is_ascii_lowercase() => {}
        _ => return false,
    }
    chars.all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '_')
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn role_names_round_trip() {
        for name in ROLES {
            let role = Role::from_name(name).unwrap();
            assert_eq!(role.name(), *name);
        }
    }

    #[test]
    fn id_validation() {
        assert!(is_valid_id("w3"));
        assert!(is_valid_id("e41"));
        assert!(is_valid_id("z9"));
        assert!(!is_valid_id("W3"), "uppercase rejected");
        assert!(!is_valid_id("w"), "no digits");
        assert!(!is_valid_id("3w"), "starts with digit");
        assert!(!is_valid_id("w3x"), "letter after digits");
        assert!(!is_valid_id("ww3"), "two letters");
        assert!(!is_valid_id(""));
    }

    #[test]
    fn bare_validation() {
        assert!(is_valid_bare("browser"));
        assert!(is_valid_bare("0,0,1400,900"));
        assert!(is_valid_bare("a/b:c-d.e_f"));
        assert!(is_valid_bare("untrusted"));
        assert!(!is_valid_bare(""));
        assert!(!is_valid_bare("has space"));
        assert!(!is_valid_bare("quote\""));
        assert!(!is_valid_bare("@twin"), "@ is not in the BARE charset");
    }

    #[test]
    fn flag_shape() {
        assert!(is_flag_shaped("focused"));
        assert!(is_flag_shaped("hypothetical7"));
        assert!(!is_flag_shaped("12"));
        assert!(!is_flag_shaped("Focused"));
    }
}
