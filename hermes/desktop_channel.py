"""The desktop's side of the action service channel (wi-desktop-09).

The action service emits a permission request on its desktop channel and
waits for the user's answer there (technical specification §3: "Action
service → Desktop: Permission request" and "Desktop → Action service:
Decision"). This module is that side of the wire: it registers the live
session (its chats, including file threads), notes turns, receives the
requests, renders them from the action data itself, and sends back the
decision the user actually gave.

Three rules are kept here as well as in the action service, because the
service is a separate process and the desktop must not become the way
around it:

* Only a click, tap or key press approves. A chat message, speech or
  on-screen text that says "yes" is not an approval — a recording or a
  web page could produce those — so :meth:`DesktopChannel.decide` refuses
  to put such a decision on the wire.
* Silence is not an approval. Nothing is sent when nobody answers, and
  the service's two-minute rule counts it as no.
* The request is rendered from its own fields (the named item, the
  action, the reason verbatim, when it ends). Nothing here can reword
  what the user is approving.

Stdlib only.
"""

from __future__ import annotations

import json
import queue
import socket
import threading
from dataclasses import dataclass, field

SCHEMA = 1

# How a user may approve (desktop.go: ViaClick/ViaTap/ViaKey).
INTERACTIVE_VIAS = ("click", "tap", "key")
# How a user may *not* approve: speech, text on screen, chat messages.
NON_INTERACTIVE_VIAS = ("voice", "text", "chat")

# Permission kinds (desktop.go: KindWebsite/KindRemote/KindDMZ/KindPayment).
KIND_WEBSITE = "website"
KIND_REMOTE = "remote"
KIND_DMZ = "dmz"
KIND_PAYMENT = "payment"


class ChannelError(RuntimeError):
    """The channel could not do what was asked."""


@dataclass
class PermissionRequest:
    """One permission request as the action service sends it."""

    request: str
    kind: str
    user: str
    action: str
    reason: str
    when_it_ends: str = ""
    path: str = ""
    domain: str = ""
    host: str = ""
    account: str = ""
    ssh_key: str = ""
    terms: dict = field(default_factory=dict)

    @classmethod
    def from_wire(cls, message: dict) -> "PermissionRequest":
        return cls(
            request=str(message.get("request", "")),
            kind=str(message.get("kind", "")),
            user=str(message.get("user", "")),
            action=str(message.get("action", "")),
            reason=str(message.get("reason", "")),
            when_it_ends=str(message.get("when_it_ends", "")),
            path=str(message.get("path", "")),
            domain=str(message.get("domain", "")),
            host=str(message.get("host", "")),
            account=str(message.get("account", "")),
            ssh_key=str(message.get("ssh_key", "")),
            terms=message.get("terms") or {},
        )

    @property
    def names_an_item(self) -> str:
        """What the request is about, in the user's words."""
        if self.kind == KIND_DMZ:
            return self.path
        if self.kind == KIND_WEBSITE:
            return self.domain
        if self.kind == KIND_REMOTE:
            return f"{self.account}@{self.host}"
        if self.kind == KIND_PAYMENT:
            return (
                f"{self.terms.get('amount', '?')} "
                f"{self.terms.get('currency', '')} to "
                f"{self.terms.get('recipient', '?')}"
            )
        return ""

    def render(self) -> list[str]:
        """What the user is shown. Every term comes from the request."""
        lines = [
            f"{self.names_an_item} — {self.action}",
            f"why: {self.reason}",
        ]
        if self.kind == KIND_PAYMENT:
            terms = self.terms
            lines.append(
                "terms: "
                + ", ".join(
                    f"{key}: {terms[key]}"
                    for key in ("amount", "currency", "recipient", "purpose",
                                "method", "repeat")
                    if terms.get(key)
                )
            )
        if self.kind == KIND_REMOTE and self.ssh_key:
            lines.append(f"host key: {self.ssh_key}")
        lines.append(f"approval ends: {self.when_it_ends or 'this session'}")
        return lines


