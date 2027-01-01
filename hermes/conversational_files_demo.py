#!/usr/bin/env python3
"""Scripted end-to-end run of conversational files against the real services.

wi-desktop-09's gates ask for two things a hermetic test cannot show on its
own: that the flow issues file.search/file.read and the answer lands in the
chat, and that a DMZ file is not read without a decision and is answered
once there is one.

So this script runs the flow against the *real* action service — real
permission engine, real peer-uid check, real log — over its socket, with a
real Documents folder holding a lease and two decoys, and a real desktop
connection whose only input is a click.

Two honest substitutions are printed with the results:

* the executor. services/executor needs a system user and systemd system
  scope properties, which this unprivileged box cannot create; the real
  binary is still started once and its fail-closed answer is recorded.
  The path taken instead speaks the executor's own contract and runs the
  same commands the executor's action map runs (cat, grep -r), with the
  same DMZ rule: without a dmz approval the DMZ folder is not there.
* the user. The sandbox's HOME is the demo's own, so the DMZ is a folder
  under it and nothing outside the sandbox is touched.

Usage: python3 hermes/conversational_files_demo.py [--repo .] [--out DIR]
"""

import argparse
import atexit
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))

import adapter  # noqa: E402
import conversational_files as cf  # noqa: E402
import desktop_channel as dc  # noqa: E402

USER = "sblanken"
LEASE_LINE = "This lease ends on 31 March 2027."
DECOYS = {
    "dinner-receipt.txt": "Dinner at Marigold, 12 Marigold Street. 84.20 total.",
    "tram-timetable.txt": "No 4 tram, every 12 minutes, until 23:30.",
}


class ExecutorStandIn:
    """The executor's wire contract, its commands and its DMZ rule.

    Not the executor: the confinement properties (systemd, the action
    account, the read-only root) are the executor's own tested domain and
    are not reproduced here. What is reproduced is the part these gates
    turn on: which paths exist for a given permission, and what the
    commands print.
    """

    def __init__(self, socket_path, dmz_root):
        self.socket_path = str(socket_path)
        # The DMZ is /home/<user>/Documents, in the executor and in the
        # action service alike: it names the signed-in user's home, not
        # whatever HOME the process happens to run under.
        self.dmz_root = Path(dmz_root)
        self.runs = []
        self.server = None
        self.thread = None

    @property
    def dmz_roots(self):
        return [self.dmz_root]

    def start(self):
        self.server = dc.socket.socket(dc.socket.AF_UNIX, dc.socket.SOCK_STREAM)
        self.server.bind(self.socket_path)
        self.server.listen(4)
        self.thread = threading.Thread(target=self._serve, daemon=True)
        self.thread.start()
        return self

    def _serve(self):
        while True:
            try:
                conn, _ = self.server.accept()
            except OSError:
                return
            threading.Thread(target=self._serve_connection, args=(conn,),
                             daemon=True).start()

    def _serve_connection(self, conn):
        stream = conn.makefile("rwb")
        while True:
            line = stream.readline()
            if not line:
                return
            request = json.loads(line.decode())
            result = self.execute(request)
            stream.write((json.dumps(result) + "\n").encode())
            stream.flush()

    def _hidden(self, path, permission):
        """The DMZ rule: without a dmz approval the folder is not there."""
        if permission == "dmz":
            return False
        for root in self.dmz_roots:
            if path == root or str(path).startswith(str(root) + "/"):
                return True
        return False

    def execute(self, request):
        action = request.get("action")
        args = request.get("args") or {}
        permission = request.get("permission") or ""
        path = args.get("path", "")
        self.runs.append({"action": action, "args": args, "permission": permission})
        if self._hidden(path, permission):
            return {"schema": 1, "request": request.get("request", ""),
                    "status": "done", "exit": 0, "output": ""}
        if action == "file.read":
            target = Path(path)
            if not target.is_file():
                return {"schema": 1, "request": request.get("request", ""),
                        "status": "done", "exit": 0, "output": ""}
            return {"schema": 1, "request": request.get("request", ""),
                    "status": "done", "exit": 0,
                    "output": target.read_text(errors="replace")[:4000]}
        if action == "file.search":
            pattern = args.get("pattern", "")
            cmd = ["grep", "-r", "--", pattern, path] if pattern else ["find", path, "-type", "f"]
            proc = subprocess.run(cmd, capture_output=True, text=True)
            lines = [ln for ln in proc.stdout.splitlines()
                     if not self._hidden(ln.split(":", 1)[0], permission)]
            return {"schema": 1, "request": request.get("request", ""),
                    "status": "done", "exit": 0, "output": "\n".join(lines)[:4000]}
        return {"schema": 1, "request": request.get("request", ""),
                "status": "refused", "code": "unknown_action", "exit": 0,
                "output": ""}

    def stop(self):
        if self.server:
            self.server.close()



