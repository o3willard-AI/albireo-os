//! The chat model (wi-desktop-04): OS, topic and application chats.
//!
//! Every item on the desktop is a chat. The **OS chat** sees every
//! window (twin scope `os`); a **topic chat** is a user conversation
//! with no window scope; an **application chat** is one per app and
//! carries that app's twin scope (`app:<app_id>`) — the Chat ID
//! binding that scopes the twin per chat. This is the MODEL and the
//! UI: no LLM wiring exists yet (that is T7), so a reply honestly
//! says so instead of faking one.

/// Which kind of desktop conversation a chat is.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ChatKind {
    /// Sees every window: twin scope `os`.
    Os,
    /// A user-created conversation; no window scope.
    Topic,
    /// One per application; twin scope `app:<app_id>`.
    App(String),
}

/// Whether a file thread is about one document or a folder of them.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum FileKind {
    /// One document: the thread's questions are about that file.
    Document,
    /// A folder: the thread's questions search what it holds.
    Folder,
}

/// A file thread (wi-desktop-09): the chat representation of one of the
/// user's things. Conversational files replace the directory tree — the
/// user reaches a document or folder as a chat, and asks about it in
/// words. Nothing here walks a tree: an item is opened by binding it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct FileThread {
    /// The item's path in the user's home.
    pub path: String,
    pub kind: FileKind,
    /// Whether the item sits in the default DMZ (Documents). Derived at
    /// binding time from the path and the signed-in user's home; the
    /// action service decides the permission either way.
    pub in_dmz: bool,
}

impl FileThread {
    pub fn new(path: &str, kind: FileKind, in_dmz: bool) -> Self {
        Self {
            path: path.to_owned(),
            kind,
            in_dmz,
        }
    }

    /// The chat's title: the item's own name, never its path — the
    /// desktop shows things, not locations.
    pub fn title(&self) -> String {
        let trimmed = self.path.trim_end_matches('/');
        trimmed
            .rsplit('/')
            .next()
            .filter(|name| !name.is_empty())
            .unwrap_or(trimmed)
            .to_owned()
    }

    /// What a fresh file thread opens with: the item, what it is, and
    /// that its questions are answered here (no folder to open).
    pub fn opening_line(&self) -> String {
        let what = match self.kind {
            FileKind::Document => "a file thread",
            FileKind::Folder => "a folder thread",
        };
        let gate = if self.in_dmz {
            " This is in Documents, so I will ask before I look inside."
        } else {
            ""
        };
        format!(
            "{} — {what}. Ask me about it and the answer arrives here; there is \
             nothing to open first.{gate}",
            self.title()
        )
    }

    /// The `file_thread` object of the desktop → adapter turn message.
    pub fn to_json(&self) -> serde_json::Value {
        serde_json::json!({
            "path": self.path,
            "kind": match self.kind {
                FileKind::Document => "document",
                FileKind::Folder => "folder",
            },
            "in_dmz": self.in_dmz,
        })
    }
}

/// What the files a chat's questions may reach are (wi-desktop-09): the
/// item it is bound to, or — for the OS chat — every file the user owns.
/// The DMZ rule applies to both; this is only which files the questions
/// are about.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum FileScope {
    /// A file thread: its bound document or folder.
    Item(FileThread),
    /// The OS chat: the user's files as a whole, searched on demand.
    AllFiles,
    /// A chat with no file reach (an application chat, an unbound topic).
    None,
}

/// Whether a path sits in the default DMZ: the user's Documents folder
/// (product specification, "DMZ folders"). Pure and path-shaped so the
/// shell and the tests agree on the boundary without touching the disk.
pub fn path_in_dmz(path: &str, home: &str) -> bool {
    let root = format!("{}/Documents", home.trim_end_matches('/'));
    let expanded = if let Some(rest) = path.strip_prefix("~/") {
        format!("{}/{rest}", home.trim_end_matches('/'))
    } else {
        path.to_owned()
    };
    expanded == root || expanded.starts_with(&format!("{root}/"))
}

/// A chat id fragment from a title: lowercase, runs of anything else
/// collapse to a single dash (the id is the shell's own; it never
/// reaches a path).
fn safe_id(title: &str) -> String {
    let mut out = String::new();
    let mut dash = false;
    for ch in title.chars() {
        if ch.is_ascii_alphanumeric() {
            out.push(ch.to_ascii_lowercase());
            dash = false;
        } else if !dash && !out.is_empty() {
            out.push('-');
            dash = true;
        }
    }
    while out.ends_with('-') {
        out.pop();
    }
    if out.is_empty() {
        "item".into()
    } else {
        out
    }
}

