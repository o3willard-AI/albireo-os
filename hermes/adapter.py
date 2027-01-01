"""The Albireo Hermes adapter (wi-desktop-07, technical specification §3
"Connecting Hermes"): per-chat Hermes sessions, twin injection scoped to
the chat, and the action service as the only tool source.

The adapter is the desktop-side driver. For every chat it owns:

- **A Hermes session** — a stable session id (``albireo-<chat>``) driven
  through the local API server, where ``conversation_history`` is
  authoritative: the adapter resends prior turns as plain text, and the
  plugin injects only the newest scoped twin at call time — no old twin
  accumulates (§5's rule, by construction).
- **The chat's scope** — ``os`` or ``app:<app_id>`` — written to the
  scopes map the plugin reads, so each chat's stream subscription is
  filtered by the twin service itself, never by a prompt.
- **The turn context** — the adapter mints the turn id per run, notes it
  on the action service's desktop channel, and writes the current
  context the MCP action tool reads: the model cannot choose user, chat
  or turn; the action service refuses anything else.

Memory, session search, skills and scheduled jobs stay off — the adapter's
config disables every built-in toolset; the only tool the model can call
is ``act`` on the MCP action server, and every call becomes a schema-1
action request the action service checks and logs.

Stdlib only.
"""

from __future__ import annotations

import json
import os
import re
import socket
import time
import urllib.error
import urllib.request
from pathlib import Path


class ChatStore:
    """Per-chat conversation histories, one JSON file per chat. Deleting a
    chat deletes exactly its own session data."""

    def __init__(self, root: Path):
        self.root = root
        self.root.mkdir(parents=True, exist_ok=True)

    def _path(self, chat: str) -> Path:
        return self.root / f"{safe_name(chat)}.json"

    def history(self, chat: str) -> list:
        path = self._path(chat)
        if not path.exists():
            return []
        try:
            return json.loads(path.read_text(encoding="utf-8"))
        except ValueError:
            return []

    def append(self, chat: str, role: str, content: str) -> None:
        history = self.history(chat)
        history.append({"role": role, "content": content})
        self._path(chat).write_text(
            json.dumps(history, ensure_ascii=False), encoding="utf-8")

    def exists(self, chat: str) -> bool:
        return self._path(chat).exists()

    def delete(self, chat: str) -> bool:
        """Delete one chat's session data; other chats are untouched."""
        path = self._path(chat)
        if not path.exists():
            return False
        path.unlink()
        return True


class ScopeMap:
    """The chat scopes the plugin reads: {session_id: {chat, scope}}."""

    def __init__(self, path: Path):
        self.path = path

    def write(self, sessions: dict) -> None:
        self.path.write_text(json.dumps(sessions, indent=1), encoding="utf-8")

    def add(self, session_id: str, chat: str, scope: str) -> None:
        sessions = self.read()
        sessions[session_id] = {"chat": chat, "scope": scope}
        self.write(sessions)

    def remove(self, session_id: str) -> None:
        sessions = self.read()
        sessions.pop(session_id, None)
        self.write(sessions)

    def read(self) -> dict:
        if not self.path.exists():
            return {}
        try:
            return json.loads(self.path.read_text(encoding="utf-8"))
        except ValueError:
            return {}


class TurnContext:
    """The current run's desktop context, read by the MCP action tool per
    call. One turn at a time — the adapter serializes runs, so "the current
    turn" is always well defined."""

    def __init__(self, path: Path):
        self.path = path

    def set(self, user: str, chat: str, turn: str) -> None:
        self.path.write_text(
            json.dumps({"user": user, "chat": chat, "turn": turn}),
            encoding="utf-8")

    def clear(self) -> None:
        if self.path.exists():
            self.path.unlink()


class ActionDesktop:
    """The action service's desktop channel: session registration, turn
    notes, app registrations — everything the action service validates."""

    def __init__(self, socket_path: Path):
        self.socket_path = socket_path

    def send(self, message: dict) -> dict:
        line = json.dumps(message) + "\n"
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(30)
            sock.connect(str(self.socket_path))
            sock.sendall(line.encode())
            chunks = []
            while True:
                chunk = sock.recv(1 << 20)
                if not chunk:
                    break
                chunks.append(chunk)
                if b"\n" in chunk:
                    break
        text = b"".join(chunks).decode("utf-8").strip()
        return json.loads(text) if text else {}


