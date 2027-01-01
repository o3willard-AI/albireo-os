"""Hermetic tests for the "point with words" selection flow
(wi-desktop-11), plus one integration run against the REAL action
service binary — the wire contract is the judge.

Run: python3 -m unittest hermes.test_point_with_words
"""

# Toolchain note (wi-desktop-14): these drivers shell out to whatever `go`
# is on PATH to build the services first. The modules require go >= 1.24
# (their go.mod directive); an older go on PATH fails with "toolchain not
# available" on an offline box. Ensure a go >= 1.24 is on PATH before
# running (go1.27.5 is what the verified runs used).

from __future__ import annotations

import json
import os
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO / "hermes"))

import point_with_words as pww  # noqa: E402

# One app-chat envelope: the editor app's focused window carries the
# selected paragraph. (On the wire the twin text is JSON-escaped.)
EDITOR_ENVELOPE = json.dumps({
    "schema": 1, "kind": "snapshot", "scope": "app:editor",
    "chat": "c-9", "rev": 41,
    "twin": 'win w1 "Notes" app=editor rect=0,0,1400,900 focused\n'
            '  text e1 "Dear sir, I am writing to inform you." sel=0,9\n',
})

# The other app has a selection of its own — an app chat must never see
# it (the twin service scopes; the flow must not look for it either).
BROWSER_ENVELOPE = json.dumps({
    "schema": 1, "kind": "snapshot", "scope": "app:browser",
    "chat": "c-8", "rev": 41,
    "twin": 'win w2 "Flights" app=browser\n'
            '  text e9 "Depart 12 Mar" sel=7,13\n',
})


class ObserveTests(unittest.TestCase):
    def test_the_selection_is_read_from_the_app_scoped_twin(self):
        selection = pww.observe_selection(EDITOR_ENVELOPE)
        self.assertIsNotNone(selection)
        self.assertEqual(selection.element, "e1")
        self.assertEqual((selection.start, selection.end), (0, 9))
        self.assertEqual(selection.selected_text, "Dear sir,")
        self.assertEqual(selection.rev, 41,
                         "the selection's rev is the action's target rev")

    def test_no_selection_yields_none(self):
        plain = json.dumps({"schema": 1, "kind": "snapshot",
                            "scope": "app:editor", "rev": 2,
                            "twin": 'win w1 "Notes" app=editor\n'
                                    '  text e1 "Nothing selected"\n'})
        self.assertIsNone(pww.observe_selection(plain))

    def test_the_browser_selection_is_not_the_editor_chats(self):
        # The flow only ever reads the app chat's own envelope; but even
        # handed the other app's envelope, what it finds is that app's
        # selection — never a mix.
        browser = pww.observe_selection(BROWSER_ENVELOPE)
        self.assertEqual(browser.element, "e9")
        self.assertEqual(browser.selected_text, "12 Mar")
        self.assertNotEqual(browser.element,
                            pww.observe_selection(EDITOR_ENVELOPE).element)


class RewriteTests(unittest.TestCase):
    def test_the_selected_range_is_replaced(self):
        self.assertEqual(
            pww.rewrite_selected("Dear sir, I am writing.", 0, 9, "Hello there,"),
            "Hello there, I am writing.")

    def test_a_mid_paragraph_selection_replaces_only_itself(self):
        self.assertEqual(
            pww.rewrite_selected("alpha beta gamma", 6, 10, "ALPHA"),
            "alpha ALPHA gamma")


class NoExtraPointingTests(unittest.TestCase):
    def setUp(self):
        self.selection = pww.observe_selection(EDITOR_ENVELOPE)

    def test_the_action_targets_the_selection_at_its_rev(self):
        request = pww.build_action_request(
            "r-1", "c-9", "alex", "t-1", self.selection, "Hello there,")
        ok, reason = pww.ensure_no_extra_pointing(request, self.selection)
        self.assertTrue(ok, reason)
        self.assertEqual(request["action"], "ui.set_value")
        self.assertEqual(request["target"], {"id": "e1", "rev": 41})
        self.assertEqual(request["args"]["value"], "Hello there,")

    def test_another_element_is_refused(self):
        request = pww.build_action_request(
            "r-1", "c-9", "alex", "t-1", self.selection, "x")
        request["target"]["id"] = "e2"
        ok, reason = pww.ensure_no_extra_pointing(request, self.selection)
        self.assertFalse(ok)
        self.assertIn("no extra pointing", reason)

    def test_a_stale_rev_is_refused(self):
        request = pww.build_action_request(
            "r-1", "c-9", "alex", "t-1", self.selection, "x")
        request["target"]["rev"] = 40
        ok, reason = pww.ensure_no_extra_pointing(request, self.selection)
        self.assertFalse(ok)
        self.assertIn("revision", reason)

    def test_any_other_action_is_refused(self):
        for action in ("ui.click", "file.write", "command.run"):
            request = pww.build_action_request(
                "r-1", "c-9", "alex", "t-1", self.selection, "x")
            request["action"] = action
            ok, reason = pww.ensure_no_extra_pointing(request, self.selection)
            self.assertFalse(ok, f"{action} slipped through")
        request = pww.build_action_request(
            "r-1", "c-9", "alex", "t-1", self.selection, "")
        ok, _ = pww.ensure_no_extra_pointing(request, self.selection)
        self.assertFalse(ok, "an empty rewrite slipped through")


