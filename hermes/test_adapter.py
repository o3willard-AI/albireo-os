"""Hermetic unit tests for the wi-desktop-07 adapter pieces: the chat
store, the scope map, the MCP action server, the plugin's allow-list and
scoped handshake, and the bridge's tool passthrough. Stdlib only; nothing
dials beyond this process's own unix sockets.

Run: python3 hermes/test_adapter.py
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

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO / "hermes"))


class ChatStoreTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="adapter-test-"))

    def test_histories_are_per_chat_and_delete_is_isolated(self):
        import adapter
        store = adapter.ChatStore(self.root / "chats")
        store.append("c-7", "user", "hello os")
        store.append("c-7", "assistant", "hi")
        store.append("c-9", "user", "hello terminal app")
        self.assertEqual(len(store.history("c-7")), 2)
        self.assertEqual(len(store.history("c-9")), 1)

        self.assertTrue(store.delete("c-7"))
        self.assertEqual(store.history("c-7"), [], "a deleted chat has no session data")
        self.assertEqual(len(store.history("c-9")), 1,
                         "deleting one chat leaves another chat's session alone")
        self.assertFalse(store.exists("c-7"))

    def test_session_ids_say_which_chat(self):
        import adapter
        self.assertEqual(adapter.session_id_of("c-7"), "albireo-c-7")
        self.assertEqual(adapter.session_id_of("../evil"), "albireo-evil")
        self.assertEqual(adapter.safe_name("c-7"), "c-7")


class ScopeMapTests(unittest.TestCase):
    def setUp(self):
        self.path = Path(tempfile.mkdtemp(prefix="adapter-test-")) / "scopes.json"

    def test_the_plugin_reads_the_scopes(self):
        import adapter
        scopes = adapter.ScopeMap(self.path)
        scopes.add("albireo-c-7", "c-7", "os")
        scopes.add("albireo-c-9", "c-9", "app:terminal")
        read = adapter.ScopeMap(self.path).read()
        self.assertEqual(read["albireo-c-9"]["scope"], "app:terminal")
        scopes.remove("albireo-c-7")
        read = adapter.ScopeMap(self.path).read()
        self.assertNotIn("albireo-c-7", read)
        self.assertIn("albireo-c-9", read)


class TurnContextTests(unittest.TestCase):
    def test_the_context_file_carries_the_current_turn(self):
        import adapter
        context = adapter.TurnContext(
            Path(tempfile.mkdtemp(prefix="adapter-test-")) / "turn.json")
        context.set("alex", "c-7", "t-1")
        self.assertEqual(json.loads(context.path.read_text()),
                         {"user": "alex", "chat": "c-7", "turn": "t-1"})
        context.clear()
        self.assertFalse(context.path.exists())


class MCPActionServerTests(unittest.TestCase):
    def setUp(self):
        self.socket_path = Path(tempfile.mkdtemp(prefix="mcp-test-")) / "action.sock"
        self.log_path = Path(tempfile.mkdtemp(prefix="mcp-test-")) / "mcp.jsonl"
        self.context_path = Path(tempfile.mkdtemp(prefix="mcp-test-")) / "turn.json"
        self.server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.server.bind(str(self.socket_path))
        self.server.listen(4)
        self.canned_result = {"schema": 1, "request": "r-x", "status": "done",
                              "permission": "free", "twin": "delta text"}
        os.environ["ALBIREO_ACTION_SOCKET"] = str(self.socket_path)
        os.environ["ALBIREO_MCP_LOG"] = str(self.log_path)
        os.environ["ALBIREO_TURN_CONTEXT"] = str(self.context_path)
        import importlib
        import mcp_action
        importlib.reload(mcp_action)
        self.mcp = mcp_action

    def tearDown(self):
        self.server.close()

    def _serve_once(self):
        received = []

        def run():
            conn, _ = self.server.accept()
            line = b""
            while b"\n" not in line:
                line += conn.recv(65536)
            received.append(json.loads(line.decode()))
            conn.sendall((json.dumps(self.canned_result) + "\n").encode())
            conn.close()
        thread = threading.Thread(target=run)
        thread.start()
        return thread, received

    def test_the_model_cannot_choose_user_chat_or_turn(self):
        self.context_path.write_text(json.dumps(
            {"user": "alex", "chat": "c-7", "turn": "t-1"}))
        request, error = self.mcp.build_action_request({
            "action": "command.run",
            "args": {"command": "df -h"},
            "why": "User asked for disk usage.",
        })
        self.assertEqual(error, "")
        self.assertEqual(request["chat"], "c-7")
        self.assertEqual(request["user"], "alex")
        self.assertEqual(request["impetus"]["turn"], "t-1")
        self.assertEqual(request["impetus"]["why"], "User asked for disk usage.")
        self.assertEqual(request["schema"], 1)
        # A forged chat in the tool arguments never reaches the request:
        # only action, args and why are read from the model.
        request, _ = self.mcp.build_action_request({
            "action": "command.run", "why": "why",
            "chat": "c-99", "user": "mallory", "impetus": {"turn": "t-999"},
        })
        self.assertEqual(request["chat"], "c-7")
        self.assertEqual(request["user"], "alex")

    def test_no_context_no_action(self):
        os.environ["ALBIREO_TURN_CONTEXT"] = ""
        import importlib
        importlib.reload(self.mcp)
        _, error = self.mcp.build_action_request({"action": "file.read", "why": "why"})
        self.assertIn("no live desktop turn", error)
        os.environ["ALBIREO_TURN_CONTEXT"] = str(self.context_path)
        importlib.reload(self.mcp)

    def test_a_tool_call_becomes_a_schema1_request_and_logs_both_ways(self):
        self.context_path.write_text(json.dumps(
            {"user": "alex", "chat": "c-7", "turn": "t-1"}))
        thread, received = self._serve_once()
        content, is_error = self.mcp.handle_tool_call({
            "action": "command.run",
            "args": {"command": "echo adapter-proof"},
            "why": "proof",
        })
        thread.join(timeout=5)
        self.assertFalse(is_error)
        self.assertIn("delta text", content[0]["text"], "the tool result carries the twin delta")
        wire = received[0]
        self.assertEqual(wire["schema"], 1)
        self.assertEqual(wire["action"], "command.run")
        self.assertEqual(wire["impetus"]["turn"], "t-1")
        logged = [json.loads(l) for l in self.log_path.read_text().splitlines() if l.strip()]
        self.assertEqual(logged[0]["event"], "action-request")
        self.assertEqual(logged[1]["event"], "action-result")
        self.assertEqual(logged[1]["result"]["status"], "done")

    def test_the_rpc_shapes(self):
        answer = self.mcp.handle({"jsonrpc": "2.0", "id": 1, "method": "initialize"})
        self.assertEqual(answer["result"]["serverInfo"]["name"], "albireo-action")
        answer = self.mcp.handle({"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
        self.assertEqual(answer["result"]["tools"][0]["name"], "act")
        self.assertIsNone(self.mcp.handle(
            {"jsonrpc": "2.0", "method": "notifications/initialized"}))


class PluginTests(unittest.TestCase):
    def setUp(self):
        import importlib.util
        # No ALBIREO_ALLOWED_TOOLS in the environment: the module's own
        # default allow-list must cover the act tool and the meta-tools.
        os.environ.pop("ALBIREO_ALLOWED_TOOLS", None)
        spec = importlib.util.spec_from_file_location(
            "albireo_twin_test", REPO / "hermes" / "albireo-twin" / "__init__.py")
        self.plugin = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.plugin)

    def test_only_the_action_tool_passes_pre_tool_call(self):
        allowed = self.plugin._on_pre_tool_call(tool_name="mcp__albireo_action__act",
                                                session_id="albireo-c-7")
        self.assertEqual(allowed, {}, "the action service's tool passes")
        for meta_tool in ("tool_search", "tool_describe", "tool_call"):
            allowed = self.plugin._on_pre_tool_call(tool_name=meta_tool,
                                                    session_id="albireo-c-7")
            self.assertEqual(allowed, {},
                             f"the deferred-catalog meta-tool {meta_tool} passes")
        blocked = self.plugin._on_pre_tool_call(tool_name="terminal",
                                                session_id="albireo-c-7")
        self.assertEqual(blocked["action"], "block")
        blocked = self.plugin._on_pre_tool_call(tool_name="computer_use",
                                                session_id="albireo-c-7")
        self.assertEqual(blocked["action"], "block")

    def test_the_handshake_carries_the_chat_scope(self):
        scopes_path = Path(tempfile.mkdtemp(prefix="plugin-test-")) / "scopes.json"
        os.environ["ALBIREO_SCOPES_FILE"] = str(scopes_path)
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "albireo_twin_test", REPO / "hermes" / "albireo-twin" / "__init__.py")
        self.plugin = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.plugin)
        scopes_path.write_text(json.dumps(
            {"albireo-c-9": {"chat": "c-9", "scope": "app:terminal"}}))

        self.assertEqual(self.plugin._scope_of("albireo-c-9"),
                         ("app:terminal", "c-9"))
        self.assertEqual(self.plugin._scope_of("albireo-unknown"),
                         ("os", None), "unknown sessions default to os")

        # The handshake line itself is what the twin service parses.
        server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        path = Path(tempfile.mkdtemp(prefix="plugin-test-")) / "twin.sock"
        server.bind(str(path))
        server.listen(1)
        os.environ["ALBIREO_TWIN_STREAM"] = str(path)
        spec = importlib.util.spec_from_file_location(
            "albireo_twin_test3", REPO / "hermes" / "albireo-twin" / "__init__.py")
        self.plugin = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.plugin)
        seen = []

        def run():
            conn, _ = server.accept()
            line = b""
            while b"\n" not in line:
                chunk = conn.recv(65536)
                if not chunk:
                    break
                line += chunk
            seen.append(json.loads(line.decode()))
            conn.sendall((json.dumps({
                "schema": 1, "kind": "snapshot", "scope": "app:terminal",
                "chat": "c-9", "rev": 1, "twin": "win w2 \"Terminal\" app=terminal"}) + "\n").encode())
            time.sleep(0.3)
            conn.close()
        thread = threading.Thread(target=run)
        thread.start()
        conn = self.plugin._connect("albireo-c-9")
        self.assertIsNotNone(conn)
        thread.join(timeout=5)
        server.close()
        self.assertEqual(seen[0],
                         {"schema": 1, "scope": "app:terminal", "chat": "c-9"},
                         "the plugin must subscribe with the chat's own scope")
        os.environ.pop("ALBIREO_SCOPES_FILE", None)
        os.environ.pop("ALBIREO_TWIN_STREAM", None)


class BridgeTests(unittest.TestCase):
    def test_tools_cross_the_bridge_to_the_gateway(self):
        gateway = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        path = Path(tempfile.mkdtemp(prefix="bridge-test-")) / "gateway.sock"
        path.unlink(missing_ok=True)
        gateway.bind(str(path))
        gateway.listen(1)
        os.environ["ALBIREO_GATEWAY_SOCKET"] = str(path)
        import importlib
        import gateway_bridge
        importlib.reload(gateway_bridge)
        seen = []

        def run():
            conn, _ = gateway.accept()
            line = b""
            while b"\n" not in line:
                chunk = conn.recv(1 << 20)
                if not chunk:
                    break
                line += chunk
            seen.append(json.loads(line.decode()))
            conn.sendall((json.dumps({
                "schema": 1, "request": "bridge-1", "status": "ok", "text": "hi",
                "tool_calls": [{"id": "call-1", "function": {"name": "act"}}],
            }) + "\n").encode())
            conn.close()
        thread = threading.Thread(target=run)
        thread.start()
        answer = gateway_bridge.ask_gateway({
            "model": "local-small",
            "messages": [{"role": "user", "content": "hello"}],
            "tools": [{"type": "function", "function": {"name": "act"}}],
        })
        thread.join(timeout=5)
        gateway.close()
        self.assertEqual(answer["tool_calls"][0]["id"], "call-1")
        self.assertEqual(seen[0]["tools"][0]["function"]["name"], "act",
                         "the tool definitions must reach the gateway")
        # And no tools field when the caller had none.
        gateway = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        path.unlink(missing_ok=True)
        gateway.bind(str(path))
        gateway.listen(1)
        seen.clear()

        def run2():
            conn, _ = gateway.accept()
            line = b""
            while b"\n" not in line:
                chunk = conn.recv(1 << 20)
                if not chunk:
                    break
                line += chunk
            seen.append(json.loads(line.decode()))
            conn.sendall(b'{"schema":1,"request":"b","status":"ok","text":"hi"}\n')
            conn.close()
        thread = threading.Thread(target=run2)
        thread.start()
        gateway_bridge.ask_gateway({"model": "x", "messages": [{"role": "user", "content": "y"}]})
        thread.join(timeout=5)
        gateway.close()
        self.assertNotIn("tools", seen[0])


class SweepTests(unittest.TestCase):
    def test_sweep_kills_stale_owners_only(self):
        # A sleeper whose command line names the scratch home — the shape a
        # stale gateway leaves behind.
        scratch = tempfile.mkdtemp(prefix="albireo-sweep-test-")
        sleeper = subprocess.Popen(
            [sys.executable, "-c",
             f"import time; print({scratch!r}); time.sleep(120)"],
            stdout=subprocess.DEVNULL)
        deadline = time.time() + 5
        while time.time() < deadline:
            probe = subprocess.run(["pgrep", "-f", scratch], capture_output=True, text=True)
            if probe.stdout.strip():
                break
            time.sleep(0.2)
        self.assertTrue(probe.stdout.strip(), "the stale owner never appeared")
        self.assertNotEqual(sleeper.poll(), 0)

        from adapter_demo import sweep_stale_for
        sweep_stale_for(Path(scratch))
        deadline = time.time() + 5
        while time.time() < deadline and sleeper.poll() is None:
            time.sleep(0.2)
        self.assertIsNotNone(sleeper.poll(), "the stale owner was swept")


if __name__ == "__main__":
    unittest.main(verbosity=2)
