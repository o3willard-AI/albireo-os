use std::{cell::RefCell, rc::Rc};

use smithay::{
    backend::{
        renderer::{
            damage::OutputDamageTracker,
            element::{solid::SolidColorRenderElement, surface::WaylandSurfaceRenderElement},
            gles::GlesRenderer,
            ImportAll, Renderer,
        },
        winit::{self, WinitEvent},
    },
    output::{Mode, Output, PhysicalProperties, Subpixel},
    reexports::calloop::{
        timer::{TimeoutAction, Timer},
        EventLoop,
    },
    utils::{Rectangle, Transform},
};

use crate::{state::FRAME_TICK, ui, AlbireoShell, CalloopData};

// The shell's own surfaces render above client windows.
smithay::render_elements! {
    ShellRenderElement<R> where R: Renderer + ImportAll;
    Surface = WaylandSurfaceRenderElement<R>,
    Shell = SolidColorRenderElement,
}

pub fn init_winit(
    event_loop: &mut EventLoop<CalloopData>,
    data: &mut CalloopData,
) -> Result<(), Box<dyn std::error::Error>> {
    let display_handle = &mut data.display_handle;
    let state = &mut data.state;

    let (backend, winit) = winit::init()?;
    // The backend is shared by two event sources on this same loop: the winit
    // events (which render) and the frame-cadence timer (which asks for the
    // render). `Rc<RefCell<..>>` is enough — calloop runs both on one thread.
    let backend = Rc::new(RefCell::new(backend));

    let mode = Mode {
        size: backend.borrow().window_size(),
        refresh: 60_000,
    };

    let output = Output::new(
        "winit".to_string(),
        PhysicalProperties {
            size: (0, 0).into(),
            subpixel: Subpixel::Unknown,
            make: "Smithay".into(),
            model: "Winit".into(),
        },
    );
    let _global = output.create_global::<AlbireoShell>(display_handle);
    output.change_current_state(
        Some(mode),
        Some(Transform::Flipped180),
        None,
        Some((0, 0).into()),
    );
    output.set_preferred(mode);

    state.space.map_output(&output, (0, 0));

    // The cadence addresses the output; the shell keeps it so `frame_tick`
    // needs nothing from the backend.
    state.output = Some(output.clone());

    let mut damage_tracker = OutputDamageTracker::from_output(&output);

    std::env::set_var("WAYLAND_DISPLAY", &state.socket_name);

    let winit_backend = backend.clone();
    event_loop
        .handle()
        .insert_source(winit, move |event, _, data| {
            let state = &mut data.state;
            let backend = &mut *winit_backend.borrow_mut();

            match event {
                WinitEvent::Resized { size, .. } => {
                    output.change_current_state(
                        Some(Mode {
                            size,
                            refresh: 60_000,
                        }),
                        None,
                        None,
                        None,
                    );
                    state.output_size = (size.w as u32, size.h as u32);
                    state.publish_scene();
                }
                WinitEvent::Input(event) => state.process_input_event(event),
                // Rendering only. The frame cadence (frame callbacks, the
                // scene publish, the client flush) runs on the timer below, so
                // an occluded window — which winit sends no `Redraw` for —
                // cannot starve the clients or freeze the published scene
                // (wi-desktop-17).
                WinitEvent::Redraw => {
                    let size = backend.window_size();
                    let damage = Rectangle::from_size(size);

                    {
                        let (renderer, mut framebuffer) = backend.bind().unwrap();

                        // The shell's own surfaces: taskbar, the
                        // centered chat window (showing the ACTIVE
                        // chat's messages and input), and one app
                        // frame per app window — above client windows.
                        let mut elements: Vec<ShellRenderElement<GlesRenderer>> = Vec::new();
                        for element in ui::taskbar_elements(state.output_size, 1.0.into()) {
                            elements.push(element.into());
                        }
                        let selection_snippet = state.selection_snippet();
                        for element in ui::CHAT_FRAME.render(
                            state.output_size,
                            1.0.into(),
                            state.chats.active_chat(),
                            state.chats.input_active,
                            state.chats.draft.len(),
                            selection_snippet.as_deref(),
                        ) {
                            elements.push(element.into());
                        }
                        for window in &state.stacking {
                            let Some(meta) = state.toplevels.get(window) else {
                                continue;
                            };
                            let Some(loc) = state.space.element_location(window) else {
                                continue;
                            };
                            let size = window.geometry().size;
                            let is_active = state
                                .chats
                                .app_chat(&meta.app_id)
                                .map(|c| c.id == state.chats.active)
                                .unwrap_or(false);
                            elements.push(
                                ui::app_frame_element(
                                    (loc.x, loc.y, size.w, size.h),
                                    is_active,
                                    1.0.into(),
                                )
                                .into(),
                            );
                        }

                        smithay::desktop::space::render_output::<
                            _,
                            ShellRenderElement<GlesRenderer>,
                            _,
                            _,
                        >(
                            &output,
                            renderer,
                            &mut framebuffer,
                            1.0,
                            0,
                            [&state.space],
                            &elements,
                            &mut damage_tracker,
                            [0.08, 0.09, 0.12, 1.0],
                        )
                        .unwrap();
                    }
                    backend.submit(Some(&[damage])).unwrap();
                }
                WinitEvent::CloseRequested => {
                    state.loop_signal.stop();
                }
                _ => (),
            };
        })?;

    // The frame cadence (wi-desktop-17). A periodic timer, independent of
    // whether winit is sending `Redraw`, so the shell keeps its clients alive
    // and its scene fresh even when its own window is occluded. The tick
    // requests a repaint as well: pixels are produced by `Redraw`, and a
    // visible shell renders at this cadence.
    let timer_backend = backend.clone();
    event_loop
        .handle()
        .insert_source(Timer::from_duration(FRAME_TICK), move |_, _, data| {
            data.state.frame_tick();
            timer_backend.borrow().window().request_redraw();
            // Re-arm: the cadence is periodic.
            TimeoutAction::ToDuration(FRAME_TICK)
        })?;

    Ok(())
}
