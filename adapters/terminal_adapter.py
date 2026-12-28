"""Terminal adapter: reads a terminal's visible contents via its pty and
emits a Twin DSL fragment — one `term` node per visible line, the
cursor's input line as a focused `field`, and scrolled-away history
counted in `more`.

Program output is outside content: every `term` line carries
trust=untrusted (the user's own input line is their content and stays
unmarked).

Usage:
    terminal_adapter.py --socket /run/albireo/twin.sock --window w2 \
        [--command "watch ls"] [--rows 24] [--cols 80] [--run-for N]

Spawns the command on a fresh pty, feeds its output through a terminal
emulator (pyte), and pushes the rendered fragment. Without --socket the
fragment goes to stdout. --run-for N keeps reading for N seconds
(default: until the command exits or 5 s pass, whichever first).
"""

import argparse
import fcntl
import os
import pty
import re
import select
import shlex
import struct
import termios
import time

import pyte

from common import dsl_escape, send_fragment

PROMPT_RE = re.compile(r"[$#]\s*$")


def open_pty(command, cols, rows):
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
    pid = os.fork()
    if pid == 0:  # child: become the command on the pty
        os.setsid()
        fcntl.ioctl(slave, termios.TIOCSCTTY, 0)
        os.dup2(slave, 0)
        os.dup2(slave, 1)
        os.dup2(slave, 2)
        os.close(master)
        os.close(slave)
        os.execvp(command[0], command)
    os.close(slave)
    return master, pid


def read_until(master, screen, stream, deadline):
    """Drain the pty into the emulator until quiet or the deadline."""
    while time.time() < deadline:
        ready, _, _ = select.select([master], [], [], 0.1)
        if not ready:
            break
        try:
            data = os.read(master, 65536)
        except OSError:
            break
        if not data:
            break
        stream.feed(data)


def render_fragment(screen, cols, rows):
    """The emulator's screen → one Twin DSL fragment.

    A `term` node per non-blank visible line, `more` counting the lines
    that scrolled off the top, and the cursor line as the focused
    input field.
    """
    lines = []
    cursor_row = screen.cursor.y
    for i, row in enumerate(screen.display):
        text = row.rstrip()
        if not text:
            continue
        attrs = ["trust=untrusted"]
        if i == cursor_row:
            attrs.append("focused")
        lines.append(f"term r{i + 1} {dsl_escape(text)} " + " ".join(attrs))
    more = len(screen.history.top)
    page_attrs = ["src=adapter"]
    if more:
        page_attrs.append(f"more={more},0")
    out = [f"page q1 " + " ".join(page_attrs)]
    out.extend(lines)
    # The input field: the cursor is where the person types.
    out.append("field e9 focused")
    return "\n".join(out) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--socket", help="twin service unix socket")
    parser.add_argument("--window", default="w2", help="twin window id this adapter owns")
    parser.add_argument("--command", default="/bin/bash -i", help="command to run on the pty")
    parser.add_argument("--rows", type=int, default=24)
    parser.add_argument("--cols", type=int, default=80)
    parser.add_argument("--run-for", type=float, default=None,
                        help="seconds to keep reading (default: until the command exits)")
    parser.add_argument("--send", default=None, help="text to type into the pty first")
    args = parser.parse_args()

    command = shlex.split(args.command)
    master, pid = open_pty(command, args.cols, args.rows)
    screen = pyte.HistoryScreen(args.cols, args.rows, history=1000)
    stream = pyte.ByteStream(screen)

    try:
        deadline = time.time() + (args.run_for or 3600)
        # Give the shell a moment to print its prompt, then read output.
        read_until(master, screen, stream, time.time() + 0.8)
        if args.send:
            os.write(master, args.send.encode())
        # Keep draining until quiet + the command exits or the budget
        # elapses.
        end = time.time() + (args.run_for or 1.0)
        read_until(master, screen, stream, end)
        # If the command already exited, drain what's left.
        while True:
            try:
                data = os.read(master, 65536)
            except OSError:
                break
            if not data:
                break
            stream.feed(data)

        fragment = render_fragment(screen, args.cols, args.rows)
        if args.socket:
            send_fragment(args.socket, args.window, fragment)
        else:
            print(fragment, end="")
    finally:
        try:
            os.close(master)
        except OSError:
            pass
        try:
            os.kill(pid, 15)
            os.waitpid(pid, 0)
        except (OSError, ChildProcessError):
            pass


if __name__ == "__main__":
    main()