class PermissionPrompter:
    """The desktop UI, as far as the channel is concerned.

    The shell draws the request and the user clicks, taps or presses a key.
    A prompter answers :meth:`ask` with ``(decision, via)``; the demo and
    the tests inject their own. ``decision`` is ``allow``, ``deny`` or
    ``None`` for no answer at all (silence).
    """

    def ask(self, request: PermissionRequest) -> tuple[str | None, str]:
        raise NotImplementedError


class NoAnswer(PermissionPrompter):
    """Nobody is at the desk: every request goes unanswered (silence)."""

    def ask(self, request: PermissionRequest) -> tuple[str | None, str]:
        return None, ""


class ClickOnce(PermissionPrompter):
    """A stand-in user who clicks allow (or deny) a fixed number of times.

    This is a seam for the scripted proof — the real desktop's click. It is
    never wired into a shipped path.
    """

    def __init__(self, times: int = 1, decision: str = "allow", via: str = "click"):
        self.times = times
        self.decision = decision
        self.via = via
        self.seen: list[PermissionRequest] = []
        self._lock = threading.Lock()

    def ask(self, request: PermissionRequest) -> tuple[str | None, str]:
        with self._lock:
            self.seen.append(request)
            if self.times <= 0:
                return None, ""
            self.times -= 1
            return self.decision, self.via


