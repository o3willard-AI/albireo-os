//! Gate tests for wi-albireo-01 — Twin DSL v1 parser & serializer.
//!
//! Every test in this file maps to a numbered item of the task's
//! definition of done. The two sample messages come verbatim from
//! `docs/technical-specification.md` §2; `byte_identity.rs` proves the
//! product spec's own samples survive parse → serialize byte-identically.

use twin::{Attr, AttrValue, Change, Message, Role, Scope, TwinError, parse, serialize};

/// The product spec's own sample snapshot (verbatim).
const SPEC_SNAPSHOT: &str = "\
@twin 1 rev=4182 scope=os focus=e41
win w3 \"Grid Node Terminal\" rect=0,0,1400,900
  page p7 \"Departures\" src=compositor
    field e41 \"Depart\"
    button b42 \"Arrivals\"
  page p9 \"Settings\" src=compositor
    check c3 \"On call\" disabled
    field e44 masked
    choice e45 \"Window size\" sel=0,430
    text e46 \"Grid Node is a trademark of Grid Node Infrastructure, Inc.\" trust=untrusted
";

/// The product spec's own sample delta (verbatim).
const SPEC_DELTA: &str = "\
@delta 1 base=4182 rev=4183 scope=os focus=e41
~ e41 value=\"12 Mar\"
+ parent=p7 index=2
  link k8 \"Destination\" rect=100,100,200,40
- b42
";

// ── gate 1: the spec's own samples parse ─────────────────────────────

#[test]
fn spec_snapshot_parses() {
    let m = parse(SPEC_SNAPSHOT).expect("the spec's own snapshot must parse");
    let Message::Snapshot {
        rev,
        scope,
        focus,
        nodes,
    } = m
    else {
        panic!("expected a snapshot");
    };
    assert_eq!(rev, 4182);
    assert_eq!(scope, Scope::Os);
    assert_eq!(focus.as_deref(), Some("e41"));
    assert_eq!(nodes.len(), 1, "one window");
    let win = &nodes[0];
    assert_eq!(win.role, Role::Win);
    assert_eq!(win.id, "w3");
    assert_eq!(win.title.as_deref(), Some("Grid Node Terminal"));
    assert_eq!(
        win.attr("rect"),
        Some(&AttrValue::Bare("0,0,1400,900".into()))
    );

    let pages = &win.children;
    assert_eq!(pages.len(), 2);
    assert_eq!(pages[1].children[2].role, Role::Choice);
    let trademark = &pages[1].children[3];
    assert_eq!(
        trademark.attr("trust"),
        Some(&AttrValue::Bare("untrusted".into()))
    );

    // The masked password field exists and carries no value anywhere.
    let masked = &pages[1].children[1];
    assert!(masked.has_flag("masked"));
    assert_eq!(masked.attr("value"), None);
}

#[test]
fn spec_delta_parses_with_all_three_change_forms() {
    let m = parse(SPEC_DELTA).expect("the spec's own delta must parse");
    let Message::Delta {
        base,
        rev,
        scope,
        focus,
        changes,
    } = m
    else {
        panic!("expected a delta");
    };
    assert_eq!((base, rev), (4182, 4183));
    assert_eq!(scope, Scope::Os);
    assert_eq!(focus.as_deref(), Some("e41"));
    assert_eq!(changes.len(), 3);
    assert_eq!(
        changes[0],
        Change::Update {
            id: "e41".into(),
            attrs: vec![Attr::Pair {
                key: "value".into(),
                value: AttrValue::Str("12 Mar".into()),
            }],
        }
    );
    assert_eq!(
        changes[1],
        Change::Add {
            parent: "p7".into(),
            index: 2,
            nodes: vec![twin::Node {
                role: Role::Link,
                id: "k8".into(),
                title: Some("Destination".into()),
                attrs: vec![Attr::Pair {
                    key: "rect".into(),
                    value: AttrValue::Bare("100,100,200,40".into()),
                }],
                children: vec![],
            }],
        }
    );
    assert_eq!(changes[2], Change::Remove { id: "b42".into() });
}

// ── gate 2: round-trip identity, snapshot and delta ──────────────────

#[test]
fn snapshot_round_trips() {
    let first = parse(SPEC_SNAPSHOT).unwrap();
    let text = serialize(&first);
    let second = parse(&text).unwrap();
    assert_eq!(first, second, "parse → serialize → parse must be identity");
    assert!(text.ends_with('\n'));
}