/// Who said a message.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Speaker {
    User,
    /// The OS/LLM side. Until T7 lands, system replies state that no
    /// LLM is connected — never a faked answer.
    System,
}

/// One message in a chat.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Message {
    pub speaker: Speaker,
    pub text: String,
}

/// One chat: an id, a title, a kind and an ordered message list.
#[derive(Debug, Clone)]
pub struct Chat {
    pub id: String,
    pub title: String,
    pub kind: ChatKind,
    pub messages: Vec<Message>,
    /// The file thread this chat is bound to, if any (wi-desktop-09):
    /// the user's things reachable as chats.
    pub file_thread: Option<FileThread>,
}

impl Chat {
    /// The twin scope this chat subscribes to: `os` for the OS chat,
    /// `app:<app_id>` for an application chat, and none for a topic
    /// chat (a conversation, not a window). A file thread is a topic
    /// chat with a binding — it carries no window scope either.
    pub fn twin_scope(&self) -> Option<String> {
        match &self.kind {
            ChatKind::Os => Some("os".into()),
            ChatKind::App(app_id) => Some(format!("app:{app_id}")),
            ChatKind::Topic => None,
        }
    }

    /// The file thread this chat is bound to.
    pub fn file_thread(&self) -> Option<&FileThread> {
        self.file_thread.as_ref()
    }

    /// The files this chat's questions reach.
    pub fn file_scope(&self) -> FileScope {
        if let Some(thread) = &self.file_thread {
            return FileScope::Item(thread.clone());
        }
        match self.kind {
            ChatKind::Os => FileScope::AllFiles,
            _ => FileScope::None,
        }
    }
}

/// Keysym constants the chat input handles (X keysym values; raw
/// numbers so the shell gains no new dependency for one enum).
pub const KEY_ESCAPE: u32 = 0xff1b;
pub const KEY_RETURN: u32 = 0xff0d;
pub const KEY_BACKSPACE: u32 = 0xff08;

/// The desktop's chat set, held in the shell's own state.
#[derive(Debug, Clone)]
pub struct ChatSet {
    pub chats: Vec<Chat>,
    /// The chat the chat window currently shows.
    pub active: String,
    /// Whether the chat window's input has focus (shell-owned focus:
    /// a click in the input region activates it; Escape releases it).
    pub input_active: bool,
    /// The draft being typed into the input.
    pub draft: String,
}

impl ChatSet {
    /// The desktop starts with its OS chat and one topic chat; app
    /// chats appear as applications map windows.
    pub fn new() -> Self {
        let os = Chat {
            id: "os".into(),
            title: "Albireo".into(),
            kind: ChatKind::Os,
            messages: vec![Message {
                speaker: Speaker::System,
                text: "OS chat — sees every window on the desktop, and can                        search your files when you ask."
                    .into(),
            }],
            file_thread: None,
        };
        let topic = Chat {
            id: "topic-flights".into(),
            title: "Flights to Lisbon".into(),
            kind: ChatKind::Topic,
            messages: vec![
                Message {
                    speaker: Speaker::User,
                    text: "Plan the Lisbon trip".into(),
                },
                Message {
                    speaker: Speaker::System,
                    text: "No LLM connected yet (lands with T7) — message recorded.".into(),
                },
            ],
            file_thread: None,
        };
        ChatSet {
            active: os.id.clone(),
            input_active: false,
            draft: String::new(),
            chats: vec![os, topic],
        }
    }

    /// The active chat.
    pub fn active_chat(&self) -> &Chat {
        self.chats
            .iter()
            .find(|c| c.id == self.active)
            .unwrap_or_else(|| &self.chats[0])
    }

    /// Sets the chat the window shows.
    pub fn set_active(&mut self, id: &str) {
        if self.chats.iter().any(|c| c.id == id) {
            self.active = id.to_owned();
            self.draft.clear();
        }
    }

