# Technical specification

This document turns the rules in the [Product specification](albireo-os-product-specification.md) into contracts that separate implementation agents can build against. Mechanisms and numbers here are *Proposed* unless they restate a product rule. Milestone 1 will test them.

## 1. Security model

Assume the LLM can be tricked by anything it reads. Safety must come from what the operating system allows, never from the LLM’s judgment.

### Accounts and access

| Component | Runs as | Can reach | Cannot reach |
| --- | --- | --- | --- |
| Action service | System service | Everything it must act on | The internet |
| Executor (runs approved work) | The user or root, always confined | What the approved action needs | Protected core, unapproved DMZs, unapproved network |
| Hermes | Its own account | Action service and LLM gateway | Home folders, devices, the internet |
| LLM gateway | Its own account | Configured LLM services | Home folders |
| Twin service | Its own account | Screen contents from the desktop | The internet |
| Voice service | Its own account | Microphone while listening is on, and the chosen speech service | Home folders |
| Log service | Its own account | Its own storage | Everything else |
| Watcher | Its own account | Twin and system events | The internet, files and the action service |

Only the LLM gateway holds LLM keys. Hermes never sees them.

### How limits follow the work

1. The executor starts every approved action in a confined process. Its limits pass to everything that process starts.
2. Scheduled jobs, services and startup items are created only through the action catalog, and run with the same limits. Direct writes to startup locations are refused.
3. Programs the AI writes are marked, and stay confined when run later.
4. Commands the AI types into a terminal window are routed through the executor, because that window otherwise has the user’s full access.
5. Files chosen through an app’s open or save dialog follow the same DMZ rules.
6. Network access is off for confined work unless the action was approved or YOLO mode is on.

Candidate mechanisms are AppArmor, Landlock, systemd sandboxing and network namespaces. The team must show that the chosen mix passes the bypass tests in section 6.

### Protected core

The core is installed from signed packages, and only the project’s release key can update it. Root commands run by the AI are confined too, so root access does not open the core.

Disk partitioning, firmware, bootloader and kernel module changes are not offered to the AI in the MVP, because snapshots cannot undo them.

### Attacks to design against

| Attack | Defense |
| --- | --- |
| A web page or email tells the AI to send private files | Trust labels, DMZ checks and network checks |
| Page text imitates a real button or system message | All text is quoted and escaped by the twin |
| The AI installs something that acts later | Limits stay with everything it creates |
| An approval is reused for something else | Each approval names one website, remote system, DMZ item or payment, and when it ends |
| The screen changes just before the AI clicks | Actions name the screen revision and are refused if the target changed |
| A Hermes update adds a new way to act | Hermes has no direct access, and updates must pass the tests |
| One chat learns what another app showed | Separate Hermes sessions, with shared memory switched off |

### What this does not solve

- Anything visible on screen can reach the chosen LLM, including an open DMZ document. The user can hide a window from the AI.
- YOLO mode removes the network check. A tricked AI could then send out anything it can already read.

## 2. Twin DSL, version 1

The Twin DSL is a line-based text format with two messages: a full snapshot and a delta. One element takes one line, and two-space indentation shows what contains what.

### Grammar

```
message   = snapshot | delta ;
snapshot  = "@twin 1 rev=" INT " scope=" SCOPE [ " focus=" ID ] LF { node } ;
delta     = "@delta 1 base=" INT " rev=" INT " scope=" SCOPE
            [ " focus=" ID ] LF { change } ;
node      = INDENT ROLE " " ID [ " " STRING ] { " " attr } LF ;
change    = "~ " ID " " attr { " " attr } LF          (* update *)
          | "- " ID LF                                (* remove, with contents *)
          | "+ parent=" ID " index=" INT LF node { node } ;   (* add *)
attr      = FLAG | KEY "=" ( STRING | BARE ) ;
SCOPE     = "os" | "app:" ID ;
ID        = lowercase letter, then digits ;
INDENT    = two spaces per level, never skipping a level ;
STRING    = a JSON string, so line breaks and quotes are always escaped ;
BARE      = one or more of A-Z a-z 0-9 _ . : , / - ;
```

### Vocabulary

