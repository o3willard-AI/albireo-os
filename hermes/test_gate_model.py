"""The model-facing catalog context (wi-desktop-12): the `act` tool's
description IS the model's only picture of the action catalog, so these
tests pin it — the description names the catalog actions, promises
nothing that does not exist, and the vocabulary it names is really the
action service's own (checked against the real binary).

Hermetic except the real-binary vocabulary check, which boots the real
action service on a scratch socket (no network, no key).

Run: python3 -m unittest hermes.test_gate_model
"""

from __future__ import annotations

import json
import os
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO / "hermes"))

import mcp_action  # noqa: E402

# The brief's minimum vocabulary, plus the habit the failing model showed.
MINIMUM_ACTIONS = ("file.search", "file.read", "command.run", "log.read")
# Names a model reaches for that are NOT catalog actions; the description
# must never present one of these as an action.
NON_CATALOG_TEMPTATIONS = ("read", "list", "cat", "browse", "ls", "shell")


class CatalogContextTests(unittest.TestCase):
    def test_the_description_names_every_catalog_action(self):
        for name in mcp_action.CATALOG_ACTIONS:
            self.assertIn(name, mcp_action.TOOL_DESCRIPTION,
                          f"the catalog action {name} is not named to the model")
        self.assertIn("- file.search (args: path, pattern)",
                      mcp_action.TOOL_DESCRIPTION,
                      "the args ride with the action")

    def test_the_minimum_vocabulary_is_all_there(self):
        for name in MINIMUM_ACTIONS:
            self.assertIn(name, mcp_action.CATALOG_ACTIONS)
            self.assertIn(name, mcp_action.TOOL_DESCRIPTION)

    def test_no_non_catalog_action_is_promised(self):
        # The action lines are exactly the catalog, generated — so no
        # invented name can appear as one. And the description says so.
        action_lines = [line for line in mcp_action.TOOL_DESCRIPTION.splitlines()
                        if line.startswith("- ")]
        for line in action_lines:
            name = line[len("- "):].split(" ")[0].rstrip(":")
            self.assertIn(name, mcp_action.CATALOG_ACTIONS,
                          f"the description promises a non-catalog action: {name}")
        self.assertIn("There are no other actions",
                      mcp_action.TOOL_DESCRIPTION,
                      "the description must close the vocabulary")

    def test_the_rpc_surface_carries_the_description(self):
        listing = mcp_action.handle({"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
        tool = listing["result"]["tools"][0]
        self.assertEqual(tool["name"], "act")
        self.assertEqual(tool["description"], mcp_action.TOOL_DESCRIPTION,
                         "the served description is the rendered catalog")

    def test_the_tool_schema_takes_action_args_why(self):
        schema = mcp_action.INPUT_SCHEMA
        required = schema["required"]
        self.assertEqual(required, ["action", "why"])


class RealActionServiceVocabulary(unittest.TestCase):
    """The named vocabulary is the REAL catalog: every action in
    CATALOG_ACTIONS must be a name the real action service accepts —
    and the names the model habitually invents (read, list) must be
    refused. The real binary on a scratch socket; no network."""

    @classmethod
    def setUpClass(cls):
        cls.root = Path(tempfile.mkdtemp(prefix="gate-model-"))
        cls.sock = cls.root / "action.sock"
        binary = cls.root / "action"
        build = subprocess.run(["go", "build", "-o", str(binary), "."],
                               cwd=REPO / "services" / "action",
                               capture_output=True, text=True)
        assert build.returncode == 0, build.stderr
        cls.action = subprocess.Popen(
            [str(binary), "-socket", str(cls.sock),
             "-log", str(cls.root / "log.jsonl"),
             "-hermes-uids", str(os.getuid()),
             "-desktop-uids", str(os.getuid())],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(100):
            if cls.sock.exists():
                break
            time.sleep(0.1)

    @classmethod
    def tearDownClass(cls):
        cls.action.terminate()
        cls.action.wait(timeout=10)
        import shutil
        shutil.rmtree(cls.root, ignore_errors=True)

    @classmethod
    def _send(cls, message: dict) -> dict:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(60)
            sock.connect(str(cls.sock))
            sock.sendall((json.dumps(message) + "\n").encode())
            chunks = []
            while True:
                chunk = sock.recv(1 << 20)
                if not chunk:
                    break
                chunks.append(chunk)
                if b"\n" in chunk:
                    break
        return json.loads(b"".join(chunks).decode())

    @classmethod
    def _register(cls):
        ack = cls._send({"schema": 1, "kind": "session", "user": "alex",
                         "chats": [{"id": "c-7", "scope": "os"}]})
        assert ack.get("status") == "ok", ack
        for app in ("editor", "terminal"):
            ack = cls._send({"schema": 1, "kind": "app",
                             "app": app, "app_kind": "local"})
            assert ack.get("status") == "ok", ack
        cls._send({"schema": 1, "kind": "turn", "chat": "c-7", "turn": "t-1"})
        cls._send({"schema": 1, "kind": "app",
                   "app": "browser", "app_kind": "website", "domain": "example.com"})

    def _classify(self, action: str, args: dict | None = None) -> dict:
        request = {
            "schema": 1, "request": f"r-{action}", "chat": "c-7", "user": "alex",
            "action": action, "args": args or {},
            "impetus": {"kind": "user", "turn": "t-1", "why": "the gate test"},
        }
        return self._send(request)

    def test_every_catalog_name_is_real(self):
        """The description's whole vocabulary is the action service's own:
        each named action is accepted (never 'not in the catalog'), with
        the catalog's rule for it."""
        self._register()
        for name in mcp_action.CATALOG_ACTIONS:
            args = {"path": "/home/alex/notes.txt", "command": "true",
                    "url": "https://example.com", "value": "x",
                    "content": "x", "window": "w1"}
            result = self._send({
                "schema": 1, "request": f"r-{name}", "chat": "c-7",
                "user": "alex", "action": name,
                "args": args,
                "target": {"id": "e1", "rev": 1},
                "impetus": {"kind": "user", "turn": "t-1", "why": "the gate test"},
            })
            self.assertNotEqual(result.get("code"), "bad_request",
                                 f"{name} is promised to the model but is not in the catalog: {result}")
            # Anything else the service says about the action (out of scope,
            # stale, needing approval) proves the name itself was accepted.

    def test_the_invented_names_are_refused(self):
        """read/list/cat are not actions — the exact failure the live run
        surfaced. The model that reaches for them is refused; the point
        of the new description is that it no longer has reason to."""
        self._register()
        for name in ("read", "list", "cat", "browse"):
            result = self._classify(name)
            self.assertEqual(result.get("status"), "denied",
                             f"{name} must be refused")
            self.assertIn(result.get("code"), ("bad_request", "core_refused"),
                          f"{name} refusal: {result.get('code')}")


class LiveActToolCall(unittest.TestCase):
    """The live act call (gate 4): the real MCP server as a real stdio
    subprocess, serving the NEW catalog description, driving one act call
    through the real action service. The action name on the wire must be
    a catalog name — never 'read'/'list'."""

    def test_the_served_description_and_a_real_act_call(self):
        root = Path(tempfile.mkdtemp(prefix="gate-live-"))
        sock = root / "action.sock"
        binary = root / "action"
        build = subprocess.run(["go", "build", "-o", str(binary), "."],
                                cwd=REPO / "services" / "action",
                                capture_output=True, text=True)
        assert build.returncode == 0, build.stderr
        action = subprocess.Popen(
            [str(binary), "-socket", str(sock),
             "-log", str(root / "log.jsonl"),
             "-hermes-uids", str(os.getuid()),
             "-desktop-uids", str(os.getuid())],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(100):
                if sock.exists():
                    break
                time.sleep(0.1)
            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
                s.settimeout(30)
                s.connect(str(sock))
                s.sendall((json.dumps({"schema": 1, "kind": "session", "user": "alex",
                                       "chats": [{"id": "c-7", "scope": "os"}]}) + "\n").encode())
                s.recv(1 << 20)
                s.sendall((json.dumps({"schema": 1, "kind": "turn",
                                       "chat": "c-7", "turn": "t-1"}) + "\n").encode())
                s.recv(1 << 20)

            context = root / "turn-context.json"
            context.write_text(json.dumps(
                {"user": "alex", "chat": "c-7", "turn": "t-1"}))
            env = {**os.environ,
                   "ALBIREO_ACTION_SOCKET": str(sock),
                   "ALBIREO_TURN_CONTEXT": str(context),
                   "ALBIREO_MCP_LOG": str(root / "mcp.jsonl")}
            mcp = subprocess.Popen(
                [sys.executable, str(REPO / "hermes" / "mcp_action.py")],
                stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL, env=env, text=True)

            def rpc(payload):
                mcp.stdin.write(json.dumps(payload) + "\n")
                mcp.stdin.flush()
                return json.loads(mcp.stdout.readline())

            listing = rpc({"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
            served = listing["result"]["tools"][0]["description"]
            self.assertEqual(served, mcp_action.TOOL_DESCRIPTION,
                             "the SERVED description is the catalog render")
            self.assertIn("file.search", served)

            # Outside the DMZ the catalog action is free and runs.
            call = rpc({"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                        "params": {"arguments": {
                            "action": "file.search",
                            "args": {"path": "/home/alex/Pictures"},
                            "why": "Find my holiday photo."}}})
            text = call["result"]["content"][0]["text"]
            result = json.loads(text)
            self.assertEqual(result["status"], "done",
                             f"the catalog action ran: {result}")
            self.assertEqual(result["permission"], "free")
            # Inside the DMZ the same catalog action needs approval, and
            # with no desktop connected the service fails closed.
            call = rpc({"jsonrpc": "2.0", "id": 3, "method": "tools/call",
                        "params": {"arguments": {
                            "action": "file.search",
                            "args": {"path": "/home/alex/Documents"},
                            "why": "Find my lease."}}})
            text = call["result"]["content"][0]["text"]
            self.assertEqual(json.loads(text)["status"], "denied",
                             "the DMZ search must fail closed without approval")

            # And the invented name through the same live tool: refused.
            call = rpc({"jsonrpc": "2.0", "id": 4, "method": "tools/call",
                        "params": {"arguments": {
                            "action": "read",
                            "args": {"path": "/home/alex/Documents/lease.txt"},
                            "why": "Read my lease."}}})
            text = call["result"]["content"][0]["text"]
            refused = json.loads(text)
            self.assertEqual(refused["status"], "denied")
            self.assertEqual(refused["code"], "bad_request",
                             "'read' is not in the catalog — refused")
            mcp.stdin.close()
            mcp.wait(timeout=10)
        finally:
            action.terminate()
            action.wait(timeout=10)
            import shutil
            shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    unittest.main(verbosity=2)
