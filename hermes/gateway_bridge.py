"""The Hermes → gateway bridge: an OpenAI-compatible HTTP face over the
Albireo LLM gateway's unix socket.

Hermes (custom provider, base_url http://127.0.0.1:<port>/v1) speaks
OpenAI's chat-completions wire; the gateway (services/gateway) speaks
its own schema-1 line protocol and is the only holder of the LLM key.
This bridge is the §3 "Hermes adapter" piece that keeps Hermes pointed
at the gateway — never directly at OpenRouter.

Translation (both directions, field by field):

    POST /v1/chat/completions            gateway request line
    ────────────────────────────────     ──────────────────────────────
    model                      →         alias
    messages[0] (system)      →         system
    messages[1:]              →         messages
    max_tokens                →         max_output_tokens
    (no field reaches the provider settings — the gateway refuses
     unknown fields, so no caller can widen its own privacy)

Stdlib only: http.server + socket. One request per connection.
"""

from __future__ import annotations

import json
import os
import socket
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

GATEWAY_SOCKET = os.environ.get("ALBIREO_GATEWAY_SOCKET", "/run/albireo/gateway.sock")
BRIDGE_LOG = os.environ.get("ALBIREO_BRIDGE_LOG", "")
CHAT_ID = os.environ.get("ALBIREO_CHAT_ID", "chat-1")


def _log(event: dict) -> None:
    if not BRIDGE_LOG:
        return
    try:
        with open(BRIDGE_LOG, "a", encoding="utf-8") as handle:
            handle.write(json.dumps(event, ensure_ascii=False) + "\n")
    except OSError:
        pass


def ask_gateway(request_body: dict) -> dict:
    """One line in, one line out, exactly the gateway's contract."""
    messages = request_body.get("messages") or []
    system = ""
    conversation = []
    for message in messages:
        role = message.get("role", "user")
        content = message.get("content", "")
        if role == "system" and not system:
            system = content if isinstance(content, str) else json.dumps(content)
            continue
        if isinstance(content, list):
            content = " ".join(
                part.get("text", "") for part in content if isinstance(part, dict)
            )
        entry = {"role": role, "content": content}
        # Model wire for the action path: the assistant's tool_calls and
        # the tool result's call id must survive the crossing.
        if message.get("tool_calls"):
            entry["tool_calls"] = message["tool_calls"]
        if message.get("tool_call_id"):
            entry["tool_call_id"] = message["tool_call_id"]
        conversation.append(entry)

    request = {
        "schema": 1,
        "request": f"bridge-{threading.get_ident()}-{id(request_body) & 0xffff:x}",
        "chat": CHAT_ID,
        "alias": request_body.get("model", ""),
        "origin": "user",
        "messages": conversation,
        "max_output_tokens": int(request_body.get("max_tokens") or 512),
        "system": system,
    }
    # Tool definitions are model wire: they cross the gateway verbatim so
    # the model can see what it may call (the action service's tool).
    if isinstance(request_body.get("tools"), list):
        request["tools"] = request_body["tools"]
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
        sock.settimeout(120)
        sock.connect(GATEWAY_SOCKET)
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


class Bridge(BaseHTTPRequestHandler):
    def do_POST(self):  # noqa: N802 — http.server API
        if self.path.rstrip("/") not in ("/v1/chat/completions", "/chat/completions"):
            self.send_error(404, "the bridge only serves chat completions")
            return
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length) or b"{}")
        tools = body.get("tools")
        # The full request body is logged (messages included): the
        # bridge is the ONE hop every model request crosses — mock or
        # real — so this log is the wire record of what the model was
        # actually shown (the injected twin, the action call), the
        # judgment source wi-desktop-19/20 drivers assert against.
        _log({
            "event": "request",
            "model": body.get("model"),
            "message_count": len(body.get("messages") or []),
            "tools": tools if isinstance(tools, list) else None,
            "stream": body.get("stream"),
            "messages": body.get("messages") or [],
        })
        stream = bool(body.get("stream"))
        answer = ask_gateway(body)
        if answer.get("status") != "ok":
            self.send_response(502)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({
                "error": {"message": answer.get("message", "the gateway refused"),
                          "code": answer.get("code", "denied")},
            }).encode())
            _log({"event": "denied", "code": answer.get("code"), "message": answer.get("message")})
            return
        usage = answer.get("usage") or {}
        model = answer.get("model", body.get("model", ""))
        text = answer.get("text", "")
        tool_calls = answer.get("tool_calls")
        request_id = answer.get("request", "bridge")

        if stream:
            # The OpenAI streaming wire shape: one content chunk, one
            # finish chunk, then DONE. Hermes v1.1.0 prefers streaming
            # for every turn (liveness health-checking), so the bridge
            # must speak SSE even though the gateway answers in one
            # piece.
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.end_headers()

            def chunk(delta, finish=None):
                event = {
                    "id": request_id,
                    "object": "chat.completion.chunk",
                    "created": 0,
                    "model": model,
                    "choices": [{
                        "index": 0,
                        "delta": delta,
                        "finish_reason": finish,
                    }],
                }
                return f"data: {json.dumps(event, ensure_ascii=False)}\n\n".encode()

            # A tool call streams as a delta carrying the tool_calls
            # payload, then finishes with tool_calls as the reason.
            first = {"role": "assistant", "content": text}
            finish = "stop"
            if tool_calls:
                first["tool_calls"] = tool_calls
                finish = "tool_calls"
            self.wfile.write(chunk(first))
            self.wfile.write(chunk({}, finish=finish))
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            message = {"role": "assistant", "content": text}
            finish_reason = "stop"
            if tool_calls:
                message["tool_calls"] = tool_calls
                finish_reason = "tool_calls"
            response = {
                "id": request_id,
                "object": "chat.completion",
                "created": 0,
                "model": model,
                "choices": [{
                    "index": 0,
                    "message": message,
                    "finish_reason": finish_reason,
                }],
                "usage": {
                    "prompt_tokens": usage.get("prompt_tokens", 0),
                    "completion_tokens": usage.get("completion_tokens", 0),
                    "total_tokens": usage.get("total_tokens", 0),
                },
                "albireo_counters": answer.get("counters"),
            }
            payload = json.dumps(response).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
        _log({"event": "ok", "alias": answer.get("alias"), "stream": stream,
              "usage": usage, "counters": answer.get("counters")})

    def log_message(self, *_args):  # quiet
        pass


def main():
    port = int(sys.argv[1] if len(sys.argv) > 1 else 8977)
    server = ThreadingHTTPServer(("127.0.0.1", port), Bridge)
    print(f"bridge: OpenAI-compatible face on 127.0.0.1:{port}/v1 → {GATEWAY_SOCKET}",
          file=sys.stderr)
    server.serve_forever()


if __name__ == "__main__":
    main()
