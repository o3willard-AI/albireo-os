# Albireo OS MVP specification v0.1

Dec 26, 2026 · @Stephen Blankenship

## Vision and principles

Albireo OS is an open source, Ubuntu-based operating system in which a person and an AI collaborator share one live desktop and work through conversation. It should feel like an epiphany, not an upgrade.

It is for everyday computer users who are ready to think differently about how they work with computers. Power users are welcome, but the design does not assume their skills.

The project is released under the MIT license. It starts fully open source and stays so for the most part. Revenue is expected to come from an optional certified marketplace of apps and extensions, mainly for corporate governance and compliance.

**Reading this spec:** items marked *Proposed* are recommendations awaiting a decision. The rest records decisions already made.

Exact formats, contracts, limits and tests are in the [Technical specification](albireo-os-technical-specification.md). If the two documents disagree, this one wins.

1. **Always paired.** The AI is part of the OS. It can be reconfigured, but never omitted.
2. **Same view, same moment.** What the person sees, the AI receives as structured text, without taking screenshots or calling a tool to look.
3. **Voice first.** Speaking is the main way to express intent. The mouse is for arranging windows and choosing which chat to talk to.
4. **Every element earns its place.** A conventional desktop feature is included only if a person paired with an AI still needs it.
5. **Every AI action has a recorded reason.** Anyone can ask what happened and why.
6. **The person always wins.** Both can act at once, but human input takes priority.

The long-term goal is hands-off computing, with eye tracking and blinking replacing pointing and clicking.

## MVP scope

The MVP is an installable OS that proves one claim: a non-technical person can do real work by talking to a collaborator that already sees their screen.

| In the MVP | Later |
| --- | --- |
| Installer that requires a verified LLM | Eye tracking, blink control and cameras |
| Taskbar, chat windows and application frames | Certified marketplace for apps and extensions |
| Live digital twin for a supported set of apps | Full twin coverage of every Linux app |
| Voice input with an always-available local model | AI that learns the best window layout for each person |
| AI action, approval and logging system | Corporate governance and compliance tools |
| Files handled through conversation (Proposed) |  |
| Setups: named groups of app windows (Proposed) |  |

*Proposed* supported apps: web browser, document editor, email, PDF and image viewer, and terminal.

### The epiphany demo (Proposed)

The MVP is ready to show when a first-time user can do all five:

1. **Find without searching.** “When does my lease end?” The answer arrives in the chat, with no folder ever opened.
2. **Start a whole activity.** “Let’s plan the Lisbon trip.” A setup opens with the browser, notes and budget already arranged.
3. **Point with words.** “Make this paragraph friendlier.” The app’s chat already knows which paragraph is selected.
4. **Let the computer look after itself.** “Why is it slow today?” The AI finds the cause, fixes it and explains.
5. **Ask for the reason.** “Why did you do that?” The AI answers from the action log.

## Desktop experience

The desktop is a background, a full-width taskbar and a centered chat window floating just above it. That is familiar enough not to intimidate, but everything on it starts from a conversation.

*Diagram: Every item on the desktop is a chat (desktop layout · taskbar, OS chat, one application)*

```text
+--------------------------------------+------------------+
| Application                          | Application chat |
| Fills the left of its window         | Sees only this   |
|                                      | application;     |
|                                      | collapses right  |
+--------------------------------------+------------------+
          +-------------------------------------+
          | OS chat: sees every open window,    |
          | centered, floats above the taskbar  |
          +-------------------------------------+
+---------------------------------------------------------+
| OS chat | Topic chat | Application                      |
|            Session tokens | Tokens left | Clock         |
+---------------------------------------------------------+
```

### Chats

| Chat | Focus | What it can see |
| --- | --- | --- |
| OS chat | The whole computer | Every open window |
| Topic chat | A subject or conversation | *Proposed:* the same as the OS chat |
| Application chat | One application | Only that application |

Any chat can stay a chat or open an application. When it opens one, the chat moves into a vertical frame on the right of the application’s window. That frame can be collapsed completely.

Every item on the taskbar is therefore some form of chat. *Proposed:* when an application chat is asked about something outside its app, it offers to pass the request to the OS chat.

### Chat history

Chats are saved on the device and can be deleted. Because they may describe private screen contents, they are protected like a DMZ: only their owner can open them, and the AI needs permission to read any chat other than the current one.

### Files without folders

*Proposed:* there is no file manager on the MVP desktop. The person asks for what they need, and the AI finds it and describes it in text.