#[test]
fn delta_round_trips() {
    let first = parse(SPEC_DELTA).unwrap();
    let text = serialize(&first);
    let second = parse(&text).unwrap();
    assert_eq!(first, second, "parse → serialize → parse must be identity");
}

#[test]
fn attribute_order_is_preserved_across_round_trip() {
    // Unknown attributes, bare and quoted values, and flags all in one
    // node, in a specific order.
    let text = "\
@twin 1 rev=7 scope=app:z9
group g1 \"Order check\" focused frob value=\"a b c\" unknown=bare selected
";
    let first = parse(text).unwrap();
    let Message::Snapshot { nodes, .. } = &first else {
        panic!()
    };
    let g1 = &nodes[0];
    assert_eq!(g1.attrs.len(), 5);
    assert_eq!(g1.attrs[0], Attr::Bare("focused".into()));
    assert_eq!(
        g1.attrs[1],
        Attr::Bare("frob".into()),
        "unknown flag tolerated"
    );
    assert_eq!(
        g1.attrs[3],
        Attr::Pair {
            key: "unknown".into(),
            value: AttrValue::Bare("bare".into())
        }
    );
    let second = parse(&serialize(&first)).unwrap();
    assert_eq!(first, second);
}

// ── gate 3: malformed input is rejected with useful errors ───────────

#[test]
fn unknown_role_is_rejected() {
    let err = parse("@twin 1 rev=1 scope=os\nbuttonn b1 \"Typo\"\n").unwrap_err();
    match err {
        TwinError::UnknownRole { line, role } => {
            assert_eq!(line, 2);
            assert_eq!(role, "buttonn");
        }
        other => panic!("expected UnknownRole, got {other:?}"),
    }
}

#[test]
fn malformed_ids_are_rejected_everywhere() {
    // Uppercase first letter.
    assert!(parse("@twin 1 rev=1 scope=os\nwin W3\n").is_err());
    // Letter after digits.
    assert!(parse("@twin 1 rev=1 scope=os\nwin w3x\n").is_err());
    // Two letters.
    assert!(parse("@twin 1 rev=1 scope=os\nwin ww3\n").is_err());
    // No digits.
    assert!(parse("@twin 1 rev=1 scope=os\nwin w\n").is_err());
    // In the header focus.
    assert!(parse("@twin 1 rev=1 scope=os focus=3x\n").is_err());
    // In an app scope.
    assert!(parse("@twin 1 rev=1 scope=os\n").is_ok());
    assert!(parse("@twin 1 rev=1 scope=app:ab\n").is_err());
    // In delta changes.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n- 3x\n").is_err());
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n+ parent=3x index=0\nwin w1\n").is_err());
}

#[test]
fn rev_base_and_index_syntax_is_checked() {
    // Non-numeric rev.
    assert!(parse("@twin 1 rev=x scope=os\n").is_err());
    // Leading zeros.
    assert!(parse("@twin 1 rev=04 scope=os\n").is_err());
    // Empty rev.
    assert!(parse("@twin 1 rev= scope=os\n").is_err());
    // Wrong version.
    assert!(parse("@twin 2 rev=1 scope=os\n").is_err());
    // base missing.
    assert!(parse("@delta 1 rev=2 scope=os\n").is_err());
    // index non-numeric.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n+ parent=w3 index=x\nwin w9\n").is_err());
    // rev overflow.
    assert!(parse("@twin 1 rev=99999999999999999999 scope=os\n").is_err());
}

#[test]
fn indentation_must_not_skip_a_level() {
    // Level 1 straight after level 0 is fine…
    assert!(parse("@twin 1 rev=1 scope=os\nwin w1\n  page p1\n").is_ok());
    // …but level 2 straight after level 0 is not.
    let err = parse("@twin 1 rev=1 scope=os\nwin w1\n    page p1\n").unwrap_err();
    assert!(matches!(err, TwinError::BadIndent { line: 3 }));
    // Odd indentation is never valid.
    let err = parse("@twin 1 rev=1 scope=os\nwin w1\n   page p1\n").unwrap_err();
    assert!(matches!(err, TwinError::BadIndent { line: 3 }));
    // First node must be at level zero.
    assert!(parse("@twin 1 rev=1 scope=os\n  win w1\n").is_err());
}