class FakeActionClient:
    """The action client as the flow uses it, answering canned results."""

    def __init__(self, result):
        self.result = result
        self.requests = []

    def execute(self, request):
        self.requests.append(request)
        return self.result


class RecordingDesktop:
    """The desktop's apply hook: the app's own edit surface."""

    def __init__(self):
        self.applied = []

    def __call__(self, chat, request, result):
        self.applied.append((chat, request))
        return "~ e1 value=\"Hello there, I am writing to inform you.\""


class FlowTests(unittest.TestCase):
    def setUp(self):
        import adapter
        self.store = adapter.ChatStore(Path(tempfile.mkdtemp()) / "chats")
        self.desktop = RecordingDesktop()

    def flow(self, result):
        return pww.SelectionFlow(
            self.store, FakeActionClient(result), desktop_apply=self.desktop)

    def test_the_full_activity_without_extra_pointing(self):
        """Gate 4 as a scripted flow: select → 'make this friendlier' →
        the ui.* action on the selection → the app's text replaced → the
        delta back in the chat."""
        flow = self.flow({"status": "done", "permission": "free",
                          "log": "l-1", "undo": "u-1",
                          "twin": "~ e1 value=\"Hello there, I am writing.\""})
        outcome = flow.turn(
            "c-9", "alex", "t-1",
            "Make this friendlier.",
            EDITOR_ENVELOPE,
            new_text="Hello there,")
        self.assertEqual(outcome["status"], "done")
        self.assertEqual(outcome["applied_text"],
                         "Hello there, I am writing to inform you.")
        text = "\n".join(entry["content"] for entry in self.store.history("c-9"))
        self.assertIn("Dear sir", text, "the original selection is named")
        self.assertIn("Hello there,", text, "the edit is reported in the chat")
        self.assertIn("Screen now:", text, "the delta flows back into the chat")
        self.assertIn("~ e1", text)
        # The desktop applied exactly one rewrite, through the app's own
        # edit surface, on the selection's element.
        self.assertEqual(len(self.desktop.applied), 1)
        chat, request = self.desktop.applied[0]
        self.assertEqual(chat, "c-9")
        self.assertEqual(request["target"]["id"], "e1")

    def test_no_selection_means_no_action(self):
        flow = self.flow({"status": "done"})
        plain = json.dumps({"schema": 1, "kind": "snapshot",
                            "scope": "app:editor", "rev": 2,
                            "twin": 'win w1 "Notes" app=editor\n'
                                    '  text e1 "Nothing selected"\n'})
        outcome = flow.turn("c-9", "alex", "t-1", "Make this friendlier.",
                            plain, new_text="x")
        self.assertEqual(outcome["status"], "no-selection")
        self.assertEqual(flow.actions.requests, [],
                         "no selection, no action, no pointing")

    def test_a_refused_action_changes_nothing(self):
        flow = self.flow({"status": "denied", "code": "out_of_scope"})
        outcome = flow.turn("c-9", "alex", "t-1", "Make this friendlier.",
                            EDITOR_ENVELOPE, new_text="Hello there,")
        self.assertEqual(outcome["status"], "denied")
        self.assertEqual(self.desktop.applied, [],
                         "a refused action never reaches the edit surface")