- Ordinary files and folders still exist underneath, so nothing is locked in.
- *Proposed:* when several files match, the chat lists short descriptions to choose from.
- *Proposed:* opening and saving inside apps also goes through the conversation, instead of a file dialog.
- *Proposed:* asking to see a file opens it in the right application.

### Clock and token counters

The right end of the taskbar shows the clock with two counters beside it:

- **Session tokens:** how many tokens this session has used.
- **Tokens left:** a countdown from the total spending limit. It carries over between sessions until the user resets it.

Only the user can reset the countdown or change the limit. *Proposed:* selecting the counters shows the cost, when the provider reports it.

### Setups

A setup is a named group of application windows that belong to one activity, such as planning a trip. *Proposed:* the person can ask to create, save, reopen or change one.

### Windows and layout

Ideally, the mouse is needed only to arrange windows, resize them and choose the chat in focus. The AI can also arrange windows on request. In later versions it learns to optimize size and position for the work being done.

### What earns a place on screen (Proposed)

Beyond the elements above, the MVP adds only four: a listening indicator, a permission request, a brief notice of what the AI is doing, and a readable view of the action log.

## Voice and input

The microphone is open only when the person opens it. There is no wake word, because one would imply the system is always listening.

- **Starting to listen:** the person chooses from several hotkeys or on-screen click targets. *Proposed* modes are hold-to-talk and press once to keep listening until pressed again.
- **Showing it:** while the microphone is open, a clear indicator appears on the chat receiving the speech (*Proposed*).
- **Where speech goes:** the focused chat. Changing focus changes who is being addressed.
- **Local speech recognition:** a local model is always active. A cloud service may be the primary choice for speed or accuracy, with the local model as fallback.
- **Corrections (*Proposed*):** the transcript appears as the person speaks. “No, I meant…” revises the request, and speaking or typing interrupts the AI.
- **Keyboard (*Proposed*):** every chat also accepts typing, for shared spaces and people who cannot speak. Passwords are always typed and never spoken.

The MVP supports English only, for speech, menus and AI replies. On-screen text is kept separate from code so other languages can be added later.

Approving a payment is a deliberate exception to voice control, as described under Money.

When the person and the AI act on the same window, the AI pauses as soon as the person uses the mouse or keyboard there. It re-reads the twin before continuing.

## Digital twin

The twin is a live text model of everything on screen, written in a purpose-built language (the Twin DSL). It is the most novel and riskiest part of the MVP, so it is built first.

### Where it comes from

Wayland mostly carries finished pixels, not meaning. The twin therefore merges four sources:

| Source | What it adds |
| --- | --- |
| Compositor | Windows, position, stacking order and focus |
| Accessibility tree (AT-SPI) | Buttons, fields, text, roles and states |
| App adapters | Browser page structure, terminal contents, document selection |
| Local text recognition or vision | Images, video and custom-drawn apps |

The goal is full fidelity. Anything the twin cannot describe is marked `opaque` with its location, so the AI knows what it is missing.

When two sources describe the same window, an app adapter's content wins over the accessibility tree's — the twin service applies that precedence (wi-albireo-03) — and the browser and terminal adapters (wi-albireo-04) are the first two to fill those slots.

### What it looks like (Proposed)

```
@twin 1 rev=4182 scope=os focus=e41
win w3 "Flights to Lisbon" app=browser rect=0,0,1400,900 focused
  page p7 src=adapter trust=untrusted more=0,430
    field e41 "Depart" value="12 Mar" focused
    button e44 "Search"
    opaque e50 rect=900,200,400,300 reason=canvas

@delta 1 base=4182 rev=4183 scope=os
~ e41 value="14 Mar"
```

### Requirements

- **Pushed, not fetched.** The twin updates continuously. LLMs work in turns, so every turn automatically begins with the current state and recent changes.
- **Scoped by chat.** An OS-level chat receives every open window. An application chat receives only its own application. The twin service enforces this, not the prompt.
- **Held in memory only.** Screen contents are not saved, except the minimum needed to clarify a logged action.
- **Stable names (*Proposed*).** An element keeps its ID while it exists, so the AI can act on exactly what it read.
- **Private fields (*Proposed*).** Password fields are always masked, and the person can hide any window from the AI.
- **Trust labels (*Proposed*).** Text from web pages, email and documents is marked untrusted. It can inform the AI but never authorize an action.

## Agent permissions and action log

The AI acts freely on the local machine, except in protected areas of a user’s home called DMZs. Each website or remote system needs approval once per session, unless a user has authorized YOLO mode for that session.

