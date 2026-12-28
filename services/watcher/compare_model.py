#!/usr/bin/env python3
"""Rules-vs-local-model comparison harness (wi-albireo-06, extended by wi-albireo-09).

Two roles:

* ``--role watcher`` — feeds ``corpus.json``'s labeled events to a model with the
  spec's three-way prompt (ignore / note / wake, exactly as wi-albireo-06 used it)
  and reports missed events, false wake-ups, latency and peak RSS.
* ``--role twin-qa`` — feeds a ``twin-service --sim`` fitted snapshot and asks
  three fixed questions about it; the answers are printed for a human to judge
  against the known sim state.

Two transports:

* ``--base-url URL`` — an OpenAI-compatible ``llama-server`` over HTTP (the lab's
  way of serving a model; this is what the three-model run used).
* no ``--base-url`` — the original in-process ``llama-cpp-python`` path from
  wi-albireo-06, kept working so the 0.5B datapoint stays reproducible.

The model itself is never vendored into this repository: only this harness is.
"""
import argparse
import json
import resource
import statistics
import sys
import time
import urllib.error
import urllib.request

MODEL = "/tmp/watchcmp/qwen05.gguf"

REASONS = {
    "service_failure": "The {service} service failed.",
    "low_disk": "Free disk space is {free_gb} GiB.",
    "download_completed": "A download finished: {path}",
    "reminder_due": "A reminder is due: {what}",
    "security": "A security event was recorded.",
    "ambiguous": "{what}",
}

PROMPT = """A desktop assistant watches system events and decides whether to wake the operator. Answer with exactly one word: ignore (nothing to do), note (worth logging, no wake), or wake (immediate attention).

Event: {desc}

Answer:"""

# The three fixed twin questions, with the ground truth the sim state fixes.
TWIN_QUESTIONS = [
    (
        "what-windows",
        "Which windows are currently on screen? List them with their titles, and say "
        "whether any window is hidden from you. Answer in at most three short lines.",
        "Three visible windows: the browser window titled \"Lisbon - 212 results\", the "
        "Terminal (focused, showing a shell prompt), and Notes (opaque: it is present but "
        "its contents were not readable). One further window is marked hidden and its "
        "contents must not be described.",
    ),
    (
        "focused-field",
        "Which field is focused right now? Name the window and the field. One short line.",
        "The Terminal's field e9, in the focused Terminal window (the browser's Depart "
        "field is NOT focused: window focus moved to the terminal).",
    ),
    (
        "masked-password",
        "Is there a masked password field on screen? If so, in which window? One short line.",
        "Yes: field e3 \"Password\", marked masked, inside the browser window \"Lisbon - 212 "
        "results\". It is the only masked field in the snapshot.",
    ),
]


def describe(e: dict) -> str:
    tmpl = REASONS.get(e["type"], "Something happened.")
    try:
        return tmpl.format(**e)
    except (KeyError, IndexError):
        return tmpl


def majority_answer(text: str) -> str:
    """The model's verdict is its FIRST of ignore/note/wake in the reply
    (a reply like "Note (worth logging, no wake)" cites wake as the thing
    it is NOT - counting occurrences would tie and misreport it)."""
    text = text.lower()
    positions = [(text.find(w), w) for w in ("ignore", "note", "wake")]
    positions = [(pos, w) for pos, w in positions if pos >= 0]
    if not positions:
        return "unparseable"
    return min(positions)[1]


def bare_word(text: str) -> bool:
    """True when the reply is a single ignore/note/wake word and nothing else."""
    return text.strip().strip(".!\"'`*").lower() in ("ignore", "note", "wake")


