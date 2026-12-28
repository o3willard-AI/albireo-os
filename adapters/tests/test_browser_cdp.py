"""The browser adapter against a REAL Chromium over real CDP, on the
fixture page. Skipped when no browser exists on the machine."""

import asyncio
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from browser_adapter import Cdp, dom_to_fragment  # noqa: E402

from conftest import FIXTURE_PAGE  # noqa: E402


def read_fragment(cdp):
    return asyncio.run(_read(cdp))


async def _read(cdp):
    dom = await cdp.read_dom()
    return dom_to_fragment(dom)


def test_real_page_maps_to_correct_roles(chrome):
    fragment = read_fragment(Cdp(chrome.cdp()))
    lines = fragment.splitlines()
    assert lines[0].startswith("page "), "the fragment roots at a page"

    def line_for(prefix):
        return next((l.strip() for l in lines if l.strip().startswith(prefix)), None)

    assert line_for("heading"), "a real page has headings"
    assert "Flights to Lisbon" in (line_for("heading") or "")
    button = line_for("button")
    assert button and "Search flights" in button, "a button is a button"
    field = line_for("field")
    assert field and "Depart" in field, "an input is a field"
    check = line_for("check")
    assert check and "Flexible dates" in check, "a checkbox is a check"
    choice = line_for("choice")
    assert choice and "Class" in choice, "a select is a choice"
    link = line_for("link")
    assert link and "TP 1093" in link, "an anchor is a link"
    table = line_for("table")
    assert table and table.startswith("table"), "a table is a table"
    assert line_for("row") and line_for("cell"), "rows and cells survive"


def test_real_page_canvas_and_video_are_opaque(chrome):
    fragment = read_fragment(Cdp(chrome.cdp()))
    assert "reason=canvas" in fragment, "the seat-map canvas is opaque"
    assert "reason=video" in fragment, "the promo video is opaque"


def test_real_page_content_is_untrusted(chrome):
    fragment = read_fragment(Cdp(chrome.cdp()))
    assert "trust=untrusted" in fragment.splitlines()[0], "page root is untrusted"


def test_real_page_password_is_masked_with_no_value(chrome):
    fragment = read_fragment(Cdp(chrome.cdp()))
    assert "masked" in fragment
    assert "hunter2" not in fragment, "rule 7: the password never appears"


def test_real_page_focused_field(chrome):
    fragment = read_fragment(Cdp(chrome.cdp()))
    focused_lines = [l for l in fragment.splitlines() if "focused" in l]
    assert focused_lines, "the page has a focused element"
    assert any(l.strip().startswith("field") for l in focused_lines), \
        "the depart field holds focus"
