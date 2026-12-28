"""Shared adapter contract: how the browser and terminal adapters speak
to the twin service (technical specification §3 — JSON messages over a
local Unix socket, each carrying a `schema` version).

The message is one NDJSON line:

    {"schema": 1, "type": "adapter_content", "window": "w2",
     "source": "adapter", "trust": "untrusted",
     "twin": "<Twin DSL fragment: node lines for this window>"}

The twin service validates every field, parses the DSL fragment with
its own parser, and merges it as the window's content. Unknown fields
are rejected.
"""

import json
import re
import socket

SCHEMA = 1
MESSAGE_TYPE = "adapter_content"
SOURCE = "adapter"
TRUST = "untrusted"

BARE = re.compile(r"^[A-Za-z0-9_.,:/-]+$")


def dsl_escape(s):
    """JSON-escape a DSL string (the grammar's STRING is JSON)."""
    return json.dumps(s, ensure_ascii=False)


def dsl_value(v):
    """A bare token when the charset allows, a JSON string otherwise."""
    if v != "" and BARE.match(v):
        return v
    return dsl_escape(v)


def send_fragment(sock_path, window, fragment, trust=TRUST):
    """Deliver one window content fragment to the twin service."""
    message = {
        "schema": SCHEMA,
        "type": MESSAGE_TYPE,
        "window": window,
        "source": SOURCE,
        "trust": trust,
        "twin": fragment,
    }
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
        sock.settimeout(10)
        sock.connect(sock_path)
        sock.sendall((json.dumps(message) + "\n").encode())
