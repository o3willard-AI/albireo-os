"""The full wire, end to end: the twin service opens its §3 merge slot
(--receive), the browser and terminal adapters deliver their fragments
through it, and the service pushes the merged stream. Real processes, a
real Unix socket, a real pty and (when present) a real browser."""

import os
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from conftest import TWIN_SERVICE, wait_for_socket  # noqa: E402

ADAPTERS = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BROWSER_ADAPTER = os.path.join(ADAPTERS, "browser_adapter.py")
TERMINAL_ADAPTER = os.path.join(ADAPTERS, "terminal_adapter.py")


def start_receiver(sock_dir, windows):
    path = str(sock_dir / "twin.sock")
    proc = subprocess.Popen(
        [TWIN_SERVICE, "--receive", path, *windows],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    wait_for_socket(path)
    return proc, path


def read_stream(proc, deadline=20.0):
    """Collect the pushed messages from the receiver's stdout until the
    asked-for content shows up (or the deadline passes)."""
    import fcntl
    fd = proc.stdout.fileno()
    fl = fcntl.fcntl(fd, fcntl.F_GETFL)
    fcntl.fcntl(fd, fcntl.F_SETFL, fl | os.O_NONBLOCK)
    out = b""
    end = time.time() + deadline
    while time.time() < end:
        try:
            out += os.read(fd, 65536)
        except BlockingIOError:
            pass
        decoded = out.decode(errors="replace")
        if "@delta" in decoded or ("reason=canvas" in decoded and "boot ok" in decoded):
            break
        time.sleep(0.1)
    time.sleep(0.5)  # let a trailing message finish printing
    try:
        out += os.read(fd, 65536)
    except BlockingIOError:
        pass
    return out.decode(errors="replace")


def test_both_adapters_deliver_through_the_merge_slot(twin_service_bin, chrome, sock_dir):
    proc, sock = start_receiver(
        sock_dir,
        ["--window=w1:browser:Flights to Lisbon", "--window=w2:terminal:Terminal"],
    )
    try:
        # Terminal adapter → its pty fragment.
        term = subprocess.run(
            [sys.executable, TERMINAL_ADAPTER, "--socket", sock, "--window", "w2",
             "--command", "/bin/bash -c 'echo boot ok; seq 1 3'", "--run-for", "3"],
            capture_output=True, text=True, timeout=30,
        )
        assert term.returncode == 0, term.stderr
        # Browser adapter → the real page fragment.
        www = subprocess.run(
            [sys.executable, BROWSER_ADAPTER, "--cdp", chrome.cdp(),
             "--socket", sock, "--window", "w1"],
            capture_output=True, text=True, timeout=60,
        )
        assert www.returncode == 0, www.stderr

        stream = read_stream(proc)
        # The pushed snapshot carries both adapters' content.
        assert stream.startswith("@twin"), "the first push is a snapshot"
        assert '"boot ok"' in stream, "terminal term line arrived"
        assert "app=terminal" in stream and "app=browser" in stream
        assert "Flights to Lisbon" in stream, "browser window content arrived"
        assert "reason=canvas" in stream, "the canvas is opaque"
        assert "masked" in stream and "hunter2" not in stream, "rule 7 on the wire"
        assert "trust=untrusted" in stream, "outside content is marked"
        # And the merged tree scoping: the app:w1 render (the stream's
        # os scope carries it; the window is there) — the terminal
        # fragment must not leak into the browser window.
        browser_block = stream[stream.find("win w1"):stream.find("win w2")]
        assert "boot ok" not in browser_block, "no terminal text inside the browser window"
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()


def test_a_second_adapter_update_arrives_as_a_delta(twin_service_bin, sock_dir):
    proc, sock = start_receiver(sock_dir, ["--window=w2:terminal:Terminal"])
    try:
        for payload in ("echo first; echo second", "echo third"):
            subprocess.run(
                [sys.executable, TERMINAL_ADAPTER, "--socket", sock, "--window", "w2",
                 "--command", f"/bin/bash -c '{payload}'", "--run-for", "3"],
                capture_output=True, text=True, timeout=30, check=True,
            )
        stream = read_stream(proc)
        assert "@delta" in stream, "the second fragment arrives as a delta"
        assert stream.index("@twin") < stream.index("@delta"), "snapshot before deltas"
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()


def test_the_service_refuses_unknown_fields(twin_service_bin, sock_dir):
    proc, sock = start_receiver(sock_dir, ["--window=w2:terminal:Terminal"])
    try:
        import json
        import socket as s
        bad = json.dumps({
            "schema": 1, "type": "adapter_content", "window": "w2",
            "source": "adapter", "trust": "untrusted",
            "twin": "page q1 src=adapter\n", "evil": "field",
        })
        with s.socket(s.AF_UNIX, s.SOCK_STREAM) as client:
            client.connect(sock)
            client.sendall((bad + "\n").encode())
            time.sleep(0.3)
        stream = read_stream(proc, deadline=3.0)
        assert "page q1" not in stream, "a malformed message must not merge"
        proc.terminate()
        err = proc.stderr.read() if proc.poll() is not None else ""
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
