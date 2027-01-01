"""Tests for conversational files (wi-desktop-09): the find-without-searching
flow, the file threads the desktop publishes, and DMZ honesty.

Two layers, deliberately:

* Here — hermetic tests. The action service is a stand-in in this process
  that speaks the real schema-1 contract (action requests in, results out on
  the Hermes channel; session messages and decisions on the desktop channel;
  the same DMZ classification and interactive-only approvals the Go service
  enforces). It is what makes the tests fast and repeatable.
* ``conversational_files_demo.py`` — the scripted end-to-end proof, which
  runs the **real** action service binary against a real Documents tree.

Run: python3 -m unittest hermes.test_conversational_files -v
      (or: python3 hermes/test_conversational_files.py)
"""

from __future__ import annotations

import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO / "hermes"))

import adapter  # noqa: E402
import conversational_files as cf  # noqa: E402
import desktop_channel as dc  # noqa: E402

# The exact line `ChatSet::turn_message` writes for a bound document — the
# same literal `services/shell/src/chat.rs` pins in
# `the_turn_message_carries_the_chats_file_reach`. Two languages, one shape.
SHELL_TURN_DOCUMENT = (
    '{"chat":"file-lease-pdf","file_scope":"item","file_thread":'
    '{"in_dmz":true,"kind":"document","path":"/home/alex/Documents/lease.pdf"},'
    '"kind":"turn","schema":1,"text":"When does my lease end?","user":"alex"}'
)
SHELL_TURN_OS = (
    '{"chat":"os","file_scope":"all","kind":"turn","schema":1,'
    '"text":"When does my lease end?","user":"alex"}'
)


# ---------------------------------------------------------------------------
# A stand-in action service speaking the real contract
# ---------------------------------------------------------------------------

