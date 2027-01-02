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

**The request assertions read the REAL request, not the mock's log.**
Every model request — mock or real — crosses the BRIDGE
(`hermes/gateway_bridge.py`), so the bridge log
(`ALBIREO_BRIDGE_LOG`) is the one wire record of what the model was
actually shown (wi-desktop-19 first asserted against the MOCK's log,
`model-requests.jsonl`, which a real model bypasses entirely — its
request goes to the gateway/OpenRouter and the mock log stays empty;
the gate-3 false-fail of that run). The bridge now logs the full
request body, messages included; the driver's
`first_request_carrying` takes the FIRST entry carrying the turn's
question — trailing housekeeping calls replay the question without
the twin.

**The act turn (wi-desktop-20).** After the read turn, a second turn
asks "What is today's date and time?" — answerable only by DOING:
the model calls the `act` tool (`command.run` date), the action
service decides + logs before acting, the executor runs the command
CONFINED (a transient systemd unit, root, with the full
confinement.md §4 property set — this box boots it via sudo), and the
action's real `Output` (the actual `date`) flows back through the
tool result into the reply.

**The model.** Honesty first: the box's OpenRouter key was probed in
wi-desktop-12 and re-probed now — 401, it does not authenticate — and
no local model answers on this network, so the driver boots the MOCK
model (hermes/demo/mock_model.py) behind the real gateway. The
mock's "brain" is canned, but its input is the REAL wire (the bridge
log), and its modes mirror what a real model would do: the read turn
answers naming the real entries it finds in its input; the act turn
issues the same catalog action and — on the follow-up — parses the
REAL `Output` the tool returned, never fabricating the executor's
result. The reply is honestly labelled as mock in the RUNLOG; the
wire proof is real either way. A real model is one registry alias
away: point the scratch config's `model.default` at a live alias and
the same driver runs it unchanged.

