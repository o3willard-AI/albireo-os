# M1 live demo + measurements — task 08 evidence

Records the Milestone 1 demo and measurements run against the live
desktop, and the full-pipeline capstone that closes the M1 claim.

## The M1 claim

> A non-technical person can do real work by talking to a collaborator
> that already sees their screen — proven by an LLM answering questions
> about a live browser and terminal with no screenshots.

## Environment

- **VM:** `albireo-cloud` (Ubuntu 26.04.1 LTS, GNOME Wayland, 8 GB) —
  the M1 test VM, SSH key auth.
- **Twin service** (Rust) built with `--features live`, running
  `twin-service --live --stream /tmp/twin.sock --poll-interval 2`.
- **LLM gateway** (Go) on `/run/albireo/gateway.sock` — the only holder
  of the LLM key.
- **Bridge** (`hermes/gateway_bridge.py`) on `127.0.0.1:8977/v1` — the
  OpenAI HTTP face Hermes points at.
- **Hermes v1.1.0** (pinned, "The Marquee Release" `064c0c9df2d1`) with
  the `albireo-twin` plugin enabled.

## 1. The live demo — the LLM answers from the twin, no screenshots

Question: **"What apps are on my screen right now?"**

Answer (gpt-4o-mini via OpenRouter, routed only through the
privacy-pinned gateway):

> gnome-shell (Main stage), gnome-initial-setup (Initial Setup),
> org.gnome.Terminal (two instances)

The model read the live GNOME tree as structured text and identified the
actual running apps. **No screenshots anywhere in the path.**

Reliability: **10 of 10 runs** answered correctly (the M1 exit criterion
is at least 9 of 10).

## 2. Measurements

| Quantity | Value |
| --- | --- |
| Twin attach latency | 1.9 s (launch → full tree walk → snapshot) |
| Twin service memory | 6.2 MB max RSS |
| Tree size | 1,842 nodes full · 353 fitted (budget 400) |
| Tokens per turn | ~2,307 (2,250 prompt for the fitted twin + 57 completion) |

## 3. The capstone — the full pipeline in one continuous run

```
live twin ── stream socket ── Hermes plugin ── Hermes ── gateway ── OpenRouter
```

Wire proof (plugin log, `ALBIREO_HERMES_LOG`):

```
{"hook":"twin-stream","event":"connected","path":"/tmp/twin.sock", ...}
{"hook":"pre_llm_call","model":"quick-cloud","context_chars":67273, ...}
```

- The plugin attached to the **live** stream socket.
- `pre_llm_call` injected the live twin (67,273 chars of real GNOME
  tree) as that turn's context.
- The turn ran with **0 tool calls** — the read-only guarantee held:
  `disabled_toolsets` (every toolset, `computer_use` included) plus the
  plugin's fail-closed `pre_tool_call` veto.

The model's answer named the live desktop correctly (GNOME Shell, the
Initial Setup wizard, two Terminal windows), from the twin alone.

## Privacy envelope (held throughout)

- The gateway is the **only** component that holds the LLM key; Hermes
  points only at the bridge, never at OpenRouter.
- The `quick-cloud` pair pins `provider.only=[OpenAI]`,
  `allow_fallbacks=false`, `require_parameters=true`,
  `data_collection=deny`, `zdr=true` — and the gateway refuses to start
  without a complete privacy attestation.

## Notes

- The demo fed the fitted twin into the gateway directly for the
  10-run reliability pass; the capstone run (section 3) exercises the
  full Hermes plugin path with the live twin.
- The `--live --stream` mode was added in PR #13 (`a482cba`) to close
  the gap between the stdout-only `--live` mode and the simulator-only
  `--stream` mode.