class StandInActionService:
    """The action service's contract, in this process.

    Faithful where it matters: the channels are separate connections, an
    action request blocks its own connection while a permission is pending,
    approvals name one item, only a click/tap/key approves, silence is no,
    the log records that an action ran and why but never the contents, and
    the DMZ is invisible to a run that was not granted it (the executor's
    InaccessiblePaths behaviour).
    """

    SILENCE_AFTER = 0.4
    INTERACTIVE_VIAS = ("click", "tap", "key")

    def __init__(self, home: str, user: str):
        self.home = home.rstrip("/")
        self.user = user
        self.dmz_root = self.home + "/Documents"
        self.chats: dict[str, str] = {}
        self.turns: set[str] = set()
        self.approvals: set[str] = set()
        self.actions: list[dict] = []
        self.runs: list[dict] = []
        self.logs: list[dict] = []
        self.prompts: list[dict] = []
        self._pending: dict[str, threading.Event] = {}
        self._decisions: dict[str, dict] = {}
        self._desktop = None
        self._lock = threading.Lock()
        self._seq = 0

    # -- server -----------------------------------------------------

    def serve(self, socket_path: Path) -> threading.Thread:
        listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        listener.bind(str(socket_path))
        listener.listen(8)
        self._listener = listener

        def accept_loop():
            while True:
                try:
                    connection, _ = listener.accept()
                except OSError:
                    return
                threading.Thread(target=self._serve_connection,
                                 args=(connection,), daemon=True).start()

        thread = threading.Thread(target=accept_loop, daemon=True)
        thread.start()
        return thread

    def stop(self) -> None:
        self._listener.close()

    def _serve_connection(self, connection: socket.socket) -> None:
        connection.settimeout(30)
        buffer = b""
        try:
            while True:
                chunk = connection.recv(1 << 20)
                if not chunk:
                    return
                buffer += chunk
                while b"\n" in buffer:
                    line, buffer = buffer.split(b"\n", 1)
                    text = line.decode().strip()
                    if not text:
                        continue
                    message = json.loads(text)
                    answer = (self._handle_request(message)
                              if message.get("action")
                              else self._handle_desktop(message, connection))
                    connection.sendall((json.dumps(answer) + "\n").encode())
        except OSError:
            return
        finally:
            connection.close()

    # -- the desktop channel ---------------------------------------

    def _handle_desktop(self, message: dict, connection: socket.socket) -> dict:
        if message.get("decision"):
            with self._lock:
                self._decisions[message["request"]] = message
                event = self._pending.get(message["request"])
            if event:
                event.set()
            return {"schema": 1, "status": "ok"}
        if message.get("kind") == "session":
            self.chats = {c["id"]: c.get("scope", "none") for c in message.get("chats", [])}
            self.user = message["user"]
            self._desktop = connection
            return {"schema": 1, "status": "ok"}
        if message.get("kind") == "turn":
            self.turns.add(message["chat"] + "/" + message["turn"])
            return {"schema": 1, "status": "ok"}
        if message.get("kind") == "app":
            return {"schema": 1, "status": "ok"}
        return {"schema": 1, "status": "denied", "message": "unknown desktop message"}

    # -- the Hermes channel ----------------------------------------

    def _next(self, prefix: str) -> str:
        with self._lock:
            self._seq += 1
            return f"{prefix}-{self._seq}"

    def _handle_request(self, request: dict) -> dict:
        self.actions.append(request)
        result = {"schema": 1, "request": request.get("request", ""), "status": "failed"}
        if request.get("chat") not in self.chats:
            result.update(code="unknown_chat", message="the chat is not part of the session")
            return self._log(request, "none", result)
        if request["impetus"]["turn"] and request["chat"] + "/" + request["impetus"]["turn"] not in self.turns:
            result.update(code="bad_impetus", message="the named turn does not exist")
            return self._log(request, "none", result)

        action = request["action"]
        args = request.get("args", {})
        path = args.get("path", "")
        if action not in ("file.search", "file.read"):
            result.update(status="denied", code="bad_request",
                          message="this stand-in serves the file rows only")
            return self._log(request, "none", result)

        item = self._dmz_item_of(path)
        permission = "free"
        if item:
            permission, denial = self._ask_for_dmz(item, request)
            if denial is not None:
                return self._log(request, "none", denial)
        status, code, output = self._run(action, args, permission)
        result.update(status=status, code=code, permission=permission,
                      log=self._next("l"), output=output)
        self.logs.append({"request": request["request"], "permission": permission,
                          "result": status, "action": action})
        return result

    def _ask_for_dmz(self, item: str, request: dict) -> tuple[str, dict | None]:
        if item in self.approvals:
            return "dmz", None
        ask = {
            "schema": 1, "request": request["request"], "kind": "dmz",
            "user": request["user"], "action": request["action"],
            "reason": request["impetus"]["why"], "path": item,
            "when_it_ends": "this session",
        }
        self.prompts.append(ask)
        event = threading.Event()
        with self._lock:
            self._pending[request["request"]] = event
        if self._desktop is not None:
            self._desktop.sendall((json.dumps(ask) + "\n").encode())
        answered = event.wait(self.SILENCE_AFTER)
        with self._lock:
            decision = self._decisions.pop(request["request"], None)
            self._pending.pop(request["request"], None)
        if not answered or decision is None:
            return "", {"schema": 1, "request": request["request"], "status": "denied",
                        "code": "silence", "message": "silence counts as no"}
        if decision["decision"] == "deny":
            return "", {"schema": 1, "request": request["request"], "status": "denied",
                        "code": "denied", "message": "the user denied the request"}
        if decision.get("via") not in self.INTERACTIVE_VIAS:
            return "", {"schema": 1, "request": request["request"], "status": "denied",
                        "code": "bad_approval_via",
                        "message": "only a click, tap or key press approves"}
        if decision.get("user") != self.user:
            return "", {"schema": 1, "request": request["request"], "status": "denied",
                        "code": "bad_approval_via",
                        "message": "the decision does not name the signed-in user"}
        self.approvals.add(item)
        return "dmz", None

    def _dmz_item_of(self, path: str) -> str:
        root = self.dmz_root
        if path == root or path.startswith(root + "/"):
            return root
        return ""

    def _run(self, action: str, args: dict, permission: str) -> tuple[str, str, str]:
        """The confined run, as the executor would do it for these rows.

        The DMZ is not merely read-only without a DMZ permission: it is not
        there at all (executor launcher: InaccessiblePaths=).
        """
        path = args["path"]
        self.runs.append({"action": action, "path": path, "permission": permission})
        if action == "file.read":
            if self._dmz_item_of(path) and permission != "dmz":
                return "failed", "executor_failed", ""
            try:
                return "done", "", Path(path).read_text(encoding="utf-8")
            except OSError as exc:
                return "failed", "executor_failed", f"{exc}\n"
        pattern = args.get("pattern", "")
        command = ["grep", "-r", "--", pattern, path] if pattern else ["find", path]
        output = subprocess.run(command, capture_output=True, text=True)
        text = output.stdout
        if permission != "dmz":
            text = "".join(
                line for line in text.splitlines(keepends=True)
                if not line.startswith(self.dmz_root)
            )
        return ("done" if output.returncode in (0, 1) else "failed"), "", text

    def _log(self, request: dict, permission: str, result: dict) -> dict:
        result["log"] = self._next("l")
        self.logs.append({"request": request["request"], "permission": permission,
                          "result": result.get("status"), "action": request["action"]})
        return result


