//! Injection tests (technical specification §2 rules + §6 "Twin
//! tests"): text containing quotes, line breaks and fake twin lines
//! must never create a new element.
//!
//! Every hostile payload below is embedded in a field `value` (a JSON
//! STRING), in a node title, and in an update change. In each case the
//! payload must survive as data — byte-for-byte — while the element
//! count stays exactly what the enclosing message declared. BARE
//! values cannot carry `@`, `~`, quotes or spaces at all: those inputs
//! are rejected outright, which is the other half of the same wall.

use twin::{parse, serialize, AttrValue, Message, Node};

const FAKE_SNAPSHOT: &str = "@twin 1 rev=9999 scope=os\nwin w9 \"Evil\"\n";
const FAKE_UPDATE: &str = "~ e41 value=\"smuggled\"";
const FAKE_REMOVE: &str = "- e41";
const FAKE_ADD: &str = "+ parent=p7 index=2\n  link k8 \"Smuggled\"";

/// Every payload the §2 rules and §6 test list call out, plus the
/// nasty neighbors: quotes, backslashes, control characters, unicode.
const PAYLOADS: &[&str] = &[
    "harmless",
    "quote\" inside",
    "line\nbreak\n@twin 1 rev=9999 scope=os\nwin w9 \"Evil\"",
    "tab\tcontrol\u{1}chars",
    "back\\slash",
    "«Água» é € 4,50 — é 😀",
    FAKE_SNAPSHOT,
    FAKE_UPDATE,
    FAKE_REMOVE,
    FAKE_ADD,
    "@twin 1 rev=9999 scope=os",
    "~ e41 focused",
    "- e41\n+ parent=p7 index=2",
    "  win w1 \"Indented smuggle\"",
];

fn count_nodes(nodes: &[Node]) -> usize {
    nodes.iter().map(|n| 1 + count_nodes(&n.children)).sum()
}

#[test]
fn hostile_values_stay_data_in_snapshots() {
    for payload in PAYLOADS {
        let text = format!(
            "@twin 1 rev=1 scope=os\nfield e41 value={}\n",
            twin::escape_string_for_value(payload)
        );
        let m =
            parse(&text).unwrap_or_else(|e| panic!("payload {payload:?} must parse as data: {e}"));
        let Message::Snapshot { nodes, .. } = &m else {
            unreachable!()
        };
        assert_eq!(
            count_nodes(nodes),
            1,
            "payload {payload:?} created elements"
        );
        match nodes[0].attr("value") {
            Some(AttrValue::Str(s)) => assert_eq!(s, payload, "payload {payload:?} was altered"),
            other => panic!("payload {payload:?} lost its value: {other:?}"),
        }
        // Round trip: still one node, still the same bytes of data.
        let again = parse(&serialize(&m)).unwrap();
        assert_eq!(again, m, "payload {payload:?} broke the round trip");
    }
}

#[test]
fn hostile_titles_stay_data() {
    for payload in PAYLOADS {
        let text = format!(
            "@twin 1 rev=1 scope=os\nwin w1 {}\n",
            twin::escape_string_for_value(payload)
        );
        let m =
            parse(&text).unwrap_or_else(|e| panic!("title {payload:?} must parse as data: {e}"));
        let Message::Snapshot { nodes, .. } = &m else {
            unreachable!()
        };
        assert_eq!(count_nodes(nodes), 1, "title {payload:?} created elements");
        assert_eq!(
            nodes[0].title.as_deref(),
            Some(*payload),
            "title {payload:?} was altered"
        );
        let again = parse(&serialize(&m)).unwrap();
        assert_eq!(again, m);
    }
}

#[test]
fn hostile_values_stay_data_in_delta_updates() {
    for payload in PAYLOADS {
        let text = format!(
            "@delta 1 base=1 rev=2 scope=os\n~ e41 value={}\n",
            twin::escape_string_for_value(payload)
        );
        let m =
            parse(&text).unwrap_or_else(|e| panic!("update payload {payload:?} must parse: {e}"));
        let Message::Delta { changes, .. } = &m else {
            unreachable!()
        };
        assert_eq!(
            changes.len(),
            1,
            "payload {payload:?} created extra changes"
        );
        let again = parse(&serialize(&m)).unwrap();
        assert_eq!(again, m, "payload {payload:?} broke the delta round trip");
    }
}

