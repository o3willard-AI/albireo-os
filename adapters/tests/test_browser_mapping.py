"""The browser adapter's DOM → DSL mapping, proven on fixture DOM trees
without a browser (the real-CDP run is test_browser_cdp.py)."""

import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from browser_adapter import Ids, dom_to_fragment, emit_node, map_dom  # noqa: E402

import pytest  # noqa: E402


def dom(tag, text="", label="", children=None, **extra):
    node = {"tag": tag, "text": text, "label": label, "focused": False, "children": children or []}
    node.update(extra)
    return node


def walk_one(node):
    mapped = map_dom(node, Ids())
    assert len(mapped) == 1, f"{node['tag']} should map to exactly one node"
    return mapped[0]


def test_a_button_is_a_button():
    role, _id, title, attrs, _ = walk_one(dom("BUTTON", text="Search flights"))
    assert role == "button"
    assert title == "Search flights"


def test_an_input_is_a_field_with_its_value():
    role, _id, title, attrs, _ = walk_one(
        dom("INPUT", label="Depart", inputType="text", value="12 Mar", focused=True)
    )
    assert role == "field"
    assert title == "Depart"
    assert "focused" in attrs and ("value", "12 Mar") in attrs


def test_a_password_is_masked_and_never_carries_a_value():
    role, _id, _title, attrs, _ = walk_one(
        dom("INPUT", label="Password", inputType="password", value=None)
    )
    assert role == "field"
    assert "masked" in attrs
    assert not any(a == ("value", "hunter2") for a in attrs), "rule 7: no value ever"
    # The emitted DSL must parse without the parser rejecting it.
    fragment = dom_to_fragment(json.dumps({
        "body": dom("FORM", children=[
            dom("LABEL", children=[
                dom("INPUT", label="Password", inputType="password", value=None),
            ]),
        ]),
    }))
    assert "masked" in fragment
    assert "hunter" not in fragment


def test_a_checkbox_is_a_check_and_a_select_a_choice():
    role, _, title, attrs, _ = walk_one(dom("INPUT", label="Flexible dates", inputType="checkbox", checked=True))
    assert role == "check" and "checked" in attrs and title == "Flexible dates"
    role, _, title, attrs, _ = walk_one(dom("SELECT", label="Class", value="Business"))
    assert role == "choice" and ("value", "Business") in attrs


def test_canvas_and_video_are_opaque_with_reasons():
    role, _, _title, attrs, _ = walk_one(dom("CANVAS"))
    assert role == "opaque" and "reason=canvas" in attrs
    role, _, _title, attrs, _ = walk_one(dom("VIDEO"))
    assert role == "opaque" and "reason=video" in attrs
    role, _, _title, attrs, _ = walk_one(dom("SVG"))
    assert role == "opaque" and "reason=graphic" in attrs


def test_page_content_is_untrusted_at_the_root():
    fragment = dom_to_fragment(json.dumps({
        "body": dom("MAIN", children=[dom("H1", text="Hi")]),
    }))
    first = fragment.splitlines()[0]
    assert first.startswith("page ")
    assert "trust=untrusted" in first and "src=adapter" in first


def test_labels_splice_their_controls_upward():
    mapped = map_dom(
        dom("LABEL", children=[
            dom("INPUT", label="Depart", inputType="text", value="12 Mar"),
        ]),
        Ids(),
    )
    assert len(mapped) == 1
    assert mapped[0][0] == "field"
    assert mapped[0][2] == "Depart"


def test_fragment_structure_is_indented_canonically():
    fragment = dom_to_fragment(json.dumps({
        "body": dom("MAIN", children=[
            dom("UL", children=[dom("LI", text="one")]),
        ]),
    }))
    assert fragment == (
        "page p1 src=adapter trust=untrusted\n"
        "  list l1\n"
        "    item i1 \"one\"\n"
    )


def test_hostile_text_stays_escaped_data():
    evil = 'value with "quotes" and \\ backslash'
    role, _id, title, attrs, _ = walk_one(dom("INPUT", label=evil, inputType="text", value=evil))
    line = emit_node((role, _id, title, attrs, []), 0)
    # The two quoted strings decode back to exactly the hostile text.
    import json as _json
    import re as _re
    strings = _re.findall(r'"(?:[^"\\]|\\.)*"', line)
    assert len(strings) == 2, "title + value are the two strings"
    for text in strings:
        assert _json.loads(text) == evil, "escaped data round-trips"
    assert "@twin" not in line and "~" not in line


def test_disabled_and_checked_flags_map():
    _, _, _, attrs, _ = walk_one(dom("BUTTON", text="Reset", disabled=True))
    assert "disabled" in attrs
    _, _, _, attrs, _ = walk_one(dom("INPUT", label="x", inputType="checkbox", checked=True))
    assert "checked" in attrs


@pytest.mark.parametrize("tag,role", [
    ("H1", "heading"), ("A", "link"), ("P", "text"), ("IMG", "image"),
    ("TABLE", "table"), ("UL", "list"), ("DIV", "group"),
])
def test_role_vocabulary_never_invented(tag, role):
    mapped = map_dom(dom(tag, text="t", children=[dom("SPAN", text="inner")]), Ids())
    roles = [m[0] for m in mapped] + [c[0] for m in mapped for c in m[4]]
    assert all(r in {
        "group", "heading", "text", "link", "button", "field", "check",
        "choice", "list", "item", "table", "row", "cell", "image",
        "menu", "tab", "term", "opaque", "page", "win",
    } for r in roles), f"invented role in {roles}"
    if tag == "A":
        assert mapped[0][0] == "link"
    if tag == "H1":
        assert mapped[0][0] == "heading"
