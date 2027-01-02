"""The real-window demo (wi-desktop-19): one model turn answered from a
LIVE app window — the real GTK4 app's own content, not the scripted twin
the earlier demos used.

The chain, every link a real process on this machine:

    Xvfb :19 (software rendering)
      → the Albireo shell (winit backend, nested) with gtk4-demo inside
      → the compositor scene (albireo.desktop.scene/1: rect/stacking/
        focused/app_id) — docs/shell-bring-up.md, verbatim
    twin-service --live --stream <sock> --scene-file <scene>
      → the MERGED twin (wi-desktop-18): scene geometry bound to the
        a11y content, scoped per chat over the §3 stream socket
    Hermes v1.1.0 (scratch home, albireo-twin plugin, every built-in
    toolset off, the act MCP tool as the only tool)
      → bridge → gateway → model → reply

**The empty-first-snapshot.** The twin's a11y poll takes a couple of
seconds to describe the freshly-mapped window, and a subscriber
connecting before the first poll has landed catches an empty `rev=0`
snapshot — the plugin would inject "(screen twin unavailable…)" or a
geometry-only twin and the turn would answer nothing. The driver
therefore WARMS the stream before the turn: it subscribes its own
probe connection with the chat's scope handshake and waits until the
envelope's twin carries the app's real content ("Demo list"), then
runs the turn. A first empty read is a warm-up fact, never the
verdict.

**The model.** Honesty first: the box's OpenRouter key was probed in
wi-desktop-12 and does not authenticate (401 "Missing Authentication
header"), and no local model answers on this network — so the driver
boots the MOCK model (hermes/demo/mock_model.py) behind the real
gateway. The mock's "brain" is canned, but its input is the REAL wire:
the model log (`ALBIREO_MOCK_LOG`) shows exactly what a real provider
would receive — the injected twin carrying the live window's
`rect`/`app_id` and its `Demo list` buttons — and the mock's
demo-list mode answers by naming the real entries it finds in that
input. The reply is honestly labelled as mock in the RUNLOG; the wire
proof is real either way. A real model is one registry alias away:
point the scratch config's `model.default` at a live alias and the
same driver runs it unchanged.

Outputs: <demo>/REAL-WINDOW-RUNLOG.md (committed proof) and PASS/FAIL
verdicts per gate. Requires: the built binaries (shell, twin with
`--features live`, gateway), gtk-4-examples (`gtk4-demo`), Python 3,
Hermes v1.1.0 at $HERMES_V11_DIR (default /tmp/hermes-ref).
"""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
DEMO = Path(os.environ.get("ALBIREO_REAL_WINDOW_DIR", "/tmp/albireo-real-window"))
HERMES_HOME = DEMO / "hermes-home"
HERMES_V11 = Path(os.environ.get("HERMES_V11_DIR", "/tmp/hermes-ref"))
HERMES_BIN = HERMES_V11 / ".hermes" / "bin" / "hermes"
RUN_IN_ENV = HERMES_V11 / "scripts" / "run-in-hermes-env"

SHELL_BIN = REPO / "target" / "debug" / "albireo-shell"
TWIN_BIN = REPO / "target" / "debug" / "twin-service"
GATEWAY_SRC = REPO / "services" / "gateway"

API_PORT = int(os.environ.get("ALBIREO_REAL_WINDOW_API_PORT", "8651"))
API_KEY = "albireo-real-window-key"
USER = "alex"
APP_ID = "org.gtk.Demo4"
APP_SCOPE = f"app:{APP_ID}"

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
    with open(DEMO / "REAL-WINDOW-RUNLOG.md", "a", encoding="utf-8") as handle:
        handle.write(line + "\n\n")


def sh(command, **kwargs) -> subprocess.CompletedProcess:
    return subprocess.run(command, shell=isinstance(command, str),
                          capture_output=True, text=True, **kwargs)


def sweep_stale_for(scratch: Path) -> int:
    probe = subprocess.run(["pgrep", "-f", str(scratch)],
                           capture_output=True, text=True)
    swept = 0
    for pid in probe.stdout.split():
        if pid.isdigit() and int(pid) != os.getpid():
            try:
                os.kill(int(pid), 15)
                swept += 1
            except ProcessLookupError:
                pass
    if swept:
        time.sleep(1.0)
    for stale in (scratch / "spawn-ledger.json",
                  scratch / "spawn-ledger.json.lock"):
        stale.unlink(missing_ok=True)
    return swept