**The executor needs the demo user's home.** The executor derives the
DMZ root from the request's user (`/home/<user>/Documents`) and adds
`InaccessiblePaths=<that root>`; if the home does not exist, systemd
fails the whole unit with `exit-code/status=226/NAMESPACE` — every
action dies. The driver therefore creates `/home/<USER>/Documents`
(the box stands in for the user's desktop) before booting the
executor.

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


def sudo_sh(command: list) -> subprocess.CompletedProcess:
    """Root for the one thing that needs it (the executor's scopes)."""
    return subprocess.run(["sudo", "-n", *command],
                          capture_output=True, text=True)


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


def message_text(entry: dict) -> str:
    """One log entry's messages, concatenated — the wire record of what
    the model was shown."""
    return "\n".join(
        str(m.get("content", "")) for m in entry.get("messages") or [])


def first_request_carrying(entries: list, needle: str) -> dict | None:
    """The FIRST log entry whose messages carry the needle — the turn's
    own request. Trailing housekeeping calls replay the question
    without the twin; the FIRST match is the real request, the LAST is
    the trap (the wi-desktop-19 gate-3 false-fail)."""
    for entry in entries:
        if needle in message_text(entry):
            return entry
    return None


def twin_carries_window(text: str, app_id: str) -> tuple[bool, str]:
    """Whether a request's text carries the live window in its injected
    twin: the twin block, the scene rect, the app_id, and the window's
    own content. Returns (carried, detail)."""
    buttons = sorted(set(re.findall(r'button e\d+ "([^"]+)"', text)))
    carried = (
        "<twin snapshot" in text
        and app_id in text
        and "rect=" in text
        and buttons != []
    )
    return carried, f"twin block: {'<twin snapshot' in text}; " \
        f"app_id={app_id} in twin: {app_id in text}; " \
        f"buttons in the twin: {buttons[:6]}"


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
                  "action-log.jsonl", "mcp.jsonl", "marked.jsonl",
                  "scene.json"):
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

        # The executor (the confined runner, wi-desktop-20): it must
        # run as root — creating system scopes is the one thing root is
        # for — so this box boots it via sudo, with the demo user's
        # Documents existing first (the executor derives
        # InaccessiblePaths from the request's user; a missing home
        # kills every unit with status=226/NAMESPACE).
        sudo_sh(["mkdir", "-p", f"/home/{USER}/Documents"])
        exec_bin = DEMO / "executor"
        build = sh("go build -o %s ." % exec_bin,
                   cwd=REPO / "services" / "executor")
        assert build.returncode == 0, build.stderr
        exec_sock = DEMO / "exec.sock"
        executor = subprocess.Popen(
            ["sudo", "-n", str(exec_bin), "-socket", str(exec_sock),
             "-action-uids", str(os.getuid()),
             "-account-uid", str(os.getuid()),
             "-marks", str(DEMO / "marked.jsonl")],
            stdout=subprocess.DEVNULL, stderr=open(DEMO / "exec.err", "w"))
        procs["executor"] = executor
        wait_socket(exec_sock)
        # The socket is root-owned: open it to the action service's
        # account (the peer-credential check still gates WHO may
        # submit — the mode only lets the connection happen).
        sudo_sh(["chmod", "666", str(exec_sock)])

        # The action service (the act tool's target) with the twin
        # stream as its screen source — the same live socket — and the
        # executor wired in (the act chain's last hop).
        action_bin = DEMO / "action"
        build = sh("go build -o %s ." % action_bin,
                   cwd=REPO / "services" / "action")
        assert build.returncode == 0, build.stderr
        action_sock = DEMO / "action.sock"
        action = subprocess.Popen(
            [str(action_bin), "-socket", str(action_sock),
             "-log", str(DEMO / "action-log.jsonl"),
             "-twin-stream", str(twin_sock),
             "-executor-socket", str(exec_sock),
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

        # ── The read gates — judged on the REAL request (the bridge
        # log: the one hop every model request crosses, mock or real),
        # not the mock's log (a real model bypasses it).
        bridge_entries = read_jsonl(DEMO / "bridge.jsonl")
        read_request = first_request_carrying(bridge_entries, question)
        if read_request is None:
            gates.append(("read gate: the turn reached the model (bridge)", False,
                         "no bridge entry carries the question"))
        else:
            text = message_text(read_request)
            carried, detail = twin_carries_window(text, APP_ID)
            carried = carried and "Demo list" in text
            gates.append((
                "read gate: the REAL request (bridge) carried the twin "
                "with the live window",
                carried,
                detail + f"; Demo list in twin: {'Demo list' in text}"))
            names = [n for n in
                     sorted(set(re.findall(r'button e\d+ "([^"]+)"', text)))
                     if n][:8]
            hits = [n for n in names if n.lower() in reply.lower()]
            gates.append((
                "read gate: the (mock) model's reply names real entries "
                "from the LIVE window's list",
                bool(hits),
                f"reply names {hits} — parsed from the bridge-request "
                "twin, mock brain, real content"))

        # ── The act turn (wi-desktop-20): a question the model must DO.
        act_question = "What is today's date and time?"
        run = adapter.turn("c-7", act_question, settle_timeout=300.0, poll_s=2.0)
        act_reply = adapter_mod.text_of(run)
        log("the act turn ran",
            f"question: {act_question!r}\nstatus={run.get('status')}\n"
            f"reply: {act_reply[:400]}")

        # The act chain, from the wires:
        mcp_entries = read_jsonl(DEMO / "mcp.jsonl")
        action_requests = [e for e in mcp_entries
                          if e.get("event") == "action-request"]
        action_results = [e for e in mcp_entries
                         if e.get("event") == "action-result"]
        action_log = read_jsonl(DEMO / "action-log.jsonl")

        # (a) the model's act call became a schema-1 action request
        if not action_requests:
            gates.append(("act gate: the act tool issued a catalog action", False,
                          "no action-request in the mcp log"))
        else:
            sent = action_requests[0]["request"]
            gates.append((
                "act gate: the model's act call became a schema-1 action "
                "request (command.run)",
                sent["action"] == "command.run",
                f"mcp log: action={sent['action']}, args={sent.get('args')}"))

        # (b) the action service decided + logged BEFORE acting
        pre = [e for e in action_log if e.get("result") == "starting"]
        done = [e for e in action_log if e.get("result") == "done"]
        gates.append((
            "act gate: the action service logged the reason BEFORE acting "
            "(log-before-act)",
            bool(pre) and bool(done) and pre[0].get("id") < done[0].get("id"),
            f"pre-entry: {pre[0].get('id') if pre else None} "
            f"permission={pre[0].get('permission') if pre else None} "
            f"reason={(pre[0].get('impetus') or {}).get('why', '')[:60] if pre else None!r}; "
            f"done-entry: {done[0].get('id') if done else None}"))

        # (c) the executor ran the command confined — the REAL output
        real_output = (action_results[0]["result"].get("output", "")
                        if action_results else "")
        today = subprocess.run(["date"], capture_output=True, text=True).stdout.strip()
        gates.append((
            "act gate: the executor ran the command confined (a transient "
            "systemd unit) and its Output is the REAL date",
            bool(real_output) and today[:10] in real_output
            and "Running as unit: albireo-action-" in real_output,
            f"executor output: {real_output[:120]!r}; the box's own date "
            f"today: {today[:16]!r}"))

        # (d) the reply reflects the real output (parsed, never fabricated)
        gates.append((
            "act gate: the (mock) model's reply carries the executor's "
            "REAL Output",
            today[:10] in act_reply,
            f"reply: {act_reply[:120]!r} — parsed from the tool result"))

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
        # The executor runs as root: sweep it with root's hand too.
        sudo_sh(["pkill", "-f", f"sudo.*{DEMO / 'executor'}"])


if __name__ == "__main__":
    sys.exit(main())