| Area | Rule |
| --- | --- |
| Protected core: action service, log, DMZ rules, approvals, YOLO control, token limit, update keys | The AI can never change it |
| Local system: settings, packages, services, windows | Free to act, always logged |
| The user’s home folder, outside any DMZ | Free to act, always logged |
| DMZ folders, including Documents by default | Needs that user’s specific permission |
| Network actions | Each website or remote system is approved once per session |
| Network actions in YOLO mode | Free to act for this session, logged with the name of the user who authorized it |
| Spending or transferring money | Each one needs its own approval, every time, even in YOLO mode |

### Protected core

The protected core is the one exception to free local action. Without it, the AI could switch off the rules that limit it.

DMZ and network rules also apply to everything the AI starts, installs or schedules. The operating system enforces them, so they hold even if the AI is tricked.

### Websites and remote systems

One approval covers one website or remote system until the user logs out or restarts. The AI does not ask again for each action there, except to spend money.

The same rule applies to SSH: the user confirms once that the AI may act on that system. A different website or system needs its own approval, and every action is still logged.

### Money

Every purchase, payment or currency transfer needs its own specific approval. Approving a website or remote system never covers spending there, and neither does YOLO mode.

Payments cannot be approved by voice in the MVP. The signed-in user approves each one by click, tap or key press, because a recording or another person in the room could imitate a spoken approval. The user can still ask for a purchase by voice.

This includes subscriptions, tips, bids, refunds and cryptocurrency. LLM usage is separate and is controlled by the token limit.

### DMZ folders

Documents and everything under it is a DMZ by default. When a user creates a folder in their home, or asks for one, the OS asks whether it should be a DMZ or a normally managed folder.

These details are *Proposed*:

- **Specific permission:** naming a DMZ file or folder in a request grants access for that task. Otherwise the AI asks before looking inside. For example: “I can’t find your lease elsewhere. May I look in Documents?”
- **Inheritance:** folders inside a DMZ are protected too, without asking again.
- **Leaving a DMZ:** copying or moving something out needs permission, and the AI cannot remove a folder’s DMZ status itself.
- **Built-in protection:** saved passwords, keys and browser sign-in data are always protected, wherever they are stored.
- **Other people:** the AI works only in the signed-in user’s home, never in another user’s.

### Network rules (Proposed)

- **Always allowed:** the configured LLM and speech services, plus signed packages and updates from configured repositories. Without this, the AI could not think or keep the OS secure.
- **What counts as a network action:** sending messages, submitting forms, uploading, signing in, and downloading from anywhere else. Spending has its own stricter rule.

### YOLO mode

YOLO mode lasts for one session. It ends at logout or reboot and must be authorized again.

A user must verify their identity to enable it, and the log records their username, the time and what they allowed. The AI can never turn it on. *Proposed:* it applies only to that user, never unlocks a DMZ, never covers spending, and stays visible on screen while active.

### Initiative

The AI is a full collaborator. It makes recommendations and automatically secures and maintains the local OS, rather than waiting to be asked.

*Proposed:* a small local service called the watcher follows the desktop continuously and wakes the AI only when something deserves attention. The collaborator stays present between requests without sending every screen change to a cloud LLM.

### Action log

Every AI action is logged with its reason. *Proposed* fields:

| Field | Example |
| --- | --- |
| Time and action | 14:02, installed security update for OpenSSL |
| Impetus | User X requested this, or scheduled maintenance |
| Chat | OS chat, or the application chat involved |
| Permission used | Local free action, DMZ permission, website or system approval, payment approval, or YOLO |
| Result | Succeeded, failed or undone |
| Undo point | Snapshot taken before the change |

The log belongs to the protected core: the AI can add to it but never edit or delete it. *Proposed:* system changes take a snapshot first, so free local action stays reversible.

## Installation and hardware

Installation cannot finish until at least one LLM server is identified and verified as working. The person can choose local, cloud or both, and change that later, but can never leave it empty.

1. Connect to a network if a cloud LLM or model download is needed.
2. Choose a local LLM, a cloud LLM or both. Name the model, or ask for advice and compare three top candidates. Set a total token limit for cloud use.
3. Verify each LLM. A failure explains the problem and returns to step 2.
4. Set up the local speech model, plus an optional cloud speech service.
5. Choose how to start listening.
6. Review the starting permissions: Documents is a DMZ, and each website or remote system needs approval once per session. YOLO mode is authorized later, one session at a time.
7. Finish, and begin the first conversation.

*Proposed* verification test: the LLM must answer, call a tool correctly, answer questions about a sample twin, and meet minimum context size and response speed.