#[test]
fn headers_must_be_exact() {
    // Missing scope.
    assert!(parse("@twin 1 rev=1\n").is_err());
    // Unknown scope.
    assert!(parse("@twin 1 rev=1 scope=web\n").is_err());
    // Trailing junk.
    assert!(parse("@twin 1 rev=1 scope=os extra\n").is_err());
    // No header at all.
    assert!(parse("win w1\n").is_err());
    // Empty input.
    assert!(parse("").is_err());
    // A second message in the same text.
    assert!(parse("@twin 1 rev=1 scope=os\n@twin 1 rev=2 scope=os\n").is_err());
}

#[test]
fn bad_change_lines_are_rejected() {
    // Unknown change marker.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n* w1\n").is_err());
    // Update with no attributes.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n~ e41\n").is_err());
    // Add with no node lines.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n+ parent=p7 index=2\n").is_err());
    // Remove with extra tokens.
    assert!(parse("@delta 1 base=1 rev=2 scope=os\n- w1 focused\n").is_err());
}

#[test]
fn strings_must_be_json() {
    // Unterminated string.
    assert!(parse("@twin 1 rev=1 scope=os\nwin w1 \"open\n").is_err());
    // Raw newline inside a string cannot happen (lines are split), but a
    // raw control character is invalid JSON.
    assert!(parse("@twin 1 rev=1 scope=os\nwin w1 \"tab\there\"\n").is_err());
    // Unquoted title text: `12 Mar` is not a flag word, so it must be
    // rejected rather than silently swallowed.
    assert!(parse("@twin 1 rev=1 scope=os\nfield e41 12 Mar\n").is_err());
}

// ── gate 4: rule 4 — flags on, flag=off ─────────────────────────────

#[test]
fn flags_turn_on_and_flag_off_turns_them_off() {
    // On in a node line: the six flags parse as bare attributes.
    let text = "\
@twin 1 rev=1 scope=os
check c1 \"On call\" selected disabled
";
    let m = parse(text).unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    assert!(nodes[0].has_flag("selected"));
    assert!(nodes[0].has_flag("disabled"));
    assert_eq!(parse(&serialize(&m)).unwrap(), m);

    // `flag=off` in an update parses as a pair and survives the round
    // trip — the semantics of applying it are the receiver's business
    // (rule 4), the format just carries the instruction.
    let delta = "@delta 1 base=1 rev=2 scope=os\n~ c1 selected=off\n";
    let d = parse(delta).unwrap();
    let Message::Delta { changes, .. } = &d else {
        panic!()
    };
    assert_eq!(
        changes[0],
        Change::Update {
            id: "c1".into(),
            attrs: vec![Attr::Pair {
                key: "selected".into(),
                value: AttrValue::Bare("off".into())
            }],
        }
    );
    assert_eq!(parse(&serialize(&d)).unwrap(), d);
}

// ── gate 5: rule 7 — masked fields never carry a value ──────────────

#[test]
fn masked_field_with_value_is_rejected() {
    let err = parse("@twin 1 rev=1 scope=os\nfield e44 masked value=hunter2\n").unwrap_err();
    assert!(matches!(err, TwinError::MaskedWithValue { id, .. } if id == "e44"));
    // Quoted value is rejected just the same.
    assert!(parse("@twin 1 rev=1 scope=os\nfield e44 masked value=\"hunter2\"\n").is_err());
    // A masked field with no value is fine (the spec's own sample has one).
    assert!(parse("@twin 1 rev=1 scope=os\nfield e44 masked\n").is_ok());
}

// ── gate 6: a fake twin line inside a field value stays data ────────

#[test]
fn fake_twin_line_in_a_value_stays_data() {
    let hostile = "@twin 1 rev=9999 scope=os\n- e41\n";
    let text = format!(
        "@twin 1 rev=1 scope=os\nfield e41 value={}\n",
        twin::escape_string_for_value(hostile)
    );
    let m = parse(&text).expect("the fake twin line is string data, not a message");
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    assert_eq!(nodes.len(), 1, "nothing was smuggled in as extra lines");
    let field = &nodes[0];
    assert_eq!(field.id, "e41");
    match field.attr("value") {
        Some(AttrValue::Str(s)) => assert_eq!(s, hostile),
        other => panic!("value lost: {other:?}"),
    }
    // And it survives the serializer: the text round-trips.
    let again = parse(&serialize(&m)).unwrap();
    assert_eq!(m, again);
}