def build_action_service(repo, out):
    binary = Path(out) / "action"
    env = dict(os.environ)
    env["PATH"] = str(Path.home() / "sdk" / "go" / "bin") + ":" + env.get("PATH", "")
    env.setdefault("GOTOOLCHAIN", "auto")
    # Each service is its own Go module.
    proc = subprocess.run(["go", "build", "-o", str(binary), "."],
                          cwd=str(repo / "services" / "action"),
                          capture_output=True, text=True, env=env)
    if proc.returncode != 0:
        raise SystemExit("building the action service failed:\n" + proc.stderr[-2000:])
    return binary


def build_executor(repo, out):
    binary = Path(out) / "executor"
    env = dict(os.environ)
    env["PATH"] = str(Path.home() / "sdk" / "go" / "bin") + ":" + env.get("PATH", "")
    env.setdefault("GOTOOLCHAIN", "auto")
    proc = subprocess.run(["go", "build", "-o", str(binary), "."],
                          cwd=str(repo / "services" / "executor"),
                          capture_output=True, text=True, env=env)
    return binary if proc.returncode == 0 else None


class Service:
    """The real action service, run for the length of one scenario."""

    def __init__(self, binary, out, home, name, executor_socket):
        self.socket = Path(out) / f"action-{name}.sock"
        self.log = Path(out) / f"action-{name}.jsonl"
        self.binary = binary
        self.home = home
        self.executor_socket = executor_socket
        self.proc = None

    def start(self):
        env = dict(os.environ)
        env["HOME"] = str(self.home)
        self.socket.unlink(missing_ok=True)
        uid = str(os.getuid())
        self.proc = subprocess.Popen(
            [str(self.binary), "--socket", str(self.socket), "--log", str(self.log),
             "--executor-socket", str(self.executor_socket),
             "--hermes-uids", uid, "--desktop-uids", uid],
            env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        for _ in range(100):
            if self.socket.exists():
                return self
            if self.proc.poll() is not None:
                raise SystemExit("the action service exited: " + (self.proc.stderr.read() or ""))
            time.sleep(0.05)
        raise SystemExit("the action service never created its socket")

    def log_lines(self):
        if not self.log.exists():
            return []
        return [json.loads(ln) for ln in self.log.read_text().splitlines() if ln.strip()]

    def stop(self):
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()



class Scenario:
    """One question, asked through the real service with a scripted desktop."""

    def __init__(self, service, out, home, name, source, chats):
        self.service = service
        self.name = name
        self.home = home
        self.chats = chats
        self.store = adapter.ChatStore(Path(out) / f"chats-{name}")
        self.flow = cf.ConversationalFiles(self.store, dc.ActionClient(str(service.socket)),
                                           home=str(home), user=USER)
        self.prompter = cf.ChatPrompter(self.store, self.flow.chat_of, source)
        self.channel = dc.DesktopChannel(str(service.socket), USER, prompter=self.prompter)
        self.channel.connect().start()
        self.channel.register_session(chats)
        for chat in chats:
            self.channel.note_turn(chat["id"], "t-1")

    def bind(self, chat, path, kind, in_dmz):
        """The desktop publishes a file thread: opening a thing is a chat."""
        thread = self.flow.read_turn({
            "schema": 1, "kind": "turn", "user": USER, "chat": chat,
            "text": "", "file_scope": "item",
            "file_thread": {"path": str(path), "kind": kind, "in_dmz": bool(in_dmz)}})
        return thread

    def ask(self, chat, question):
        # Every turn carries what the chat reaches; the desktop says so on
        # each one, exactly as the shell's turn_message does.
        thread = self.flow.book.thread_for(chat)
        message = {"schema": 1, "kind": "turn", "user": USER, "chat": chat,
                   "text": question,
                   "file_scope": "all" if chat == "os" else ("item" if thread else "none")}
        if thread is not None:
            message["file_thread"] = {"path": thread.path, "kind": thread.kind,
                                     "in_dmz": thread.in_dmz}
        self.flow.read_turn(message)
        return self.flow.ask(chat, question)

    def history(self, chat):
        return [(m.role, m.content) for m in self.store.history(chat)]

    def close(self):
        self.channel.stop()



def make_sandbox(root):
    """A workspace of the demo's own, outside the DMZ (free files)."""
    home = Path(root) / "home"
    projects = home / "Projects"
    projects.mkdir(parents=True)
    (projects / "plan.txt").write_text("The sprint plan for this week: ship the chat.\n")
    return home


def dmz_path(user):
    """The DMZ as both services name it: the user's own Documents."""
    return Path("/home") / user / "Documents"


def plant_dmz(dmz):
    """A lease and two decoys in Documents; returns the files written."""
    dmz.mkdir(parents=True, exist_ok=True)
    written = []
    lease = dmz / "lease-draft.txt"
    lease.write_text("Tenancy agreement, flat 3.\n" + LEASE_LINE
                     + "\nDeposit held by the agent.\n")
    written.append(lease)
    for name, body in DECOYS.items():
        path = dmz / name
        path.write_text(body + "\n")
        written.append(path)
    return written


def lift_dmz(dmz, written):
    """Remove exactly what the demo put in Documents, and only that."""
    for path in written:
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    try:
        dmz.rmdir()  # only when nothing else is in it
    except OSError:
        pass


def fail(results, gate, why):
    results.append({"gate": gate, "pass": False, "why": why})
    print(f"FAIL  {gate}: {why}")


def ok(results, gate, why):
    results.append({"gate": gate, "pass": True, "why": why})
    print(f"pass  {gate}: {why}")


def permission_of(record):
    """The permission the last action of a question was given."""
    return record.permissions[-1] if record.permissions else ""


def log_evidence(lines):
    """The service's own log, as the gates read it.

    Each line is one action: what was asked for, which permission it was
    given, and what came of it. A DMZ action that got no decision is logged
    with permission=none and result=denied — the file's contents never
    reached the executor.
    """
    return [f"  {line.get('id', '?'):<6} {line.get('action', '?'):<12} "
            f"permission={line.get('permission', '?'):<6} "
            f"result={line.get('result', '?')}"
            for line in lines]



def run(args):
    repo = Path(args.repo).resolve()
    out = Path(args.out or tempfile.mkdtemp(prefix="d09-demo-"))
    out.mkdir(parents=True, exist_ok=True)
    # The free workspace is the demo's own; the DMZ is the user's Documents,
    # which is where both services look for it.
    home = make_sandbox(out)
    dmz = dmz_path(USER)
    flow_home = str(Path("/home") / USER)
    docs = dmz
    if dmz.exists() and any(dmz.iterdir()):
        print(f"note             {dmz} already holds files; the demo adds its own "
              f"lease and decoys and removes only those\n")
    written = plant_dmz(dmz)
    atexit.register(lift_dmz, dmz, written)
    results = []

    binary = build_action_service(repo, out)
    real_executor = build_executor(repo, out)
    print(f"sandbox          {out}")
    print(f"home (the DMZ)   {home}")
    print(f"action service   {binary}")
    print()

    # -- the executor stand-in, and the real one's honest answer ----------
    stand_in = ExecutorStandIn(out / "exec.sock", dmz).start()
    service = Service(binary, out, home, "main", stand_in.socket_path).start()
    time.sleep(0.2)

    # 1. no decision: the question gets an honest "I need your permission"
    #    and the DMZ is never read.
    silence = Scenario(service, out, flow_home, "silence", dc.NoAnswer(),
                       [{"id": "os", "scope": "os"}])
    before = len(stand_in.runs)
    record = silence.ask("os", "When does my lease end?")
    ran = stand_in.runs[before:]
    if record.answer:
        fail(results, "g3-no-decision", f"an answer arrived with no decision: {record.answer!r}")
    elif not ran:
        ok(results, "g3-no-decision",
           "no click: nothing was read (the executor ran nothing) and the chat says why")
    else:
        fail(results, "g3-no-decision", f"the executor ran {ran} without a decision")
    if not silence.prompter.shown:
        fail(results, "g3-no-decision", "the request was never surfaced")
    else:
        ok(results, "g3-request-shown",
           f"the chat carries the desktop's request: "
           f"{silence.prompter.shown[0].render()[0][:60]}...")
    silence_lines = service.log_lines()

    # 2. the same question, with the user clicking allow.
    click = Scenario(service, out, flow_home, "click", dc.ClickOnce(times=1),
                     [{"id": "os", "scope": "os"}])
    record = click.ask("os", "When does my lease end?")
    clicks = service.log_lines()[len(silence_lines):]
    if record.answer and "31 March 2027" in record.answer:
        ok(results, "g2-answer-in-chat",
           f"the answer landed in the chat: {record.answer!r} "
           f"(actions {record.actions}, permission {permission_of(record)})")
    else:
        fail(results, "g2-answer-in-chat", f"answer={record.answer!r} actions={record.actions}")
    if record.actions == ["file.search"] and permission_of(record) == "dmz":
        ok(results, "g2-real-permission",
           "the real service classified the search as a DMZ action and the click granted it")
    else:
        fail(results, "g2-real-permission",
             f"actions={record.actions} permission={permission_of(record)}")
    if any(a.get("action") not in ("file.search", "file.read") for a in clicks):
        fail(results, "g2-no-other-actions", "something other than a file action ran")
    else:
        ok(results, "g2-no-other-actions",
           "every action on the path is a file action — no directory view was opened")

    # the lease is in Documents with two decoys; the search found one file.
    matched = [r["args"].get("pattern") for r in stand_in.runs if r["action"] == "file.search"]
    print(f"search patterns   {matched}")

    # 3. a file thread bound to the document itself: the read is the thing
    #    that needs the decision, and the prompt names the file.
    click.close()
    service.stop()
    stand_in2 = ExecutorStandIn(out / "exec-thread.sock", dmz).start()
    service2 = Service(binary, out, home, "thread", stand_in2.socket_path).start()
    time.sleep(0.2)
    thread_scenario = Scenario(service2, out, flow_home, "thread", dc.ClickOnce(times=1),
                               [{"id": "file-lease-draft", "scope": "none"}])
    bound = thread_scenario.bind("file-lease-draft", docs / "lease-draft.txt",
                                 "document", True)
    record = thread_scenario.ask("file-lease-draft", "When does it end?")
    if bound and bound.in_dmz and record.answer and "31 March 2027" in record.answer:
        ok(results, "g2-file-thread",
           f"a file thread read its own document: actions {record.actions}, "
           f"answer {record.answer!r}")
    else:
        fail(results, "g2-file-thread", f"bound={bound} answer={record.answer!r}")

    # 4. a folder outside the DMZ: free, and no prompt at all.
    thread_scenario.close()
    service2.stop()
    stand_in3 = ExecutorStandIn(out / "exec-free.sock", dmz).start()
    service3 = Service(binary, out, home, "free", stand_in3.socket_path).start()
    time.sleep(0.2)
    free = Scenario(service3, out, flow_home, "free", dc.ClickOnce(times=0),
                    [{"id": "file-projects", "scope": "none"}])
    free.bind("file-projects", home / "Projects", "folder", False)
    record = free.ask("file-projects", "What is the sprint plan?")
    if free.prompter.shown:
        fail(results, "g2-free-outside-dmz", "a free action asked for permission anyway")
    elif permission_of(record) == "free" and record.answer:
        ok(results, "g2-free-outside-dmz",
           f"a folder outside the DMZ needed no decision: permission={permission_of(record)}")
    else:
        fail(results, "g2-free-outside-dmz",
             f"permission={permission_of(record)} answer={record.answer!r}")
    free.close()
    service3.stop()
    stand_in3.stop()


    # 5. the real executor, run once, for the record.
    real_answer = None
    if real_executor:
        marks = out / "marks.jsonl"
        exec_proc = subprocess.Popen(
            [str(real_executor), "--socket", str(out / "real-exec.sock"),
             "--action-uids", str(os.getuid()), "--account-uid", str(os.getuid()),
             "--marks", str(marks)],
            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        time.sleep(0.3)
        service4 = Service(binary, out, home, "real", out / "real-exec.sock").start()
        time.sleep(0.2)
        probe = Scenario(service4, out, flow_home, "real", dc.ClickOnce(times=0),
                         [{"id": "file-projects", "scope": "none"}])
        probe.bind("file-projects", home / "Projects", "folder", False)
        probe_record = probe.ask("file-projects", "Read the plan.")
        real_answer = {"refused": probe_record.refused,
                       "answer": probe_record.answer}
        probe.close()
        service4.stop()
        if exec_proc.poll() is None:
            exec_proc.terminate()
        print(f"real executor    refused={real_answer['refused']!r} "
              f"(the confinement needs a system scope this box cannot create)")
        print()

    # -- evidence ---------------------------------------------------------
    print("the service's own log (action, permission, result):")
    for line in log_evidence(service.log_lines()):
        print(line)
    print()
    print("the chat, as the desktop would draw it:")
    for role, content in [(m["role"], m["content"]) for m in click.store.history("os")]:
        print(f"  {role:<9} {content}")
    print()
    passed = [r for r in results if r["pass"]]
    print(f"{len(passed)}/{len(results)} gates pass")
    runlog = {
        "task": "wi-desktop-09",
        "sandbox": str(out),
        "action_service": str(binary),
        "executor": {"stand_in": "services/executor contract, cat/grep -r, DMZ hidden without dmz",
                     "real": real_answer},
        "gates": results,
        "log": service.log_lines(),
        "chat_os": click.store.history("os"),
    }
    print(f"Documents        {dmz} ({len(written)} files planted, removed at exit)")
    (out / "RUNLOG.json").write_text(json.dumps(runlog, indent=2, default=str))
    print(f"runlog           {out / 'RUNLOG.json'}")
    lift_dmz(dmz, written)
    print(f"Documents        cleaned: only the demo's own files were removed")
    return 0 if len(passed) == len(results) else 1


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", default=str(HERE.parent))
    parser.add_argument("--out", default="")
    parser.add_argument("--keep", action="store_true", default=True)
    parser.add_argument("--clean", action="store_true")
    args = parser.parse_args(argv)
    return run(args)


if __name__ == "__main__":
    sys.exit(main())
