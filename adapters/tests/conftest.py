"""Shared pytest fixtures: the built twin-service binary, a real Chromium
with CDP, and a scratch socket directory."""

import os
import shutil
import socket
import subprocess
import time
import urllib.request

import pytest

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
ADAPTERS = os.path.join(REPO, "adapters")
TWIN_SERVICE = os.path.join(REPO, "services", "twin", "target", "debug", "twin-service")
CHROME_CANDIDATES = [
    os.path.expanduser("~/.cache/ms-playwright/chromium-1260/chrome-linux64/chrome"),
    os.path.expanduser("~/.cache/ms-playwright/chromium-*/chrome-linux*/chrome"),
]
FIXTURE_PAGE = os.path.join(ADAPTERS, "tests", "fixture_page.html")


def find_chrome():
    import glob
    for candidate in CHROME_CANDIDATES:
        for path in glob.glob(os.path.expanduser(candidate)):
            if os.path.exists(path):
                return path
    return shutil.which("chromium") or shutil.which("chromium-browser") or shutil.which("google-chrome")


@pytest.fixture(scope="session")
def twin_service_bin():
    """Build twin-service (quiet; cached builds are fast)."""
    subprocess.run(
        ["cargo", "build", "--quiet"],
        cwd=os.path.join(REPO, "services", "twin"),
        check=True,
        env={**os.environ, "PATH": os.path.expanduser("~/.cargo/bin") + ":" + os.environ["PATH"]},
    )
    assert os.path.exists(TWIN_SERVICE), "twin-service must build"
    return TWIN_SERVICE


@pytest.fixture
def sock_dir(tmp_path):
    return tmp_path


def wait_for_socket(path, timeout=10.0):
    deadline = time.time() + timeout
    while time.time() < deadline:
        if os.path.exists(path):
            try:
                s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                s.connect(path)
                s.close()
                return
            except (FileNotFoundError, ConnectionRefusedError):
                pass
        time.sleep(0.05)
    raise RuntimeError(f"twin-service socket never appeared at {path}")


class Chrome:
    def __init__(self, url, port, proc):
        self.url = url
        self.port = port
        self.proc = proc

    def cdp(self):
        return f"http://127.0.0.1:{self.port}"


@pytest.fixture(scope="session")
def chrome():
    """A real Chromium with the fixture page open and CDP listening."""
    binary = find_chrome()
    if not binary:
        pytest.skip("no Chromium on this machine — CDP tests need a real browser")
    port = 9777
    proc = subprocess.Popen(
        [
            binary, "--headless=new", "--no-sandbox", "--disable-gpu",
            f"--remote-debugging-port={port}",
            "--user-data-dir=/tmp/albireo-chrome-test-profile",
            f"file://{FIXTURE_PAGE}",
        ],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    # Wait for the CDP endpoint.
    deadline = time.time() + 20
    while time.time() < deadline:
        try:
            urllib.request.urlopen(f"http://127.0.0.1:{port}/json/version", timeout=2)
            break
        except Exception:
            time.sleep(0.3)
    else:
        proc.terminate()
        pytest.fail("Chromium CDP endpoint never came up")
    yield Chrome(f"file://{FIXTURE_PAGE}", port, proc)
    proc.terminate()
    proc.wait(timeout=10)