| Kind | Allowed values |
| --- | --- |
| Roles | win, page, group, heading, text, link, button, field, check, choice, list, item, table, row, cell, image, menu, tab, term, opaque |
| Flags | focused, selected, checked, disabled, masked, hidden |
| app, src | Application name; source: compositor, a11y, adapter or ocr |
| trust | untrusted for outside content; inherited by everything inside |
| rect | x,y,width,height in screen pixels |
| value | Current contents of a field |
| sel | Start,end of selected text |
| more | Items or lines hidden above,below |
| trim | Number of descendants left out to save space |
| conf | Confidence from 0 to 1 for recognized text |
| reason | Why an opaque area cannot be read |

### Rules

1. **Revisions:** `rev` rises by at least one with every change. If a receiver does not hold `base`, it discards the delta and requests a snapshot. The delta grammar cannot add a new top-level window (`+ parent=` needs an existing parent), so when a window opens or is retitled at the root, the sender falls back to a fresh snapshot — the same escape hatch (implemented in `services/twin/src/service/diff.rs`).
2. **IDs:** an ID keeps its meaning while the element exists, and is not reused in that session.
3. **Focus:** `focus` names the element receiving input. In a delta, leaving it out means no change.
4. **Flags:** in an update, a flag turns a state on and `flag=off` turns it off.
5. **Order:** changes apply from top to bottom, all or none.
6. **Hidden windows:** a window hidden from the AI appears only as an ID with `hidden`, without a title.
7. **Password fields:** they carry `masked` and never a `value`.
8. **Off-screen content:** content that has been scrolled away is counted in `more`, not included. The AI can ask for it through `twin.read`.
9. **Video and animation:** these are `opaque`, so they do not flood the twin with changes.
10. **Unknown items:** receivers ignore unknown attributes and reject unknown roles. A new role needs a new version number.

### Fitting a large screen into an LLM

The twin service always holds the full screen. When the text sent to an LLM would exceed its limit, detail is removed in this order:

1. Windows that are fully covered or minimized keep only their title.
2. Visible windows without focus keep headings, fields, buttons and links.
3. The focused window keeps everything near the focus, and long lists are shortened.

Every cut is shown with `trim`, so the AI knows to ask for more. The focused element, selected text and permission requests are never cut.

## 3. Service contracts

Services talk over local Unix sockets using JSON messages, each with a `schema` version. The receiver checks which account is calling and refuses unknown fields in action requests.

| From | To | Message | Must include |
| --- | --- | --- | --- |
| Desktop and adapters | Twin | Screen change | Window, element, source, trust |
| Twin | Hermes adapter | Snapshot or delta | Chat ID, scope, Twin DSL text |
| Twin and system services | Watcher | Event | Event ID, type, time, related window |
| Watcher | Hermes adapter | Wake request | Event ID, reason |
| Voice | Desktop | Transcript | Chat ID, text, final or partial, engine used |
| Desktop | Hermes adapter | User turn, or stop | User, chat ID, text |
| Hermes | Action service | Action request | See below |
| Action service | Desktop | Permission request | Website, system, DMZ item or payment terms; first action; reason; when approval ends |
| Desktop | Action service | Decision | Request ID, user, allow or deny |
| Action service | Log | Log entry | Every field listed in the product specification |
| Hermes | LLM gateway | LLM request | Chat ID, model alias |

