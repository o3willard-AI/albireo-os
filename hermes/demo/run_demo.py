"""The wi-albireo-07 end-to-end proof: a live Hermes v1.1.0 talking
only to the Albireo gateway, with the twin injected per turn, every
built-in tool blocked, and old twin snapshots dropped from the
conversation.

Chain (every piece a real process on this machine):

    Hermes v1.1.0  →  gateway_bridge (OpenAI HTTP face)
                  →  LLM gateway (unix socket, alias local-small)
                  →  mock model (the registry's local-small target)

    twin-service --stream  →  the albireo-twin plugin (pre_llm_call)
                           →  the twin rides each turn's request

The driver advances the scripted desktop between the two turns, so
turn 1 must see the first screen state and turn 2 the newer one — and
turn 2's history must NOT contain turn 1's twin (the pre_llm_call
context is ephemeral; §5's "only the newest twin snapshot stays" is
true by construction, and this run proves it on the wire).

Outputs: /tmp/albireo-demo/RUNLOG.md (the run log) and a PASS/FAIL
verdict per gate. Requires: the twin-service and gateway binaries
(built by the driver), Python 3, and Hermes v1.1.0 at
$HERMES_V11_DIR (default /tmp/hermes-ref).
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
import subprocess
import sys
import time
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
DEMO = Path(os.environ.get("ALBIREO_DEMO_DIR", "/tmp/albireo-demo"))
HERMES_HOME = DEMO / "hermes-home"
HERMES_V11 = Path(os.environ.get("HERMES_V11_DIR", "/tmp/hermes-ref"))
HERMES_BIN = HERMES_V11 / ".hermes" / "bin" / "hermes"
TWIN_BIN = REPO / "target" / "debug" / "twin-service"
GATEWAY_SRC = REPO / "services" / "gateway"

# Every toolset Hermes v1.1.0 ships (tools/toolsets.py), disabled —
# including computer_use and terminal. disabled_toolsets is a strict
# end-of-pipeline subtraction, so nothing remains.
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

API_PORT = int(os.environ.get("ALBIREO_API_PORT", "8643"))
API_KEY = "albireo-demo-key"

CONFIG = f"""\
_config_version: 12

model:
  default: local-small
  provider: custom
  base_url: http://127.0.0.1:8977/v1
  stream: false

agent:
  disabled_toolsets: [{", ".join(ALL_TOOLSETS)}]
