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
        reply = {
            "id": "mock-1",
            "object": "chat.completion",
            "created": int(time.time()),
            "model": body.get("model", "local-model"),
            "choices": [{
                "index": 0,
                "message": {"role": "assistant", "content": REPLY_TEXT},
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