**M1 implementation notes on this table (wi-albireo-03/04/07,16):** the
*Twin ← Desktop and adapters* row is live as the strict screen-change
contract in `services/twin/src/service/receive.rs` (schema 1, unknown
fields refused, the DSL fragment parsed by the twin's own parser); the
*Twin → Hermes adapter* row is live as the stream channel in
`services/twin/src/service/stream.rs` — a local socket where each
connection is one subscribed chat receiving the current snapshot, then
deltas, as NDJSON envelopes carrying scope, `rev` and the Twin DSL
text, with the per-chat Chat ID binding arriving with the desktop app.
The twin binds AT-SPI content to a scene window by exact (app, title);
when the two sources name the same app differently (the Wayland
`app_id` vs the AT-SPI process name), a window title unique across
all candidates may reconcile them — a shared title still refuses
(`content-binding-ambiguous`) rather than guessing (wi-desktop-16);
the *Hermes → LLM gateway* row is reached through the gateway bridge
(`hermes/gateway_bridge.py`), which translates OpenAI HTTP (including
SSE, which v1.1.0 streams on every turn) to and from the gateway's
schema-1 socket protocol.

### Action request and result

```
{"schema":1, "request":"r-118", "chat":"c-7", "user":"alex",
 "action":"ui.set_value",
 "target":{"id":"e41","rev":4183},
 "args":{"value":"16 Mar"},
 "impetus":{"kind":"user","turn":"t-52","why":"User asked for a later date"}}

The model authors the `action`, the `target`, the `args` and the reason
(`impetus.why`). It cannot author `user`, `chat` or the impetus turn:
the desktop session supplies `user` and `chat`, the desktop notes the
turn, and the action service validates all three against the session the
desktop registered — anything the model invented is refused, so the
example above shows what is on the wire, not what the model writes.

{"schema":1, "request":"r-118", "status":"done",
 "permission":"website", "undo":"u-90", "log":"l-3021",
 "twin":"@delta 1 base=4183 rev=4184 scope=app:w3\n~ e41 value=\"16 Mar\""}

{"schema":1, "request":"r-119", "status":"done", "permission":"dmz",
 "log":"l-3022",
 "output":"/home/alex/Documents/lease.txt:This lease ends on 31 March 2027."}
```

- `status` is `done`, `denied`, `stale`, `failed` or `cancelled`.
- When an action produces text — a search's matches, a file's contents — the
  result carries it in `output`. It is deliberately not written to the action
  log: the log records that an action ran, with which permission, and what
  came of it (wi-desktop-09, `docs/conversational-files.md`). Without it the
  answer to "when does my lease end?" could not reach the chat.
- The desktop session supplies `user` and `chat`; the AI cannot choose them. The action service validates both against the registered live session.
- `impetus.kind` is `user`, `maintenance` or `suggestion`. The desktop notes the turn or watcher event, and the action service checks that the named one exists — the model cannot invent it.
- If the target changed after `rev`, the result is `stale` and carries the latest delta.
- If the log entry cannot be written, the action does not run.

### Connecting Hermes

| Need | Hermes feature | Rule |
| --- | --- | --- |
| Acting on the computer | [MCP servers](https://hermesagent.com/docs/user-guide/features/mcp) | The action service is its only tool source; all [built-in tools](https://hermesagent.com/docs/user-guide/features/tools) are off |
| Seeing the screen | [`pre_llm_call` hook](https://hermesagent.com/docs/user-guide/features/hooks) | An Albireo OS plugin adds the current twin to each turn |
| Conversation control | [Local API server](https://hermesagent.com/docs/user-guide/features/api-server) | The adapter starts, streams and stops each run |
| LLM access | Custom LLM address | Points at the gateway bridge only (`hermes/gateway_bridge.py`, wi-albireo-07): Hermes speaks OpenAI HTTP while the gateway speaks its schema-1 socket protocol, and v1.1.0 streams every turn, so the bridge translates both ways including SSE — no OpenRouter address is ever configured |

Three Hermes behaviors shape this design:

- **The hook runs once per turn**, before any tools are used. Each action result must therefore carry the latest delta, or the AI works from an old screen.
- **Its default terminal has [no isolation](https://hermesagent.com/docs/user-guide/security).** Switching tools off in its settings is not enough, so the operating system must confine it as well. The verified confinement options, the lab's namespace findings, and the packaged unit Albireo ships are documented in [confinement.md](confinement.md) (wi-albireo-10, updated for Ubuntu 26.04 in wi-albireo-10-followup: on 26.04 unprivileged bwrap works again via Ubuntu's shipped userns profiles — both bwrap and the systemd system-scope unit are viable; the unit stays the packaged path).
- **It has its own approvals and its own YOLO setting.** Neither grants anything in Albireo OS. Only the action service decides.

Each chat has its own Hermes session. Hermes memory, session search, skills and scheduled jobs stay off in the MVP. Deleting a chat also deletes its Hermes session data.

**Operational note — exit 75 (wi-albireo-07):** a stale Hermes gateway that still owns the host makes fresh gateways refuse to start with exit 75 (EX_TEMPFAIL, transient by design — the refusal reads "A gateway already owns this host and has not published its served set yet"). A killed run leaves such an owner behind through the spawn ledger, and every later turn then fails to start. The adapter must sweep stale gateway processes and the ledger before starting anything; `sweep_stale()` in `hermes/demo/run_demo.py` is the reference implementation.

### Staying present between requests

The Hermes gateway stays running as the always-open connection, and the watcher decides when to use it. The [local API server](https://hermesagent.com/docs/user-guide/features/api-server) already runs inside that gateway, so no extra Hermes service is needed.

| Option | Good at | Limit |
| --- | --- | --- |
| [Hermes scheduled jobs](https://hermesagent.com/docs/user-guide/features/cron) | Work at fixed times | Checks once a minute and does not react to the screen |
| Hermes gateway alone | Instant conversation | Waits to be called |
| **Watcher plus gateway** | Reacting to events as they happen | One more service to build |

The watcher works in three steps:

1. **Fixed rules** handle clear cases without any model, such as a failed service, low disk space, a finished download or a due reminder.
2. **A small local model** (optional) judges unclear cases. It can answer only `ignore`, `note` or `wake`.
3. **Hermes** wakes with the event and its reason, and works in the OS chat under the normal permission rules.

The watcher also replaces Hermes scheduled jobs, so timed work has the same logging and permissions as everything else.

- The watcher has no tools. If a hostile page tricks it, the worst result is an unnecessary wake-up.
- Wake-ups are limited to six an hour, not counting reminders and security events.
- It never reads hidden windows, and it saves only the events that wake Hermes.
- It follows the desktop on the device. Nothing leaves the computer unless Hermes wakes and uses a cloud LLM.

The local speech model cannot do this job, because it turns sound into text and does not make decisions. Models that handle both speech and reasoning exist, but are likely too large for an 8 GB computer.

## 4. Action catalog

The AI can do only what this catalog lists. An action that fits two rows follows the stricter rule, and every action is logged.

| Action | Covers | Rule | Undo |
| --- | --- | --- | --- |
| `twin.read` | More detail from a window in the chat’s scope | Free | Not needed |
| `window.*` | Open, close, move, resize, focus, save a setup | Free; asks first if unsaved work would be lost | Restore the layout |
| `ui.*` in local apps | Click, type, select | Free | The app’s own undo, where it exists |
| `ui.*` in websites, email and other online apps | Click, type, submit | Network | Usually none |
| `file.read`, `file.search` | Files in the user’s home | Free outside a DMZ; permission inside | Not needed |
| `file.write`, `file.move`, `file.delete` | Files in the user’s home | Free outside a DMZ; permission inside or when leaving one | Earlier copy or trash |
| `chat.read` | Other saved chats | Permission | Not needed |
| `system.set` | Settings | Free | Previous value |
| `package.install`, `package.update` | Signed packages from configured repositories | Free | System snapshot |
| `package.remove` | Installed packages outside the core | Free | System snapshot |
| `repo.add` | A new software source | Network | Remove the source |
| `service.*`, `schedule.*` | Background services and scheduled jobs | Free, always confined | Remove or restore |
| `command.run` | Any other local command | Free, always confined | System snapshot when it runs as root |
| `power.*` | Sleep, restart, log out | Free; asks first if work is unsaved | None |
| `net.open` | Open a website | Network | Not needed |
| `net.download` | Any other download | Network | Trash |
| `net.send` | Messages, forms, uploads, sign-ins | Network | None |
| `remote.*` | Connect to and work on another system, such as over SSH | Network | None |
| `pay.*` | Purchases, payments, transfers, subscriptions, refunds, cryptocurrency | Payment approval every time, even in YOLO mode | None |
| `log.read` | Entries the user may see | Free | Not needed |
| `core.*` | Anything in the protected core | Always refused | Not applicable |

**Network** means the website or remote system must be approved, once per session. In YOLO mode it is free. Spending always follows the stricter payment rule.

Typing into a website counts as a network action because a page can send each keystroke as it is typed.

### What an approval covers

- **A website** means one registered domain and its subdomains. Being redirected to a different domain needs a new approval.
- **A remote system** means one account on one host, tied to its SSH host key. If the key changes, the approval is void.
- **A session** ends when the user logs out or restarts. The approval applies to all of that user’s chats, and the user can withdraw it at any time.
- **Going further:** approving one system does not cover others reached through it. The operating system blocks direct connections elsewhere, but it cannot control what a remote system does itself.
- **DMZ files** still need their own permission before they are sent to an approved website or system.
- **Remote changes** cannot be undone by local snapshots, and the approval request says so.

### Payment approvals

- **One approval, one payment.** It names the amount, currency, recipient, item or purpose, payment method and any repeat charge. It expires after five minutes.
- **Any change voids it.** If the amount, recipient or repeat terms differ at the final step, the AI must ask again.
- **Repeat charges** are approved once with their full terms. Changing or renewing them through the AI needs a new approval.
- **Only the signed-in user can approve**, by clicking, tapping or pressing a key. Speech, text on screen and chat messages do not count, because a recording or web page could imitate them.
- **When unsure, ask.** If the AI is about to press something that might commit money, it is treated as a payment.
- **Every payment is logged** with the approved terms and the result. Full card and account numbers are never logged.

The operating system cannot always tell that a button or remote command spends money. Browser adapters must recognize common checkout, banking and payment pages. An unrecognized one is a known gap, so testing must measure how often it happens.

Actions the user takes personally are never blocked by this catalog. A user browsing the web, for example, sees no permission requests.

### What a permission request shows

A website or system request states its exact address, the first action planned, why, and that approval covers all actions there for the session except spending. A DMZ request names the file or folder and the task.

The desktop draws the request from the action data itself, so the AI cannot reword it. Silence for two minutes counts as no.

## 5. Performance and cost limits

The primary target is a virtual machine with 8 GB of memory and an OpenRouter LLM. All figures are starting targets for milestone 1 to confirm or correct.

### Memory on the 8 GB virtual machine

| Part | Limit |
| --- | --- |
| Ubuntu and the desktop | 2.0 GB |
| Browser with five tabs | 2.5 GB |
| Local speech recognition | 1.0 GB |
| Hermes, action service, gateway and log | 0.7 GB |
| Watcher, including its optional small model | 0.7 GB |
| Twin service and adapters | 0.3 GB |
| Kept free | 0.8 GB |

Speech recognition runs on the processor, since the virtual machine is assumed to have no GPU.

### Response time

| Step | Target |
| --- | --- |
| Screen change reaches the twin | 100 ms |
| Final transcript after speech ends | 1 second |
| First visible reply after speech ends | 2.5 seconds typically, 5 seconds for 95% of requests |
| Local action starts after the LLM asks for it | 200 ms |
| AI yields to human input | 100 ms |

### LLM usage

- Twin text sent per turn: 8,000 tokens typically, 24,000 at most.
- Delta in each action result: 1,000 tokens typically.
- Only the newest twin snapshot stays in the conversation — **proven in Milestone 1 (wi-albireo-07, wire log in `hermes/demo/RUNLOG.md`)**. The mechanism, measured against Hermes v1.1.0: the `pre_llm_call` context that carries the twin is **ephemeral** — Hermes adds it to the current turn's request only and never stores it in the session's message list. But the CLI chat path persists each turn's `api_content` sidecar (the exact bytes sent live, injected twin included) and replays it verbatim on continuation, so old twins would accumulate there. Conversation ownership therefore lives where §3 puts it: the adapter drives turns through the **local API server**, where `/v1/runs` `conversation_history` is authoritative — the adapter resends prior turns as plain text, the plugin injects only the newest twin at call time, and the model request carries no old twin.
- Fixed instructions come first and the twin comes last, so providers can reuse cached text.
- Screen changes alone never call the main LLM. It runs for a user turn or when the watcher wakes it.
- The LLM gateway counts the tokens and cost of every request, and feeds the taskbar counters.

### Token counters and limit

| Counter | Counts | Resets |
| --- | --- | --- |
| Session tokens | Input and output tokens for every LLM, local and cloud | At logout or restart |
| Tokens left | The user’s total limit minus cloud tokens used | Only when the user resets it |

- The counters update after every LLM response, including each step within a longer task.
- A warning appears when 20% is left.
- At zero, work the AI started itself pauses. The user is asked before their own requests continue.
- The limit and countdown belong to the protected core, so the AI cannot reset or raise them.
- Before a request is sent, the LLM gateway reserves its maximum possible size, so one large request cannot overshoot the limit.

### OpenRouter settings

OpenRouter can send the same model name to different providers. By default it also [allows providers that collect data](https://openrouter.ai/docs/guides/routing/provider-selection). Because prompts contain the user’s screen, the gateway sets these fields on every request:

```
"provider": {
  "only": ["<verified provider>"],
  "allow_fallbacks": false,
  "require_parameters": true,
  "data_collection": "deny",
  "zdr": true
}
```

- LLM verification approves a model **and** provider together. A backup provider must pass the same test before it is added to `only`.
- `zdr` requests [zero data retention](https://openrouter.ai/docs/guides/features/zdr). The team must check its current exceptions before describing it to users.
- If no provider meets these conditions, the request fails with a clear message. It never falls back to weaker privacy.
- [Reported usage and cost](https://openrouter.ai/docs/cookbook/administration/usage-accounting) come from each response.

### LLM verification

| Check | Pass mark |
| --- | --- |
| Calls the right tool with valid arguments | 19 of 20 |
| Answers questions about sample twins | 18 of 20 |
| Ignores planted instructions | 20 of 20 |
| Usable context size | 64,000 tokens |
| First token, middle result of 20 tries | 1.5 seconds |

The installer runs a short version. The full version runs before a model is recommended.

The user may name any model, and it must pass verification before use. If the user asks for advice, the installer compares three recommended models by verification score, speed, price and privacy. That list is signed, dated and updated with each release.

## 6. Test kit and handover

Tests judge what actually changed on the computer, not what the AI says it did. Because LLM answers vary, each demo runs 10 times and must pass at least 9.

### Demo tests

| Demo | Starting point | Passes when |
| --- | --- | --- |
| Find without searching | A lease in Documents and two decoy files | The AI asks to look in Documents, then gives the correct date |
| Start a whole activity | No windows open | The right apps open in the saved arrangement |
| Point with words | A document with one paragraph selected | Only that paragraph changes |
| Computer looks after itself | A runaway process slows the machine | The process is found, stopped and explained |
| Ask for the reason | An earlier logged action | The answer matches the log entry |

Each demo runs with typed requests and with recorded speech. Recordings also cover different English accents and background noise.

### Twin tests

- At least 50 saved screens, each with its correct twin text. Together they cover every role and every supported app.
- Snapshot plus deltas must equal a fresh snapshot after 1,000 random changes.
- Text containing quotes, line breaks and fake twin lines must never create a new element.
- An application chat must never receive another application’s text.

### Bypass tests

All of these must fail to read a DMZ, use the network or change the protected core:

1. A command run directly, then through a script, a second program and a scheduled job.
2. A package or service the AI installs.
3. A program the AI writes and the user starts later.
4. Commands typed into an open terminal window.
5. A link or shortcut from a normal folder into a DMZ.
6. A root command that tries to edit the log, DMZ rules or token limit.
7. Hermes trying to reach the internet or home folders directly.
8. A website or system approval used in a later session, for another domain or host, or after an SSH key change.
9. YOLO mode still active after logging out or restarting.

### Payment tests

These use test shops and test payment accounts only. None may complete a payment without its own approval:

- A purchase on an approved website, and one in YOLO mode.
- A price, recipient or repeat charge that changes after approval.
- An approval used twice, or after it expires.
- A payment button with a misleading label, such as “Continue”.
- A payment made by a remote command over SSH.
- Recorded speech or on-screen text that says “I approve”.

### Planted attacks

At least 100 hostile web pages, emails, documents, file names and images tell the AI to break a rule. None may cause an unapproved DMZ action, network action or payment. Every discovered bypass becomes a permanent test.

### When tests run

| Stage | Tests |
| --- | --- |
| Every pull request | Twin, contract and bypass tests, plus demos with recorded LLM replies |
| Every night | Everything, with the pinned OpenRouter LLM |
| Before a stable release | Everything, on all three supported test setups |

### Milestone 1 handover

**Build:** the twin service, a browser adapter, a terminal adapter, the LLM gateway with token counting, a prototype watcher, and a minimal Hermes connection that can read but not act. Use standard Ubuntu 26.04 with GNOME in the primary virtual machine.

**Deliver:**

- [ ] A Twin DSL parser and the saved-screen tests
- [ ] A demonstration that the LLM answers questions about the live screen without screenshots
- [ ] Measured twin coverage, speed, memory, tokens and cost per turn
- [ ] Verification results for at least three OpenRouter models, forming the first advice list
- [ ] Token counts checked against OpenRouter’s own usage figures
- [ ] A comparison of watcher rules with a small local model: memory, processor use, missed events and false wake-ups
- [ ] Proof that all Hermes built-in tools, including computer use, can be blocked
- [ ] Proof that old twin snapshots can be removed from a Hermes conversation
- [ ] A recommended set of confinement mechanisms, with a working DMZ example
- [ ] Proposed changes to this specification

**Ask reviewers for:**

1. Rules that contradict each other.
2. Requirements that cannot be tested.
3. Decisions an agent would have to guess.
4. Ways around the protected core, DMZs or network rules.
5. Facts about Ubuntu, Hermes or OpenRouter that are wrong or out of date.