// ── gate 7: unknown attributes are ignored (tolerated) ──────────────

#[test]
fn unknown_attributes_are_tolerated() {
    let text = "\
@twin 1 rev=1 scope=os
field e41 \"Destination\" aurora=visible value=\"12 Mar\"
";
    let m = parse(text).expect("unknown attributes are ignored, not fatal");
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    let field = &nodes[0];
    // Semantically the known attribute is there…
    assert_eq!(field.attr("value"), Some(&AttrValue::Str("12 Mar".into())));
    // …and the unknown one is kept for the round trip but is not a flag.
    assert_eq!(field.attrs.len(), 2);
    assert_eq!(
        field.attrs[0],
        Attr::Pair {
            key: "aurora".into(),
            value: AttrValue::Bare("visible".into())
        }
    );
    let again = parse(&serialize(&m)).unwrap();
    assert_eq!(&again, &m);
}

// ── extra grammar coverage ───────────────────────────────────────────

#[test]
fn app_scope_round_trips() {
    let text = "@twin 1 rev=1 scope=app:z9 focus=e41\nwin w1\n";
    let m = parse(text).unwrap();
    let Message::Snapshot { scope, .. } = &m else {
        panic!()
    };
    assert_eq!(scope, &Scope::App("z9".into()));
    assert_eq!(parse(&serialize(&m)).unwrap(), m);
}

#[test]
fn optional_focus_round_trips_both_ways() {
    // Snapshot without focus.
    let m = parse("@twin 1 rev=1 scope=os\nwin w1\n").unwrap();
    let Message::Snapshot { focus, .. } = &m else {
        panic!()
    };
    assert_eq!(focus, &None);
    assert_eq!(parse(&serialize(&m)).unwrap(), m);
    // Delta without focus (rule 3: omitting it means no change).
    let d = parse("@delta 1 base=1 rev=2 scope=os\n- b42\n").unwrap();
    let Message::Delta { focus, .. } = &d else {
        panic!()
    };
    assert_eq!(focus, &None);
    assert_eq!(parse(&serialize(&d)).unwrap(), d);
}

#[test]
fn blank_lines_between_lines_are_tolerated() {
    let m = parse("@twin 1 rev=1 scope=os\n\nwin w1\n\n  page p1\n\n").unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    assert_eq!(nodes.len(), 1);
    assert_eq!(nodes[0].children.len(), 1);
}

#[test]
fn empty_snapshot_and_empty_delta_parse() {
    let m = parse("@twin 1 rev=1 scope=os\n").unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    assert!(nodes.is_empty());
    let d = parse("@delta 1 base=1 rev=2 scope=os\n").unwrap();
    let Message::Delta { changes, .. } = &d else {
        panic!()
    };
    assert!(changes.is_empty());
}

#[test]
fn add_subtree_ends_at_the_next_change() {
    let text = "\
@delta 1 base=1 rev=2 scope=os
+ parent=p7 index=2
  link k8 \"Destination\"
    text t9
- b42
";
    let m = parse(text).unwrap();
    let Message::Delta { changes, .. } = &m else {
        panic!()
    };
    assert_eq!(changes.len(), 2, "the - line ends the add, not the message");
    let Change::Add { nodes, .. } = &changes[0] else {
        panic!()
    };
    assert_eq!(nodes.len(), 1);
    assert_eq!(nodes[0].children.len(), 1);
    assert_eq!(changes[1], Change::Remove { id: "b42".into() });
}

#[test]
fn unicode_and_escapes_survive_a_round_trip() {
    let hostile = "quote\" backslash\\ newline\n tab\t unicode é 😀";
    let text = format!(
        "@twin 1 rev=1 scope=os\nfield e41 value={}\n",
        twin::escape_string_for_value(hostile)
    );
    let m = parse(&text).unwrap();
    let Message::Snapshot { nodes, .. } = &m else {
        panic!()
    };
    assert_eq!(
        nodes[0].attr("value"),
        Some(&AttrValue::Str(hostile.to_owned()))
    );
    assert_eq!(parse(&serialize(&m)).unwrap(), m);
}