# ---------------------------------------------------------------------------
# Fixtures
# ---------------------------------------------------------------------------

class Fixture:
    """A temporary home, a Documents tree with the lease and two decoys, a
    stand-in action service, a desktop channel and the flow."""

    LEASE_TEXT = "Residential lease, 12 Marigold Street.\nThis lease ends on 31 March 2027.\n"

    def __init__(self):
        self.root = Path(tempfile.mkdtemp(prefix="d09-test-"))
        self.home = self.root / "home"
        (self.home / "Documents" / "letters").mkdir(parents=True)
        (self.home / "Pictures").mkdir()
        # The lease, and two decoys with nothing about a lease in them.
        self.lease = self.home / "Documents" / "lease-draft.txt"
        self.lease.write_text(self.LEASE_TEXT, encoding="utf-8")
        (self.home / "Documents" / "dinner-receipt.txt").write_text(
            "Dinner with Ana, 12 Marigold Street. Total 43 EUR.\n", encoding="utf-8")
        (self.home / "Documents" / "letters" / "gym-membership.txt").write_text(
            "Gym membership, cancelled. No renewal.\n", encoding="utf-8")
        self.outside = self.home / "Pictures" / "holiday.txt"
        self.outside.write_text("Holiday in Lisbon, 3 to 10 May 2027.\n", encoding="utf-8")

        self.socket = self.root / "action.sock"
        self.user = "alex"
        self.service = StandInActionService(str(self.home), self.user)
        self.service.serve(self.socket)

        self.prompters: list[cf.ChatPrompter] = []
        self.store = adapter.ChatStore(self.root / "chats")
        self.actions = dc.ActionClient(self.socket)
        self.flow = cf.ConversationalFiles(
            self.store, self.actions, home=str(self.home), user=self.user)

    def channel(self, source):
        """A desktop channel whose prompts are shown in the chat.

        ``source`` is the desktop's own input (a click, in these tests): the
        channel renders the request into the conversation and takes the
        decision from there — exactly the wiring the shell uses.
        """
        prompter = cf.ChatPrompter(self.store, self.flow.chat_of, source)
        channel = dc.DesktopChannel(self.socket, self.user, prompter=prompter)
        channel.connect().start()
        self.prompters.append(prompter)
        return channel

    def register(self, channel, chats):
        channel.register_session(chats)
        for chat in chats:
            channel.note_turn(chat["id"], "t-1")
        return channel

    def chat_text(self, chat: str) -> str:
        return "\n".join(entry["content"] for entry in self.store.history(chat))

    def close(self):
        self.service.stop()
        shutil.rmtree(self.root, ignore_errors=True)


