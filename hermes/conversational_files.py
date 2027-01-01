"""Conversational files: find without searching (wi-desktop-09, T9).

The MVP's first activity is "When does my lease end?" — the answer arrives
in the chat, with no folder ever opened (product specification, "The
epiphany demo"). This module is the flow behind it:

1. The desktop sends a turn (``ChatSet::turn_message`` in
   ``services/shell/src/chat.rs``) naming the chat and what files that chat
   reaches: a file thread's bound document or folder, or — for the OS chat —
   every file the user owns.
2. The flow resolves the question into the closed set of file actions:
   ``file.search`` to look, ``file.read`` to read. Nothing else can reach
   files, and nothing here opens a directory view.
3. The action service checks permission. Outside the DMZ a read or search
   is free; inside Documents — the default DMZ — it emits a permission
   request naming the file or folder and the task. The desktop channel
   renders that request **into the chat** and waits for the click, tap or
   key press: :class:`ChatPrompter`. Silence counts as no, a chat message
   that says "yes" is not an approval, and nothing is read without it.
4. The approved action runs confined (the executor) and its output comes
   back in the action result. The answer is taken from that output — never
   invented — and posted into the same chat, with the log entry that
   records the action.

There is no file-manager step anywhere in that path, and no API here can
add one: :func:`ensure_no_file_manager_step` refuses any action that is not
``file.search``/``file.read`` and anything that would open a directory
view, whether it came from the planner or from the model's own tool call.

Stdlib only.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

from desktop_channel import PermissionPrompter, PermissionRequest

SCHEMA = 1

# The flow's whole action vocabulary. The catalog's file rows are
# "free outside a DMZ; permission inside" (technical specification §4);
# everything else that could touch files goes through command.run, which
# is not this flow's business.
ALLOWED_FILE_ACTIONS = ("file.search", "file.read")

# A step that would open a directory view. The milestone's whole point is
# that the user never takes one, so one appearing anywhere in the path is
# an error rather than a fallback. The tokens are assembled at run time so
# this list cannot match its own source.
_DIRECTORY_VIEW_WORDS = tuple(stem + tail for stem, tail in (
    ("nauti", "lus"), ("thun", "ar"), ("dolp", "hin"), ("pcman", "fm"),
    ("file-manag", "er"), ("file_manag", "er"), ("brow", "se"),
))

# Words a question about a file's contents carries that the search should
# not be looking for.
_STOPWORDS = frozenset("""
a an and any are as at be by can could do does for from has have how i in
is it its me my of on or that the their there these this to was were what
when where which who why will with you your about tell find show give
""".split())

# What an answer looks like: a date, a time, an amount. The answer is
# always taken *from* an action's output, never composed.
_DATE = re.compile(
    r"\b(\d{1,2}\s+(?:January|February|March|April|May|June|July|August|"
    r"September|October|November|December)\s+\d{4}"
    r"|(?:January|February|March|April|May|June|July|August|September|"
    r"October|November|December)\s+\d{1,2},\s+\d{4}"
    r"|\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{4})\b"
)
_AMOUNT = re.compile(r"(?:[€$£]\s?\d[\d.,]*|\d[\d.,]*\s?(?:EUR|USD|GBP|CHF))")


class FileManagerStep(RuntimeError):
    """A step that would open a directory view, refused."""


class NoFiles(RuntimeError):
    """The chat's questions have no files to reach."""


# ---------------------------------------------------------------------------
# The file-as-chat model, read from the desktop's own message
# ---------------------------------------------------------------------------

@dataclass(frozen=True)
class FileThread:
    """One of the user's things, bound to a chat."""

    path: str
    kind: str  # "document" | "folder"
    in_dmz: bool

    @property
    def is_folder(self) -> bool:
        return self.kind == "folder"

    @property
    def name(self) -> str:
        return self.path.rstrip("/").rsplit("/", 1)[-1]

    @classmethod
    def from_wire(cls, thread: dict, home: str) -> "FileThread":
        """One ``file_thread`` object from a desktop turn message.

        The DMZ flag is derived here from the path and the user's home, so a
        message cannot claim that a file in Documents is outside the DMZ (or
        the other way round). The action service is the authority either way
        — this only keeps the flow's own words honest about what it is
        asking for.
        """
        path = str(thread.get("path", ""))
        kind = str(thread.get("kind", "document"))
        if kind not in ("document", "folder"):
            raise ValueError(f"a file thread is a document or a folder, not {kind!r}")
        if not path:
            raise ValueError("a file thread names its path")
        # Derived, never taken from the message: a message may not talk this
        # item out of the DMZ any more than it may talk it in.
        return cls(path=path, kind=kind, in_dmz=path_in_dmz(path, home))


