"""The wi-desktop-07 end-to-end proof: the real adapter chain, live.

    user turn (chat c-7, scope os)
      → adapter (per-chat Hermes session via the local API server)
      → Hermes v1.1.0 (all built-in toolsets off, albireo-twin plugin on,
                       one MCP server: the action service)
      → bridge (OpenAI HTTP) → LLM gateway (schema-1 socket) → mock model
      ← the plugin injects the chat-SCOPED twin (os or app:<id>) per turn
      ← the model calls the act tool → the MCP server → the action service
        (schema-1, checked, logged) → the result's twin delta → the turn

Every gate is judged from the wires: the mock model's request log (what a
provider would see), the MCP exchange log, the action service's own log,
and the adapter's per-chat stores. Output: <demo>/RUNLOG.md + verdicts.

Requires: Hermes v1.1.0 at $HERMES_V11_DIR (default /tmp/hermes-ref), the
twin/gateway/action sources of this repo, Python 3.
"""

# Toolchain note (wi-desktop-14): these drivers shell out to whatever `go`
# is on PATH to build the services first. The modules require go >= 1.24
# (their go.mod directive); an older go on PATH fails with "toolchain not
# available" on an offline box. Ensure a go >= 1.24 is on PATH before
# running (go1.27.5 is what the verified runs used).

from __future__ import annotations

import json
import os
import shutil
import signal
import subprocess
import sys
import time
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
DEMO = Path(os.environ.get("ALBIREO_DEMO_DIR", "/tmp/albireo-adapter-demo"))
HERMES_HOME = DEMO / "hermes-home"
HERMES_V11 = Path(os.environ.get("HERMES_V11_DIR", "/tmp/hermes-ref"))
HERMES_BIN = HERMES_V11 / ".hermes" / "bin" / "hermes"
RUN_IN_ENV = HERMES_V11 / "scripts" / "run-in-hermes-env"

API_PORT = int(os.environ.get("ALBIREO_API_PORT", "8649"))
API_KEY = "albireo-adapter-key"
USER = "alex"

# Every toolset Hermes v1.1.0 ships, disabled — memory, session search,
# skills, cron and computer use included. The MCP action server is the
# only tool source (it is configured separately, below).
ALL_TOOLSETS = [
    "bot_room", "browser", "catalog", "clarify", "code_execution", "coding",
    "computer_use", "connections", "context_engine", "cronjob", "debugging",
    "delegation", "desktop_ui", "discord", "discord_admin", "file",
    "hermes-acp", "hermes-api-server", "hermes-bluebubbles", "hermes-cli",
    "hermes-cron", "hermes-discord", "hermes-email", "hermes-gateway",
    "hermes-matrix", "hermes-mattermost", "hermes-signal", "hermes-slack",
    "hermes-sms", "hermes-telegram", "hermes-webhook", "hermes-whatsapp",
    "image_gen", "kanban", "memory", "onboarding", "project", "safe",
    "search", "session_search", "skills", "terminal", "todo", "tts",
    "video", "video_gen", "vision", "web", "x_search",
]


def log(step: str, detail: str = "") -> None:
    line = f"### {step}"
    if detail:
        line += f"\n{detail}"
    print(line, flush=True)
    with open(DEMO / "RUNLOG.md", "a", encoding="utf-8") as handle:
        handle.write(line + "\n\n")


def sh(command, **kwargs) -> subprocess.CompletedProcess:
    return subprocess.run(command, shell=isinstance(command, str),
                          capture_output=True, text=True, **kwargs)


