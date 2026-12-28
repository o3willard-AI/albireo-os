# Albireo OS — agent instructions

Agents building this repository follow these rules. They implement the technical specification, not their own judgment about what the product should do.

## Read first

- `docs/product-specification.md` — what the product is and why. This document **wins** over the technical spec if they disagree.
- `docs/technical-specification.md` — the contracts: the security model, the Twin DSL, service contracts, the action catalog, and the test kit.

## Scope

Build **milestone 1 only** (the "twin proof"): the twin service, a browser adapter, a terminal adapter, the LLM gateway with token counting, a prototype watcher, and a minimal Hermes connection that can read but not act.

Do **not** start the action service, the voice service, the new desktop shell, the installer, or the marketplace — those are later milestones.

## Architecture limits (do not violate)

- **Safety comes from the OS, never from the LLM.** Permission checks, DMZ rules, network rules and logging live in services the LLM cannot reach, never in a prompt.
- **The twin is scoped by chat and enforced by the twin service** — not by a prompt. An application chat never receives another application's contents.
- **The twin is pushed, not fetched, and held in memory only.** Screen contents are not saved except the minimum needed to clarify a logged action.
- **The LLM gateway is the only component that holds LLM keys.** Nothing else sees them.
- **Every AI action is logged with a reason.** In M1 the action path is read-only; still, write code so the log is where reasons will go.
- **Trust labels:** text from web pages, email and documents is untrusted. It can inform the AI but never authorizes an action.

## Languages and layout

- `services/twin` — **Rust**. Performance- and safety-critical (100 ms target, 8 GB budget, safety boundary).
- `services/gateway`, `services/watcher` — **Go**. Simpler services.
- Adapters and the Hermes connection may use the language that best fits the upstream API.
- Services talk over local Unix sockets with JSON messages carrying a `schema` version, exactly as the technical spec's "Service contracts" section defines. Reject unknown fields in action requests.

## Workflow

- **Specification first.** Every change starts from a written requirement with a test that proves it. Put the requirement in the change description.
- **Tests judge what changed on the machine**, not what the AI says it did. Demo tests run 10 times and must pass at least 9.
- **Independent review.** A different agent — ideally a different model — reviews each change. The authoring agent cannot approve its own work or weaken the tests that judge it.
- **No new dependencies without a written reason** in the change description.
- **Forward small fixes upstream** (Ubuntu, Hermes) rather than carrying private patches.
- **Sensitive code** (permissions, identity, logging, installation) merges only after a second review and attack tests.

## Do not

- Do not add a wake word or make the microphone always-on.
- Do not build anything outside milestone 1's scope.
- Do not weaken or bypass the protected core, DMZ rules, network rules, or the action log.
- Do not invent a screenshot-based path to the screen — the twin is structured text.
- Do not commit secrets, keys, or credentials of any kind.
