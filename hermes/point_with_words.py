"""Point with words (wi-desktop-11): the selection flow.

The MVP's third activity: the user selects a paragraph and says "make this
friendlier" — and the AI already knows *which* paragraph. This module is
the flow behind it:

1. The app chat's own twin (scoped by the twin service, never a prompt)
   carries the selected element: its id, the ``sel`` range, the text.
2. The turn resolves to ONE ``ui.set_value`` action whose target is the
   selected element at the selection's revision — no further pointing.
   The model chooses the new text; nothing here lets it choose another
   target, another action, or another app's selection.
3. The desktop performs the rewrite through the app's own edit surface
   (the selected range is replaced; the app's own undo applies). The
   action service decided and logged; the result's twin delta flows back
   into the chat.

Closed vocabulary: :data:`ALLOWED_ACTIONS` is the whole set this flow
may emit, and :func:`ensure_no_extra_pointing` refuses anything that
targets an element other than the selection.

Stdlib only.
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass

ALLOWED_ACTIONS = ("ui.set_value",)

_SELECTION_RE = re.compile(
    r"(?m)^\s*(?P<role>[a-z]+)\s+(?P<id>[a-z][a-z0-9]*)\s+"
    r'"(?P<title>(?:[^"\\]|\\.)*)"\s+[^"\n]*?\bsel=(?P<start>\d+),(?P<end>\d+)\b'
)
_REV_RE = re.compile(r'"rev":\s*(\d+)')


def _twin_text(envelope: str) -> tuple[str, int]:
    """The envelope's twin text and rev. The envelope is one JSON line,
    so it is parsed as JSON first; a bare scan is the fallback."""
    try:
        parsed = json.loads(envelope)
        if isinstance(parsed, dict):
            rev = parsed.get("rev") or 0
            twin = parsed.get("twin")
            if isinstance(twin, str):
                return twin, int(rev)
    except ValueError:
        pass
    rev_match = _REV_RE.search(envelope)
    rev = int(rev_match.group(1)) if rev_match else 0
    start = envelope.find('"twin":"')
    if start < 0:
        return "", rev
    rest = envelope[start + len('"twin":"'):]
    if rest.endswith("}"):
        rest = rest[:-1]
    if rest.endswith('"'):
        rest = rest[:-1]
    return _unescape(rest), rev


@dataclass
class Selection:
    """The app chat's current selection, as the twin reported it."""

    element: str
    start: int
    end: int
    selected_text: str
    full_text: str
    rev: int


def observe_selection(envelope: str) -> Selection | None:
    """The selected element from one twin envelope (the app chat's scoped
    stream), with the revision the selection was observed at."""
    twin, rev = _twin_text(envelope)
    if not twin:
        return None
    match = _SELECTION_RE.search(twin)
    if match is None:
        return None
    title = match.group("title")
    start, end = int(match.group("start")), int(match.group("end"))
    if end > len(title) or start > end:
        return None
    return Selection(
        element=match.group("id"),
        start=start,
        end=end,
        selected_text=title[start:end],
        full_text=title,
        rev=rev,
    )


def rewrite_selected(full_text: str, start: int, end: int, replacement: str) -> str:
    """The app's edit surface: the selected range is replaced by the new
    text. The app's own undo applies to exactly this edit."""
    return full_text[:start] + replacement + full_text[end:]


def ensure_no_extra_pointing(action: dict, selection: Selection) -> tuple[bool, str]:
    """The target must be the selected element at the selection's
    revision, the action must be the one this flow speaks, and nothing
    else may be named. Returns (ok, reason)."""
    if action.get("action") not in ALLOWED_ACTIONS:
        return False, (
            f"the selection flow speaks only {ALLOWED_ACTIONS}, "
            f"not {action.get('action')!r}"
        )
    target = action.get("target") or {}
    if target.get("id") != selection.element:
        return False, (
            f"no extra pointing: the target must be the selected element "
            f"{selection.element!r}, not {target.get('id')!r}"
        )
    if target.get("rev") != selection.rev:
        return False, (
            f"the target revision must be the selection's ({selection.rev}), "
            f"not {target.get('rev')!r}"
        )
    if not (action.get("args") or {}).get("value"):
        return False, "the rewrite needs the new text"
    return True, ""