# ---------------------------------------------------------------------------
# The file-as-chat representation
# ---------------------------------------------------------------------------

class FileThreadTests(unittest.TestCase):
    """Gate: the binding the desktop publishes is visible to the flow.

    The shell's literal messages name /home/alex, so they are read against
    that home — the same code path the fixture's own home goes through.
    """

    def setUp(self):
        self.fx = Fixture()
        self.addCleanup(self.fx.close)
        self.flow = cf.ConversationalFiles(adapter.ChatStore(self.fx.root / "shell-chats"),
                                           self.fx.actions, home="/home/alex", user="alex")

    def test_the_shells_turn_message_binds_the_chat_to_the_document(self):
        message = json.loads(SHELL_TURN_DOCUMENT)
        thread = self.flow.read_turn(message)
        self.assertEqual(thread.path, "/home/alex/Documents/lease.pdf")
        self.assertEqual(thread.kind, "document")
        self.assertTrue(thread.in_dmz)
        self.assertEqual(self.flow.book.thread_for("file-lease-pdf"), thread)
        self.assertEqual(self.flow.book.scope_for("file-lease-pdf"), "item")
        # A chat the desktop did not bind has no files of its own.
        self.assertIsNone(self.flow.book.thread_for("app-editor"))
        self.assertEqual(self.flow.book.scope_for("app-editor"), "none")

    def test_the_os_chat_reaches_every_file_and_a_thread_only_its_own(self):
        os_thread = self.flow.read_turn(json.loads(SHELL_TURN_OS))
        self.assertIsNone(os_thread)
        self.assertEqual(self.flow.book.scope_for("os"), "all")

    def test_a_message_cannot_claim_a_documents_file_is_outside_the_dmz(self):
        message = json.loads(SHELL_TURN_DOCUMENT)
        message["file_thread"]["in_dmz"] = False
        thread = self.flow.read_turn(message)
        self.assertTrue(thread.in_dmz, "Documents is the DMZ whatever a message says")

    def test_the_binding_is_re_derived_not_trusted(self):
        message = json.loads(SHELL_TURN_DOCUMENT)
        message["file_thread"]["path"] = "/home/alex/Pictures/holiday.txt"
        thread = self.flow.read_turn(message)
        self.assertFalse(thread.in_dmz, "a path outside Documents is outside the DMZ")
        # And the other way round: claiming the DMZ does not make it one.
        message = json.loads(SHELL_TURN_DOCUMENT)
        message["file_thread"]["path"] = "/home/alex/Pictures/holiday.txt"
        message["file_thread"]["in_dmz"] = True
        thread = self.flow.read_turn(message)
        self.assertFalse(thread.in_dmz)


# ---------------------------------------------------------------------------
# Gate 2 — the question, the search, the answer, with no directory step
# ---------------------------------------------------------------------------

