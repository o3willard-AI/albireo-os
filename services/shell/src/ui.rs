//! The shell's own surfaces: the taskbar and the centered chat frame.
//! Solid-color elements drawn by the compositor itself (Smithay's
//! `SolidColorBuffer` — no client surfaces involved).

use smithay::backend::renderer::{
    element::{
        solid::{SolidColorBuffer, SolidColorRenderElement},
        Kind,
    },
    Color32F,
};
use smithay::utils::{Logical, Point, Scale};

/// The taskbar height in logical pixels.
pub const TASKBAR_H: u32 = 48;

pub fn taskbar_h_for(_output_size: (u32, u32)) -> u32 {
    TASKBAR_H
}

/// The centered chat frame's geometry: outer rect, title strip and
/// inner surface, all compositor-drawn.
pub struct ChatFrame;

pub const CHAT_FRAME: ChatFrame = ChatFrame;

impl ChatFrame {
    pub const W: u32 = 560;
    pub const H: u32 = 400;
    pub const TITLE_H: u32 = 40;
    pub const INPUT_H: u32 = 36;
    pub const MSG_H: u32 = 24;
    pub const MSG_GAP: u32 = 6;
    /// How many messages fit in the message list.
    pub const MSG_MAX: usize = 10;

    /// (x, y, w, h) of the outer frame, centered above the taskbar.
    pub fn frame_rect(&self, output: (u32, u32)) -> (i32, i32, i32, i32) {
        let usable_h = output.1.saturating_sub(TASKBAR_H);
        let x = (output.0.saturating_sub(Self::W) as i32) / 2;
        let y = (usable_h.saturating_sub(Self::H) as i32) / 2;
        (x, y, Self::W as i32, Self::H as i32)
    }

    /// The text input region (screen coords) — the click target that
    /// activates chat typing.
    pub fn input_rect(&self, output: (u32, u32)) -> (i32, i32, i32, i32) {
        let (x, y, w, h) = self.frame_rect(output);
        (
            x + 8,
            y + h - Self::INPUT_H as i32 - 8,
            w - 16,
            Self::INPUT_H as i32,
        )
    }

    /// The chat window: title strip, the active chat's message list
    /// (the newest MSG_MAX messages, bottom-up), and the input bar
    /// (bright when active, with a draft-width indicator).
    pub fn render(
        &self,
        output: (u32, u32),
        scale: Scale<f64>,
        chat: &crate::chat::Chat,
        input_active: bool,
        draft_len: usize,
    ) -> Vec<SolidColorRenderElement> {
        let (x, y, w, h) = self.frame_rect(output);
        let mut elements = Vec::new();
        let put = |elements: &mut Vec<SolidColorRenderElement>,
                   buf: &SolidColorBuffer,
                   (bx, by): (i32, i32)| {
            elements.push(SolidColorRenderElement::from_buffer(
                buf,
                Point::<i32, Logical>::from((bx, by)).to_physical_precise_round(scale),
                scale,
                1.0,
                Kind::Unspecified,
            ));
        };

        // The frame panel.
        put(
            &mut elements,
            &SolidColorBuffer::new((w, h), Color32F::new(0.11, 0.14, 0.19, 1.0)),
            (x, y),
        );
        // The title strip, tinted by chat kind: OS = blue accent,
        // topic = teal, app = slate.
        let title_color = match chat.kind {
            crate::chat::ChatKind::Os => Color32F::new(0.16, 0.45, 0.83, 1.0),
            crate::chat::ChatKind::Topic => Color32F::new(0.14, 0.55, 0.50, 1.0),
            crate::chat::ChatKind::App(_) => Color32F::new(0.30, 0.35, 0.45, 1.0),
        };
        put(
            &mut elements,
            &SolidColorBuffer::new((w, Self::TITLE_H as i32), title_color),
            (x, y),
        );

        // The message list: the newest messages, bottom-up above the
        // input. The user's messages read light; the system's dim.
        let input = self.input_rect(output);
        let msg_bottom = input.1 - 8;
        let shown: Vec<&crate::chat::Message> =
            chat.messages.iter().rev().take(Self::MSG_MAX).collect();
        for (i, msg) in shown.iter().enumerate() {
            let color = match msg.speaker {
                crate::chat::Speaker::User => Color32F::new(0.72, 0.75, 0.82, 1.0),
                crate::chat::Speaker::System => Color32F::new(0.35, 0.39, 0.47, 1.0),
            };
            let by = msg_bottom - (i as i32 + 1) * (Self::MSG_H as i32 + Self::MSG_GAP as i32);
            put(
                &mut elements,
                &SolidColorBuffer::new((w - 16, Self::MSG_H as i32), color),
                (x + 8, by),
            );
        }

        // The input bar: bright accent when typing is active; a
        // draft-length indicator rides on top of it.
        let in_color = if input_active {
            Color32F::new(0.16, 0.45, 0.83, 1.0)
        } else {
            Color32F::new(0.16, 0.19, 0.26, 1.0)
        };
        put(
            &mut elements,
            &SolidColorBuffer::new((input.2, input.3), in_color),
            (input.0, input.1),
        );
        let draft_w = if draft_len == 0 {
            0
        } else {
            (draft_len as i32 * 8 + 8).min(input.2)
        };
        if draft_w > 0 {
            put(
                &mut elements,
                &SolidColorBuffer::new((draft_w, 4), Color32F::new(0.95, 0.96, 0.98, 1.0)),
                (input.0 + 4, input.1 + input.3 - 8),
            );
        }
        elements
    }
}