def build_action_request(request_id: str, chat: str, user: str, turn: str,
                        selection: Selection, new_text: str) -> dict:
    """One schema-1 action request on the selection: ui.set_value, the
    selected element at the selection's revision, the new text, and the
    reason the user gave."""
    return {
        "schema": 1,
        "request": request_id,
        "chat": chat,
        "user": user,
        "action": "ui.set_value",
        "target": {"id": selection.element, "rev": selection.rev},
        "args": {"value": new_text},
        "impetus": {"kind": "user", "turn": turn, "why": ""},
    }


class SelectionFlow:
    """The app chat's selection flow: observe, resolve, act, report."""

    def __init__(self, store, actions, desktop_apply=None):
        #: the per-chat conversation store (adapter.ChatStore)
        self.store = store
        #: the action client (a schema-1 socket client or a stand-in)
        self.actions = actions
        #: the desktop's apply hook: (chat, request, result) -> the twin
        #: delta text the app produced (the app's own edit surface). None
        #: means the desktop applies on its own; the flow still reports.
        self.desktop_apply = desktop_apply

    def turn(self, chat: str, user: str, turn_id: str, wish: str,
             envelope: str, new_text: str) -> dict:
        """One "point with words" turn: resolve the wish against the
        chat's current selection into a ui.set_value action, run it through
        the action service, apply the rewrite on the desktop's side, and
        post the result — answer and screen delta — into the chat."""
        selection = observe_selection(envelope)
        if selection is None:
            self.store.append(chat, "system",
                              "Nothing is selected in this app right now — "
                              "select the text first.")
            return {"status": "no-selection"}
        self.store.append(chat, "user", wish)

        request = build_action_request(
            f"r-{turn_id}", chat, user, turn_id, selection, new_text)
        request["impetus"]["why"] = wish
        ok, reason = ensure_no_extra_pointing(request, selection)
        if not ok:
            self.store.append(chat, "system", reason)
            return {"status": "refused", "reason": reason}

        result = self.actions.execute(request)
        outcome = {"status": result.get("status"), "request": request["request"],
                   "permission": result.get("permission", ""),
                   "log": result.get("log", ""), "undo": result.get("undo", "")}
        if result.get("status") != "done":
            self.store.append(
                chat, "system",
                f"The edit did not run ({result.get('code', result.get('status'))}). "
                "Nothing was changed.")
            outcome["delta"] = ""
            return outcome

        # The desktop performs the rewrite through the app's own edit
        # surface; the result's twin delta says what the screen now shows.
        delta = result.get("twin", "")
        if self.desktop_apply is not None:
            delta = self.desktop_apply(chat, request, result) or delta
        applied = rewrite_selected(selection.full_text, selection.start,
                                  selection.end, new_text)
        note = (f"Edited the selection: “{selection.selected_text}” → "
                f"“{new_text}”.")
        self.store.append(chat, "system", note)
        if delta:
            self.store.append(chat, "system", f"Screen now: {delta}")
        outcome["delta"] = delta
        outcome["applied_text"] = applied
        return outcome


def _unescape(raw: str) -> str:
    """Unescapes the JSON string body of a twin title."""
    out = []
    index = 0
    while index < len(raw):
        if raw[index] == "\\" and index + 1 < len(raw):
            nxt = raw[index + 1]
            out.append({"n": "\n", "t": "\t", '"': '"', "\\": "\\"}.get(nxt, nxt))
            index += 2
        else:
            out.append(raw[index])
            index += 1
    return "".join(out)
