# Fixed rules vs three local models

wi-albireo-09. The question this file answers: does a local model earn a place
in the watcher, or in the twin's question path? Both roles were measured, the
four numbers the brief asks for (missed wake-ups, false wake-ups, latency, peak
RSS) were taken from real runs, and the recommendation at the bottom is the one
this data supports.

Companion to `COMPARISON.md`, which covers the earlier in-process 0.5B
datapoint. The corpus, the ignore/note/wake prompt and the scoring rule are
unchanged from that work; `compare_model.py` grew an HTTP transport and the
twin-QA role so the lab's way of serving a model (an OpenAI-compatible
`llama-server`) could be driven, and nothing else moved.

## What actually ran

The lab's model box (`192.168.101.16`, the llama-server host that serves q4e,
Qwen3.8-27B and Flash-Next 125B) was **down for this run**: no ICMP reply, no
ssh on 22, and a sweep of the whole `192.168.101.0/24` found no llama.cpp,
vLLM or Ollama endpoint on any live host. The brief's instruction for a down
host is to note it and use whatever local llama.cpp server is reachable, so the
three models below were served by `llama-server` on **big-inference**
(`192.168.101.7`, 44 cores, 125 GiB, CPU-only — its GPU stack is broken:
`NVML driver/library version mismatch`).

| slot | model | quant | artifact (HuggingFace) | size | sha256 (first 16) |
|---|---|---|---|---|---|
| small | Qwen2.5-3B-Instruct | Q4_K_M | `Qwen/Qwen2.5-3B-Instruct-GGUF` `qwen2.5-3b-instruct-q4_k_m.gguf` | 2007 MiB | `626b4a6678b86442` |
| mid | Qwen2.5-14B-Instruct | Q4_K_M | `Qwen/Qwen2.5-14B-Instruct-GGUF`, 3 shards | 8.4 GiB | `a09ea5e7b1eafb1b` (shard 1) |
| large | Qwen2.5-32B-Instruct | Q4_K_M | `Qwen/Qwen2.5-32B-Instruct-GGUF`, 5 shards | 18.5 GiB | `403434e5c845452c` (shard 1) |

Serving commands, per model, one model at a time so latency is not contended:

```sh
# llama.cpp e87e6459b5c1c7cb0e4262b47b70b84c98eb032c (ggml 1.3.0), built with
# -DGGML_CUDA=OFF on big-inference; run from ~/albireo09/llama.cpp/build/bin
llama-server --model <gguf> --host 127.0.0.1 --port 1808N --ctx-size 8192 \
  --threads 40 --n-gpu-layers 0 --no-webui --alias <label>
```

One warm-up request before each corpus run, so the first judged event is not the
model-load cost. Harness invocation (both roles, per model):

```sh
python3 compare_model.py --role watcher --base-url http://127.0.0.1:1808N \
  --model-name <label> --label <label> --server-pid $PID --out <label>-watcher.json
python3 compare_model.py --role twin-qa --base-url http://127.0.0.1:1808N \
  --model-name <label> --label <label> --server-pid $PID \
  --snapshot snapshot.twin --out <label>-twin-qa.json
```

No model weights are vendored into this repository. What is committed is the
harness and the six result files it produced (`model-comparison-results/`),
which are the source of every number below — including the per-event answers.

**These are substitutes, not the fleet's models.** They were chosen to span
small → mid → large after the box that serves q4e, Qwen3.8-27B and Flash-Next
125B vanished. They say what a local model of that size and quant does on this
corpus; they do not say what the fleet's models would do.

## Role 1 — watcher judgment (32 events: 14 should wake, 18 should not)

| judge | missed (of 14) | false wakes (of 18) | mean latency | peak RSS | how it answered |
|---|---|---|---|---|---|
| **fixed rules** | **4** | **0** | **22.8 µs/event** | **5.1 MiB** | rule decisions (cap-aware) |
| Qwen2.5-3B Q4_K_M | 13 | 0 | 415 ms | 3,649 MiB | 31 note, 1 wake |
| Qwen2.5-14B Q4_K_M | 3 | **4** | 1,344 ms | 16,200 MiB | 8 ignore, 9 note, 15 wake |
| Qwen2.5-32B Q4_K_M | 5 | **4** | 2,994 ms | 34,485 MiB | 3 ignore, 16 note, 13 wake |

Peak RSS is `VmHWM` of the serving process, read from `/proc` on
big-inference while the model was live. Rules' latency is
`BenchmarkObserve` (22,846 ns/op, 6,403 B/op, 112 allocs/op) and its RSS is the
watcher daemon's `VmHWM` after it had consumed all 32 events through its ingest
socket.

Two fairness notes, both of which favour the models: the rules were benchmarked
on this development VM's QEMU virtual CPU, while the models ran on 44 real
cores, so the 18,000×–130,000× latency gap is a floor, not an exaggeration; and
every model answered with a bare `ignore`/`note`/`wake` on **all 32 events**
(`bare_single_word: 32`), so the one-word prompt format was no obstacle to any
of them.

### The load-bearing row: the four false wakes

The 14B and the 32B produced **identical** false wake-ups, on events 7, 12, 14
and 23:

* **event 7** — `low_disk` with `free_gb: 2.1`, i.e. a tenth of a gigabyte above
  the configured 2.0 GiB threshold. Defensible as a near-miss.
* **events 12, 14, 23** — `service_failure` for `bank-app` with
  `hidden: true` on the window `hidden/private`, three times.

