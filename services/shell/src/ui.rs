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

    /// (x, y, w, h) of the outer frame, centered above the taskbar.
    pub fn frame_rect(&self, output: (u32, u32)) -> (i32, i32, i32, i32) {
        let usable_h = output.1.saturating_sub(TASKBAR_H);
        let x = (output.0.saturating_sub(Self::W) as i32) / 2;
        let y = (usable_h.saturating_sub(Self::H) as i32) / 2;
        (x, y, Self::W as i32, Self::H as i32)
    }

    pub fn render(&self, output: (u32, u32), scale: Scale<f64>) -> Vec<SolidColorRenderElement> {
        let (x, y, w, h) = self.frame_rect(output);
        let mut elements = Vec::new();
        // Colors are 0xAABBGGRR (Smithay's Color32F from u32 layout
        // matches BGRA byte order); the palette is a dark slate frame
        // with an accent title strip.
        let frame = SolidColorBuffer::new((w, h), Color32F::new(0.11, 0.14, 0.19, 1.0));
        elements.push(SolidColorRenderElement::from_buffer(
            &frame,
            Point::<i32, Logical>::from((x, y)).to_physical_precise_round(scale),
            scale,
            1.0,
            Kind::Unspecified,
        ));
        let title = SolidColorBuffer::new(
            (w, Self::TITLE_H as i32),
            Color32F::new(0.16, 0.45, 0.83, 1.0),
        );
        elements.push(SolidColorRenderElement::from_buffer(
            &title,
            Point::<i32, Logical>::from((x, y)).to_physical_precise_round(scale),
            scale,
            1.0,
            Kind::Unspecified,
        ));
        let inner = SolidColorBuffer::new(
            (w - 2, h - Self::TITLE_H as i32 - 2),
            Color32F::new(0.06, 0.08, 0.11, 1.0),
        );
        elements.push(SolidColorRenderElement::from_buffer(
            &inner,
            Point::<i32, Logical>::from((x + 1, y + Self::TITLE_H as i32 + 1))
                .to_physical_precise_round(scale),
            scale,
            1.0,
            Kind::Unspecified,
        ));
        elements
    }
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
