# Conversational files (wi-desktop-09)

The user's things are reachable as chats. There is no folder tree to walk and
no file-manager step anywhere in the path: a document or a folder becomes a
*file thread*, and a question asked in a thread (or in the OS chat) is
answered from the files by the action service, under the normal permission
rules. The exit test is the MVP's first activity: "When does my lease end?"
gets the correct date in the chat, with no folder ever opened.

## The shell: a file thread is a chat (`services/shell/src/chat.rs`)

* `FileThread { path, kind: document|folder, in_dmz }` — the chat's binding to
  one of the user's things. A chat carries at most one (`Chat::file_thread`).
* Only a topic chat accepts a binding: the OS chat keeps its own meaning (it
  reaches *every* file), and an application chat stays inside its app.
  `Chat::file_scope()` is therefore `item` for a bound thread, `all` for the
  OS chat, `none` otherwise.
* `ChatSet::open_file_chat(path, kind, in_dmz)` is the only way a file is
  *opened*: it returns the chat already bound to that path, or makes one and
  makes it active. One item, one chat. There is no API that lists a directory,
  and `the_shell_has_no_directory_view_surface` fails the build if file-manager
  vocabulary appears in the shell's sources.
* `ChatSet::turn_message(chat, text)` is what the desktop publishes for a turn:
  schema-1 JSON carrying the binding, so the flow knows which files the
  question reaches. `hermes/test_conversational_files.py` decodes the very
  string the Rust test pins, so the two sides cannot drift apart silently.

```
{"schema":1,"kind":"turn","user":"alex","chat":"file-lease-pdf",
 "text":"When does my lease end?","file_scope":"item",
 "file_thread":{"path":"/home/alex/Documents/lease.pdf","kind":"document","in_dmz":true}}
```

## The flow: find without searching (`hermes/conversational_files.py`)

`ConversationalFiles.ask(chat, question)` plans, runs and answers:

1. `plan_question` produces the actions from a *closed* vocabulary. A file
   thread about a document plans `file.read` of that document; a folder thread
   or the OS chat plans `file.search` in the folder (the OS chat's questions
   reach Documents, which is what a question about "my lease" means). The
   search pattern is the question's longest content word — questions about a
   lease search for `lease`, so two decoy files in the folder do not match.
2. Every action goes through the action service like any other; the flow never
   reads a file itself. A search that found where the answer is but not the
   answer itself is followed by one `file.read` of the matching file.
3. The answer is taken from the action's `output` and nothing else. If the
   output holds no date (or no match), the chat gets the matches and an honest
   "that is everything I found", never a plausible invention.

`ensure_no_file_manager_step` is the guard rather than a convention: any action
outside `file.read`/`file.search`, or any action that would open a directory
view, raises `FileManagerStep` before anything is sent. `act()` applies the
same guard to an action the *model* chose, and refuses to leave a file thread
for a file the thread does not reach.

## The permission: the DMZ is asked for, never assumed

`hermes/desktop_channel.py` is the desktop's side of the action service
channel. It registers the session (including the file threads, so the service
knows which chat is asking), carries turns, receives permission requests, and
sends decisions back.

* A DMZ action (a file or folder inside Documents) is refused by the service
  unless the desktop grants it. The request is rendered into the chat from its
  own fields — the named folder, the action, the reason, when the approval ends
  (`ChatPrompter`) — and the flow waits.
* Only a click, tap or key press approves. A decision arriving as `chat`,
  `voice` or `text` is refused by `DesktopChannel.decide` as well as by the
  action service, so a sentence in a conversation can never be an approval.
* Silence is not an approval: nothing is sent, and the service's two-minute
  rule counts it as no. The flow then answers "I did not read it" rather than
  guessing, and the file's contents never reach the executor.
* The DMZ flag on a file thread is *derived* from the path and the user's home,
  never taken from the message, so a message cannot talk an item out of the
  DMZ. The action service is the authority either way.

## What proves it

| Gate | Where |
| --- | --- |
| The binding is visible in the chat model | `services/shell/src/chat.rs` tests (`a_file_thread_is_visible_in_the_chat_model`, one chat per item, only a topic chat holds one, the OS chat reaches every file) and the `ui.rs` tint test — `cargo test -p albireo-shell` |
| A question becomes an action and the answer lands in the chat | `hermes/test_conversational_files.py` end to end over a socket, plus `hermes/conversational_files_demo.py` against the **real** action service |
| A DMZ file is not read without a decision | the silence, denial and "a chat message is not an approval" cases |
| A DMZ file is answered once there is one | the click case, in the hermetic suite and in the scripted run |
| No directory-view step in the path | `ensure_no_file_manager_step` plus `the_shell_has_no_directory_view_surface` over the shell's own sources, and the demo's action log, which contains nothing but file actions |

`python3 hermes/conversational_files_demo.py` builds and runs the real action
service, plants a lease and two decoys in Documents, asks "When does my lease
end?" twice (once with no answer from the desktop, once with a click), and
prints the service's own log as the evidence. It writes `RUNLOG.json` and
removes only the files it planted.

Two honest substitutions, printed with the results: the executor (this
unprivileged box cannot create the system scope `services/executor` needs — the
real binary runs once and its fail-closed answer is recorded) and the desktop's
click (the desktop is not built yet; the decision comes from a scripted source
through the same channel and the same rules).

## Limits

* The executor handoff is not exercised in confinement here; the demo's stand-in
  runs the same commands with the same DMZ rule but without the sandbox.
* Figures and runs are single-machine; the demo is a scripted flow, not the
  desktop. The shell has no action-service client yet: it publishes the turn
  message and the flow consumes it, and the DesktopChannel is the desktop's
  half of that wiring.
* `file.search` matches case-sensitively, because that is the command the
  executor's action map runs (`grep -r`). The flow takes the question's own
  word rather than lowering it, so a question about a lease finds prose that
  says "lease" — but a document that shouts "LEASE" needs the read follow-up
  or an `ignore case` argument added to the executor's own map, not a fudge
  here.
* The DMZ is the user's own Documents (`/home/<user>/Documents`), as both
  services define it. A second DMZ folder is a rules-file question
  (`/var/lib/albireo/dmz-rules.json`), not a flow question.