class DesktopChannel:
    """The desktop connection to the action service's socket."""

    def __init__(self, socket_path, user: str, prompter: PermissionPrompter | None = None,
                 timeout: float = 30.0):
        self.socket_path = str(socket_path)
        self.user = user
        self.prompter = prompter or NoAnswer()
        self.timeout = timeout
        self._sock: socket.socket | None = None
        self._reader: threading.Thread | None = None
        self._stop = threading.Event()
        # One reader owns the socket; the acks it reads are handed to
        # whoever is waiting for one, in order.
        self._acks: "queue.Queue[dict]" = queue.Queue()
        self._send_lock = threading.Lock()
        self.requests_shown: list[PermissionRequest] = []
        self.decisions_sent: list[dict] = []
        # Decisions the desktop refused to send (a "yes" typed in chat, say).
        self.refused_decisions: list[dict] = []

    # -- connection -------------------------------------------------

    def connect(self) -> "DesktopChannel":
        self._sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self._sock.settimeout(self.timeout)
        self._sock.connect(self.socket_path)
        return self

    def start(self) -> "DesktopChannel":
        """Begin routing what the service pushes."""
        if self._reader is None:
            self._reader = threading.Thread(target=self._read_loop, daemon=True)
            self._reader.start()
        return self

    def stop(self) -> None:
        self._stop.set()
        if self._sock is not None:
            try:
                self._sock.close()
            except OSError:
                pass
            self._sock = None

    # -- the wire ---------------------------------------------------

    def send(self, message: dict) -> dict:
        """One desktop message out, one ack in.

        The reader thread owns the socket, so the ack is taken from what it
        routed — never read here, or two readers would race for it.
        """
        if self._sock is None:
            raise ChannelError("the desktop channel is not connected")
        with self._send_lock:
            self._sock.sendall((json.dumps(message) + "\n").encode("utf-8"))
            try:
                return self._acks.get(timeout=self.timeout)
            except queue.Empty:
                raise ChannelError("the action service did not acknowledge the message") from None

    def _read_loop(self) -> None:
        """Route what arrives unprompted: permission requests, and acks."""
        buffer = b""
        while not self._stop.is_set():
            try:
                chunk = self._sock.recv(1 << 20)
            except OSError:
                return
            if not chunk:
                return
            buffer += chunk
            while b"\n" in buffer:
                line, buffer = buffer.split(b"\n", 1)
                text = line.decode("utf-8").strip()
                if text:
                    self._route(text)

    def _route(self, line: str) -> None:
        try:
            message = json.loads(line)
        except ValueError:
            return
        # An ack answers something the desktop sent; a permission request
        # is pushed and names a kind. They never look alike.
        if message.get("status"):
            self._acks.put(message)
            return
        if message.get("kind") in (KIND_WEBSITE, KIND_REMOTE, KIND_DMZ, KIND_PAYMENT):
            # The user answers on their own time: never hold the reader.
            threading.Thread(target=self._handle_permission,
                             args=(PermissionRequest.from_wire(message),),
                             daemon=True).start()

    # -- session state ----------------------------------------------

    def register_session(self, chats: list[dict]) -> dict:
        """A login: the user and the live chats with their scopes.

        A file thread arrives here like any other chat. Its scope is the
        twin scope it subscribes to — a file thread sees no window, so it
        registers as ``none`` — and the action service's only use of the
        scope is to bind the chat to this user.
        """
        ack = self.send({
            "schema": SCHEMA, "kind": "session", "user": self.user,
            "chats": [{"id": str(c["id"]), "scope": str(c.get("scope") or "none")}
                      for c in chats],
        })
        if ack.get("status") != "ok":
            raise ChannelError(f"the session was not registered: {ack}")
        return ack

    def note_turn(self, chat: str, turn: str) -> dict:
        return self.send({"schema": SCHEMA, "kind": "turn", "chat": chat, "turn": turn})

    def register_app(self, app: str, app_kind: str, domain: str = "") -> dict:
        message = {"schema": SCHEMA, "kind": "app", "app": app, "app_kind": app_kind}
        if domain:
            message["domain"] = domain
        return self.send(message)

    # -- permissions -------------------------------------------------

    def _handle_permission(self, request: PermissionRequest) -> None:
        self.requests_shown.append(request)
        decision, via = self.prompter.ask(request)
        if decision is None:
            # Silence: nothing is sent, and the service counts it as no.
            return
        try:
            self.decide(request.request, decision, via)
        except ChannelError as exc:
            # A decision only a user can give was not one: the attempt is
            # recorded here and nothing goes on the wire.
            self.refused_decisions.append({"request": request.request,
                                           "decision": decision, "via": via,
                                           "reason": str(exc)})

    def decide(self, request_id: str, decision: str, via: str) -> bool:
        """Send the user's decision, if it is one a user can give."""
        if decision not in ("allow", "deny"):
            raise ChannelError(f"a decision is allow or deny, not {decision!r}")
        if decision == "allow" and via not in INTERACTIVE_VIAS:
            # Speech, on-screen text and chat messages do not approve.
            raise ChannelError(
                f"{via!r} cannot approve an action: only a click, tap or key press does"
            )
        if decision == "deny" and via not in INTERACTIVE_VIAS + NON_INTERACTIVE_VIAS:
            raise ChannelError(f"{via!r} is not a way to answer")
        ack = self.send({"schema": SCHEMA, "request": request_id, "user": self.user,
                         "decision": decision, "via": via})
        self.decisions_sent.append({"request": request_id, "decision": decision, "via": via})
        return ack.get("status") == "ok"


class ActionClient:
    """The Hermes side of the action service socket: one request per call.

    A blocked permission flow holds this connection, so the timeout is
    longer than the service's own two-minute rule.
    """

    def __init__(self, socket_path, timeout: float = 180.0):
        self.socket_path = str(socket_path)
        self.timeout = timeout

    def request(self, request: dict) -> dict:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(self.timeout)
            sock.connect(self.socket_path)
            sock.sendall((json.dumps(request) + "\n").encode("utf-8"))
            chunks: list[bytes] = []
            while True:
                chunk = sock.recv(1 << 20)
                if not chunk:
                    break
                chunks.append(chunk)
                if b"\n" in chunk:
                    break
        text = b"".join(chunks).decode("utf-8").strip()
        if not text:
            raise ChannelError("the action service answered nothing")
        return json.loads(text)
