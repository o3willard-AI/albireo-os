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
}

impl Chat {
    /// The twin scope this chat subscribes to: `os` for the OS chat,
    /// `app:<app_id>` for an application chat, and none for a topic
    /// chat (a conversation, not a window).
    pub fn twin_scope(&self) -> Option<String> {
        match &self.kind {
            ChatKind::Os => Some("os".into()),
            ChatKind::App(app_id) => Some(format!("app:{app_id}")),
            ChatKind::Topic => None,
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
                text: "OS chat — sees every window on the desktop.".into(),
            }],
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
        });
    }

    /// The app chat for an app id, if it exists.
    pub fn app_chat(&self, app_id: &str) -> Option<&Chat> {
        self.chats
            .iter()
            .find(|c| c.kind == ChatKind::App(app_id.into()))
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
}