    /// Ensures an application chat exists for an app (idempotent —
    /// one chat per app no matter how many windows it has).
    pub fn ensure_app_chat(&mut self, app_id: &str) {
        if app_id.is_empty() {
            return;
        }
        if self
            .chats
            .iter()
            .any(|c| c.kind == ChatKind::App(app_id.into()))
        {
            return;
        }
        eprintln!("chat ready: id=app-{app_id} title={app_id:?} kind=App scope=app:{app_id}");
        self.chats.push(Chat {
            id: format!("app-{app_id}"),
            title: app_id.to_owned(),
            kind: ChatKind::App(app_id.into()),
            messages: vec![Message {
                speaker: Speaker::System,
                text: format!("Application chat for {app_id} — scoped to app:{app_id}."),
            }],
            file_thread: None,
        });
    }

    /// The app chat for an app id, if it exists.
    pub fn app_chat(&self, app_id: &str) -> Option<&Chat> {
        self.chats
            .iter()
            .find(|c| c.kind == ChatKind::App(app_id.into()))
    }

    /// Binds a topic chat to a document or folder — the file thread
    /// (wi-desktop-09). Only a topic chat accepts a binding: the OS chat
    /// reaches every file, and an application chat belongs to its app,
    /// so neither becomes a file thread. Returns whether it bound.
    pub fn bind_file(&mut self, chat_id: &str, thread: FileThread) -> bool {
        let Some(index) = self.chats.iter().position(|c| c.id == chat_id) else {
            return false;
        };
        if self.chats[index].kind != ChatKind::Topic {
            return false;
        }
        // One item, one chat: the binding belongs to the first chat that
        // took it, so a second chat is refused rather than shadowing it.
        let taken = self.chats.iter().any(|c| {
            c.id != chat_id
                && c.file_thread
                    .as_ref()
                    .is_some_and(|t| t.path == thread.path)
        });
        if taken {
            return false;
        }
        let title = thread.title();
        let opening = thread.opening_line();
        eprintln!(
            "file thread bound: chat={chat_id} path={} kind={:?} dmz={}",
            thread.path, thread.kind, thread.in_dmz
        );
        let chat = &mut self.chats[index];
        chat.title = title;
        chat.messages.push(Message {
            speaker: Speaker::System,
            text: opening,
        });
        chat.file_thread = Some(thread);
        true
    }

    /// The chat bound to an item, if the user has one.
    pub fn file_thread_chat(&self, path: &str) -> Option<&Chat> {
        self.chats
            .iter()
            .find(|c| c.file_thread.as_ref().is_some_and(|t| t.path == path))
    }

    /// Opens one of the user's things: its chat, created if the user has
    /// none for it yet. This is how an item is reached — there is no
    /// directory to walk, so opening a file *is* arriving in its thread.
    /// Returns the chat id.
    pub fn open_file_chat(&mut self, path: &str, kind: FileKind, home: &str) -> String {
        if let Some(existing) = self.file_thread_chat(path) {
            let id = existing.id.clone();
            self.set_active(&id);
            return id;
        }
        let thread = FileThread::new(path, kind, path_in_dmz(path, home));
        let title = thread.title();
        let opening = thread.opening_line();
        let id = format!("file-{}", safe_id(&title));
        eprintln!("file thread opened: chat={id} path={path} kind={kind:?}");
        self.chats.push(Chat {
            id: id.clone(),
            title,
            kind: ChatKind::Topic,
            messages: vec![Message {
                speaker: Speaker::System,
                text: opening,
            }],
            file_thread: Some(thread),
        });
        self.set_active(&id);
        id
    }

    /// The desktop → adapter turn message (schema 1, the technical
    /// specification's "Desktop → Hermes adapter: User turn" row) with the
    /// chat's file reach attached: the flow on the adapter side must know
    /// which of the user's things this question is about — and that a
    /// Documents question needs the DMZ permission flow.
    pub fn turn_message(&self, chat_id: &str, text: &str, user: &str) -> String {
        let chat = self.chats.iter().find(|c| c.id == chat_id);
        let (scope, thread) = match chat {
            Some(chat) => (
                match chat.file_scope() {
                    FileScope::Item(_) => "item",
                    FileScope::AllFiles => "all",
                    FileScope::None => "none",
                },
                chat.file_thread.clone(),
            ),
            None => ("none", None),
        };
        let mut message = serde_json::json!({
            "schema": 1,
            "kind": "turn",
            "user": user,
            "chat": chat_id,
            "text": text,
            "file_scope": scope,
        });
        if let Some(thread) = thread {
            message["file_thread"] = thread.to_json();
        }
        serde_json::to_string(&message).unwrap_or_default()
    }