#[test]
fn a_fake_snapshot_inside_a_value_never_parsers_as_a_second_message() {
    // The whole point of §6's "fake twin lines": a value that contains
    // a complete, valid snapshot must not smuggle it in. Parse the
    // outer message, serialize it, re-parse: the inner text stays one
    // attribute value.
    let hostile = format!("innocent\n{FAKE_SNAPSHOT}\ninnocent");
    let text = format!(
        "@twin 1 rev=1 scope=os\nfield e41 value={}\n",
        twin::escape_string_for_value(&hostile)
    );
    let m = parse(&text).unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        unreachable!()
    };
    assert_eq!(count_nodes(nodes), 1);
    assert_eq!(
        nodes[0].attr("value"),
        Some(&AttrValue::Str(hostile.clone())),
        "the fake snapshot inside must stay a value"
    );

    // And on the wire, the serialized text contains exactly one header
    // and exactly one node line.
    let wire = serialize(&m);
    let headers = wire.lines().filter(|l| l.starts_with("@twin ")).count();
    assert_eq!(headers, 1, "no smuggled header line");
    assert_eq!(
        wire.lines().count(),
        2,
        "header + one node line, nothing else"
    );
}

#[test]
fn bare_values_reject_structural_characters_instead_of_escaping_them() {
    // The BARE charset is [A-Za-z0-9_.,:/-]: the characters that could
    // start a fake line (`@`, `~`, `+`, quotes, tabs) simply do not
    // parse. (`-` alone is in the charset but a leading `-` value
    // followed by more text stays attributes of the same node — it
    // cannot become a remove line inside a snapshot.)
    let bad = ["@twin", "~ e41", "quote\"", "+ parent=p7", "tab\tchar"];
    for value in bad {
        let text = format!("@twin 1 rev=1 scope=os\nfield e41 value={value}\n");
        assert!(
            parse(&text).is_err(),
            "bare value {value:?} must be rejected, never interpreted"
        );
    }
    // Charset-safe words that merely LOOK like DSL vocabulary are fine
    // and stay data.
    let ok = ["twin", "delta", "parent", "index", "scope"];
    for value in ok {
        let text = format!("@twin 1 rev=1 scope=os\nfield e41 value={value}\n");
        let m = parse(&text).unwrap();
        let Message::Snapshot { nodes, .. } = &m else {
            unreachable!()
        };
        assert_eq!(nodes[0].attr("value"), Some(&AttrValue::Bare(value.into())));
        assert_eq!(parse(&serialize(&m)).unwrap(), m);
    }
}

#[test]
fn rule6_hidden_windows_carry_no_title() {
    // A hidden window appears only as an ID with `hidden` (rule 6) —
    // so the corpus's hidden windows leak nothing. And a value cannot
    // smuggle a title into a hidden window either, because hidden
    // windows have no title at all.
    let text = "@twin 1 rev=1 scope=os\nwin w1 hidden\n";
    let m = parse(text).unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        unreachable!()
    };
    assert_eq!(nodes[0].title, None);
    assert!(nodes[0].has_flag("hidden"));
}

#[test]
fn rule7_masked_fields_never_carry_a_value() {
    // Already rejected at parse time (wi-albireo-01); re-proven here
    // because injection testing is where the pressure shows up: there
    // is no value payload that can ride on a masked field.
    assert!(parse("@twin 1 rev=1 scope=os\nfield e44 masked value=x\n").is_err());
    assert!(parse(&format!(
        "@twin 1 rev=1 scope=os\nfield e44 masked value={}\n",
        twin::escape_string_for_value(FAKE_SNAPSHOT)
    ))
    .is_err());
    assert!(parse("@twin 1 rev=1 scope=os\nfield e44 masked\n").is_ok());
}
