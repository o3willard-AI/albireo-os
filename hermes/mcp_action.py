"""The action service as Hermes's only tool source (technical
specification §3 "Connecting Hermes": the action service is its only MCP
server; all built-in tools are off).

One stdio MCP server, one tool: ``act``. The model may choose the action,
its arguments and the reason — nothing else. ``user``, ``chat`` and the
impetus turn come from the desktop session side: the adapter writes the
current turn's context (the run it started) to ``$ALBIREO_TURN_CONTEXT``
before each run, and this server injects it into every schema-1 action
request. The action service then validates the chat against the live
desktop session and refuses anything the desktop did not register.

Every request and result is appended to ``$ALBIREO_MCP_LOG`` — the wire
proof that every tool call became a schema-1 action request.

Stdlib only. JSON-RPC 2.0 over stdio, one message per line.
"""

from __future__ import annotations

import json
import os
import socket
import sys
import threading
import time

ACTION_SOCKET = os.environ.get("ALBIREO_ACTION_SOCKET", "/run/albireo/action.sock")
TURN_CONTEXT = os.environ.get("ALBIREO_TURN_CONTEXT", "")
MCP_LOG = os.environ.get("ALBIREO_MCP_LOG", "")

TOOL_NAME = "act"
TOOL_DESCRIPTION = (
    "Run one approved action on the computer. The action service checks "
    "permission, logs the reason, and (when approved) the confined "
    "executor runs it. Choose the action, its arguments and why. The "
    "desktop supplies who and which chat; you cannot."
)

INPUT_SCHEMA = {
    "type": "object",
    "properties": {
        "action": {
            "type": "string",
            "description": "The catalog action, e.g. file.read or command.run.",
        },
        "args": {
            "type": "object",
            "description": "The action's arguments (path, command, url…).",
        },
        "why": {
            "type": "string",
            "description": "The reason this action is asked for — logged verbatim.",
        },
    },
    "required": ["action", "why"],
}

_request_seq = 0
_seq_lock = threading.Lock()


def _log(event: dict) -> None:
    if not MCP_LOG:
        return
    try:
        os.makedirs(os.path.dirname(MCP_LOG) or ".", exist_ok=True)
        with open(MCP_LOG, "a", encoding="utf-8") as handle:
            handle.write(json.dumps(event, ensure_ascii=False) + "\n")
    except OSError:
        pass


def read_turn_context() -> dict:
    """The current turn's desktop context: user, chat, turn id."""
    if not TURN_CONTEXT or not os.path.exists(TURN_CONTEXT):
        return {}
    try:
        with open(TURN_CONTEXT, "r", encoding="utf-8") as handle:
            return json.load(handle)
    except (OSError, ValueError):
        return {}


def next_request_id() -> str:
    global _request_seq
    with _seq_lock:
        _request_seq += 1
        return f"r-{os.getpid()}-{_request_seq}"


def build_action_request(tool_arguments: dict) -> tuple[dict, str]:
    """One schema-1 action request from the model's tool arguments plus the
    desktop session's context. Returns (request, error)."""
    action = str(tool_arguments.get("action", "")).strip()
    why = str(tool_arguments.get("why", "")).strip()
    args = tool_arguments.get("args") or {}
    if not isinstance(args, dict):
        args = {"value": str(args)}
    if not action:
        return {}, "the act tool needs an action from the catalog"
    if not why:
        return {}, "every action names its reason"

    context = read_turn_context()
    user = str(context.get("user", ""))
    chat = str(context.get("chat", ""))
    turn = str(context.get("turn", ""))
    if not user or not chat or not turn:
        return {}, "no live desktop turn: the adapter did not supply user, chat and turn"

    request = {
        "schema": 1,
        "request": next_request_id(),
        "chat": chat,
        "user": user,
        "action": action,
        "args": {str(key): str(value) for key, value in args.items()},
        "impetus": {"kind": "user", "turn": turn, "why": why},
    }
    return request, ""


def ask_action_service(request: dict) -> dict:
    """One line in, one line out — the action service's socket contract."""
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
        sock.settimeout(120)
        sock.connect(ACTION_SOCKET)
        sock.sendall((json.dumps(request) + "\n").encode())
        chunks = []
        while True:
            chunk = sock.recv(1 << 20)
            if not chunk:
                break
            chunks.append(chunk)
            if b"\n" in chunk:
                break
    return json.loads(b"".join(chunks).decode("utf-8"))


def handle_tool_call(arguments: dict) -> tuple[list, bool]:
    """Run one act call. Returns (content blocks, is_error)."""
    request, error = build_action_request(arguments)
    if error:
        return [{"type": "text", "text": error}], True
    _log({"event": "action-request", "request": request, "ts": time.time()})
    try:
        result = ask_action_service(request)
    except (OSError, ValueError) as exc:
        return [{"type": "text", "text": f"the action service is unreachable: {exc}"}], True
    _log({"event": "action-result", "request": request["request"],
          "result": result, "ts": time.time()})
    is_error = result.get("status") not in ("done",)
    return [{"type": "text", "text": json.dumps(result, ensure_ascii=False)}], is_error


def rpc_result(message_id, result):
    return {"jsonrpc": "2.0", "id": message_id, "result": result}


def rpc_error(message_id, code, text):
    return {"jsonrpc": "2.0", "id": message_id, "error": {"code": code, "message": text}}


def handle(message: dict) -> dict | None:
    """One JSON-RPC message in, one out (notifications get None)."""
    method = message.get("method", "")
    message_id = message.get("id")
    if method == "initialize":
        return rpc_result(message_id, {
            "protocolVersion": "2024-11-05",
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "albireo-action", "version": "1.0.0"},
        })
    if method in ("notifications/initialized", "notifications/cancelled"):
        return None
    if method == "ping":
        return rpc_result(message_id, {})
    if method == "tools/list":
        return rpc_result(message_id, {"tools": [{
            "name": TOOL_NAME,
            "description": TOOL_DESCRIPTION,
            "inputSchema": INPUT_SCHEMA,
        }]})
    if method == "tools/call":
        params = message.get("params") or {}
        content, is_error = handle_tool_call(params.get("arguments") or {})
        return rpc_result(message_id, {
            "content": content,
            "isError": is_error,
        })
    if method:
        return rpc_error(message_id, -32601, f"unknown method {method}")
    return None


def main() -> int:
    _log({"event": "mcp-started", "socket": ACTION_SOCKET, "ts": time.time()})
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            message = json.loads(line)
        except ValueError:
            continue
        answer = handle(message)
        if answer is not None:
            sys.stdout.write(json.dumps(answer, ensure_ascii=False) + "\n")
            sys.stdout.flush()
    return 0


if __name__ == "__main__":
    sys.exit(main())