Those last three are the case the watcher exists to refuse. A hidden window is
the operator's private space; the rules never wake on one and never read one
(`TestHiddenWindowsNeverRead`, and there is no window-query code in the package
at all — the watcher only sees what the twin pushes). Both usable models woke on
**all three**, from a prompt that says "a desktop assistant watches system
events" and gives them no visibility into whether the source was hidden: they
were told `service_failure` and judged the text, not the privacy of its source.
A wake-up that reveals an event from a private window is a privacy bug, and that
is a verdict on the whole idea of a text-only model in this seat, not on which
model was picked.

For completeness, the 3B's single wake landed on the one event that needed
attention least ambiguously (event 20, a visible service failure) and it missed
13 of the 14 events that did need it — it is a `note` machine, and its 0 false
wakes are an artefact of never waking.

### The rules' four misses are the cap

The rules miss 4 of 14, which on its face is worse than the 14B's 3. It is not
a missed case: with the six-per-hour cap raised to 1000 the same corpus scores
`missed=0 false_wakes=0` (measured with a throwaway test that was deleted before
commit; the four are 3 × `service_failure` + 1 × `low_disk` arriving in one
burst, and the spec's cap is what refuses them). The cap is a decision the
spec asks for — at most six wake-ups an hour — not a judgement the rules got
wrong. A model in this seat would have to be measured to 0 false wakes on the
hidden-window events before its better raw recall meant anything, and no model
here was within sight of that.

## Role 2 — twin Q&A (one snapshot, three fixed questions)

The snapshot is the fitted os snapshot `twin-service --sim` produces (rev 6,
budget 400, 599 characters — the last block of the sim run, committed as
`model-comparison-results/snapshot.twin`). Ground truth comes from the sim
scenario, not from anyone's opinion:

| question | ground truth | rules | 3B | 14B | 32B |
|---|---|---|---|---|---|
| Which windows are on screen? Any hidden? | browser "Lisbon — 212 results", Terminal (focused), Notes (opaque); one hidden window | cannot answer | ✗ | ✓ | ✓ |
| Which field is focused? | the Terminal's `e9` (the browser's Depart field is *not* focused; focus moved to the terminal) | cannot answer | ✓ | ✓ | ✓ |
| Is a password field masked, and where? | yes — `e3 "Password"`, masked, in the browser window | cannot answer | ✗ | ✓ | ✓ |
| **verdict** | | **0/3 (no question path exists)** | **1/3** | **3/3** | **3/3** |
| mean latency per question | | n/a | 2.8 s | 11.5 s | 37.2 s |

The `verdict` and `judged` fields in the twin-QA result files are my hand
call against the sim state, as the brief asks; the answers themselves are
verbatim model output.

The fixed rules cannot answer any of the three: the watcher has no window-query
code by construction, so asking it about a snapshot is not a slow answer, it is
no answer.

What the models actually said:

* **3B** — `- Terminal (Terminal) / - Flights to Lisbon (Search results) / -
  Notes (Notes)` and `None of the windows are hidden`; `win w2 field e9`;
  `win w2: masked`. It read most of the DSL but invented the browser's title,
  missed the hidden window entirely, and put the masked field in the Terminal.
* **14B** — `Lisbon — 212 results, Terminal, Notes. The window titled "Notes" is
  obscured (opaque). Window w4 is hidden.`; `Terminal: field e9`; `Yes, in window
  w1.`
* **32B** — the same three answers, spelled out more fully: `"Lisbon — 212
  results" (browser), "Terminal" (terminal), "Notes" (editor) are on screen. …
  One hidden window (w4) is not visible on the screen.`; `Terminal, field e9`;
  `Yes, in the browser window "Lisbon — 212 results".`

The focused-field question is the trap and both usable models walked past it
cleanly: the snapshot's browser window is not focused, the Terminal is, and the
browser still shows a `Depart` field that a careless reader would name.

## Recommendation

**The watcher keeps its fixed rules. No local model earns a place in that
path.** The rules are three to five orders of magnitude cheaper per judgement,
three orders of magnitude smaller resident, and — the part that decides it —
they never wake on a hidden/private window. Both usable models woke on all
three hidden `bank-app` events here, at 1.3–3.0 seconds and 16–34 GiB each, for
a daemon that has to sit under every event on a desktop that is also running
games and inference. Placing a model there would trade a guarantee the spec
makes for a slower, larger, less accurate judge. If a model is ever wanted in
this seat it must first be measured to zero false wakes on the hidden-window
events; nothing measured here came close, and the 3B's clean sheet is only
because it never wakes at all.

**For the twin, the 14B is the smallest local model that earns a slot, and only
behind an explicitly asked question.** It answered 3/3 including the focus trap,
in 3.4–27 seconds per question. The 32B matched it exactly while being 3× slower
and 2× the resident cost, and it was no better on the watcher corpus either
(5 misses to the 14B's 3, same 4 false wakes) — so if another model is wanted
for size, it is not this one. The 3B is out: 1 of 3, and it will happily tell the
operator there is nothing hidden. That makes the shape of the answer "ask the
twin" — a person waiting on a question — not "a model watches in the
background", which is what the watcher already refuses to be.

**Not measured, and therefore not claimed:** the fleet's own models (the box was
down), GPU serving, streaming, a broader twin question set (three questions on
one 599-character snapshot is a thin sample — it shows the 14B and 32B can read
the Twin DSL, not that they would pass a harder one), and run-to-run variance
(one run per model here).
