use std::time::Duration;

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
    reexports::calloop::EventLoop,
    utils::{Rectangle, Transform},
};

use crate::{ui, AlbireoShell, CalloopData};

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

    let (mut backend, winit) = winit::init()?;

    let mode = Mode {
        size: backend.window_size(),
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

    let mut damage_tracker = OutputDamageTracker::from_output(&output);

    std::env::set_var("WAYLAND_DISPLAY", &state.socket_name);

    event_loop
        .handle()
        .insert_source(winit, move |event, _, data| {
            let display = &mut data.display_handle;
            let state = &mut data.state;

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

                    // The scene is republished every redraw; the
                    // publisher change-detects, so an unchanged scene
                    // costs one string compare.
                    state.publish_scene();

                    state.space.elements().for_each(|window| {
                        window.send_frame(
                            &output,
                            state.start_time.elapsed(),
                            Some(Duration::ZERO),
                            |_, _| Some(output.clone()),
                        )
                    });

                    state.space.refresh();
                    state.popups.cleanup();
                    let _ = display.flush_clients();

                    // Ask for redraw to schedule new frame.
                    backend.window().request_redraw();
                }
                WinitEvent::CloseRequested => {
                    state.loop_signal.stop();
                }
                _ => (),
            };
        })?;

    Ok(())
}