class AlbireoAdapter:
    """The per-chat Hermes session driver."""

    def __init__(self, root: Path, api_port: int, api_key: str, user: str):
        self.root = Path(root)
        self.store = ChatStore(self.root / "chats")
        self.scopes = ScopeMap(self.root / "scopes.json")
        self.turn_context = TurnContext(self.root / "turn-context.json")
        self.api_port = api_port
        self.api_key = api_key
        self.user = user
        self.desktop: ActionDesktop | None = None
        self.turn_seq = 0
        self.chats: dict = {}  # chat id -> scope

    def register_chat(self, chat: str, scope: str) -> None:
        self.chats[chat] = scope
        self.scopes.add(session_id_of(chat), chat, scope)

    def delete_chat(self, chat: str) -> bool:
        """Deleting a chat deletes its session data — and only its own."""
        removed = self.store.delete(chat)
        self.scopes.remove(session_id_of(chat))
        self.chats.pop(chat, None)
        return removed

    def _mint_turn(self, chat: str) -> str:
        self.turn_seq += 1
        turn = f"t-{self.turn_seq}"
        if self.desktop is not None:
            self.desktop.send({"schema": 1, "kind": "turn", "chat": chat, "turn": turn})
        return turn

    def _api(self, path: str, payload: dict | None = None, method: str = "GET") -> dict:
        url = f"http://127.0.0.1:{self.api_port}{path}"
        data = json.dumps(payload).encode() if payload is not None else None
        request = urllib.request.Request(
            url, data=data, method=method,
            headers={"Authorization": f"Bearer {self.api_key}",
                     "Content-Type": "application/json"})
        with urllib.request.urlopen(request, timeout=120) as reply:
            return json.loads(reply.read())

    def _wait_api(self, timeout: float = 120.0) -> None:
        deadline = time.time() + timeout
        while time.time() < deadline:
            try:
                self._api("/v1/models")
                return
            except Exception:  # noqa: BLE001 — probe until the API server is up
                time.sleep(1.0)
        raise TimeoutError("the Hermes API server never came up")

    def start(self, desktop_socket: Path | None = None) -> None:
        if desktop_socket is not None:
            self.desktop = ActionDesktop(desktop_socket)
        self._wait_api()

    def turn(self, chat: str, text: str, poll_s: float = 2.0,
             settle_timeout: float = 300.0) -> dict:
        """One user turn: a run through the chat's own Hermes session, with
        the adapter-owned conversation resent as plain text and only the
        newest twin injected by the plugin at call time. Returns the run."""
        if chat not in self.chats:
            raise KeyError(f"chat {chat} is not registered")
        turn = self._mint_turn(chat)
        self.store.append(chat, "user", text)
        self.turn_context.set(self.user, chat, turn)
        try:
            history = self.store.history(chat)[:-1]  # the input IS the last line
            started = self._api("/v1/runs", {
                "input": text,
                "conversation_history": history,
                "session_id": session_id_of(chat),
            }, method="POST")
            run_id = started.get("run_id")
            if not run_id:
                raise RuntimeError(f"no run_id in {started}")
            deadline = time.time() + settle_timeout
            while time.time() < deadline:
                status = self._api(f"/v1/runs/{run_id}")
                if status.get("status") in ("completed", "failed", "cancelled"):
                    self.store.append(chat, "assistant", text_of(status))
                    return status
                time.sleep(poll_s)
            raise TimeoutError(f"run {run_id} never settled")
        finally:
            self.turn_context.clear()


def safe_name(raw: str) -> str:
    """A filesystem-safe form of a chat id: runs of odd characters collapse
    to one dash."""
    return re.sub(r"[^a-zA-Z0-9_-]+", "-", raw).strip("-")


def session_id_of(chat: str) -> str:
    """Each chat is its own Hermes session, and the session id says so."""
    return f"albireo-{safe_name(chat)}"


def text_of(run: dict) -> str:
    for key in ("output", "text", "reply", "result"):
        value = run.get(key)
        if isinstance(value, str) and value.strip():
            return value
        if isinstance(value, list):
            parts = [str(item.get("text", item.get("content", "")))
                     if isinstance(item, dict) else str(item) for item in value]
            joined = "\n".join(p for p in parts if p)
            if joined.strip():
                return joined
    return json.dumps(run)[:400]