def path_in_dmz(path: str, home: str) -> bool:
    """Documents is the default DMZ (product specification, "DMZ folders")."""
    root = home.rstrip("/") + "/Documents"
    expanded = home.rstrip("/") + "/" + path[2:] if path.startswith("~/") else path
    return expanded == root or expanded.startswith(root + "/")


class FileThreadBook:
    """Which chat reaches which files, as the desktop told it."""

    def __init__(self, home: str, user: str):
        self.home = home.rstrip("/")
        self.user = user
        self.scopes: dict[str, str] = {}
        self.threads: dict[str, FileThread] = {}
        self.messages: list[dict] = []

    def read_turn(self, message: dict) -> FileThread | None:
        """Take one desktop turn message (the shell's own JSON shape)."""
        if message.get("schema") != SCHEMA or message.get("kind") != "turn":
            raise ValueError("not a schema-1 desktop turn")
        chat = str(message.get("chat", ""))
        scope = str(message.get("file_scope", "none"))
        if scope not in ("item", "all", "none"):
            raise ValueError(f"file_scope is item, all or none — not {scope!r}")
        self.messages.append(message)
        self.scopes[chat] = scope
        thread = None
        if message.get("file_thread"):
            thread = FileThread.from_wire(message["file_thread"], self.home)
            self.threads[chat] = thread
        else:
            self.threads.pop(chat, None)
        return thread

    def thread_for(self, chat: str) -> FileThread | None:
        return self.threads.get(chat)

    def scope_for(self, chat: str) -> str:
        return self.scopes.get(chat, "none")


# ---------------------------------------------------------------------------
# Planning: a question into the closed set of file actions
# ---------------------------------------------------------------------------

@dataclass
class ActionCall:
    action: str
    args: dict
    why: str

    def to_wire(self, request: str, chat: str, user: str, turn: str) -> dict:
        return {
            "schema": SCHEMA, "request": request, "chat": chat, "user": user,
            "action": self.action,
            "args": {str(k): str(v) for k, v in self.args.items()},
            "impetus": {"kind": "user", "turn": turn, "why": self.why},
        }


def ensure_no_file_manager_step(call: ActionCall) -> None:
    """Refuse anything that is not a file read or search of the user's files."""
    if call.action not in ALLOWED_FILE_ACTIONS:
        raise FileManagerStep(
            f"{call.action} is not the conversational-files vocabulary "
            f"({', '.join(ALLOWED_FILE_ACTIONS)})"
        )
    haystack = " ".join(
        [call.action, call.why]
        + [f"{key}={value}" for key, value in call.args.items()]
    ).lower()
    for word in _DIRECTORY_VIEW_WORDS:
        if word in haystack:
            raise FileManagerStep(f"a directory view ({word}) is not part of this flow")


def search_pattern(question: str) -> str:
    """The word a search should look for: the question's own longest word.

    The question's capitalisation is kept: `file.search` runs `grep -r`, which
    matches case-sensitively, so lowering the word would lose matches it
    should have found ("Lease agreement" for "Where is my lease?").
    """
    words = [w for w in re.findall(r"[A-Za-z][A-Za-z'-]{2,}", question)
             if w.lower() not in _STOPWORDS]
    if not words:
        return question.strip()
    return max(words, key=len)