def wait_socket(path: Path, timeout: float = 60.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if path.exists():
            return
        time.sleep(0.2)
    raise RuntimeError(f"never appeared: {path}")


def read_envelope(sock: Path, scope: str, chat: str | None = None,
                  timeout: float = 10.0) -> dict:
    import socket as pysocket
    with pysocket.socket(pysocket.AF_UNIX, pysocket.SOCK_STREAM) as conn:
        conn.settimeout(timeout)
        conn.connect(str(sock))
        handshake = {"schema": 1, "scope": scope}
        if chat:
            handshake["chat"] = chat
        conn.sendall((json.dumps(handshake) + "\n").encode())
        line = b""
        while b"\n" not in line:
            chunk = conn.recv(1 << 20)
            if not chunk:
                break
            line += chunk
    return json.loads(line.decode())


def hermes_command(extra: list) -> list:
    return ["bash", RUN_IN_ENV, str(HERMES_BIN), *extra]


def read_jsonl(path: Path) -> list:
    if not path.exists():
        return []
    return [json.loads(l) for l in path.read_text(encoding="utf-8").splitlines()
            if l.strip()]


def main() -> int:
    DEMO.mkdir(parents=True, exist_ok=True)
    (DEMO / "REAL-WINDOW-RUNLOG.md").unlink(missing_ok=True)
    scene_file = DEMO / "scene.json"
    for stale in ("model-requests.jsonl", "plugin.jsonl", "bridge.jsonl",
                  "action-log.jsonl", "scene.json"):
        (DEMO / stale).unlink(missing_ok=True)

    procs: dict[str, subprocess.Popen] = {}
    gates: list[tuple[str, bool, str]] = []
    try:
        # ── 1. The real desktop (docs/shell-bring-up.md, verbatim).
        os.environ.update({
            "XDG_RUNTIME_DIR": f"/run/user/{os.getuid()}",
            "LIBGL_ALWAYS_SOFTWARE": "1",
            "GALLIUM_DRIVER": "llvmpipe",
            "WGPU_BACKEND": "gl",
        })
        xvfb = subprocess.Popen(["Xvfb", ":19", "-screen", "0", "1280x800x24"],
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        procs["xvfb"] = xvfb
        time.sleep(1.5)
        os.environ["DISPLAY"] = ":19"

        os.environ["ALBIREO_SCENE_FILE"] = str(scene_file)
        os.environ["ALBIREO_SCENE_SOCK"] = str(DEMO / "scene.sock")
        shell_env = {k: v for k, v in os.environ.items()}
        shell = subprocess.Popen([str(SHELL_BIN)], env=shell_env,
                                  stdout=subprocess.DEVNULL,
                                  stderr=open(DEMO / "shell.err", "w"))
        procs["shell"] = shell

        wayland_socket = None
        deadline = time.time() + 60
        while time.time() < deadline:
            probe = subprocess.run(
                ["find", os.environ["XDG_RUNTIME_DIR"], "-maxdepth", "1",
                 "-name", "wayland-*", "-type", "s", "-newermt", "-60 seconds"],
                capture_output=True, text=True)
            found = probe.stdout.splitlines()
            if found:
                wayland_socket = Path(found[0]).name
                break
            time.sleep(1.0)
        if not wayland_socket:
            raise RuntimeError("the shell never published a wayland socket")
        log("the shell is up (nested, Xvfb, llvmpipe)",
            f"wayland socket: {wayland_socket}")

        gtk_env = {k: v for k, v in os.environ.items()}
        gtk_env.pop("DISPLAY", None)
        gtk_env["WAYLAND_DISPLAY"] = wayland_socket
        gtk = subprocess.Popen(["gtk4-demo"], env=gtk_env,
                               stdout=open(DEMO / "gtk.out", "w"),
                               stderr=open(DEMO / "gtk.err", "w"))
        procs["gtk4-demo"] = gtk

        # ── 2. The merged twin stream (wi-desktop-18's mode).
        twin_sock = DEMO / "twin.sock"
        twin_env = {k: v for k, v in os.environ.items()}
        twin_env["RUST_LOG"] = "twin=debug"
        twin = subprocess.Popen(
            [str(TWIN_BIN), "--live", "--stream", str(twin_sock),
             "--scene-file", str(scene_file), "--poll-interval", "1"],
            env=twin_env, stdout=subprocess.DEVNULL,
            stderr=open(DEMO / "twin.err", "w"))
        procs["twin"] = twin
        wait_socket(twin_sock)

        # ── 3. The Hermes chain, exactly as adapter_demo boots it —
        # except the model behind the gateway, which is the mock because
        # this box's OpenRouter key does not authenticate (recorded
        # honestly; the wire proof is real either way).
        mock = subprocess.Popen(
            [sys.executable, REPO / "hermes" / "demo" / "mock_model.py", "8080"],
            env={**os.environ, "ALBIREO_MOCK_LOG": str(DEMO / "model-requests.jsonl")})
        procs["mock"] = mock

        gateway_bin = DEMO / "gateway"
        build = sh(f"go build -o {gateway_bin} .", cwd=GATEWAY_SRC)
        assert build.returncode == 0, build.stderr
        gateway = subprocess.Popen(
            [str(gateway_bin), "-socket", str(DEMO / "gateway.sock"),
             "-state", str(DEMO / "gateway-state.json")],
            env={**os.environ,
                 "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
                 "ALBIREO_GATEWAY_STATE": str(DEMO / "gateway-state.json")},
            stdout=subprocess.DEVNULL, stderr=open(DEMO / "gateway.err", "w"))
        procs["gateway"] = gateway

        bridge = subprocess.Popen(
            [sys.executable, REPO / "hermes" / "gateway_bridge.py", "8977"],
            env={**os.environ,
                 "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
                 "ALBIREO_BRIDGE_LOG": str(DEMO / "bridge.jsonl")},
            stdout=subprocess.DEVNULL, stderr=open(DEMO / "bridge.err", "w"))
        procs["bridge"] = bridge

        # The action service (the act tool's target) with the twin
        # stream as its screen source — the same live socket.
        action_bin = DEMO / "action"
        build = sh("go build -o %s ." % action_bin,
                   cwd=REPO / "services" / "action")
        assert build.returncode == 0, build.stderr
        action_sock = DEMO / "action.sock"
        action = subprocess.Popen(
            [str(action_bin), "-socket", str(action_sock),
             "-log", str(DEMO / "action-log.jsonl"),
             "-twin-stream", str(twin_sock),
             "-hermes-uids", str(os.getuid()),
             "-desktop-uids", str(os.getuid())],
            stdout=subprocess.DEVNULL, stderr=open(DEMO / "action.err", "w"))
        procs["action"] = action
        wait_socket(action_sock)

        # ── The scratch Hermes home (adapter_demo's shape).
        if HERMES_HOME.exists():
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
      ALBIREO_ACTION_SOCKET: "{action_sock}"
      ALBIREO_TURN_CONTEXT: "{DEMO / 'turn-context.json'}"
      ALBIREO_MCP_LOG: "{DEMO / 'mcp.jsonl'}"
"""
        (HERMES_HOME / "config.yaml").write_text(config, encoding="utf-8")
        (HERMES_HOME / ".env").write_text(
            f"API_SERVER_ENABLED=true\nAPI_SERVER_KEY={API_KEY}\n"
            f"API_SERVER_PORT={API_PORT}\n", encoding="utf-8")
        shutil.copytree(REPO / "hermes" / "albireo-twin",
                        HERMES_HOME / "plugins" / "albireo-twin")
        scratch_env = {**os.environ, "HERMES_HOME": str(HERMES_HOME)}
        enable = subprocess.run(
            hermes_command(["plugins", "enable", "albireo-twin"]),
            capture_output=True, text=True, env=scratch_env)
        assert enable.returncode == 0, enable.stderr

        # ── The Hermes gateway: the plugin reads the LIVE merged stream.
        sweep_stale_for(HERMES_HOME)
        hermes_env = {
            **os.environ,
            "HERMES_HOME": str(HERMES_HOME),
            "ALBIREO_TWIN_STREAM": str(twin_sock),
            "ALBIREO_HERMES_LOG": str(DEMO / "plugin.jsonl"),
            "ALBIREO_SCOPES_FILE": str(DEMO / "scopes.json"),
            "ALBIREO_ALLOWED_TOOLS":
                "mcp__albireo_action__act,tool_search,tool_describe,tool_call",
        }
        hermes = subprocess.Popen(
            hermes_command(["gateway"]), env=hermes_env,
            stdout=open(DEMO / "hermes.out", "w"),
            stderr=subprocess.STDOUT)
        procs["hermes"] = hermes

        # ── The adapter.
        sys.path.insert(0, str(REPO / "hermes"))
        import adapter as adapter_mod  # noqa: E402
        (DEMO / "scopes.json").unlink(missing_ok=True)
        adapter = adapter_mod.AlbireoAdapter(
            DEMO / "adapter", api_port=API_PORT, api_key=API_KEY, user=USER)
        adapter.register_chat("c-7", "os")
        adapter.register_chat("c-9", APP_SCOPE)

        # Register the desktop session on the action service (the act
        # tool's target): the user, the chats with their twin scopes,
        # and the app as local — exactly the desktop channel wiring.
        import socket as pysocket

        def desktop(message: dict) -> dict:
            with pysocket.socket(pysocket.AF_UNIX, pysocket.SOCK_STREAM) as sock:
                sock.settimeout(30)
                sock.connect(str(action_sock))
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
            {"id": "c-7", "scope": "os"}, {"id": "c-9", "scope": APP_SCOPE}]})
        assert ack.get("status") == "ok", ack
        ack = desktop({"schema": 1, "kind": "app", "app": APP_ID,
                       "app_kind": "local"})
        assert ack.get("status") == "ok", ack

        # ── 4/5. Warm the stream, then one model turn.
        # The a11y poll is slow and the first subscriber can catch an
        # empty rev=0 snapshot (see the docstring): warm the stream with
        # a probe connection in the chat's own scope until the twin
        # carries the app's real content, THEN run the turn.
        question = "What does the demo window list?"
        warmed = None
        for attempt in range(90):
            try:
                envelope = read_envelope(twin_sock, APP_SCOPE, "c-9", timeout=5)
            except (OSError, ValueError):
                time.sleep(1.0)
                continue
            warmed = envelope
            twin = envelope.get("twin", "")
            if "Demo list" in twin and APP_ID in twin and "rect=" in twin:
                break
            time.sleep(1.0)
        if warmed is None or "Demo list" not in warmed.get("twin", ""):
            gates.append(("warm: the merged twin carries the live window", False,
                          f"last envelope: {json.dumps(warmed)[:300] if warmed else None}"))
        else:
            gates.append(("warm: the merged twin carries the live window", True,
                          f"scope={warmed.get('scope')} rev={warmed.get('rev')} — "
                          "rect, app_id and Demo list all present in the probe envelope"))
        log("the merged twin is warm",
            (warmed or {}).get("twin", "")[:400])

        # The API server needs to be up before the adapter starts.
        adapter.start(desktop_socket=action_sock)

        run = adapter.turn("c-9", question, settle_timeout=300.0, poll_s=2.0)
        reply = adapter_mod.text_of(run)
        log("the turn ran against the live window",
            f"question: {question!r}\nstatus={run.get('status')}\n"
            f"reply: {reply[:400]}")

        # ── The wire gates.
        requests = read_jsonl(DEMO / "model-requests.jsonl")
        # The FIRST request carrying the question is the turn's own
        # request (the mock answered it); trailing housekeeping calls
        # replay the question without the twin — judge the first, not
        # the last.
        turn_request = None
        for entry in requests:
            text = "\n".join(str(m.get("content", ""))
                             for m in entry.get("messages") or [])
            if question in text:
                turn_request = entry
                break
        if turn_request is None:
            gates.append(("gate 3: the turn reached the model carrying the twin", False,
                         "no model request carries the question"))
        else:
            text = "\n".join(str(m.get("content", ""))
                            for m in turn_request.get("messages") or [])
            carried = (
                "Demo list" in text
                and APP_ID in text
                and "rect=" in text
                and "<twin snapshot" in text
            )
            buttons = re.findall(r'button e\d+ "([^"]+)"', text)
            gates.append((
                "gate 3: the injected twin carries the real window "
                "(rect/app_id AND Demo list content)",
                carried,
                f"twin block present: {'<twin snapshot' in text}; "
                f"app_id={APP_ID} in twin: {APP_ID in text}; "
                f"Demo list in twin: {'Demo list' in text}; "
                f"buttons found in the twin: {sorted(set(buttons))[:6]}"))

        if turn_request is not None:
            text = "\n".join(str(m.get("content", ""))
                             for m in turn_request.get("messages") or [])
            names = sorted(set(re.findall(r'button e\d+ "([^"]+)"', text)))
            names = [n for n in names if n][:8]
            hits = [n for n in names if n.lower() in reply.lower()]
            mock_brain = "mock"  # honest label: the model behind the gateway
            gates.append((
                f"gate 4: the ({mock_brain}) model's reply names real entries "
                "from the LIVE window's list",
                bool(hits),
                f"reply names {hits} — entries parsed from the model's own "
                "input (the injected twin), mock brain, real content"))

        verdict = all(ok for _, ok, _ in gates)
        log("VERDICT", "\n".join(
            f"- {'PASS' if ok else 'FAIL'} {name}: {detail}"
            for name, ok, detail in gates))
        print("\n" + "\n".join(
            f"{'PASS' if ok else 'FAIL'}  {name}" for name, ok, _ in gates))
        return 0 if verdict else 1
    finally:
        for proc in procs.values():
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
        sweep_stale_for(HERMES_HOME)


if __name__ == "__main__":
    sys.exit(main())
