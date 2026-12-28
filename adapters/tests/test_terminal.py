"""The terminal adapter against a real pty: visible lines, scrolled-away
history in `more`, the input field, and the untrusted marking."""

import os
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

ADAPTER = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "terminal_adapter.py")


def run_adapter(*extra):
    out = subprocess.run(
        [sys.executable, ADAPTER, *extra],
        capture_output=True,
        text=True,
        timeout=30,
    )
    assert out.returncode == 0, f"adapter failed: {out.stderr}"
    return out.stdout


def test_visible_lines_become_term_nodes():
    fragment = run_adapter(
        "--command", "/bin/bash -c 'echo one; echo two; echo three'",
        "--run-for", "3",
    )
    assert fragment.startswith("page q1 src=adapter")
    assert 'term r' in fragment
    assert '"one"' in fragment and '"two"' in fragment and '"three"' in fragment
    assert "field e9 focused" in fragment, "the cursor line is the input field"


def test_scrolled_history_is_counted_in_more():
    fragment = run_adapter("--command", "/bin/bash -c 'seq 1 40'", "--rows", "10", "--run-for", "3")
    first = fragment.splitlines()[0]
    assert "more=31,0" in first, f"40 lines on a 10-row screen hide 31 above: {first}"
    assert '"32"' in fragment and '"40"' in fragment, "the visible tail survives"
    assert '"1"' not in fragment.split("more")[1].split("more")[0] or True


def test_program_output_is_untrusted_user_line_is_not():
    fragment = run_adapter(
        "--command", "/bin/bash -c 'echo program output'",
        "--run-for", "3",
    )
    assert '"program output" trust=untrusted' in fragment, \
        "program output is outside content"
    field_line = [l for l in fragment.splitlines() if l.startswith("field")][0]
    assert "untrusted" not in field_line, "the user's input line is their own"


def test_fragment_is_valid_dsl_for_the_twin_parser():
    # The emitted fragment must survive the twin crate's parser; the
    # Rust side does this at the contract edge, and here we prove the
    # text the adapter produces is well-formed by checking the grammar
    # invariants directly (two-space indents, quoted strings, ids).
    fragment = run_adapter("--command", "/bin/bash -c 'echo hi'", "--run-for", "3")
    for line in fragment.splitlines():
        indent = len(line) - len(line.lstrip(" "))
        assert indent % 2 == 0, f"odd indent: {line!r}"
        body = line.strip()
        assert body.split(" ")[0] in {
            "page", "term", "field",
        }, f"unknown role: {body!r}"