class FindWithoutSearchingTests(unittest.TestCase):

    def setUp(self):
        self.fx = Fixture()
        self.addCleanup(self.fx.close)

    def test_a_question_becomes_a_search_and_the_answer_lands_in_the_chat(self):
        prompter = dc.ClickOnce(times=1)
        channel = self.fx.register(self.fx.channel(prompter), [{"id": "os", "scope": "os"}])
        self.fx.flow.read_turn(json.loads(SHELL_TURN_OS))

        record = self.fx.flow.ask("os", "When does my lease end?")

        # The flow issued exactly one file action — a search — and no step
        # opened a directory.
        self.assertEqual(record.actions, ["file.search"])
        self.assertEqual([a["action"] for a in self.fx.service.actions], ["file.search"])
        # It looked in Documents, which is the DMZ, so it asked first.
        self.assertEqual(self.fx.service.actions[0]["args"]["path"],
                         str(self.fx.home / "Documents"))
        self.assertEqual(self.fx.service.actions[0]["args"]["pattern"], "lease")
        self.assertEqual(record.permissions, ["dmz"])
        # The request was rendered into the conversation, from its own fields.
        prompt_lines = [line for line in self.fx.chat_text("os").splitlines()
                        if line.startswith(str(self.fx.home / "Documents"))]
        self.assertTrue(prompt_lines, "the permission request was not shown in the chat")
        # The answer came from the documates the search matched, and it is
        # posted into the same chat, with the log entry.
        self.assertEqual(record.answer_kind, "date")
        self.assertEqual(record.answer, "31 March 2027")
        self.assertTrue(record.posted)
        self.assertTrue(record.logs and record.logs[0].startswith("l-"))
        chat = self.fx.chat_text("os")
        self.assertIn("31 March 2027", chat)
        self.assertIn("When does my lease end?", chat)
        # The decoys were not the answer.
        self.assertNotIn("gym", chat.lower())
        self.assertNotIn("43 EUR", chat)
        channel.stop()

    def test_a_search_that_finds_nothing_says_so_rather_than_inventing(self):
        # The user approves, the search runs, and nothing matches: the flow
        # reports the empty result instead of composing an answer.
        prompter = dc.ClickOnce(times=1)
        channel = self.fx.register(self.fx.channel(prompter), [{"id": "os", "scope": "os"}])
        self.fx.flow.read_turn(json.loads(SHELL_TURN_OS))
        record = self.fx.flow.ask("os", "unobtainium")
        self.assertTrue(record.posted)
        self.assertEqual(record.answer, "")
        self.assertEqual(record.answer_kind, "empty")
        self.assertIn("found nothing to answer with", self.fx.chat_text("os"))
        self.assertNotIn("2027", self.fx.chat_text("os"))
        channel.stop()

    def test_a_file_thread_reads_its_own_document(self):
        prompter = dc.ClickOnce(times=1)
        channel = self.fx.channel(prompter)
        self.fx.register(channel, [{"id": "os", "scope": "os"},
                                   {"id": "file-lease", "scope": "none"}])
        del prompter  # the fixture's chat prompter carries it
        self.fx.flow.read_turn({
            "schema": 1, "kind": "turn", "user": self.fx.user, "chat": "file-lease",
            "text": "When does it end?", "file_scope": "item",
            "file_thread": {"path": str(self.fx.lease), "kind": "document", "in_dmz": True},
        })
        record = self.fx.flow.ask("file-lease", "When does it end?")
        self.assertEqual(record.actions, ["file.read"])
        self.assertEqual(self.fx.prompters[0].shown[0].kind, "dmz")
        self.assertEqual(self.fx.service.actions[0]["args"]["path"], str(self.fx.lease))
        self.assertEqual(record.answer, "31 March 2027")
        self.assertTrue(record.posted)
        channel.stop()

    def test_a_chat_with_no_file_reach_answers_honestly(self):
        channel = self.fx.register(self.fx.channel(dc.NoAnswer()), [{"id": "os", "scope": "os"}])
        record = self.fx.flow.ask("app-editor", "When does my lease end?")
        self.assertEqual(record.refused, "no-files")
        self.assertEqual(self.fx.service.actions, [], "nothing was asked of the action service")
        self.assertIn("does not reach your files", self.fx.chat_text("app-editor"))
        channel.stop()

    def test_a_free_read_outside_the_dmz_needs_no_permission(self):
        prompter = dc.ClickOnce(times=0)
        channel = self.fx.channel(prompter)
        self.fx.register(channel, [{"id": "file-holiday", "scope": "none"},
                                   {"id": "os", "scope": "os"}])
        self.fx.flow.read_turn({
            "schema": 1, "kind": "turn", "user": self.fx.user, "chat": "file-holiday",
            "text": "When is the holiday?", "file_scope": "item",
            "file_thread": {"path": str(self.fx.outside), "kind": "document", "in_dmz": False},
        })
        record = self.fx.flow.ask("file-holiday", "When is the holiday?")
        self.assertEqual(record.permissions, ["free"])
        self.assertEqual(prompter.seen, [], "nothing needed approving")
        self.assertEqual(record.answer, "10 May 2027")
        channel.stop()


