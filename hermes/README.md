# The Hermes connection (wi-albireo-07 + wi-desktop-07)

Milestone 1 wired Hermes (pinned **v1.1.0**) behind an adapter as a
read-only twin view. Wave 2 (wi-desktop-07) turned that into the real
adapter: **per-chat Hermes sessions**, twin injection **scoped to the
chat**, and the **action service as the only tool source** — every tool
call becomes a schema-1 action request the action service checks and
logs (and the confined executor runs). This directory is the connection:
a plugin, an MCP action server, the adapter, a gateway bridge, and demo
drivers that prove every gate with real processes.

## The pieces

- **`albireo-twin/`** — the Hermes plugin (enabled with
  `hermes plugins enable albireo-twin`, never a hand-edited config):
  - `pre_llm_call` — injects the current twin (newest snapshot + the
    deltas since) from the twin service's §3 stream socket into every
    turn.
  - `pre_tool_call` — vetoes **every** tool call, fail-closed and
    unconditional, computer use included. Defense in depth *behind*
    the settings.
  - A JSONL run log (`ALBIREO_HERMES_LOG`) recording every hook
    invocation — the run-log proof.
- **`gateway_bridge.py`** — the OpenAI-compatible face (including SSE
  streaming, which v1.1.0 prefers on every turn) over the Albireo LLM
  gateway's unix socket. Hermes's `provider: custom` points here and
  nowhere else; the gateway stays the only key holder.
- **`demo/run_demo.py`** — the Milestone-1 end-to-end proof: builds the
  services, boots mock model + gateway + bridge + twin stream, runs real
  Hermes v1.1.0 turns, and judges all five M1 gates from the wire.
- **`demo/mock_model.py`** — the local model the gateway's
  `local-small` alias points at; it logs every request it receives,
  which is exactly what a provider would see. The Wave-2 version also
  answers scripted `tool_calls` so the action path can be proven.
- **`adapter.py`** — the Wave-2 adapter: per-chat Hermes sessions driven
  through the local API server (`session_id: albireo-<chat>`,
  `conversation_history` authoritative, prior turns resent as plain
  text, only the newest twin injected at call time); the chat scope map
  the plugin reads; the turn context the MCP tool reads (the model can
  never choose user, chat or turn — the adapter supplies them, the
  action service refuses anything else); deleting a chat deletes its
  session data and nothing else.
- **`mcp_action.py`** — the action service as Hermes's **only MCP
  server**: one stdio JSON-RPC tool, `act`. The model chooses action,
  arguments and reason; the request is schema-1 to the action service
  with the desktop-supplied user/chat/turn; every exchange is logged
  (the wire proof that every tool call became an action request).
- **`adapter_demo.py`** — the Wave-2 end-to-end proof: the live chain
  (adapter → Hermes → bridge → gateway → mock model, twin scoped per
  chat, act tool → the action service) judged from the wires: the
  per-chat scoped twin, the tool call as a schema-1 action, the action
  delta carried into the next turn, per-chat session deletion, and the
  stale-gateway sweep.
- **`test_adapter.py`** — hermetic unit tests for the adapter pieces
  (chat store, scope map, turn context, the MCP server's request
  building, the plugin's allow-list and scoped handshake, the bridge's
  tool passthrough, the sweep). `python3 hermes/test_adapter.py`.

## How each gate is satisfied (mechanism + proof)

**1. Twin injection.** The plugin drains its stream subscription on
every `pre_llm_call` and returns the newest snapshot plus following
deltas as the turn's context. Proven on the wire: turn 1's model
request contains the `12 Mar` screen, turn 2's the `14 Mar` screen,
both wrapped in `<twin snapshot rev=…>`.

**2. Every built-in tool blocked, computer use included.**
Three layers:
- *Settings*: `agent.disabled_toolsets` in config.yaml lists **all 49
  toolsets** v1.1.0 ships (from `tools/toolsets.py`, `computer_use`
  and `terminal` among them). `disabled_toolsets` is a strict
  end-of-pipeline subtraction, so nothing remains.
- *Plugin*: `pre_tool_call` returns an unconditional
  `{"action": "block"}` — even a future misconfiguration cannot give
  the model a working tool.
- *OS*: Hermes's default terminal has no isolation, so the OS must
  confine the process. The demo runs a full turn under
  `systemd-run --user --property=ProtectSystem=strict` (the packaged
  service mechanism): the turn completes while `/etc` writes are
  refused. **Precision note (wi-albireo-10):** under `--user` the
  mount-namespace directives silently degrade on this box (the user
  manager cannot create mount namespaces without unprivileged userns,
  which Ubuntu's AppArmor restricts), and the `/etc` refusal in this
  demo's log was Unix DAC at work, not ProtectSystem. The verified
  packaged path — a **system-scope** unit with a dedicated account,
  where every directive applies — is documented, with verbatim
  outputs, in [docs/confinement.md](../docs/confinement.md).
Proof: the mock model's request log shows `tools: null` on **every**
request, and the plugin log shows the hooks loaded and invoked.

**3. Old snapshots dropped.** Two v1.1.0 findings shape this:
- `pre_llm_call` context is **ephemeral** — it rides the current
  turn's API request only and is never persisted, so twin text never
  accumulates in a session by itself.
- BUT the CLI chat path persists turn 1's *sidecar* (`api_content` —
  the exact bytes sent live), which includes the injected twin; v1.1.0
  replays that sidecar verbatim on continuation.
So the conversation is owned where §3 puts conversation control: the
**local API server**. `/v1/runs` takes an authoritative
`conversation_history` — the adapter resends prior turns as plain text
(no twin block) and the plugin injects only the newest twin. Proven on
the wire: run 2's turn request carries turn 1's question and reply,
the **newest** twin, and **no** old `12 Mar` twin.

**4. LLM address = gateway only.** `model.base_url` points at the
bridge (`http://127.0.0.1:8977/v1`); the bridge is the only caller of
the gateway socket; the gateway is the only holder of the LLM key.
Proven: every model request in the run arrived via the bridge's log,
and the mock model (the registry's local target) was reached only
through the gateway.

**5. No action path.** Nothing in this connection addresses an action
service (none exists in M1); the plugin blocks all tools; the gateway
answers text only.

## Reproducing

```sh
export PATH="$HOME/tools/go/bin:$HOME/.cargo/bin:$PATH"
python3 hermes/demo/run_demo.py     # → RUNLOG.md + five PASS lines
```

Requires the Hermes v1.1.0 reference checkout (pm-synced) at
`$HERMES_V11_DIR` (default `/tmp/hermes-ref`). The demo uses a scratch
`HERMES_HOME`; a stale gateway from a killed run is swept
automatically (a leftover host-owner makes fresh gateways exit 75 —
EX_TEMPFAIL, transient by design).

The full run log of the passing run is committed alongside this note
as `demo/RUNLOG.md`.
