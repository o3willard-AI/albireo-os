//! Errors produced while parsing Twin DSL text.

use std::fmt;

/// Everything that can go wrong turning text into a twin tree.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum TwinError {
    /// Input was empty or did not start with `@twin`/`@delta`.
    MissingHeader,
    /// The header was malformed or used an unsupported version.
    BadHeader(String),
    /// A node line's role is not one of the twenty known roles (rule 10).
    UnknownRole { line: usize, role: String },
    /// An ID did not match `lowercase letter, then digits`.
    BadId { line: usize, id: String },
    /// Indentation was not two spaces per level, or skipped a level.
    BadIndent { line: usize },
    /// An attribute or separator could not be parsed.
    BadAttr { line: usize, why: &'static str },
    /// A `field` carried both `masked` and `value` (rule 7).
    MaskedWithValue { line: usize, id: String },
    /// A change line (`~`/`-`/`+`) was malformed.
    BadChange { line: usize, why: &'static str },
    /// A JSON string was malformed (unterminated, bad escape, lone surrogate).
    BadString { line: usize },
    /// An integer field (`rev`, `base`, `index`) was malformed.
    BadInt { line: usize, text: String },
    /// Blank lines or trailing content where nothing was expected.
    UnexpectedLine { line: usize },
}

impl fmt::Display for TwinError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            TwinError::MissingHeader => write!(f, "input has no @twin/@delta header"),
            TwinError::BadHeader(why) => write!(f, "malformed header: {why}"),
            TwinError::UnknownRole { line, role } => {
                write!(
                    f,
                    "line {line}: unknown role {role:?} (a new role needs a new version)"
                )
            }
            TwinError::BadId { line, id } => {
                write!(
                    f,
                    "line {line}: {id:?} is not a valid ID (one lowercase letter, then digits)"
                )
            }
            TwinError::BadIndent { line } => {
                write!(
                    f,
                    "line {line}: indentation must be two spaces per level and never skip a level"
                )
            }
            TwinError::BadAttr { line, why } => write!(f, "line {line}: bad attribute: {why}"),
            TwinError::MaskedWithValue { line, id } => write!(
                f,
                "line {line}: field {id} is masked and must never carry a value (rule 7)"
            ),
            TwinError::BadChange { line, why } => write!(f, "line {line}: bad change: {why}"),
            TwinError::BadString { line } => write!(f, "line {line}: malformed JSON string"),
            TwinError::BadInt { line, text } => {
                write!(f, "line {line}: {text:?} is not a valid integer")
            }
            TwinError::UnexpectedLine { line } => {
                write!(f, "line {line}: unexpected content")
            }
        }
    }
}

impl std::error::Error for TwinError {}