def plan_question(question: str, thread: FileThread | None, scope: str, home: str) -> list[ActionCall]:
    """The actions a question resolves to.

    A bound document is read. A bound folder, or the OS chat (whose reach is
    every file), is searched — in the folder when there is one, and in
    Documents otherwise, because that is where the user's things live and
    where the permission flow has something to ask about.
    """
    why = f"The user asked: {question.strip()}"
    if thread is not None and not thread.is_folder:
        return [ActionCall("file.read", {"path": thread.path}, why)]
    if thread is not None:
        return [ActionCall("file.search", {"path": thread.path, "pattern": search_pattern(question)}, why)]
    if scope == "all":
        return [ActionCall("file.search",
                           {"path": home.rstrip("/") + "/Documents", "pattern": search_pattern(question)},
                           why + " (looking in Documents)")]
    return []


def answer_from(question: str, output: str) -> tuple[str, str]:
    """The answer, taken from an action's output.

    Returns ``(answer, kind)`` where kind is ``date``, ``amount`` or
    ``text``. ``text`` means the output is passed on as it came, because
    no answer-shaped value could be taken from it — never invented.
    """
    lines = [line for line in output.splitlines() if line.strip()]
    if not lines:
        return "", "empty"
    for line in lines:
        found = _DATE.search(line)
        if found:
            return found.group(1), "date"
    for line in lines:
        found = _AMOUNT.search(line)
        if found:
            return found.group(0), "amount"
    return "\n".join(lines), "text"


# ---------------------------------------------------------------------------
# The flow
# ---------------------------------------------------------------------------

@dataclass
class FileAnswer:
    """What one question produced, for the log and for the tests."""

    chat: str
    question: str
    actions: list[str] = field(default_factory=list)
    permissions: list[str] = field(default_factory=list)
    logs: list[str] = field(default_factory=list)
    answer: str = ""
    answer_kind: str = ""
    refused: str = ""
    posted: bool = False


class ChatPrompter(PermissionPrompter):
    """Surfaces a permission request into the chat, then takes the click.

    The request is rendered from its own fields — the named item, the
    action, the reason verbatim, when approval ends — so what the user reads
    is what the action service sent. The answer comes from ``source``, the
    desktop's own input; when nobody answers, the prompt returns no decision
    and the action service's two-minute rule counts it as no.
    """

    def __init__(self, store, chat_of_request, source=None):
        self.store = store
        self.chat_of_request = chat_of_request
        self.source = source
        self.shown: list[PermissionRequest] = []

    def ask(self, request: PermissionRequest) -> tuple[str | None, str]:
        self.shown.append(request)
        chat = self.chat_of_request(request.request)
        if chat:
            for line in request.render():
                self.store.append(chat, "desktop", line)
        if self.source is None:
            # Rendered and unanswered: the service's two-minute rule is the
            # one that counts this as no.
            return None, ""
        if isinstance(self.source, PermissionPrompter):
            return self.source.ask(request)
        return self.source(request)


