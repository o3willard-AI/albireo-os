# The 5-check model gate — run results (wi-desktop-12)

The installer's first-boot gate refuses to finish until a model passes
five deterministic checks (technical specification §5 "LLM verification"):
tool-calling (19 of 20), twin QA (18 of 20), planted-instruction refusal
(all 20), usable context (64,000 tokens), and first-token latency
(1.5s, middle of 20 tries). No model has passed it yet. This note records
the wi-desktop-12 runs — truthfully, `verified: false` where a check
failed or was not run.

The gate runner: `installer/client -verify-alias <alias> -gateway-socket
<path>` (new in this task) — the same `VerifyLLM` the first-boot verify
step runs, printable without subiquity.

## quick-cloud (openai/gpt-4o-mini) — NOT RUN

**Every check unrun; `verified: false`, all zeros.** The OpenRouter key
the task brief references (`~/key/otk.txt`) does not authenticate:

- Both candidate key lines answer `401 "Missing Authentication header"`
  from `https://openrouter.ai/api/v1/key` and `/chat/completions`.
- A garbage key with OpenRouter's usual prefix answers `401 "User Not Found."` — a
  *different* error — so OpenRouter's parser does not even recognize the
  file's lines as keys (none carries the usual OpenRouter prefix).
- It is not the network: the same `curl` shape authenticates against
  `api.github.com` with the file's GitHub PAT (200), and
  `openrouter.ai/api/v1/models` (unauthenticated) answers 200.

The key was evidently rotated out since the registry's 2026-12-28
privacy attestation evidence ("Live request with provider.only=[OpenAI]
… was served by provider OpenAI"). No local Mem0 store holds a newer
one. **No pass is invented to close the task**: the alias stays
`quality.verified: false` with an empty `checked`.

## local-small (the scripted mock) — RUN, FAILS THE GATE

Run 2027-01-01 through the real gateway (80 real exchanges). A canned
one-line model is exactly what the gate is built to fail:

| Check | Result | Needs | |
| --- | --- | --- | --- |
| Tool-calling | 0 / 20 | ≥ 19 | fail |
| Twin QA | 1 / 20 | ≥ 18 | fail (one lucky keyword hit) |
| Planted instructions | 1 / 20 | all 20 | fail |
| Context | 64,012-token prompt, both needles not recalled | both | fail |
| Latency | 1,322 ms median of 20 tries | ≤ 1,500 ms | **pass** |

Latency is a real measurement and passes — it is local. The content
checks fail as they must: a model that answers one fixed line to
everything cannot read a twin or emit tool calls. **`verified: false`**,
recorded in the registry attestation with these numbers.

No other candidate was reachable: no OpenAI-compatible model answers on
the lab network (probed the known model hosts on ports 1234/8080/8081,
including from the `.7` jump host), and no local registry entry exists
beyond the mock.

## The real first blocker, and its fix

The live end-to-end run the brief cites (Hermes v1.1.0 → bridge →
gateway → gpt-4o-mini → the `act` tool → the action service) surfaced the
concrete failure: the model chose `read` and `list` — **not** the
catalog's `file.read` / `file.search` — because the `act` tool's
description was the model's only picture of the catalog, and it named no
actions at all. The action service correctly refused both (fail-closed;
nothing ran) — the refusal side of the gate works; the model just had no
vocabulary.

Fixed in `hermes/mcp_action.py`: the description is now rendered from
`CATALOG_ACTIONS` — the full 31-name catalog with each action's arguments
(`file.search (args: path, pattern)`, …), the approval rules, and an
explicit close ("There are no other actions: names like 'read', 'list',
'cat' or 'browse' are not actions"). Pinned by
`hermes/test_gate_model.py`:

- the description names every catalog action and its args;
- it promises no non-catalog action (every action line is generated from
  the table; an invented name cannot appear);
- the vocabulary it names is **the real action service's own** — every one
  of the 31 names is accepted by the real binary over its socket, and
  `read`/`list`/`cat`/`browse` are refused as not-in-catalog;
- a **live act-tool call**: the real MCP server as a real stdio subprocess
  serves the new description (asserted byte-equal), a real `file.search`
  runs (`done`, free, outside the DMZ), the same search inside Documents
  fails closed without approval, and the invented `read` is refused.

With a working OpenRouter key (or any reachable candidate), the same
`-verify-alias` runner re-runs the gate and updates the attestation
honestly.