def wait_for(path: Path, timeout: float = 20.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if path.exists():
            return
        time.sleep(0.1)
    raise RuntimeError(f"never appeared: {path}")


def sweep_stale_for(scratch: Path) -> int:
    """Kill anything still holding the scratch hermes home and clear the
    spawn ledger: a stale gateway that owns the host makes every fresh
    gateway refuse with exit 75, and every later turn fails (the
    operational note, §3). The sweep runs before every start; a stale
    owner is cleared, never fatal. The pgrep pattern matches the scratch
    path, never this process's own command line."""
    probe = subprocess.run(["pgrep", "-f", str(scratch)],
                           capture_output=True, text=True)
    swept = 0
    for pid in probe.stdout.split():
        if pid.isdigit() and int(pid) != os.getpid():
            try:
                os.kill(int(pid), signal.SIGTERM)
                swept += 1
            except ProcessLookupError:
                pass
    if swept:
        time.sleep(1.0)
    for stale in (scratch / "spawn-ledger.json", scratch / "spawn-ledger.json.lock"):
        stale.unlink(missing_ok=True)
    return swept


def sweep_stale() -> int:
    return sweep_stale_for(HERMES_HOME)


def hermes_command(extra: list) -> list:
    return ["bash", RUN_IN_ENV, str(HERMES_BIN), *extra]


def write_config() -> None:
    if HERMES_HOME.exists():
        shutil.rmtree(HERMES_HOME, ignore_errors=True)
        if HERMES_HOME.exists():
            time.sleep(2)
            shutil.rmtree(HERMES_HOME, ignore_errors=True)
    (HERMES_HOME / "plugins").mkdir(parents=True)
    config = f"""_config_version: 12

model:
  default: local-small
  provider: custom
  base_url: http://127.0.0.1:8977/v1
  stream: false

agent:
  disabled_toolsets: [{", ".join(ALL_TOOLSETS)}]

mcp_servers:
  albireo-action:
    command: python3
    args: ["{REPO / 'hermes' / 'mcp_action.py'}"]
    env:
      ALBIREO_ACTION_SOCKET: "{DEMO / 'action.sock'}"
      ALBIREO_TURN_CONTEXT: "{DEMO / 'adapter' / 'turn-context.json'}"
      ALBIREO_MCP_LOG: "{DEMO / 'mcp.jsonl'}"
"""
    (HERMES_HOME / "config.yaml").write_text(config, encoding="utf-8")
    (HERMES_HOME / ".env").write_text(
        f"API_SERVER_ENABLED=true\nAPI_SERVER_KEY={API_KEY}\n"
        f"API_SERVER_PORT={API_PORT}\n", encoding="utf-8")
    shutil.copytree(REPO / "hermes" / "albireo-twin",
                    HERMES_HOME / "plugins" / "albireo-twin")
    scratch_env = {**os.environ, "HERMES_HOME": str(HERMES_HOME)}
    enable = subprocess.run(hermes_command(["plugins", "enable", "albireo-twin"]),
                            capture_output=True, text=True, env=scratch_env)
    assert enable.returncode == 0, enable.stderr
    log("scratch home + plugin (CLI-enabled)",
        f"plugins enable rc={enable.returncode}")


def gateway_env() -> dict:
    return {**os.environ,
            "HERMES_HOME": str(HERMES_HOME),
            "ALBIREO_TWIN_STREAM": str(DEMO / "twin.sock"),
            "ALBIREO_HERMES_LOG": str(DEMO / "plugin.jsonl"),
            "ALBIREO_SCOPES_FILE": str(DEMO / "adapter" / "scopes.json"),
            "ALBIREO_ALLOWED_TOOLS": "mcp__albireo_action__act,tool_search,tool_describe,tool_call"}


def read_jsonl(path: Path) -> list:
    if not path.exists():
        return []
    return [json.loads(l) for l in path.read_text(encoding="utf-8").splitlines() if l.strip()]


def main() -> int:
    DEMO.mkdir(parents=True, exist_ok=True)
    (DEMO / "RUNLOG.md").unlink(missing_ok=True)
    for stale in ("model-requests.jsonl", "mcp.jsonl", "plugin.jsonl",
                  "bridge.jsonl", "action-log.jsonl"):
        (DEMO / stale).unlink(missing_ok=True)

    procs = []
    gates: list[tuple[str, bool, str]] = []
    try:
        # 1. Build the services.
        toolchain = os.path.expanduser(
            "~/.rustup/toolchains/1.98.0-x86_64-unknown-linux-gnu/bin")
        build = sh("cargo build --quiet -p twin", cwd=REPO,
                   env={**os.environ, "PATH": toolchain + ":" + os.environ["PATH"]})
        assert build.returncode == 0, build.stderr
        for service in ("gateway", "action"):
            build = sh(f"go build -o {DEMO / service} .", cwd=REPO / "services" / service)
            assert build.returncode == 0, build.stderr
        log("binaries built", "twin (cargo), gateway + action (go)")

        # 2. The scratch home, plugin enabled by CLI.
        write_config()

        # 3. Boot the Albireo services.
        mock = subprocess.Popen(
            [sys.executable, REPO / "hermes" / "demo" / "mock_model.py", "8080"],
            env={**os.environ, "ALBIREO_MOCK_LOG": str(DEMO / "model-requests.jsonl")})
        procs.append(mock)
        gateway = subprocess.Popen(
            [str(DEMO / "gateway"), "-socket", str(DEMO / "gateway.sock"),
             "-state", str(DEMO / "gateway-state.json")],
            env={**os.environ, "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
                 "ALBIREO_GATEWAY_STATE": str(DEMO / "gateway-state.json")})
        procs.append(gateway)
        bridge = subprocess.Popen(
            [sys.executable, REPO / "hermes" / "gateway_bridge.py", "8977"],
            env={**os.environ, "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
                 "ALBIREO_BRIDGE_LOG": str(DEMO / "bridge.jsonl")})
        procs.append(bridge)
        twin = subprocess.Popen(
            [str(REPO / "target" / "debug" / "twin-service"),
             "--stream", str(DEMO / "twin.sock")],
            stdin=subprocess.PIPE, text=True, bufsize=1)
        procs.append(twin)
        wait_for(DEMO / "twin.sock")
        action = subprocess.Popen(
            [str(DEMO / "action"), "-socket", str(DEMO / "action.sock"),
             "-log", str(DEMO / "action-log.jsonl"),
             "-twin-stream", str(DEMO / "twin.sock"),
             "-hermes-uids", str(os.getuid()), "-desktop-uids", str(os.getuid())])
        procs.append(action)
        wait_for(DEMO / "action.sock")

        # 4. Register the desktop session on the action service: user alex,
        #    the OS chat and the terminal app chat, the app registration.
        import socket as pysocket

        def desktop(message: dict) -> dict:
            with pysocket.socket(pysocket.AF_UNIX, pysocket.SOCK_STREAM) as sock:
                sock.settimeout(30)
                sock.connect(str(DEMO / "action.sock"))
                sock.sendall((json.dumps(message) + "\n").encode())
                chunks = []
                while True:
                    chunk = sock.recv(1 << 20)
                    if not chunk:
                        break
                    chunks.append(chunk)
                    if b"\n" in chunk:
                        break
            text = b"".join(chunks).decode().strip()
            return json.loads(text) if text else {}

        ack = desktop({"schema": 1, "kind": "session", "user": USER, "chats": [
            {"id": "c-7", "scope": "os"}, {"id": "c-9", "scope": "app:terminal"}]})
        assert ack.get("status") == "ok", ack
        ack = desktop({"schema": 1, "kind": "app", "app": "terminal", "app_kind": "local"})
        assert ack.get("status") == "ok", ack
        log("desktop session registered", "user alex; chats c-7 (os), c-9 (app:terminal)")

        # 5. The stale-owner sweep gate: plant a killed gateway that still
        #    owns the host, then sweep. A stale owner must be cleared, not
        #    fatal — the fresh gateway below must boot without exit 75.
        stale = subprocess.Popen(
            hermes_command(["gateway"]), stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL, env=gateway_env())
        ledger = HERMES_HOME / "spawn-ledger.json"
        deadline = time.time() + 90
        while time.time() < deadline and not ledger.exists():
            time.sleep(1.0)
        assert ledger.exists(), "the planted stale gateway never wrote its ledger"
        stale.kill()
        stale.wait(timeout=10)
        swept = sweep_stale()
        gates.append(("5. the stale-gateway sweep runs before start", swept > 0,
                      f"planted a killed owner holding {ledger.name}; swept {swept} process(es); "
                      "the ledger is cleared"))

        # 6. The real Hermes gateway, swept and fresh.
        hermes_gateway = subprocess.Popen(
            hermes_command(["gateway"]), env=gateway_env(),
            stdout=(DEMO / "gateway.out").open("w"),
            stderr=subprocess.STDOUT)
        procs.append(hermes_gateway)

        # 7. The adapter.
        sys.path.insert(0, str(REPO / "hermes"))
        import adapter as adapter_mod
        adapter = adapter_mod.AlbireoAdapter(
            DEMO / "adapter", api_port=API_PORT, api_key=API_KEY, user=USER)
        adapter.register_chat("c-7", "os")
        adapter.register_chat("c-9", "app:terminal")
        adapter.start(desktop_socket=DEMO / "action.sock")
        log("adapter up", "per-chat sessions registered: c-7 (os), c-9 (app:terminal)")

        # 8. Desktop state 1, then turn 1 in the OS chat: the model calls
        #    the act tool; the action service runs it.
        assert twin.stdin is not None
        twin.stdin.write("next\n")
        twin.stdin.flush()
        time.sleep(0.5)

        run1 = adapter.turn("c-7", "What windows are on my screen right now?")
        reply1 = adapter_mod.text_of(run1)
        log("turn 1 (c-7)", f"status={run1.get('status')}\nreply: {reply1[:300]}")
        gates.append(("2. a user turn streams a reply back to the chat",
                      run1.get("status") == "completed" and bool(reply1.strip()),
                      f"run status {run1.get('status')}; reply {len(reply1)} chars"))

        # The action result's twin delta is carried into the next turn.
        action_results = [e for e in read_jsonl(DEMO / "mcp.jsonl")
                          if e.get("event") == "action-result"]
        delta = (action_results[-1]["result"].get("twin", "")
                 if action_results else "")
        if delta:
            adapter.store.append(
                "c-7", "assistant",
                f"[after action {action_results[-1]['request']}: screen delta]\n{delta}")
            log("delta note appended", delta[:200])

        # 9. Desktop state 2, then turn 2 in the OS chat: history + delta
        #    note present, and only the newest twin injected.
        twin.stdin.write("next\n")
        twin.stdin.flush()
        time.sleep(0.3)
        twin.stdin.write("next\n")
        twin.stdin.flush()
        time.sleep(0.3)

        run2 = adapter.turn("c-7", "Has the screen changed? Answer briefly.")
        log("turn 2 (c-7)", f"status={run2.get('status')}")

        # 10. Turn 3 in the application chat: the twin must be scoped to
        #     the terminal app alone — the per-chat binding at the adapter.
        run3 = adapter.turn("c-9", "What is in my terminal right now?")
        log("turn 3 (c-9)", f"status={run3.get('status')}")

        # 11. Delete chat c-7: its session data goes, c-9's stays.
        removed = adapter.delete_chat("c-7")
        gates.append(("4. deleting a chat removes its session data only",
                      removed and not adapter.store.exists("c-7")
                      and adapter.store.exists("c-9"),
                      f"c-7 history removed: {removed}; c-9 history intact: "
                      f"{len(adapter.store.history('c-9'))} messages"))

        run4 = adapter.turn("c-9", "And now?")
        log("turn 4 (c-9, after c-7 was deleted)", f"status={run4.get('status')}")
        gates.append(("4b. another chat's session survives the delete",
                      run4.get("status") == "completed",
                      "c-9 turned again after c-7's deletion"))

        # ── The wire gates.
        requests = read_jsonl(DEMO / "model-requests.jsonl")
        flat = [(index, "\n".join(str(m.get("content", "")) for m in r.get("messages") or []))
                for index, r in enumerate(requests)]

        def turn_request(*needles, exclude=None) -> tuple[int, str] | None:
            for index, text in flat:
                if all(n in text for n in needles) and not (exclude and exclude in text):
                    return index, text
            return None

        # Gate 1: the scoped twin — the os chat sees the desktop, the app
        # chat sees ONLY the terminal app.
        os_turn = turn_request("What windows are on my screen right now?")
        app_turn = turn_request("What is in my terminal right now?")
        ok = False
        detail = f"os turn found: {os_turn is not None}; app turn found: {app_turn is not None}"
        if os_turn and app_turn:
            os_ok = "Flights to Lisbon" in os_turn[1] and "<twin snapshot" in os_turn[1]
            app_ok = ("Terminal" in app_turn[1] and "<twin snapshot" in app_turn[1]
                      and "Flights to Lisbon" not in app_turn[1]
                      and "Settings" not in app_turn[1])
            ok = os_ok and app_ok
            detail = (f"os chat twin has the desktop: {os_ok}; app chat twin is scoped "
                      f"(terminal in, browser/settings out): {app_ok}")
        gates.append(("1. the chat-scoped twin is injected per turn", ok, detail))

        # Gate 3: every tool call was a schema-1 action request, and the
        # delta rode into the next turn.
        tool_wire = [r.get("tools") for r in requests]
        meta = {"tool_search", "tool_describe", "tool_call"}
        names_on_wire = {t.get("function", {}).get("name")
                         for r in requests for t in (r.get("tools") or [])
                         if isinstance(t, dict)}
        no_tools_elsewhere = names_on_wire <= meta
        catalog_names_act = all(
            "mcp__albireo_action__act" in json.dumps(t)
            for t in tool_wire if t)
        mcp_requests = [e["request"] for e in read_jsonl(DEMO / "mcp.jsonl")
                        if e.get("event") == "action-request"]
        action_log = read_jsonl(DEMO / "action-log.jsonl")
        delta_next = turn_request("Has the screen changed?",
                                  "[after action")
        gate3 = (catalog_names_act and no_tools_elsewhere and len(mcp_requests) >= 2
                 and len(action_log) >= 2 and delta_next is not None)
        gates.append(("3. the act tool is the only tool; each call is a schema-1 action",
                      gate3,
                      f"tool names on the wire: {sorted(names_on_wire)}; "
                      f"the deferred catalog names only the act tool: {catalog_names_act}; "
                      f"schema-1 requests via MCP: {len(mcp_requests)}; "
                      f"action log entries: {len(action_log)}; "
                      f"delta note in the next turn: {delta_next is not None}"))

        # Gate 6: no built-in tool ever appeared, and memory/search/skills/
        # cron stayed off (the config names them all disabled).
        config_text = (HERMES_HOME / "config.yaml").read_text(encoding="utf-8")
        off = all(name in config_text for name in
                  ("memory", "session_search", "skills", "cronjob", "computer_use"))
        gates.append(("6. built-ins off; the action service is the only tool source",
                      off and no_tools_elsewhere,
                      f"disabled list present: {off}; no stray tools on any request"))

        verdict = all(ok for _, ok, _ in gates)
        log("VERDICT", "\n".join(
            f"- {'PASS' if ok else 'FAIL'} {name}: {detail}"
            for name, ok, detail in gates))
        print("\n" + "\n".join(
            f"{'PASS' if ok else 'FAIL'}  {name}" for name, ok, _ in gates))
        return 0 if verdict else 1
    finally:
        for proc in procs:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
        sweep_stale()


if __name__ == "__main__":
    sys.exit(main())