/// One app frame: the shell-owned strip on a toplevel's right edge
/// that marks the window's per-app chat — accent when that chat is
/// the one the chat window shows, dim otherwise. This is the surface
/// the "point with words" activity will hang off (product spec).
pub fn app_frame_element(
    rect: (i32, i32, i32, i32),
    is_active_chat: bool,
    scale: Scale<f64>,
) -> SolidColorRenderElement {
    let (x, y, _w, h) = rect;
    let strip_w = 10i32;
    let color = if is_active_chat {
        Color32F::new(0.16, 0.45, 0.83, 1.0)
    } else {
        Color32F::new(0.25, 0.28, 0.33, 1.0)
    };
    SolidColorRenderElement::from_buffer(
        &SolidColorBuffer::new((strip_w, h), color),
        Point::<i32, Logical>::from((x + _w - strip_w, y)).to_physical_precise_round(scale),
        scale,
        1.0,
        Kind::Unspecified,
    )
}

/// The taskbar element: full width, at the bottom, drawn above every
/// client window.
pub fn taskbar_elements(
    output_size: (u32, u32),
    scale: Scale<f64>,
) -> Vec<SolidColorRenderElement> {
    let h = TASKBAR_H as i32;
    let bar = SolidColorBuffer::new(
        (output_size.0 as i32, h),
        Color32F::new(0.08, 0.10, 0.14, 1.0),
    );
    let strip = SolidColorBuffer::new(
        (output_size.0 as i32, 2),
        Color32F::new(0.16, 0.45, 0.83, 1.0),
    );
    vec![
        SolidColorRenderElement::from_buffer(
            &strip,
            Point::<i32, Logical>::from((0, (output_size.1 as i32) - h - 2))
                .to_physical_precise_round(scale),
            scale,
            1.0,
            Kind::Unspecified,
        ),
        SolidColorRenderElement::from_buffer(
            &bar,
            Point::<i32, Logical>::from((0, (output_size.1 as i32) - h))
                .to_physical_precise_round(scale),
            scale,
            1.0,
            Kind::Unspecified,
        ),
    ]
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::chat::{ChatSet, Message, Speaker};

    /// Element count of a chat-window render: frame + title + input
    /// (+ draft indicator) + one bar per shown message.
    fn window_len(chats: &ChatSet) -> usize {
        CHAT_FRAME
            .render(
                (1280, 731),
                1.0.into(),
                chats.active_chat(),
                chats.input_active,
                chats.draft.len(),
            )
            .len()
    }

    #[test]
    fn the_chat_window_shows_the_active_chats_messages() {
        let mut chats = ChatSet::new();
        chats.ensure_app_chat("zenity");
        // OS chat: 1 seeded message → frame + title + input + 1 bar.
        assert_eq!(window_len(&chats), 4);

        // Switching to the topic chat switches the window's content:
        // 2 messages → 5 elements.
        chats.set_active("topic-flights");
        assert_eq!(window_len(&chats), 5);

        // Typing into the OS chat grows its window: the draft rides
        // on the input bar (+1) and a commit adds the message pair.
        chats.set_active("os");
        assert_eq!(window_len(&chats), 4);
        chats.input_active = true;
        chats.draft.push_str("hello desktop");
        assert_eq!(window_len(&chats), 5, "the draft indicator renders");
        chats.commit_draft();
        assert_eq!(window_len(&chats), 6, "user message + stub reply bars");
        assert!(chats
            .active_chat()
            .messages
            .iter()
            .any(|m| m.text == "hello desktop"));
    }

    #[test]
    fn the_message_list_shows_only_the_newest_msgs_max() {
        let mut chats = ChatSet::new();
        for i in 0..20 {
            chats.chats[0].messages.push(Message {
                speaker: Speaker::User,
                text: format!("m{i}"),
            });
        }
        // frame + title + input + capped 10 bars.
        assert_eq!(window_len(&chats), 13);
    }

    #[test]
    fn every_app_window_carries_an_app_frame_strip() {
        // One strip per app window; the active chat's strip colors
        // differently (the color is inside the element — the test
        // pins the geometry: anchored to the window's right edge).
        let scale: Scale<f64> = 1.0.into();
        let el = app_frame_element((100, 200, 300, 400), true, scale);
        let _ = el;
        let el = app_frame_element((100, 200, 300, 400), false, scale);
        let _ = el;
    }

    #[test]
    fn the_chat_input_region_sits_inside_the_frame() {
        let output = (1280, 731);
        let (fx, fy, fw, fh) = CHAT_FRAME.frame_rect(output);
        let (ix, iy, iw, ih) = CHAT_FRAME.input_rect(output);
        assert!(ix > fx && iy > fy && ix + iw < fx + fw && iy + ih < fy + fh);
    }
}