    /// One keysym of input while the chat input is active. Returns
    /// true when the key was consumed (the caller intercepts it so
    /// no client sees chat typing).
    pub fn handle_keysym(&mut self, sym: u32) -> bool {
        if !self.input_active {
            return false;
        }
        match sym {
            KEY_ESCAPE => {
                self.input_active = false;
                self.draft.clear();
            }
            KEY_RETURN => {
                if !self.draft.is_empty() {
                    self.commit_draft();
                } else {
                    self.input_active = false;
                }
            }
            KEY_BACKSPACE => {
                self.draft.pop();
            }
            s if (0x20..=0x7e).contains(&s) => {
                self.draft.push(char::from_u32(s).unwrap_or('?'));
            }
            _ => return false,
        }
        true
    }

    /// Commits the draft to the active chat as the user's message,
    /// appending the honest stub reply (no LLM yet — T7).
    pub fn commit_draft(&mut self) {
        if self.draft.is_empty() {
            return;
        }
        let text = std::mem::take(&mut self.draft);
        let logged = text.clone();
        let active = self.active.clone();
        let chat = match self.chats.iter_mut().find(|c| c.id == active) {
            Some(chat) => chat,
            None => &mut self.chats[0],
        };
        chat.messages.push(Message {
            speaker: Speaker::User,
            text,
        });
        chat.messages.push(Message {
            speaker: Speaker::System,
            text: "No LLM connected yet (lands with T7) — message recorded.".into(),
        });
        // Live evidence: every committed message is logged.
        eprintln!(
            "chat message: chat={} user={:?} reply=honest-stub",
            chat.id, logged
        );
    }
}