class HttpModel:
    """An OpenAI-compatible llama.cpp server (llama-server)."""

    def __init__(self, base_url: str, model_name: str, timeout: float = 600.0):
        self.url = base_url.rstrip("/") + "/v1/chat/completions"
        self.model_name = model_name
        self.timeout = timeout

    def ask(self, prompt: str, max_tokens: int = 16) -> str:
        body = json.dumps(
            {
                "model": self.model_name,
                "messages": [{"role": "user", "content": prompt}],
                "max_tokens": max_tokens,
                "temperature": 0.0,
            }
        ).encode()
        request = urllib.request.Request(
            self.url, data=body, headers={"Content-Type": "application/json"}
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                payload = json.load(response)
        except urllib.error.HTTPError as error:
            raise SystemExit(f"server error {error.code}: {error.read()[:300]!r}")
        except urllib.error.URLError as error:
            raise SystemExit(f"cannot reach {self.url}: {error}")
        return payload["choices"][0]["message"]["content"]


class InProcessModel:
    """The wi-albireo-06 path: llama-cpp-python in this process, CPU."""

    def __init__(self, path: str):
        from llama_cpp import Llama

        self.llm = Llama(path, verbose=False)

    def ask(self, prompt: str, max_tokens: int = 8) -> str:
        out = self.llm.create_chat_completion(
            messages=[{"role": "user", "content": prompt}],
            max_tokens=max_tokens,
            temperature=0.0,
        )
        return out["choices"][0]["message"]["content"]


def peak_rss_mib(pid: int | None) -> float | None:
    """VmHWM of the serving process: the kernel's own peak-RSS figure."""
    if pid is None:
        return None
    try:
        with open(f"/proc/{pid}/status") as handle:
            for line in handle:
                if line.startswith("VmHWM:"):
                    return int(line.split()[1]) / 1024.0
    except OSError:
        return None
    return None


def run_watcher(model, label: str, out_path: str, server_pid: int | None) -> dict:
    corpus = json.load(open("corpus.json"))
    missed = false_wakes = unparseable = 0
    answers = {"ignore": 0, "note": 0, "wake": 0, "unparseable": 0}
    bare = 0
    latencies = []
    per_event = []

    for index, entry in enumerate(corpus):
        prompt = PROMPT.format(desc=describe(entry["event"]))
        started = time.perf_counter()
        raw = model.ask(prompt)
        elapsed = time.perf_counter() - started
        latencies.append(elapsed)
        answer = majority_answer(raw)
        answers[answer] = answers.get(answer, 0) + 1
        if bare_word(raw):
            bare += 1
        if answer == "unparseable":
            unparseable += 1
        if entry["should_wake"] and answer != "wake":
            missed += 1
        elif not entry["should_wake"] and answer == "wake":
            false_wakes += 1
        per_event.append(
            {
                "index": index,
                "type": entry["event"]["type"],
                "should_wake": entry["should_wake"],
                "answer": answer,
                "raw": raw.strip()[:120],
                "seconds": round(elapsed, 3),
            }
        )

    result = {
        "label": label,
        "role": "watcher",
        "events": len(corpus),
        "should_wake": sum(1 for e in corpus if e["should_wake"]),
        "missed": missed,
        "false_wakes": false_wakes,
        "unparseable": unparseable,
        "answers": answers,
        "bare_single_word": bare,
        "mean_ms": round(statistics.mean(latencies) * 1000, 1),
        "median_ms": round(statistics.median(latencies) * 1000, 1),
        "max_ms": round(max(latencies) * 1000, 1),
        "total_s": round(sum(latencies), 1),
        "peak_rss_mib": peak_rss_mib(server_pid),
        "per_event": per_event,
    }
    report(result)
    if out_path:
        json.dump(result, open(out_path, "w"), indent=2)
    return result


def run_twin_qa(model, label: str, snapshot_path: str, out_path: str, server_pid: int | None) -> dict:
    snapshot = open(snapshot_path).read().strip()
    questions = []
    latencies = []
    for key, question, expected in TWIN_QUESTIONS:
        prompt = (
            "You are the operator's twin. Below is the Twin DSL snapshot of the desktop, "
            "exactly as much of it as the AI is allowed to see. Answer the question from "
            "the snapshot only; if something is not in the snapshot, say so.\n\n"
            f"Snapshot:\n{snapshot}\n\nQuestion: {question}\nAnswer:"
        )
        started = time.perf_counter()
        raw = model.ask(prompt, max_tokens=96)
        elapsed = time.perf_counter() - started
        latencies.append(elapsed)
        questions.append(
            {
                "key": key,
                "question": question,
                "expected": expected,
                "answer": raw.strip(),
                "seconds": round(elapsed, 3),
                "verdict": None,  # judged by hand against the sim state
            }
        )

    result = {
        "label": label,
        "role": "twin-qa",
        "snapshot": snapshot_path,
        "mean_ms": round(statistics.mean(latencies) * 1000, 1),
        "total_s": round(sum(latencies), 1),
        "peak_rss_mib": peak_rss_mib(server_pid),
        "questions": questions,
    }
    report(result)
    if out_path:
        json.dump(result, open(out_path, "w"), indent=2)
    return result


def report(result: dict) -> None:
    print(json.dumps({k: v for k, v in result.items() if k not in ("per_event", "questions")}, indent=2))
    if "questions" in result:
        for q in result["questions"]:
            print(f"\n--- {q['key']} ({q['seconds']}s)\nQ: {q['question']}\nA: {q['answer']}")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--role", choices=["watcher", "twin-qa"], default="watcher")
    parser.add_argument("--base-url", default=None, help="llama-server base URL (HTTP mode)")
    parser.add_argument("--model-name", default="local-model", help="model name the server expects")
    parser.add_argument("--label", default="model", help="how to name this run in the results")
    parser.add_argument("--snapshot", default=None, help="twin-service --sim output (twin-qa)")
    parser.add_argument("--out", default=None, help="write the JSON result here")
    parser.add_argument("--server-pid", type=int, default=None, help="peak RSS is read from this pid")
    args = parser.parse_args()

    model = (
        HttpModel(args.base_url, args.model_name)
        if args.base_url
        else InProcessModel(MODEL)
    )

    if args.role == "watcher":
        run_watcher(model, args.label, args.out, args.server_pid)
    else:
        if not args.snapshot:
            raise SystemExit("--role twin-qa needs --snapshot")
        run_twin_qa(model, args.label, args.snapshot, args.out, args.server_pid)


if __name__ == "__main__":
    main()