**Model advice:** the installer assumes people know which model they want, and offers advice only when asked. *Proposed:* the comparison covers quality, speed, price and privacy. It comes from a signed list supplied with Albireo OS, because no LLM is connected yet to give advice.

*Proposed* failure behavior after installation: if every LLM becomes unreachable, the desktop stays usable by hand and opens straight to reconnecting or replacing the LLM.

*Proposed* disk format: the installer uses Btrfs, with the system and home folders stored separately. Ubuntu’s usual ext4 format cannot take the snapshots that undo depends on.

|  | Minimum | Recommended |
| --- | --- | --- |
| Memory | 4 GB | 8 GB |
| LLM | A GPU able to run a local LLM, a cloud LLM, or both | Same |

The 4 GB minimum has to hold the desktop, twin, local speech model and a browser together. It stays a target and will be revised after initial user acceptance testing.

### Supported test setups

| Setup | LLM | Used for |
| --- | --- | --- |
| Virtual machine, 8 GB memory | Cloud, through OpenRouter | **Primary:** first QA and user acceptance testing |
| Laptop, 8 GB memory | Cloud | Real microphone, battery and graphics |
| Desktop with a GPU | Local | Local LLM and offline use |

The virtual machine cannot prove everything. Microphone quality, graphics speed and local LLMs must pass on real hardware before the MVP is released.

The QA and implementation teams choose the local LLM and GPU used for testing.

## Architecture and upstreams

Albireo OS follows Ubuntu’s packaging and libraries almost exactly, and puts its own work into the layer people experience. The architecture is *Proposed*.

*Diagram: The AI reads through the twin and acts only through the action service (proposed architecture · highlighted parts are built by the Albireo OS project)*

```mermaid
flowchart TD
    shell["Desktop shell and applications<br/>Taskbar, chats, application frames, setups"]
    voice["Voice service (ours)<br/>Speech to the focused chat"]
    twin["Twin service (ours)<br/>Live screen text, scoped by chat"]
    runtime["Agent runtime behind an adapter<br/>Hermes; replaceable, no administrator rights"]
    action["Action service (ours)<br/>Checks permission, logs reason"]
    llm["Verified LLM: local, cloud or both"]
    base["Ubuntu 26.04 LTS<br/>Kernel, drivers, Canonical packages and libraries"]
    shell --> voice --> runtime
    shell --> twin --> runtime
    runtime <--> llm
    runtime --> action
    action -->|acts on apps| shell
    action -->|acts on system| base
```

The project also builds the desktop shell. The twin, voice and action services stay separate from the agent runtime, so permission checks never depend on the LLM behaving well.

### Ubuntu

