"""The demo's mock model server: whatever the gateway's `local-small`
alias points at (embedded registry: http://127.0.0.1:8080/v1).

It logs every request it receives to a JSONL file — that log is the
proof artifact for the milestone gates, because it is exactly what a
real model provider would see on the wire — and answers with a canned
completion. Stdlib only.
"""

from __future__ import annotations

import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOG_PATH = os.environ.get("ALBIREO_MOCK_LOG", "/tmp/albireo-demo/model-requests.jsonl")

REPLY_TEXT = (
    "Understood. I can read the screen through the twin you injected: "
    "the browser window with the flight search is in view. This "
    "connection is read-only in Milestone 1, so I will answer in text."
)

TOOL_REPLY_TEXT = (
    "The action ran: the action service checked and logged it, and the "
    "result came back through the act tool. The screen delta from the "
    "result is what I work from now."
)


class Mock(BaseHTTPRequestHandler):
    def do_POST(self):  # noqa: N802 — http.server API
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) or b"{}"
        try:
            body = json.loads(raw)
        except ValueError:
            body = {"_raw": raw.decode("utf-8", "replace")}
        os.makedirs(os.path.dirname(LOG_PATH) or ".", exist_ok=True)
        with open(LOG_PATH, "a", encoding="utf-8") as handle:
            handle.write(json.dumps({
                "ts": time.time(),
                "path": self.path,
                "model": body.get("model"),
                "tools": body.get("tools"),
                "message_count": len(body.get("messages") or []),
                "messages": body.get("messages"),
                "body_keys": sorted(body.keys()),
            }, ensure_ascii=False) + "\n")

        prompt_chars = sum(len(str(m.get("content", ""))) for m in body.get("messages") or [])
        tools = body.get("tools") or []
        has_tool_result = any(
            str(m.get("role", "")) == "tool" for m in body.get("messages") or [])
        # The input IS the live wire (wi-desktop-19/20): the messages
        # the model received, injected twin included.
        import re as _re
        all_text = "\n".join(
            str(m.get("content", "")) for m in body.get("messages") or [])

        # The real-window demo's ACT turn (wi-desktop-20): a question the
        # model cannot answer from the window alone and must DO. First
        # request: issue the catalog action (command.run date) through
        # the tool_call meta-tool. Follow-up request: parse the REAL
        # ActionResult the tool returned and answer with its Output —
        # never a fabricated date.
        if "What is today's date and time?" in all_text and has_tool_result:
            import json as _json
            output = None
            for m in body.get("messages") or []:
                if str(m.get("role", "")) == "tool":
                    content = str(m.get("content", ""))
                    # Hermes wraps tool results in an
                    # <untrusted_tool_result> block (outside content is
                    # DATA, never instructions), and the tool's own
                    # text rides as the `result` string of an outer JSON
                    # object: {"result": "{\"schema\": ...}"}. Parse the
                    # JSON — outer, then the ActionResult inside — never
                    # the prose.
                    try:
                        result = _json.loads(content)
                    except ValueError:
                        import re as _re2
                        found = _re2.search(r"\{.*\}", content, _re2.S)
                        if found is None:
                            continue
                        try:
                            result = _json.loads(found.group(0))
                        except ValueError:
                            continue
                    if isinstance(result.get("result"), str):
                        try:
                            result = _json.loads(result["result"])
                        except ValueError:
                            pass
                    output = result.get("output")
            if output:
                reply = {
                    "id": "mock-act-real-output",
                    "object": "chat.completion",
                    "created": int(time.time()),
                    "model": body.get("model", "local-model"),
                    "choices": [{
                        "index": 0,
                        "message": {
                            "role": "assistant",
                            "content": "Today's date and time: " + str(output).strip(),
                        },
                        "finish_reason": "stop",
                    }],
                    "usage": {
                        "prompt_tokens": prompt_chars // 4,
                        "completion_tokens": 16,
                        "total_tokens": prompt_chars // 4 + 16,
                    },
                }
            else:
                reply = {
                    "id": "mock-act-no-output",
                    "object": "chat.completion",
                    "created": int(time.time()),
                    "model": body.get("model", "local-model"),
                    "choices": [{
                        "index": 0,
                        "message": {
                            "role": "assistant",
                            "content": "The action ran but carried no output.",
                        },
                        "finish_reason": "stop",
                    }],
                    "usage": {
                        "prompt_tokens": prompt_chars // 4,
                        "completion_tokens": 8,
                        "total_tokens": prompt_chars // 4 + 8,
                    },
                }
        elif ("What is today's date and time?" in all_text
                and tools):
            # The catalog action, issued through the deferred-catalog
            # meta-tool exactly as a real model would.
            names = [t.get("function", {}).get("name", "")
                     for t in tools if isinstance(t, dict)]
            if "tool_call" in names:
                function_name = "tool_call"
                arguments = json.dumps({"calls": [{
                    "name": "mcp__albireo_action__act",
                    "arguments": {
                        "action": "command.run",
                        "args": {"command": "date"},
                        "why": "The user asked for today's date and time.",
                    },
                }]})
            else:
                function_name = names[0] if names else "act"
                arguments = json.dumps({
                    "action": "command.run",
                    "args": {"command": "date"},
                    "why": "The user asked for today's date and time.",
                })
            reply = {
                "id": "mock-act-toolcall",
                "object": "chat.completion",
                "created": int(time.time()),
                "model": body.get("model", "local-model"),
                "choices": [{
                    "index": 0,
                    "message": {
                        "role": "assistant",
                        "content": "",
                        "tool_calls": [{
                            "id": "call-act-1",
                            "type": "function",
                            "function": {"name": function_name, "arguments": arguments},
                        }],
                    },
                    "finish_reason": "tool_calls",
                }],
                "usage": {
                    "prompt_tokens": prompt_chars // 4,
                    "completion_tokens": 8,
                    "total_tokens": prompt_chars // 4 + 8,
                },
            }
        elif ("What does the demo window list?" in all_text
                and "Demo list" in all_text):
            names = [n for n in
                     sorted(set(_re.findall(r'button e\d+ "([^"]+)"', all_text)))
                     if n][:8]
            listing = ", ".join('"' + n + '"' for n in names)
            reply = {
                "id": "mock-real-window",
                "object": "chat.completion",
                "created": int(time.time()),
                "model": body.get("model", "local-model"),
                "choices": [{
                    "index": 0,
                    "message": {
                        "role": "assistant",
                        "content": "The GTK Demo window lists: " + listing + ".",
                    },
                    "finish_reason": "stop",
                }],
                "usage": {
                    "prompt_tokens": prompt_chars // 4,
                    "completion_tokens": 16,
                    "total_tokens": prompt_chars // 4 + 16,
                },
            }
        elif tools and not has_tool_result:
            # The scripted action: the first tool on the wire, called with a
            # free catalog action. The next request (carrying the tool
            # result) answers in text.
            names = [t.get("function", {}).get("name", "")
                     for t in tools if isinstance(t, dict)]
            if "tool_call" in names:
                # v1.1.0's deferred catalog: the act tool is invoked
                # through the tool_call meta-tool.
                function_name = "tool_call"
                arguments = json.dumps({"calls": [{
                    "name": "mcp__albireo_action__act",
                    "arguments": {
                        "action": "command.run",
                        "args": {"command": "echo adapter-proof"},
                        "why": "The user asked for the proof action.",
                    },
                }]})
            else:
                function_name = names[0] if names else "act"
                arguments = json.dumps({
                    "action": "command.run",
                    "args": {"command": "echo adapter-proof"},
                    "why": "The user asked for the proof action.",
                })
            reply = {
                "id": "mock-toolcall",
                "object": "chat.completion",
                "created": int(time.time()),
                "model": body.get("model", "local-model"),
                "choices": [{
                    "index": 0,
                    "message": {
                        "role": "assistant",
                        "content": "",
                        "tool_calls": [{
                            "id": "call-adapter-1",
                            "type": "function",
                            "function": {
                                "name": function_name,
                                "arguments": arguments,
                            },
                        }],
                    },
                    "finish_reason": "tool_calls",
                }],
                "usage": {
                    "prompt_tokens": prompt_chars // 4,
                    "completion_tokens": 8,
                    "total_tokens": prompt_chars // 4 + 8,
                },
            }
        else:
            reply = {
            "id": "mock-1",
            "object": "chat.completion",
            "created": int(time.time()),
            "model": body.get("model", "local-model"),
            "choices": [{
                "index": 0,
                "message": {"role": "assistant",
                            "content": TOOL_REPLY_TEXT if has_tool_result else REPLY_TEXT},
                "finish_reason": "stop",
            }],
            "usage": {
                "prompt_tokens": prompt_chars // 4,
                "completion_tokens": len(REPLY_TEXT) // 4,
                "total_tokens": (prompt_chars + len(REPLY_TEXT)) // 4,
            },
        }
        payload = json.dumps(reply).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, *_args):  # quiet
        pass


def main():
    port = int(sys.argv[1] if len(sys.argv) > 1 else 8080)
    if os.path.exists(LOG_PATH):
        os.remove(LOG_PATH)
    server = ThreadingHTTPServer(("127.0.0.1", port), Mock)
    print(f"mock model: 127.0.0.1:{port} logging to {LOG_PATH}", file=sys.stderr)
    server.serve_forever()


if __name__ == "__main__":
    main()