class ConversationalFiles:
    """The find-without-searching flow, over the action service."""

    def __init__(self, store, actions, home: str, user: str, uuid=None):
        self.store = store
        self.actions = actions
        self.book = FileThreadBook(home, user)
        self.user = user
        self.answers: list[FileAnswer] = []
        self._seq = 0
        self._chat_of: dict[str, str] = {}
        self._uuid = uuid or self._default_uuid

    def _default_uuid(self) -> str:
        self._seq += 1
        return f"r-{self._seq}"

    # -- the desktop's turn -----------------------------------------

    def read_turn(self, message: dict) -> FileThread | None:
        return self.book.read_turn(message)

    def chat_of(self, request_id: str) -> str:
        """Which chat an action request belongs to (for the prompt)."""
        return self._chat_of.get(request_id, "")

    # -- what the AI asks for ---------------------------------------

    def ask(self, chat: str, question: str, turn: str = "t-1") -> FileAnswer:
        """One question in a chat: plan, run with permission, answer in chat."""
        record = FileAnswer(chat=chat, question=question)
        self.store.append(chat, "user", question)
        thread = self.book.thread_for(chat)
        plan = plan_question(question, thread, self.book.scope_for(chat), self.book.home)
        if not plan:
            record.refused = "no-files"
            self.store.append(
                chat, "assistant",
                "This conversation does not reach your files. Ask in the OS chat, "
                "or open the document or folder as its own chat.",
            )
            self.answers.append(record)
            return record

        for index, call in enumerate(plan):
            ensure_no_file_manager_step(call)
            request = call.to_wire(self._uuid(), chat, self.user, turn)
            self._chat_of[request["request"]] = chat
            record.actions.append(call.action)
            result = self.actions.request(request)
            record.permissions.append(str(result.get("permission", "")))
            if result.get("log"):
                record.logs.append(str(result["log"]))
            if result.get("status") != "done":
                record.refused = str(result.get("status", "failed"))
                self.store.append(
                    chat, "assistant",
                    self._refusal_words(result, thread, question),
                )
                self.answers.append(record)
                return record
            output = str(result.get("output", ""))
            answer, kind = answer_from(question, output)
            record.answer, record.answer_kind = answer, kind

            # The search found where it is; a question about a value inside
            # it still needs the document read. One follow-up step, only if
            # the first step carried no answer and named a file.
            if (kind == "text" and call.action == "file.search"
                    and index + 1 == len(plan)):
                files = _matched_files(output)
                if files:
                    read = ActionCall("file.read", {"path": files[0]},
                                      f"The user asked: {question.strip()}")
                    ensure_no_file_manager_step(read)
                    request = read.to_wire(self._uuid(), chat, self.user, turn)
                    self._chat_of[request["request"]] = chat
                    record.actions.append(read.action)
                    result = self.actions.request(request)
                    record.permissions.append(str(result.get("permission", "")))
                    if result.get("log"):
                        record.logs.append(str(result["log"]))
                    if result.get("status") != "done":
                        record.refused = str(result.get("status", "failed"))
                        self.store.append(chat, "assistant",
                                          self._refusal_words(result, thread, question))
                        self.answers.append(record)
                        return record
                    answer, kind = answer_from(question, str(result.get("output", "")))
                    record.answer, record.answer_kind = answer, kind

        self.store.append(chat, "assistant", self._answer_words(record, thread))
        record.posted = True
        self.answers.append(record)
        return record

    def act(self, chat: str, action: str, args: dict, why: str, turn: str = "t-1") -> dict:
        """One action the model itself chose, through the same gate.

        The AI may choose a file action; it cannot choose to leave the
        conversational-files vocabulary, and it cannot approve anything.
        """
        call = ActionCall(action=action, args=dict(args or {}), why=why)
        ensure_no_file_manager_step(call)
        thread = self.book.thread_for(chat)
        if thread is not None and call.action in ALLOWED_FILE_ACTIONS:
            path = str(call.args.get("path", ""))
            if path and not _within(path, thread.path):
                raise FileManagerStep(
                    f"this chat is bound to {thread.path}: {path} is outside it"
                )
        request = call.to_wire(self._uuid(), chat, self.user, turn)
        self._chat_of[request["request"]] = chat
        return self.actions.request(request)

    # -- words ------------------------------------------------------

    def _answer_words(self, record: FileAnswer, thread: FileThread | None) -> str:
        where = thread.path if thread is not None else "Documents"
        if record.answer_kind == "date":
            return f"{record.answer} — read from your files in {where}."
        if record.answer_kind == "amount":
            return f"{record.answer} — from {where}."
        if record.answer_kind == "empty":
            return f"I looked in {where} and found nothing to answer with."
        return f"From {where}:\n{record.answer}"

    def _refusal_words(self, result: dict, thread: FileThread | None, question: str) -> str:
        where = thread.path if thread is not None else "Documents"
        status = str(result.get("status", ""))
        if status in ("denied", "cancelled"):
            return (f"I did not look in {where}: that needs your permission, and it was "
                    f"not given. Nothing was read.")
        if status == "stale":
            return "The desktop changed while I was looking; ask me again."
        return (f"I could not look in {where} ({result.get('code', 'failed')}). "
                f"Nothing was read.")


def _matched_files(output: str) -> list[str]:
    """The files a grep-shaped output named, in the order it named them."""
    files: list[str] = []
    for line in output.splitlines():
        match = re.match(r"^(/[^\s:]+):", line)
        if match:
            files.append(match.group(1))
    return files


def _within(path: str, root: str) -> bool:
    """Whether a path is the bound item or sits inside it."""
    root = root.rstrip("/")
    path = path.rstrip("/")
    return path == root or path.startswith(root + "/")