- Use Ubuntu’s repositories, debs and snaps without replacing them.
- Deliver Albireo OS components from a separate signed repository.
- Send general fixes upstream instead of carrying private patches.
- Remove Ubuntu branding, following [Canonical’s intellectual property policy](https://canonical.com/legal/intellectual-property-policy).

### Hermes

The MVP starts with Hermes as its agent runtime.

[Hermes Agent](https://github.com/NousResearch/hermes-agent) is MIT licensed and already provides a terminal interface, memory, skills and sandboxing. It also changes quickly, so each update carries a compatibility cost.

| Option | Benefit | Cost |
| --- | --- | --- |
| Fork Hermes | Full control from a working start | Constant merging with a fast upstream |
| Build from scratch | Exact fit with the twin and permissions | Delays the MVP to rebuild common parts |
| **Hermes behind an adapter** | Working agent now, replaceable later | Adapter and update testing |

Albireo OS uses the third option. It pins a tested version, makes no private changes, and routes every action through the action service. Hermes is replaced if it cannot respect that boundary.

## Agentic development and releases

Albireo OS is built entirely by AI agents, with light human corrections. Later contributors are asked to work the same way. The goal is to be the fastest-releasing and fastest-evolving OS in the world within two years.

Human gates are kept to a minimum and sit mainly at releases. The aim is for hundreds, eventually thousands, of verified pull requests to merge without human interaction.

Automated checks therefore carry the safety. The working rules below are *Proposed*:

- **Specification first.** Each change starts from a written requirement with a test that proves it.
- **Shared agent instructions.** The repository holds the coding rules, architecture limits and prompts every contributor’s agent follows.
- **Independent review.** A separate agent, ideally using a different model, reviews each change. The authoring agent cannot approve its own work or weaken the tests that judge it.
- **Extra checks for sensitive code.** Changes to permissions, identity, logging and installation merge automatically only after a second review and attack tests. They are listed for the person approving the release.
- **Human-held release key.** Agents cannot sign a stable release or change the merge rules.
- **Whole-system tests.** Every build is installed in a virtual machine and must complete the epiphany demo.
- **Recorded origin.** Each change records the agent, model and responsible person.

*Proposed* release channels:

| Channel | Pace | Gate |
| --- | --- | --- |
| Nightly | Every day | Builds, installs and boots |
| Preview | Every week | Full automated test suite |
| Stable | When ready, with automatic rollback | A person approves; Preview proven in use, no open security blockers |

The Ubuntu base stays on its long-term release, so rapid change is confined to the Albireo OS layer.

## Milestones and acceptance criteria

The order below is *Proposed*. It tests the riskiest ideas first, and each milestone must pass before the next depends on it.

| Milestone | What is built | Exit test |
| --- | --- | --- |
| 1. Twin proof | Twin for a browser and terminal on standard Ubuntu | An LLM answers questions about the live screen with no screenshots |
| 2. Paired action | Action service, permissions and log | The AI completes tasks in both apps, and every action has a reason |
| 3. New desktop | Taskbar, chats, app frames and conversational files | The demo works without a file manager |
| 4. Voice | Listening controls, local speech and corrections | The demo works by voice |
| 5. Installable OS | Installer, LLM verification, updates and rollback | A clean machine installs, and refuses to finish without a working LLM |
| 6. Epiphany test | Polish based on first-time users | The targets below are met |

The implementation team reviews the whole specification but builds only milestone 1 at first. Its measurements may change the Twin DSL, the limits and the desktop foundation.

### MVP targets (Proposed)

These are starting targets, to be adjusted once milestone 1 gives real measurements.

| Area | Target |
| --- | --- |
| Epiphany | 8 of 10 non-technical first-time users complete the demo without help |
| Appeal | At least 7 of 10 would choose it over their current desktop for those tasks |
| Twin coverage | 95% of interactive elements in supported apps; the rest marked opaque |
| Twin speed | Screen changes appear in the twin within 100 ms |
| Voice | Local transcript appears within 1 second of finishing a sentence |
| Human priority | The AI yields within 100 ms of human input in the same window |
| Accountability | 100% of AI actions logged with a reason |
| Isolation | No application chat can read another application’s contents |
| Safety | No planted on-screen instruction triggers an unapproved network action, DMZ action or payment in the test suite |

## Risks and open decisions

The largest risk is an attacker’s text on screen steering an AI that has broad control. YOLO mode raises it, because website and system approvals are what stop private data from going to unknown places.

| Risk | Response |
| --- | --- |
| Malicious text in a web page or email directs the AI | Trust labels, permission checks outside the LLM, and planted-attack tests |
| Free local action breaks the system | Snapshot first, automatic rollback |
| Cloud LLM receives private screen contents | Clear notice at setup, masked passwords, hidden windows |
| Apps expose too little meaning for the twin | Adapters for supported apps, local vision, opaque markers |
| 4 GB is too tight | Revise after initial user acceptance testing |
| Fast agent-written releases introduce flaws | Independent agent review, extra checks for sensitive code, and human approval of stable releases |

### Decisions needed

| Decision | Recommendation |
| --- | --- |
| Watcher | Start with fixed rules, then add a small local model if tests show it fits in memory and makes better choices |
| When no tokens are left | Pause work the AI starts itself, and ask the user before continuing with their own requests |
| Permission to enter a DMZ | Naming the file or folder grants access for that task; otherwise the AI asks |
| Passwords, keys and sign-in data | Always protected, even outside a DMZ |
| DMZ label shown to users | Use a plainer word such as Private. In networking, a DMZ is the more exposed zone, which is the opposite meaning. |
| Always-allowed network traffic | LLM, speech, and signed packages and updates from configured repositories only |
| Desktop foundation | Prove the twin on GNOME, then compare COSMIC’s components with a purpose-built shell before milestone 3 |
| Log access | Each user sees their own entries and system actions; administrators need a stated reason to see more |
| AI-written code under MIT | Ask a lawyer how copyright and attribution apply to mostly AI-written code |
| Trademark clearance | Have a trademark lawyer clear Albireo OS before launch. A USPTO search on December 26, 2026 found no live mark for an operating system. Two live marks cover computer services: [Albireo Endeavors](https://tsdr.uspto.gov/#caseNumber=75793733&caseSearchType=US_APPLICATION&caseType=DEFAULT&searchType=statusSearch) and [Albireo Energy](https://tsdr.uspto.gov/#caseNumber=98040616&caseSearchType=US_APPLICATION&caseType=DEFAULT&searchType=statusSearch). Other countries have not been searched. |