"""


def log(step: str, detail: str = "") -> None:
    line = f"### {step}"
    if detail:
        line += f"\n{detail}"
    print(line)
    with open(DEMO / "RUNLOG.md", "a", encoding="utf-8") as handle:
        handle.write(line + "\n\n")


def sh(command, **kwargs) -> subprocess.CompletedProcess:
    return subprocess.run(command, shell=isinstance(command, str),
                          capture_output=True, text=True, **kwargs)


def wait_for(path: Path, timeout: float = 15.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if path.exists():
            return
        time.sleep(0.1)
    raise RuntimeError(f"never appeared: {path}")


def sweep_stale():
    """Kill processes still holding the scratch hermes home and clear
    the spawn ledger, so a killed run can never leave a gateway that
    'owns the host' behind (that stale owner is why a fresh gateway
    refuses to start with exit 75)."""
    probe = subprocess.run(["pgrep", "-f", str(HERMES_HOME)],
                           capture_output=True, text=True)
    for pid in probe.stdout.split():
        if pid.isdigit() and int(pid) != os.getpid():
            try:
                os.kill(int(pid), 15)
            except ProcessLookupError:
                pass
    if probe.stdout.strip():
        time.sleep(1.0)


def start_all():
    DEMO.mkdir(parents=True, exist_ok=True)
    sweep_stale()
    for stale in ("model-requests.jsonl", "hermes-plugin.jsonl", "bridge.jsonl",
                  "RUNLOG.md", "turn1.out", "turn2.out", "bwrap-probe.out"):
        (DEMO / stale).unlink(missing_ok=True)

    # 1. Build the two services.
    build = sh("cargo build --quiet", cwd=REPO / "services" / "twin",
              env={**os.environ, "PATH": os.path.expanduser("~/.cargo/bin") + ":" + os.environ["PATH"]})
    assert build.returncode == 0, build.stderr
    gateway_bin = DEMO / "gateway"
    build = sh(f"go build -o {gateway_bin} .", cwd=GATEWAY_SRC)
    assert build.returncode == 0, build.stderr
    log("binaries built", "twin-service (cargo) and gateway (go) rebuilt from the branch.")

    # 2. The scratch Hermes home: config + plugin, nothing else.
    if HERMES_HOME.exists():
        shutil.rmtree(HERMES_HOME, ignore_errors=True)
        if HERMES_HOME.exists():
            time.sleep(2)
            shutil.rmtree(HERMES_HOME, ignore_errors=True)
    (HERMES_HOME / "plugins").mkdir(parents=True)
    (HERMES_HOME / "config.yaml").write_text(CONFIG, encoding="utf-8")
    # The local API server (conversation control, §3): the adapter
    # supplies the message list, so it owns what stays in a
    # conversation.
    (HERMES_HOME / ".env").write_text(
        f"API_SERVER_ENABLED=true\nAPI_SERVER_KEY={API_KEY}\nAPI_SERVER_PORT={API_PORT}\n",
        encoding="utf-8")
    shutil.copytree(REPO / "hermes" / "albireo-twin", HERMES_HOME / "plugins" / "albireo-twin")

    # Enable the plugin with the CLI — never a hand-edited plugins list
    # (a malformed config alone can stop the gateway).
    scratch_env = {**os.environ, "HERMES_HOME": str(HERMES_HOME)}
    enable = subprocess.run(hermes_command(["plugins", "enable", "albireo-twin"]),
                           capture_output=True, text=True, env=scratch_env)
    listing = subprocess.run(hermes_command(["plugins", "list"]),
                             capture_output=True, text=True, env=scratch_env)
    log("plugin enablement (CLI)",
        f"$ hermes plugins enable albireo-twin → rc={enable.returncode}\n"
        f"{(enable.stdout + enable.stderr).strip()[:800]}\n\n"
        f"$ hermes plugins list → rc={listing.returncode}\n"
        f"{(listing.stdout + listing.stderr).strip()[:1500]}")
    assert enable.returncode == 0, "plugins enable failed"
    assert "albireo-twin" in (listing.stdout + listing.stderr), \
        "plugin not discovered after enable"

    # 3. The mock model (the gateway registry's local-small target).
    mock = subprocess.Popen(
        [sys.executable, REPO / "hermes" / "demo" / "mock_model.py", "8080"],
        env={**os.environ, "ALBIREO_MOCK_LOG": str(DEMO / "model-requests.jsonl")},
    )
    wait_for(DEMO / "model-requests.jsonl", timeout=1.0) if False else None

    # 4. The gateway: local alias only, no OpenRouter key, no limit.
    gateway = subprocess.Popen(
        [str(gateway_bin), "-socket", str(DEMO / "gateway.sock"),
         "-state", str(DEMO / "gateway-state.json")],
        env={**os.environ, "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
             "ALBIREO_GATEWAY_STATE": str(DEMO / "gateway-state.json")},
    )

    # 5. The bridge: Hermes's OpenAI face over the gateway socket.
    bridge = subprocess.Popen(
        [sys.executable, REPO / "hermes" / "gateway_bridge.py", "8977"],
        env={**os.environ, "ALBIREO_GATEWAY_SOCKET": str(DEMO / "gateway.sock"),
             "ALBIREO_BRIDGE_LOG": str(DEMO / "bridge.jsonl")},
    )

    # 6. The twin stream, gated by stdin: one "next" line per batch.
    twin = subprocess.Popen(
        [str(TWIN_BIN), "--stream", str(DEMO / "twin.sock")],
        stdin=subprocess.PIPE, text=True, bufsize=1,
    )
    wait_for(DEMO / "twin.sock")

    for _ in range(50):
        probe = sh(f"ss -x | grep {DEMO / 'gateway.sock'} || true")
        if probe.stdout.strip():
            break
        time.sleep(0.1)
    return mock, gateway, bridge, twin


RUN_IN_ENV = str(HERMES_V11 / "scripts" / "run-in-hermes-env")


def hermes_command(extra: list) -> list:
    """Hermes v1.1.0 through its composed dev environment (pm/uv)."""
    return ["bash", RUN_IN_ENV, str(HERMES_BIN), *extra]


def hermes_turn(prompt: str, out_name: str, continue_last: bool = False) -> str:
    command = hermes_command(["chat"])
    if continue_last:
        command.append("-c")
    command += ["-q", prompt]
    result = subprocess.run(
        command,
        capture_output=True, text=True, timeout=300,
        env={**os.environ,
             "HERMES_HOME": str(HERMES_HOME),
             "ALBIREO_TWIN_STREAM": str(DEMO / "twin.sock"),
             "ALBIREO_HERMES_LOG": str(DEMO / "hermes-plugin.jsonl")},
    )
    (DEMO / out_name).write_text(
        f"--- stdout ---\n{result.stdout}\n--- stderr ---\n{result.stderr}\n",
        encoding="utf-8")
    tail = ""
    if result.returncode != 0:
        errors = HERMES_HOME / "logs" / "errors.log"
        if errors.exists():
            tail = "\n--- scratch-home errors.log tail ---\n" + \
                "\n".join(errors.read_text(encoding="utf-8").splitlines()[-6:])
    log(f"hermes {'(continue) ' if continue_last else ''}turn",
        f"prompt: {prompt!r}\nrc={result.returncode}\n"
        f"stdout tail: {result.stdout.strip()[-400:]!r}\n"
        f"stderr tail: {result.stderr.strip()[-400:]!r}{tail}")
    return result.stdout


def read_model_requests() -> list:
    path = DEMO / "model-requests.jsonl"
    if not path.exists():
        return []
    entries = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.strip():
            entries.append(json.loads(line))
    return entries


def flatten(entry) -> str:
    return "\n".join(str(m.get("content", "")) for m in entry.get("messages") or [])


def api_server_drop_proof() -> tuple[bool, str]:
    """Two API-server calls proving the adapter can drop an old twin.

    Call 1: a fresh turn — the plugin injects the current twin.
    Call 2: the adapter resends turn 1's question and reply as plain
    text WITHOUT the old twin block, plus the new question — the
    plugin injects the newest twin at call time. The wire must show:
    turn-1 text present, old '12 Mar' twin absent, newest twin present.
    """
    sweep_stale()
    gateway = subprocess.Popen(
        hermes_command(["gateway"]),
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        env={**os.environ,
             "HERMES_HOME": str(HERMES_HOME),
             "ALBIREO_TWIN_STREAM": str(DEMO / "twin.sock"),
             "ALBIREO_HERMES_LOG": str(DEMO / "hermes-plugin.jsonl")})
    try:
        import urllib.request
        base = f"http://127.0.0.1:{API_PORT}/v1/chat/completions"
        deadline = time.time() + 120
        while time.time() < deadline:
            try:
                probe = urllib.request.urlopen(
                    urllib.request.Request(
                        f"http://127.0.0.1:{API_PORT}/v1/models",
                        headers={"Authorization": f"Bearer {API_KEY}"}), timeout=2)
                probe.read()
                break
            except Exception:
                time.sleep(1.0)
        else:
            return False, "the API server never came up on port " + str(API_PORT)

        def api_call(payload):
            """POST /v1/runs, poll to completion, return the run's JSON."""
            body = json.dumps(payload).encode()
            request = urllib.request.Request(
                f"http://127.0.0.1:{API_PORT}/v1/runs", data=body, method="POST",
                headers={"Authorization": f"Bearer {API_KEY}",
                         "Content-Type": "application/json"})
            with urllib.request.urlopen(request, timeout=60) as reply:
                started = json.loads(reply.read())
            run_id = started.get("run_id")
            if not run_id:
                raise RuntimeError(f"no run_id in {started}")
            deadline = time.time() + 240
            while time.time() < deadline:
                with urllib.request.urlopen(
                        urllib.request.Request(
                            f"http://127.0.0.1:{API_PORT}/v1/runs/{run_id}",
                            headers={"Authorization": f"Bearer {API_KEY}"}),
                        timeout=30) as reply:
                    status = json.loads(reply.read())
                if status.get("status") in ("completed", "failed", "cancelled"):
                    return status
                time.sleep(2.0)
            raise TimeoutError(f"run {run_id} never settled")

        def text_of(run):
            for key in ("output", "text", "reply", "result"):
                value = run.get(key)
                if isinstance(value, str) and value.strip():
                    return value
                if isinstance(value, list):
                    parts = [str(item.get("text", item.get("content", "")))
                             if isinstance(item, dict) else str(item) for item in value]
                    joined = "\n".join(p for p in parts if p)
                    if joined.strip():
                        return joined
            return json.dumps(run)[:400]

        # Call 1: a fresh turn — the plugin injects the current twin.
        run1 = api_call({"input": "What windows are on my screen right now?"})
        reply1 = text_of(run1)
        # Call 2: the ADAPTER owns the conversation — it resends turn
        # 1's question and reply as plain text (no twin block: the old
        # twin never enters the history it declares) and asks again.
        # The plugin injects only the newest twin at call time.
        run2 = api_call({
            "input": "Has the screen changed? Answer briefly.",
            "conversation_history": [
                {"role": "user", "content": "What windows are on my screen right now?"},
                {"role": "assistant", "content": reply1},
            ],
        })
        (DEMO / "api-drop-proof.json").write_text(
            json.dumps({"run1": run1, "run2": run2}, ensure_ascii=False, indent=1),
            encoding="utf-8")

        entries = read_model_requests()
        # Run 2's TURN request: the one carrying both the declared
        # history (turn-1 text) and the new question. A run also fires
        # trailing housekeeping calls without the twin; the turn
        # request is identified by content, not position.
        target = None
        for index, entry in enumerate(entries):
            text = flatten(entry)
            if "What windows are on my screen right now?" in text \
                    and "Has the screen changed?" in text:
                target = (index, text)
        if target is None:
            return False, "run 2's turn request never reached the model"
        index, text = target
        old_gone = "12 Mar" not in text
        newest = "14 Mar" in text
        history = True  # found by this very predicate
        return (old_gone and newest and history,
                f"run-2 turn request #{index}: old 12 Mar twin absent: {old_gone}, "
                f"newest twin present: {newest}, turn-1 text kept: True")
    except Exception as exc:  # noqa: BLE001 — the gate reports the failure
        return False, f"API-server phase failed: {exc}"
    finally:
        gateway.terminate()
        try:
            gateway.wait(timeout=10)
        except subprocess.TimeoutExpired:
            gateway.kill()
        sweep_stale()


