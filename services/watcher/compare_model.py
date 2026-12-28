#!/usr/bin/env python3
"""Rules-vs-local-model comparison harness (wi-albireo-06).

Feeds corpus.json's labeled events to a small local model with the spec's
three-way prompt (ignore / note / wake) and compares against ground
truth. Measures what the M1 handover asks for: memory (peak RSS),
processor use (wall time per judgment), missed events, false wake-ups.
"""
import json
import resource
import time

from llama_cpp import Llama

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


def describe(e: dict) -> str:
    tmpl = REASONS.get(e["type"], "Something happened.")
    try:
        return tmpl.format(**e)
    except (KeyError, IndexError):
        return tmpl


def majority_answer(text: str) -> str:
    """The model's verdict is its FIRST of ignore/note/wake in the reply
    (a reply like "Note (worth logging, no wake)" cites wake as the thing
    it is NOT — counting occurrences would tie and misreport it)."""
    text = text.lower()
    positions = [(text.find(w), w) for w in ("ignore", "note", "wake")]
    positions = [(pos, w) for pos, w in positions if pos >= 0]
    if not positions:
        return "unparseable"
    return min(positions)[1]


def main():
    corpus = json.load(open("corpus.json"))
    llm = Llama(MODEL, verbose=False)

    missed = false_wakes = unparseable = 0
    total_time = 0.0
    wakes_budget = 0  # model-side six-per-hour logic is the watcher limiter's job; not simulated here

    for le in corpus:
        prompt = PROMPT.format(desc=describe(le["event"]))
        t0 = time.perf_counter()
        out = llm.create_chat_completion(
            messages=[{"role": "user", "content": prompt}],
            max_tokens=8, temperature=0.0,
        )
        dt = time.perf_counter() - t0
        total_time += dt
        ans = majority_answer(out["choices"][0]["message"]["content"])
        should = le["should_wake"]
        if ans == "unparseable":
            unparseable += 1
        if should and ans != "wake":
            missed += 1
        elif not should and ans == "wake":
            false_wakes += 1

    peak_kb = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
    n = len(corpus)
    print(f"events:            {n} ({sum(1 for c in corpus if c['should_wake'])} should-wake)")
    print(f"model:             qwen2.5-0.5b-instruct-q4_k_m (llama.cpp, CPU)")
    print(f"missed events:     {missed}")
    print(f"false wake-ups:    {false_wakes}")
    print(f"unparseable:       {unparseable}")
    print(f"total CPU time:    {total_time:.1f}s ({total_time/n*1000:.0f} ms/judgment)")
    print(f"peak RSS:          {peak_kb/1024:.1f} MiB")


if __name__ == "__main__":
    main()
