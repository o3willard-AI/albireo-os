//! Twin DSL v1 — the digital-twin wire format of Albireo OS.
//!
//! Implements the grammar and rules of `docs/technical-specification.md`
//! §2 ("Twin DSL, version 1"). One text is one message: either a full
//! snapshot (`@twin`) or a delta (`@delta`).
//!
//! Scope of this crate: **parse** DSL text into an in-memory tree and
//! **serialize** the tree back to canonical DSL text. Applying deltas to
//! a held snapshot, revision bookkeeping across messages, and scoping
//! enforcement belong to the twin *service*, not to the wire format.
//!
//! Strictness (spec rule 10 and §2 grammar):
//! - Unknown **roles** are rejected — a new role needs a new version.
//! - Unknown **attributes** are tolerated: kept in the tree so a message
//!   round-trips byte-stably, and semantically ignored by the accessors.
//! - `STRING` is a JSON string, hand-implemented here (no dependencies):
//!   quotes, backslashes and control characters are always escaped, so a
//!   field value can never smuggle in a new element.
//! - IDs are one lowercase letter followed by digits (`w3`, `e41`) and are
//!   validated everywhere they appear (`focus`, `parent`, nodes, scope).
//! - Indentation is two spaces per level and never skips a level.
//! - A `field` carrying `masked` must not also carry `value` (rule 7) —
//!   enforced at parse time so a violating message can never be built.
//!
//! Serialization is canonical: `parse(serialize(m)) == m` for every
//! message `m` the parser accepts, and `parse → serialize → parse` is the
//! identity on the tree (test-proven).

mod apply;
mod error;
mod jsonstr;
mod model;
mod parser;
mod serialize;
pub mod service;

pub use apply::{apply_change, apply_delta, ApplyError};
pub use error::TwinError;
pub use model::{Attr, AttrValue, Change, Message, Node, Role, Scope};
pub use parser::{parse, parse_nodes};
pub use serialize::{serialize, serialize_nodes};
pub use service::fit::FitParams;
pub use service::{Content, SourceEvent, Subscriber, TwinService, WindowFrame, WindowRecord};

/// Encodes `s` as a quoted JSON string, the exact form a `STRING` value
/// takes on the wire (used by tests to embed hostile text in a value).
pub fn escape_string_for_value(s: &str) -> String {
    jsonstr::escape(s)
}