class RealActionServiceTests(unittest.TestCase):
    """Gate 3 against the real binary: the action service classifies the
    ui.* rewrite (local app, free), checks scope and staleness against
    its own twin feed, logs it, and answers done with the twin delta."""

    @classmethod
    def setUpClass(cls):
        cls.root = Path(tempfile.mkdtemp(prefix="pww-real-"))
        cls.twin_sock = cls.root / "twin.sock"
        cls.action_sock = cls.root / "action.sock"
        # A fake twin stream serving the editor envelope (the T7 wire
        # format); the action service's screen tracker reads it.
        server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        server.bind(str(cls.twin_sock))
        server.listen(4)
        cls.server = server
        threading.Thread(target=cls._serve, daemon=True).start()

        binary = cls.root / "action"
        build = subprocess.run(
            ["go", "build", "-o", str(binary), "."],
            cwd=REPO / "services" / "action", capture_output=True, text=True)
        assert build.returncode == 0, build.stderr
        cls.action = subprocess.Popen(
            [str(binary), "-socket", str(cls.action_sock),
             "-log", str(cls.root / "action-log.jsonl"),
             "-twin-stream", str(cls.twin_sock),
             "-hermes-uids", str(os.getuid()),
             "-desktop-uids", str(os.getuid())],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(100):
            if cls.action_sock.exists():
                break
            import time
            time.sleep(0.1)
        # Register the desktop session: user alex, the editor app chat,
        # the app, and the turn — the desktop channel.
        cls._desktop({"schema": 1, "kind": "session", "user": "alex", "chats": [
            {"id": "c-9", "scope": "app:editor"}]})
        cls._desktop({"schema": 1, "kind": "app", "app": "editor",
                      "app_kind": "local"})
        cls._desktop({"schema": 1, "kind": "turn", "chat": "c-9", "turn": "t-1"})

    _state = {"envelope": EDITOR_ENVELOPE}

    @classmethod
    def _serve(cls):
        while True:
            try:
                conn, _ = cls.server.accept()
            except OSError:
                return
            conn.sendall((cls._state["envelope"] + "\n").encode())
            conn.close()

    @classmethod
    def _desktop(cls, message):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(30)
            sock.connect(str(cls.action_sock))
            sock.sendall((json.dumps(message) + "\n").encode())
            sock.recv(1 << 20)

    @classmethod
    def tearDownClass(cls):
        cls.action.terminate()
        cls.action.wait(timeout=10)
        cls.server.close()
        import shutil
        shutil.rmtree(cls.root, ignore_errors=True)

    def _execute(self, request):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(60)
            sock.connect(str(self.action_sock))
            sock.sendall((json.dumps(request) + "\n").encode())
            chunks = []
            while True:
                chunk = sock.recv(1 << 20)
                if not chunk:
                    break
                chunks.append(chunk)
                if b"\n" in chunk:
                    break
        return json.loads(b"".join(chunks).decode())

    def test_the_real_action_service_runs_the_selection_rewrite(self):
        selection = pww.observe_selection(EDITOR_ENVELOPE)
        request = pww.build_action_request(
            "r-real-1", "c-9", "alex", "t-1", selection, "Hello there,")
        request["impetus"]["why"] = "Make this friendlier."
        result = self._execute(request)
        self.assertEqual(result["status"], "done", result)
        self.assertEqual(result["permission"], "free",
                         "a ui.* in a local app is free — the app's own undo applies")
        self.assertTrue(result["undo"].startswith("u-"),
                        "the app's own undo point is minted: " + result["undo"])
        self.assertTrue(result["log"], "the rewrite is logged with its reason")
        self.assertIn("e1", result.get("twin", ""),
                       "the result carries the twin delta for the next turn")
        # The log entry carries the reason.
        entries = [json.loads(line) for line in
                   (self.root / "action-log.jsonl").read_text().splitlines()
                   if line.strip()]
        self.assertTrue(any(entry.get("impetus", {}).get("why")
                            == "Make this friendlier." for entry in entries))

    def test_the_real_action_service_refuses_the_other_app(self):
        # A rewrite aimed at the browser's element from the editor chat:
        # the action service's scope check refuses it — the same
        # architecture limit, on the action path.
        selection = pww.observe_selection(BROWSER_ENVELOPE)
        request = pww.build_action_request(
            "r-real-2", "c-9", "alex", "t-1", selection, "Hello there,")
        request["impetus"]["why"] = "Make this friendlier."
        result = self._execute(request)
        self.assertIn(result["status"], ("denied", "stale"), result)
        self.assertIn(result["code"], ("out_of_scope", "stale_target"),
                      "the other app's element is not this chat's screen at all: "
                      f"{result['code']}")


if __name__ == "__main__":
    unittest.main(verbosity=2)