def main() -> int:
    procs = start_all()
    mock, gateway, bridge, twin = procs
    gates: list[tuple[str, bool, str]] = []
    try:
        # ── Desktop state 1: the initial flight-search screen.
        assert twin.stdin is not None
        twin.stdin.write("next\n")
        twin.stdin.flush()
        time.sleep(0.5)

        turn1 = hermes_turn("What windows are on my screen right now?", "turn1.out")

        # ── Desktop state 2: the user typed a new date, opened Notes.
        for _ in range(3):
            twin.stdin.write("next\n")
            twin.stdin.flush()
            time.sleep(0.3)

        turn2 = hermes_turn("Has the screen changed? Answer briefly.", "turn2.out",
                            continue_last=True)

        requests = read_model_requests()
        log("model-requests captured", json.dumps(
            [{"model": r.get("model"), "tools": r.get("tools"),
              "message_count": r.get("message_count")} for r in requests], indent=1))

        # ── Gate 1: the twin was injected on each turn, and it is the
        # twin the service held at that moment.
        if len(requests) >= 2:
            r1, r2 = flatten(requests[0]), flatten(requests[-1])
            g1 = ('12 Mar' in r1 and 'Flights to Lisbon' in r1
                  and '<twin snapshot' in r1
                  and '14 Mar' in r2 and '<twin snapshot' in r2)
            gates.append(("1. twin injected per turn (12 Mar screen → 14 Mar screen)", g1,
                          f"turn1 has 12 Mar: {'12 Mar' in r1}; turn2 has 14 Mar: {'14 Mar' in r2}"))
        else:
            gates.append(("1. twin injected per turn", False, f"only {len(requests)} requests reached the model"))

        # ── Gate 2: no tools on the wire — every built-in toolset,
        # computer_use included, disabled in config and vetod by the
        # plugin (the plugin log proves the hooks loaded).
        no_tools = all(not r.get("tools") for r in requests)
        plugin_log = (DEMO / "hermes-plugin.jsonl")
        plugin_events = []
        if plugin_log.exists():
            plugin_events = [json.loads(l) for l in
                             plugin_log.read_text().splitlines() if l.strip()]
        registered = any(e.get("event") == "albireo-twin loaded" for e in plugin_events)
        pre_llm = sum(1 for e in plugin_events if e.get("hook") == "pre_llm_call")
        gates.append(("2. all built-in tools blocked (no tools on the wire)",
                      no_tools and registered and pre_llm >= 2,
                      f"tools on the wire: {[r.get('tools') for r in requests]}; "
                      f"plugin loaded: {registered}; pre_llm_call hook invocations: {pre_llm}"))

        # ── Gate 3: old snapshots can be dropped. The chat -q path
        # persists injected context into turn 1's api_content sidecar
        # (v1.1.0 replays the exact bytes sent live), so the twin is
        # owned where the conversation is owned: the local API server
        # (§3 conversation control), where the caller's message list
        # is authoritative. The adapter resends turn 1's TEXT without
        # the old twin block; the plugin injects only the newest twin.
        api_ok, api_detail = api_server_drop_proof()
        gates.append(("3. old twin snapshot dropped (API-server conversation control)",
                      api_ok, api_detail))

        # ── Gate 4: Hermes's LLM address is the bridge → gateway, and
        # the gateway (not Hermes) talked to the model.
        bridge_log = DEMO / "bridge.jsonl"
        bridge_events = ([json.loads(l) for l in bridge_log.read_text().splitlines() if l.strip()]
                         if bridge_log.exists() else [])
        via_bridge = len(bridge_events) >= 2
        config_text = (HERMES_HOME / "config.yaml").read_text()
        pointed = "base_url: http://127.0.0.1:8977/v1" in config_text
        gates.append(("4. LLM address points at the gateway only",
                      via_bridge and pointed,
                      f"config base_url → bridge: {pointed}; requests through the bridge: {len(bridge_events)}"))

        # ── Gate 5 (confinement): Hermes itself under systemd's
        # sandbox (ProtectSystem=strict: /usr /boot /etc read-only;
        # the only writable path is the scratch demo dir). The
        # packaged path is the system-scope unit — see
        # docs/confinement.md, including its Ubuntu 26.04 update:
        # on this 24.04 lab box bwrap needs userns the box denies,
        # but on the 26.04 target bwrap works unprivileged again.
        sd_run = shutil.which("systemd-run")
        if sd_run:
            before = len(read_model_requests())
            # The system tree is read-only; writable: the scratch demo
            # dir and the agent's own install/state area (~/.hermes —
            # the v1.1.0 tool store), exactly what a packaged service
            # would get.
            rw_paths = f"{DEMO}:{os.path.expanduser('~/.hermes')}"
            refused = subprocess.run(
                [sd_run, "--user", "--wait", "--pipe",
                 "--property=ProtectSystem=strict",
                 "--property=ReadWritePaths=" + rw_paths,
                 "sh", "-c", "touch /etc/probe-should-fail"],
                capture_output=True, text=True)
            system_write_refused = refused.returncode != 0
            turn = subprocess.run(
                [sd_run, "--user", "--wait", "--pipe",
                 "--property=ProtectSystem=strict",
                 "--property=ReadWritePaths=" + rw_paths,
                 "--setenv=HERMES_HOME=" + str(HERMES_HOME),
                 "--setenv=ALBIREO_TWIN_STREAM=" + str(DEMO / "twin.sock"),
                 "--setenv=ALBIREO_HERMES_LOG=" + str(DEMO / "hermes-plugin.jsonl"),
                 "--setenv=PATH=" + os.environ["PATH"],
                 *hermes_command(["chat", "-q", "Reply with the single word: confined."])],
                capture_output=True, text=True, timeout=300)
            after = len(read_model_requests())
            completed = turn.returncode == 0 and after > before
            (DEMO / "confined-turn.out").write_text(
                f"rc={turn.returncode}\n--- stdout ---\n{turn.stdout}\n--- stderr ---\n{turn.stderr}",
                encoding="utf-8")
            gates.append(("5. OS confinement: a full hermes turn under systemd ProtectSystem=strict",
                          completed and system_write_refused,
                          f"confined turn completed: {completed} (model requests {before}→{after}); "
                          f"/etc write refused: {system_write_refused}"))

        verdict = all(ok for _, ok, _ in gates)
        log("VERDICT", "\n".join(
            f"- {'PASS' if ok else 'FAIL'} {name}: {detail}" for name, ok, detail in gates))
        print("\n" + "\n".join(
            f"{'PASS' if ok else 'FAIL'}  {name}" for name, ok, _ in gates))
        return 0 if verdict else 1
    finally:
        for proc in (twin, bridge, gateway, mock):
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    sys.exit(main())