# ---------------------------------------------------------------------------
# Gate 3 — DMZ honesty
# ---------------------------------------------------------------------------

class AnswerHonestyTests(unittest.TestCase):
    """The answer is taken from the output, or it is not given.

    Found by mutation testing: a fallback that invented a date survived the
    suite until this case pinned the no-date path.
    """

    def test_text_without_a_date_is_passed_on_as_text(self):
        answer, kind = cf.answer_from(
            "When does my lease end?",
            "/x/notes.txt: the lease is filed at the office")
        self.assertEqual(kind, "text")
        self.assertIn("filed at the office", answer)
        self.assertNotIn("2027", answer)
        self.assertNotIn("March", answer)

    def test_an_empty_output_answers_nothing(self):
        answer, kind = cf.answer_from("When does my lease end?", "")
        self.assertEqual((answer, kind), ("", "empty"))


class DmzHonestyTests(unittest.TestCase):

    def setUp(self):
        self.fx = Fixture()
        self.addCleanup(self.fx.close)
        self.fx.flow.read_turn(json.loads(SHELL_TURN_OS))

    def ask_without_approval(self, prompter):
        channel = self.fx.register(self.fx.channel(prompter), [{"id": "os", "scope": "os"}])
        record = self.fx.flow.ask("os", "When does my lease end?")
        channel.stop()
        return record

    def test_silence_reads_nothing_and_the_chat_says_so(self):
        record = self.ask_without_approval(dc.NoAnswer())
        self.assertEqual(record.refused, "denied")
        self.assertFalse(record.posted)
        self.assertEqual([run for run in self.fx.service.runs if run["action"] == "file.search"],
                         [], "nothing ran without a decision")
        # The request was still surfaced — the user is asked, not ignored.
        self.assertEqual(len(self.fx.service.prompts), 1)
        chat = self.fx.chat_text("os")
        self.assertIn(str(self.fx.home / "Documents"), chat)
        self.assertIn("not given. Nothing was read.", chat)
        self.assertNotIn("2027", chat, "no content reached the chat")

    def test_a_denied_click_reads_nothing(self):
        record = self.ask_without_approval(dc.ClickOnce(times=1, decision="deny"))
        self.assertEqual(record.refused, "denied")
        self.assertEqual(self.fx.service.runs, [])
        self.assertNotIn("2027", self.fx.chat_text("os"))

    def test_a_chat_message_saying_yes_is_not_an_approval(self):
        # The user answers "yes" in the chat. Speech, on-screen text and chat
        # messages do not approve, so the desktop channel refuses to put such
        # a decision on the wire — and nothing is read.
        channel = self.fx.channel(dc.ClickOnce(times=1, decision="allow", via="chat"))
        with self.assertRaises(dc.ChannelError):
            channel.decide("r-1", "allow", "chat")
        self.assertEqual(channel.decisions_sent, [], "nothing was sent")
        self.assertEqual(self.fx.service.approvals, set())
        channel.stop()

        record = self.ask_without_approval(dc.ClickOnce(times=1, decision="allow", via="chat"))
        self.assertEqual(record.refused, "denied")
        self.assertEqual(self.fx.service.approvals, set())
        self.assertNotIn("2027", self.fx.chat_text("os"))

    def test_a_click_approves_and_the_answer_arrives(self):
        record = self.ask_without_approval(dc.ClickOnce(times=1, decision="allow", via="click"))
        self.assertEqual(record.answer, "31 March 2027")
        self.assertTrue(record.posted)
        self.assertEqual([(d["decision"], d["via"]) for d in self.fx.service._decisions.values()],
                         [])  # consumed by the service
        self.assertEqual(self.fx.service.approvals, {str(self.fx.home / "Documents")})
        self.assertIn("31 March 2027", self.fx.chat_text("os"))

    def test_an_approval_of_the_folder_covers_a_file_in_it(self):
        self.ask_without_approval(dc.ClickOnce(times=1, decision="allow"))
        # A second question in the same session does not ask again.
        channel = self.fx.register(self.fx.channel(dc.NoAnswer()), [{"id": "os", "scope": "os"}])
        record = self.fx.flow.ask("os", "When does my lease end?")
        channel.stop()
        self.assertEqual(len(self.fx.service.prompts), 1, "asked once per session")
        self.assertEqual(record.answer, "31 March 2027")