impl Default for ChatSet {
    fn default() -> Self {
        Self::new()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_desktop_starts_with_the_os_and_a_topic_chat() {
        let chats = ChatSet::new();
        assert!(chats.chats.iter().any(|c| c.kind == ChatKind::Os));
        assert!(chats.chats.iter().any(|c| c.kind == ChatKind::Topic));
        // The OS chat is what the window shows first.
        assert_eq!(chats.active, "os");
        assert_eq!(chats.active_chat().twin_scope().as_deref(), Some("os"));
    }

    #[test]
    fn app_chats_appear_once_per_app_as_windows_map() {
        let mut chats = ChatSet::new();
        chats.ensure_app_chat("zenity");
        chats.ensure_app_chat("zenity");
        chats.ensure_app_chat("org.gnome.TextEditor");
        let app_chats: Vec<&Chat> = chats
            .chats
            .iter()
            .filter(|c| matches!(c.kind, ChatKind::App(_)))
            .collect();
        assert_eq!(app_chats.len(), 2, "one chat per app, not per window");
        // The Chat ID binding: each app chat carries its app's twin
        // scope — the key the twin's Scope::App filters by.
        assert_eq!(
            chats.app_chat("zenity").unwrap().twin_scope().as_deref(),
            Some("app:zenity")
        );
        assert_eq!(
            chats
                .app_chat("org.gnome.TextEditor")
                .unwrap()
                .twin_scope()
                .as_deref(),
            Some("app:org.gnome.TextEditor")
        );
        // A topic chat carries no window scope.
        let topic = chats
            .chats
            .iter()
            .find(|c| c.kind == ChatKind::Topic)
            .unwrap();
        assert_eq!(topic.twin_scope(), None);
    }

    #[test]
    fn typing_into_the_input_appends_the_message_and_the_honest_stub() {
        let mut chats = ChatSet::new();
        chats.input_active = true;
        for ch in "Plan the trip".chars() {
            assert!(chats.handle_keysym(ch as u32));
        }
        assert_eq!(chats.draft, "Plan the trip");
        assert!(chats.handle_keysym(KEY_RETURN));

        let os = chats.active_chat();
        let last_two: Vec<&Message> = os.messages.iter().rev().take(2).rev().collect();
        assert_eq!(last_two[0].speaker, Speaker::User);
        assert_eq!(last_two[0].text, "Plan the trip");
        assert_eq!(last_two[1].speaker, Speaker::System);
        assert!(last_two[1].text.contains("No LLM connected"), "honest stub");
        assert_eq!(chats.draft, "", "draft cleared on commit");
    }

    #[test]
    fn backspace_edits_escape_closes_and_inactive_input_ignores_keys() {
        let mut chats = ChatSet::new();
        // Inactive: keys pass through to clients.
        assert!(!chats.handle_keysym('a' as u32));
        chats.input_active = true;
        assert!(chats.handle_keysym('h' as u32));
        assert!(chats.handle_keysym('i' as u32));
        assert!(chats.handle_keysym(KEY_BACKSPACE));
        assert_eq!(chats.draft, "h");
        assert!(chats.handle_keysym(KEY_ESCAPE));
        assert!(!chats.input_active);
        assert_eq!(chats.draft, "");
    }

    #[test]
    fn switching_the_active_chat_switches_the_shown_conversation() {
        let mut chats = ChatSet::new();
        chats.ensure_app_chat("zenity");
        chats.set_active("topic-flights");
        assert_eq!(chats.active_chat().title, "Flights to Lisbon");
        assert_eq!(chats.active_chat().messages.len(), 2);
        chats.set_active("app-zenity");
        assert_eq!(chats.active_chat().title, "zenity");
        // The app chat exists with its own conversation and scope.
        assert_eq!(
            chats.active_chat().twin_scope().as_deref(),
            Some("app:zenity")
        );
        assert!(!chats.active_chat().messages.is_empty());
        // An unknown id is ignored, not invented.
        chats.set_active("no-such-chat");
        assert_eq!(chats.active, "app-zenity");
    }

    /// wi-desktop-09 gate: a topic chat can be bound to a document or
    /// folder, and the binding is visible in the chat model.
    #[test]
    fn a_topic_chat_binds_to_a_document_and_the_binding_is_in_the_model() {
        let home = "/home/alex";
        let mut chats = ChatSet::new();
        let id = chats.open_file_chat("/home/alex/Documents/lease.pdf", FileKind::Document, home);
        assert_eq!(id, "file-lease-pdf");

        let chat = chats
            .file_thread_chat("/home/alex/Documents/lease.pdf")
            .unwrap();
        assert_eq!(chat.id, id);
        // The binding the model exposes: path, kind, and the DMZ the
        // item sits in (Documents is the default DMZ).
        let thread = chat.file_thread().unwrap();
        assert_eq!(thread.path, "/home/alex/Documents/lease.pdf");
        assert_eq!(thread.kind, FileKind::Document);
        assert!(thread.in_dmz);
        // A file thread is titled by the item's own name — the desktop
        // shows things, not locations.
        assert_eq!(chat.title, "lease.pdf");
        // It is a topic chat: no window scope, but a file reach.
        assert_eq!(chat.twin_scope(), None);
        assert_eq!(chat.file_scope(), FileScope::Item(thread.clone()));
        // It opened with its own words, not with a listing.
        assert!(chat.messages[0]
            .text
            .starts_with("lease.pdf — a file thread"));
        // The second binding API: a topic chat takes one.
        assert!(chats.bind_file(
            "topic-flights",
            FileThread::new("/home/alex/notes", FileKind::Folder, false)
        ));
        let topic = chats
            .chats
            .iter()
            .find(|c| c.id == "topic-flights")
            .unwrap();
        assert_eq!(topic.title, "notes");
        assert_eq!(topic.file_thread().unwrap().kind, FileKind::Folder);
    }

    #[test]
    fn one_item_is_one_chat_and_the_os_chat_reaches_every_file() {
        let home = "/home/alex";
        let mut chats = ChatSet::new();
        let first =
            chats.open_file_chat("/home/alex/Documents/lease.pdf", FileKind::Document, home);
        let chats_before = chats.chats.len();
        let again =
            chats.open_file_chat("/home/alex/Documents/lease.pdf", FileKind::Document, home);
        assert_eq!(
            first, again,
            "opening the same item lands in its own thread"
        );
        assert_eq!(
            chats.chats.len(),
            chats_before,
            "no second chat for one item"
        );

        // A different item is a different chat.
        let other = chats.open_file_chat("/home/alex/Documents/letters", FileKind::Folder, home);
        assert_ne!(first, other);
        assert_eq!(chats.chats.len(), chats_before + 1);

        // Only a topic chat binds: the OS chat reaches every file, an
        // application chat belongs to its app.
        assert!(!chats.bind_file(
            "os",
            FileThread::new("/home/alex/x", FileKind::Document, false)
        ));
        chats.ensure_app_chat("zenity");
        assert!(!chats.bind_file(
            "app-zenity",
            FileThread::new("/home/alex/y", FileKind::Document, false)
        ));
        assert_eq!(
            chats
                .chats
                .iter()
                .find(|c| c.id == "os")
                .unwrap()
                .file_scope(),
            FileScope::AllFiles
        );
        assert_eq!(
            chats.app_chat("zenity").unwrap().file_scope(),
            FileScope::None
        );
        // The item that already has a thread refuses a second owner.
        assert!(!chats.bind_file(
            "topic-flights",
            FileThread::new("/home/alex/Documents/lease.pdf", FileKind::Document, true)
        ));
    }

    /// The desktop → adapter turn message, pinned exactly: the Rust shell
    /// writes it and `hermes/conversational_files.py` reads it, so the
    /// shape is asserted on both sides (the twin's contract discipline).
    #[test]
    fn the_turn_message_carries_the_chats_file_reach() {
        let home = "/home/alex";
        let mut chats = ChatSet::new();
        chats.open_file_chat("/home/alex/Documents/lease.pdf", FileKind::Document, home);

        let line = chats.turn_message("file-lease-pdf", "When does my lease end?", "alex");
        assert_eq!(
            line,
            r#"{"chat":"file-lease-pdf","file_scope":"item","file_thread":{"in_dmz":true,"kind":"document","path":"/home/alex/Documents/lease.pdf"},"kind":"turn","schema":1,"text":"When does my lease end?","user":"alex"}"#
        );
        // Parsed back: the flow reads these fields, not the key order.
        let message: serde_json::Value = serde_json::from_str(&line).unwrap();
        assert_eq!(message["schema"], 1);
        assert_eq!(message["kind"], "turn");
        assert_eq!(message["user"], "alex");
        assert_eq!(message["file_scope"], "item");
        assert_eq!(message["file_thread"]["kind"], "document");
        assert!(message["file_thread"]["in_dmz"].as_bool().unwrap());

        // A folder thread and the OS chat differ on the wire: the OS
        // chat names its reach as every file and carries no thread.
        let folder = chats.open_file_chat("/home/alex/Documents/letters", FileKind::Folder, home);
        let line = chats.turn_message(&folder, "any invoices in there?", "alex");
        let message: serde_json::Value = serde_json::from_str(&line).unwrap();
        assert_eq!(message["file_thread"]["kind"], "folder");
        assert_eq!(message["file_scope"], "item");

        let os_line = chats.turn_message("os", "When does my lease end?", "alex");
        let os_message: serde_json::Value = serde_json::from_str(&os_line).unwrap();
        assert_eq!(os_message["file_scope"], "all");
        assert!(os_message.get("file_thread").is_none());
    }

    #[test]
    fn the_dmz_boundary_is_documents_in_the_users_home() {
        assert!(path_in_dmz("/home/alex/Documents/lease.pdf", "/home/alex"));
        assert!(path_in_dmz("/home/alex/Documents", "/home/alex"));
        assert!(path_in_dmz("~/Documents/letters/a.txt", "/home/alex"));
        assert!(!path_in_dmz("/home/alex/Pictures/lease.pdf", "/home/alex"));
        assert!(!path_in_dmz("/home/alex/Documentsx/a.txt", "/home/alex"));
        assert!(!path_in_dmz("/home/alex/Documents/a.txt", "/home/bob"));
    }

    /// The milestone's deliberate absence: the shell grows no directory
    /// tree view. This judges the shell's own source, so adding one fails
    /// the build rather than passing review.
    #[test]
    fn the_shell_has_no_directory_browsing_surface() {
        let sources = [
            include_str!("chat.rs"),
            include_str!("state.rs"),
            include_str!("ui.rs"),
            include_str!("scene.rs"),
            include_str!("input.rs"),
            include_str!("main.rs"),
        ];
        for source in sources {
            // The tokens are assembled at run time so this list cannot
            // match itself (the source it judges is this file too).
            let stems = ["File", "file_", "brow", "nauti", "thu"];
            let tails = ["Manager", "manager", "se", "lus", "nar"];
            for (stem, tail) in stems.iter().zip(tails.iter()) {
                let forbidden = format!("{stem}{tail}");
                assert!(
                    !source.contains(&forbidden),
                    "the shell must reach files through chats, not {forbidden}"
                );
            }
        }
    }
}
