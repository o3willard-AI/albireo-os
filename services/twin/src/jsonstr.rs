//! Hand-rolled JSON string handling for the DSL's `STRING` rule.
//!
//! The grammar says "a JSON string, so line breaks and quotes are always
//! escaped" — RFC 8259 string syntax, implemented here with no
//! dependencies. Escapes accepted: `\"` `\\` `\/` `\b` `\f` `\n` `\r`
//! `\t` `\uXXXX` (including surrogate pairs; a lone surrogate is an
//! error). Any other control or invalid escape is rejected.
//!
//! Serialization escapes the mandatory set only: quote, backslash, and
//! control characters below U+0020 (`\n`, `\r`, `\t` get short forms,
//! everything else becomes `\u00XX`), so `parse → serialize` is stable.

/// Decodes the JSON string starting at `bytes[i]` (which must be `"`).
/// Returns the decoded string and the index just past the closing quote.
pub fn unescape(bytes: &[u8], mut i: usize) -> Result<(String, usize), ()> {
    debug_assert_eq!(bytes.get(i), Some(&b'"'));
    i += 1;
    let mut out = String::new();
    loop {
        let b = *bytes.get(i).ok_or(())?;
        match b {
            b'"' => return Ok((out, i + 1)),
            b'\\' => {
                i += 1;
                let esc = *bytes.get(i).ok_or(())?;
                i += 1;
                match esc {
                    b'"' => out.push('"'),
                    b'\\' => out.push('\\'),
                    b'/' => out.push('/'),
                    b'b' => out.push('\u{0008}'),
                    b'f' => out.push('\u{000C}'),
                    b'n' => out.push('\n'),
                    b'r' => out.push('\r'),
                    b't' => out.push('\t'),
                    b'u' => {
                        let hi = hex4(bytes, i)?;
                        i += 4;
                        if (0xD800..0xDC00).contains(&hi) {
                            // High surrogate: must be followed by \uXXXX low surrogate.
                            if bytes.get(i) != Some(&b'\\') || bytes.get(i + 1) != Some(&b'u') {
                                return Err(());
                            }
                            let lo = hex4(bytes, i + 2)?;
                            i += 6;
                            if !(0xDC00..0xE000).contains(&lo) {
                                return Err(());
                            }
                            let cp = 0x10000 + ((hi - 0xD800) << 10) + (lo - 0xDC00);
                            out.push(char::from_u32(cp).ok_or(())?);
                        } else if (0xDC00..0xE000).contains(&hi) {
                            return Err(()); // lone low surrogate
                        } else {
                            out.push(char::from_u32(hi).ok_or(())?);
                        }
                    }
                    _ => return Err(()),
                }
            }
            0x00..=0x1F => return Err(()), // raw control characters are invalid JSON
            _ => {
                // Copy one UTF-8 encoded character.
                let len = utf8_len(b).ok_or(())?;
                let s = std::str::from_utf8(bytes.get(i..i + len).ok_or(())?).map_err(|_| ())?;
                out.push_str(s);
                i += len;
            }
        }
    }
}

/// Encodes `s` as a JSON string literal (with surrounding quotes).
pub fn escape(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {
                out.push_str(&format!("\\u{:04x}", c as u32));
            }
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

fn hex4(bytes: &[u8], i: usize) -> Result<u32, ()> {
    let mut value = 0u32;
    for k in 0..4 {
        let b = *bytes.get(i + k).ok_or(())?;
        let d = match b {
            b'0'..=b'9' => u32::from(b - b'0'),
            b'a'..=b'f' => u32::from(b - b'a' + 10),
            b'A'..=b'F' => u32::from(b - b'A' + 10),
            _ => return Err(()),
        };
        value = (value << 4) | d;
    }
    Ok(value)
}

fn utf8_len(first: u8) -> Option<usize> {
    match first {
        0x00..=0x7F => Some(1),
        0xC2..=0xDF => Some(2),
        0xE0..=0xEF => Some(3),
        0xF0..=0xF4 => Some(4),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn round_trips_plain_text() {
        let esc = escape("Depart");
        assert_eq!(esc, "\"Depart\"");
        let (out, end) = unescape(esc.as_bytes(), 0).unwrap();
        assert_eq!(out, "Depart");
        assert_eq!(end, esc.len());
    }

    #[test]
    fn escapes_the_dangerous_characters() {
        let s = "a\"b\\c\nd\te";
        let (out, _) = unescape(escape(s).as_bytes(), 0).unwrap();
        assert_eq!(out, s);
    }

    #[test]
    fn escapes_every_control_char() {
        for c in 0u32..0x20 {
            let s = char::from_u32(c).unwrap().to_string();
            let (out, _) = unescape(escape(&s).as_bytes(), 0).unwrap();
            assert_eq!(out, s, "control char U+{c:04X}");
        }
    }

    #[test]
    fn accepts_all_json_short_escapes() {
        let (out, _) = unescape(br#""a\"b\\c\/d\b\f\n\re\td""#, 0).unwrap();
        assert_eq!(out, "a\"b\\c/d\u{8}\u{C}\n\re\td");
    }

    #[test]
    fn accepts_utf8_and_unicode_escapes() {
        let (out, _) = unescape("\"A\u{e9}\u{1F600}\"".as_bytes(), 0).unwrap();
        assert_eq!(out, "A\u{e9}\u{1F600}");
        // Surrogate pair for U+1F600.
        let (out, _) = unescape(b"\"\\uD83D\\uDE00\"", 0).unwrap();
        assert_eq!(out, "\u{1F600}");
    }

    #[test]
    fn rejects_lone_surrogates_and_bad_escapes() {
        assert!(unescape(b"\"\\uD83D\"", 0).is_err()); // high surrogate alone
        assert!(unescape(b"\"\\uDC00\"", 0).is_err()); // low surrogate alone
        assert!(unescape(b"\"\\x41\"", 0).is_err()); // unknown escape
        assert!(unescape(b"\"unterminated", 0).is_err());
        let raw_control = "\"\u{1}x\"";
        assert!(unescape(raw_control.as_bytes(), 0).is_err()); // raw control is invalid JSON
    }
}