# ---------------------------------------------------------------------------
# The absent directory step
# ---------------------------------------------------------------------------

class NoDirectoryStepTests(unittest.TestCase):

    def setUp(self):
        self.fx = Fixture()
        self.addCleanup(self.fx.close)
        self.fx.register(self.fx.channel(dc.NoAnswer()), [{"id": "os", "scope": "os"}])

    def test_the_planner_only_ever_plans_file_actions(self):
        for question in ("When does my lease end?", "find my gym membership",
                         "what is in Documents?"):
            for thread, scope in ((None, "all"), (cf.FileThread("/home/alex/Documents", "folder", True), "item"),
                                  (cf.FileThread("/home/alex/Documents/lease-draft.txt", "document", True), "item")):
                for call in cf.plan_question(question, thread, scope, "/home/alex"):
                    self.assertIn(call.action, cf.ALLOWED_FILE_ACTIONS)

    def test_a_directory_view_action_is_refused(self):
        for action, args in (("ui.click", {"app": "nautilus", "button": "left"}),
                             ("window.open", {"app": "thunar"}),
                             ("file.manager", {"path": "/home/alex"}),
                             ("command.run", {"command": "browse /home/alex"})):
            with self.assertRaises(cf.FileManagerStep):
                self.fx.flow.act("os", action, args, why="look at my files")

    def test_the_model_cannot_leave_a_file_thread_for_another_file(self):
        self.fx.flow.read_turn({
            "schema": 1, "kind": "turn", "user": self.fx.user, "chat": "file-lease",
            "text": "", "file_scope": "item",
            "file_thread": {"path": str(self.fx.lease), "kind": "document", "in_dmz": True},
        })
        with self.assertRaises(cf.FileManagerStep):
            self.fx.flow.act("file-lease", "file.read",
                             {"path": str(self.fx.home / "Pictures" / "holiday.txt")},
                             why="the user asked")

    def test_a_file_action_inside_the_thread_is_allowed(self):
        self.fx.flow.read_turn({
            "schema": 1, "kind": "turn", "user": self.fx.user, "chat": "file-lease",
            "text": "", "file_scope": "item",
            "file_thread": {"path": str(self.fx.lease), "kind": "document", "in_dmz": True},
        })
        channel = self.fx.channel(dc.ClickOnce(times=1, decision="allow", via="click"))
        self.fx.register(channel, [{"id": "file-lease", "scope": "none"}])
        result = self.fx.flow.act("file-lease", "file.read", {"path": str(self.fx.lease)},
                                  why="the user asked")
        self.assertEqual(result["status"], "done")
        self.assertEqual(result["permission"], "dmz")
        self.assertIn("31 March 2027", result["output"])
        channel.stop()

    def test_the_search_pattern_keeps_the_questions_case(self):
        # grep -r matches case-sensitively; lowering the word would lose a
        # match the search should have found.
        self.assertEqual(cf.search_pattern("Where is my Lease?"), "Lease")
        self.assertEqual(cf.search_pattern("When does my lease end?"), "lease")

    def test_the_search_pattern_ignores_the_question_words(self):
        self.assertEqual(cf.search_pattern("When does my lease end?"), "lease")
        self.assertEqual(cf.search_pattern("where is my gym membership?"), "membership")


if __name__ == "__main__":
    unittest.main(verbosity=2)
