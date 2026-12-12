use nsh_base::{button, input, theme};
use nsh_core::element::desktop::title_bar;
use nsh_core::prelude::*;

use crate::model::{
    Approval, DiscoveredModel, Message, ModelEndpoint, SUPPORTED_DIALECTS, ThreadEntry,
};
use crate::store::{
    AppearanceChoice, Route, StarterPrompt, Store, starter_cards, starter_chips,
};
use crate::ui;

const APPEARANCES: [AppearanceChoice; 3] = [
    AppearanceChoice::System,
    AppearanceChoice::Light,
    AppearanceChoice::Dark,
];

pub fn column(store: Store) -> impl IntoElement {
    view()
        .flex_1()
        .min_w(px(0.0))
        .h_full()
        .relative()
        .overflow_hidden()
        .bg(move || theme().background)
        .child(header(store))
        .child(notice_banner(store))
        .child(when(
            move || store.route.get() == Route::AgentForm,
            move || agent_form_view(store),
        ))
        .child(when(
            move || store.route.get() == Route::Settings,
            move || settings_view(store),
        ))
        .child(when(
            move || store.route.get() == Route::Chat,
            move || {
                view()
                    .flex_1()
                    .min_h(px(0.0))
                    .child(chat_transcript_view(store))
                    .child(composer(store))
            },
        ))
}

fn header(store: Store) -> impl IntoElement {
    view()
        .h(move || {
            let top = title_bar().top.0;
            px(top.max(52.0))
        })
        .flex_shrink_0()
        .flex_row()
        .items_center()
        .gap(px(8.0))
        .px(px(12.0))
        .pr(move || title_bar().right + px(12.0))
        .border_b_1()
        .border_color(move || theme().border)
        .window_drag(true)
        .child(view().flex_1().window_drag(true))
        .child(bot_pill(store))
        .child(view().flex_1().window_drag(true))
        .child(when(
            move || store.route.get() == Route::Chat && store.streaming(),
            move || {
                button()
                    .accessibility_label("Cancel generation")
                    .flex_row()
                    .items_center()
                    .gap(px(6.0))
                    .px(px(12.0))
                    .py(px(5.0))
                    .rounded(px(16.0))
                    .bg(move || theme().card)
                    .shadow_sm()
                    .cursor_pointer()
                    .hover(|style| style.bg(move || theme().accent))
                    .on_press(move || store.cancel_reply())
                    .child(ui::glyph(store, "stop", false))
                    .child(
                        text("Cancel")
                            .text_size(px(12.0))
                            .font_weight(FontWeight::SEMIBOLD),
                    )
            },
        ))
        .child(when(
            move || {
                store.route.get() == Route::Chat && store.selected_agent.get().is_some()
            },
            move || {
                ui::icon_button(
                    store,
                    "Edit bot",
                    "edit",
                    ui::Circle::White,
                    || true,
                    move || store.open_edit_agent(),
                )
            },
        ))
        .child(ui::icon_button(
            store,
            "Settings",
            "sliders",
            ui::Circle::White,
            || true,
            move || {
                if store.route.get() == Route::Settings {
                    store.open_chat();
                } else {
                    store.open_settings();
                }
            },
        ))
}

fn bot_pill(store: Store) -> impl IntoElement {
    button()
        .flex_row()
        .items_center()
        .gap(px(6.0))
        .px(px(10.0))
        .py(px(4.0))
        .rounded(px(16.0))
        .bg(move || theme().card)
        .shadow_sm()
        .cursor_pointer()
        .max_w(px(300.0))
        .hover(|style| style.bg(move || theme().accent))
        .focus(|style| {
            style
                .outline(px(2.0))
                .outline_offset(px(2.0))
                .outline_color(move || theme().ring)
        })
        .accessibility_label("Bot details")
        .on_press(move || {
            if store.route.get() == Route::Chat {
                store.toggle_details();
            } else {
                store.open_chat();
            }
        })
        .child(when(
            move || store.route.get() == Route::Chat,
            move || ui::blob_live(move || store.active_agent_shape(), 18.0),
        ))
        .child(
            text(move || match store.route.get() {
                Route::AgentForm => {
                    if store.editing_agent.get().is_some() {
                        "Edit bot".to_owned()
                    } else {
                        "New bot".to_owned()
                    }
                }
                Route::Settings => "Settings".to_owned(),
                Route::Chat => store.active_agent_name(),
            })
            .number_of_lines(1)
            .text_size(px(13.0))
            .font_weight(FontWeight::MEDIUM),
        )
}

fn notice_banner(store: Store) -> impl IntoElement {
    when(
        move || store.banner_text().is_some(),
        move || {
            view()
                .mx(px(16.0))
                .mb(px(6.0))
                .px(px(12.0))
                .py(px(8.0))
                .rounded(px(12.0))
                .bg(move || theme().muted)
                .flex_row()
                .items_center()
                .gap(px(8.0))
                .child(
                    text(move || store.banner_text().unwrap_or_default())
                        .flex_1()
                        .text_size(px(13.0))
                        .text_color(move || theme().foreground),
                )
                .child(ui::icon_button(
                    store,
                    "Dismiss notice",
                    "close",
                    ui::Circle::White,
                    || true,
                    move || store.dismiss_banner(),
                ))
        },
    )
}

fn agent_form_view(store: Store) -> impl IntoElement {
    let mut name_input = ui::field("Bot name")
        .test_id("bot-name")
        .value(move || store.form_name.get())
        .on_change(move |v: &str| store.form_name.set(v.to_owned()))
        .on_submit(move |_: &str| store.save_agent());
    if let Some(name_ref) = &store.name_field {
        name_input = name_input.element_ref(name_ref);
    }
    scroll()
        .flex_1()
        .min_h(px(0.0))
        .child(
            view()
                .w_full()
                .max_w(px(620.0))
                .self_center()
                .p(px(24.0))
                .gap(px(14.0))
                .child(
                    text(move || {
                        if store.editing_agent.get().is_some() {
                            "Edit bot".to_owned()
                        } else {
                            "New bot".to_owned()
                        }
                    })
                    .text_size(px(22.0))
                    .font_weight(FontWeight::SEMIBOLD),
                )
                .child(ui::quiet(
                    "Saved directly to the connected philo-server over /v1/agents.",
                ))
                .child(ui::section_label("Name"))
                .child(name_input)
                .child(ui::section_label("Instructions"))
                .child(
                    input()
                        .placeholder("System instructions for this bot")
                        .multiline(true)
                        .min_h(px(96.0))
                        .px(px(12.0))
                        .py(px(10.0))
                        .rounded(px(12.0))
                        .border_1()
                        .border_color(move || theme().input)
                        .bg(move || theme().card)
                        .text_size(px(14.0))
                        .text_color(move || theme().foreground)
                        .value(move || store.form_instructions.get())
                        .on_change(move |v: &str| store.form_instructions.set(v.to_owned())),
                )
                .child(ui::section_label("Default model ID"))
                .child(
                    ui::field("Optional override (uses brain.primary role binding when empty)")
                        .value(move || store.form_model.get())
                        .on_change(move |v: &str| store.form_model.set(v.to_owned())),
                )
                .child(ui::section_label("Sandbox hand"))
                .child(
                    view().flex_row().flex_wrap().gap(px(6.0)).child(each(
                        move || store.hands.get().sandbox_drivers,
                        |driver| driver.clone(),
                        move |driver, _| {
                            let val = driver.get();
                            let cmp_val = val.clone();
                            let set_val = val.clone();
                            ui::pill_choice(
                                val,
                                move || store.form_sandbox_driver.get() == cmp_val,
                                move || store.form_sandbox_driver.set(set_val.clone()),
                            )
                        },
                    )),
                )
                .child(ui::section_label("Coding hand"))
                .child(
                    view().flex_row().flex_wrap().gap(px(6.0)).child(each(
                        move || store.hands.get().coding_drivers,
                        |driver| driver.clone(),
                        move |driver, _| {
                            let val = driver.get();
                            let cmp_val = val.clone();
                            let set_val = val.clone();
                            ui::pill_choice(
                                val,
                                move || store.form_coding_driver.get() == cmp_val,
                                move || store.form_coding_driver.set(set_val.clone()),
                            )
                        },
                    )),
                )
                .child(
                    view()
                        .flex_row()
                        .gap(px(8.0))
                        .pt(px(6.0))
                        .child(ui::text_button(
                            "Save bot",
                            true,
                            move || !store.sending.get(),
                            move || store.save_agent(),
                        ))
                        .child(ui::text_button(
                            "Cancel",
                            false,
                            || true,
                            move || store.open_chat(),
                        )),
                ),
        )
}

fn settings_view(store: Store) -> impl IntoElement {
    scroll()
        .flex_1()
        .min_h(px(0.0))
        .child(
            view()
                .w_full()
                .max_w(px(660.0))
                .self_center()
                .p(px(24.0))
                .gap(px(16.0))
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .child(
                            text("Settings & model endpoints")
                                .flex_1()
                                .text_size(px(22.0))
                                .font_weight(FontWeight::SEMIBOLD),
                        )
                        .child(ui::text_button(
                            "Back to chat",
                            false,
                            || true,
                            move || store.open_chat(),
                        )),
                )
                .child(server_connection_card(store))
                .child(role_binding_card(store))
                .child(endpoints_card(store)),
        )
}

fn server_connection_card(store: Store) -> impl IntoElement {
    settings_card()
        .gap(px(10.0))
        .child(
            view()
                .flex_row()
                .items_center()
                .gap(px(8.0))
                .child(ui::status_dot(move || store.connection_badge()))
                .child(
                    text(move || {
                        let driver = store
                            .health
                            .get()
                            .map(|h| h.driver)
                            .filter(|d| !d.is_empty())
                            .unwrap_or_else(|| "no driver".to_owned());
                        format!("{} ({driver})", store.connection_badge())
                    })
                    .flex_1()
                    .text_size(px(15.0))
                    .font_weight(FontWeight::SEMIBOLD),
                )
                .child(ui::quiet(move || store.socket_label.get())),
        )
        .child(ui::section_label("Server URL"))
        .child(
            ui::field("https://api.philo.sh or http://127.0.0.1:8080")
                .test_id("server-url")
                .value(move || store.server_draft.get())
                .on_change(move |v: &str| store.server_draft.set(v.to_owned()))
                .on_submit(move |_: &str| store.save_connection()),
        )
        .child(ui::section_label("Bearer token (kept in memory only)"))
        .child(
            ui::field("PHILO_ACTOR_TOKEN")
                .masked(true)
                .test_id("bearer-token")
                .value(move || store.token_draft.get())
                .on_change(move |v: &str| store.token_draft.set(v.to_owned()))
                .on_submit(move |_: &str| store.save_connection()),
        )
        .child(
            view()
                .flex_row()
                .flex_wrap()
                .gap(px(8.0))
                .child(ui::text_button(
                    "Connect",
                    true,
                    || true,
                    move || store.save_connection(),
                ))
                .child(ui::text_button(
                    "Disconnect",
                    false,
                    || true,
                    move || store.disconnect_and_clear_token(),
                )),
        )
        .child(ui::section_label("Appearance"))
        .child(
            view()
                .flex_row()
                .gap(px(6.0))
                .children(APPEARANCES.into_iter().map(|choice| {
                    ui::pill_choice(
                        choice.label(),
                        move || store.appearance.get() == choice,
                        move || store.set_appearance(choice),
                    )
                })),
        )
}

fn role_binding_card(store: Store) -> impl IntoElement {
    settings_card()
        .gap(px(10.0))
        .child(
            text("Primary brain role (brain.primary)")
                .text_size(px(15.0))
                .font_weight(FontWeight::SEMIBOLD),
        )
        .child(ui::quiet(move || match store.primary_binding() {
            Some(binding) => format!(
                "Active binding: {} / {}",
                binding.endpoint_id, binding.model_id
            ),
            None => "No brain.primary binding set yet.".to_owned(),
        }))
        .child(
            view()
                .flex_row()
                .gap(px(8.0))
                .child(
                    view()
                        .flex_1()
                        .min_w(px(0.0))
                        .gap(px(4.0))
                        .child(ui::section_label("Endpoint ID"))
                        .child(
                            ui::field("Endpoint ID")
                                .value(move || store.binding_endpoint_id.get())
                                .on_change(move |v: &str| {
                                    store.binding_endpoint_id.set(v.to_owned())
                                }),
                        ),
                )
                .child(
                    view()
                        .flex_1()
                        .min_w(px(0.0))
                        .gap(px(4.0))
                        .child(ui::section_label("Model ID"))
                        .child(
                            ui::field("Model ID")
                                .value(move || store.binding_model_id.get())
                                .on_change(move |v: &str| {
                                    store.binding_model_id.set(v.to_owned())
                                }),
                        ),
                ),
        )
        .child(
            view().flex_row().child(ui::text_button(
                "Save brain.primary",
                false,
                || true,
                move || store.save_primary_binding(),
            )),
        )
}

fn endpoints_card(store: Store) -> impl IntoElement {
    settings_card()
        .gap(px(12.0))
        .child(
            text("Model endpoints")
                .text_size(px(15.0))
                .font_weight(FontWeight::SEMIBOLD),
        )
        .child(ui::quiet(
            "Configure standard Anthropic Messages, OpenAI Responses, or OpenAI Chat endpoints.",
        ))
        .child(
            when(
                move || store.endpoints.with(Vec::is_empty),
                || ui::quiet("No model endpoints configured on this server yet."),
            )
            .otherwise(move || {
                view().gap(px(8.0)).child(each(
                    move || store.endpoints.get(),
                    |ep| ep.id.clone(),
                    move |ep, _| endpoint_row(store, ep),
                ))
            }),
        )
        .child(
            view()
                .pt(px(8.0))
                .border_t_1()
                .border_color(move || theme().border)
                .gap(px(8.0))
                .child(ui::section_label("Add or update endpoint"))
                .child(
                    view()
                        .flex_row()
                        .gap(px(8.0))
                        .child(
                            view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(4.0))
                                .child(ui::quiet("Label"))
                                .child(
                                    ui::field("Anthropic API, OpenAI API, Local Server")
                                        .value(move || store.ep_label.get())
                                        .on_change(move |v: &str| {
                                            store.ep_label.set(v.to_owned())
                                        }),
                                ),
                        )
                        .child(
                            view()
                                .w(px(180.0))
                                .gap(px(4.0))
                                .child(ui::quiet("Endpoint ID (optional)"))
                                .child(
                                    ui::field("auto-generated")
                                        .value(move || store.ep_id.get())
                                        .on_change(move |v: &str| store.ep_id.set(v.to_owned())),
                                ),
                        ),
                )
                .child(ui::section_label("Dialect"))
                .child(
                    view()
                        .flex_row()
                        .flex_wrap()
                        .gap(px(6.0))
                        .children(SUPPORTED_DIALECTS.into_iter().map(|dialect| {
                            ui::pill_choice(
                                dialect,
                                move || store.ep_dialect.get() == dialect,
                                move || store.ep_dialect.set(dialect.to_owned()),
                            )
                        })),
                )
                .child(
                    view()
                        .gap(px(4.0))
                        .child(ui::quiet("Base URL"))
                        .child(
                            ui::field("https://api.openai.com/v1")
                                .value(move || store.ep_base_url.get())
                                .on_change(move |v: &str| store.ep_base_url.set(v.to_owned())),
                        ),
                )
                .child(
                    view()
                        .flex_row()
                        .gap(px(8.0))
                        .child(
                            view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(4.0))
                                .child(ui::quiet("API key (leave blank when updating to keep existing)"))
                                .child(
                                    ui::field("Stored encrypted via /v1/secrets")
                                        .masked(true)
                                        .value(move || store.ep_api_key.get())
                                        .on_change(move |v: &str| {
                                            store.ep_api_key.set(v.to_owned())
                                        }),
                                ),
                        )
                        .child(
                            view()
                                .w(px(190.0))
                                .gap(px(4.0))
                                .child(ui::quiet("Session header (optional)"))
                                .child(
                                    ui::field("X-Session-Id")
                                        .value(move || store.ep_session_header.get())
                                        .on_change(move |v: &str| {
                                            store.ep_session_header.set(v.to_owned())
                                        }),
                                ),
                        ),
                )
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .gap(px(10.0))
                        .child(ui::pill_choice(
                            "Allow plain HTTP (local endpoints)",
                            move || store.ep_allow_http.get(),
                            move || store.ep_allow_http.update(|v| *v = !*v),
                        ))
                        .child(view().flex_1())
                        .child(ui::text_button(
                            "Save endpoint",
                            true,
                            || true,
                            move || store.save_model_endpoint(),
                        )),
                ),
        )
}

fn endpoint_row(store: Store, ep: ReadSignal<ModelEndpoint>) -> impl IntoElement {
    let ep_id = ep.with(|e| e.id.clone());
    let discover_id = ep_id.clone();
    let delete_id = ep_id.clone();
    let models_id = ep_id.clone();
    let bind_ep_id = ep_id;
    view()
        .p(px(10.0))
        .rounded(px(12.0))
        .bg(move || theme().muted)
        .gap(px(6.0))
        .child(
            view()
                .flex_row()
                .items_center()
                .gap(px(8.0))
                .child(
                    view()
                        .flex_1()
                        .min_w(px(0.0))
                        .child(
                            text(move || ep.with(|e| format!("{} ({})", e.label, e.id)))
                                .text_size(px(13.0))
                                .font_weight(FontWeight::SEMIBOLD)
                                .number_of_lines(1),
                        )
                        .child(ui::quiet(move || {
                            ep.with(|e| format!("{} · {}", e.dialect, e.base_url))
                        })),
                )
                .child(ui::text_button(
                    "Discover models",
                    false,
                    || true,
                    move || store.discover_endpoint_models(discover_id.clone()),
                ))
                .child(ui::icon_button(
                    store,
                    "Delete endpoint",
                    "trash",
                    ui::Circle::White,
                    || true,
                    move || store.remove_model_endpoint(delete_id.clone()),
                )),
        )
        .child(when(
            move || {
                store
                    .discovered_models
                    .with(|map| map.get(&models_id).is_some_and(|list| !list.is_empty()))
            },
            {
                let lookup_id = bind_ep_id.clone();
                move || {
                    let row_ep = bind_ep_id.clone();
                    let list_ep = lookup_id.clone();
                    view()
                        .flex_row()
                        .flex_wrap()
                        .gap(px(6.0))
                        .child(each(
                            move || {
                                store
                                    .discovered_models
                                    .with(|map| map.get(&list_ep).cloned().unwrap_or_default())
                            },
                            |m| m.id.clone(),
                            move |m: ReadSignal<DiscoveredModel>, _| {
                                let target_ep = row_ep.clone();
                                let active_ep = row_ep.clone();
                                let model_id = m.with(|item| item.id.clone());
                                let active_model = model_id.clone();
                                let label = m.with(|item| item.label().to_owned());
                                ui::pill_choice(
                                    label,
                                    move || {
                                        store.primary_binding().is_some_and(|b| {
                                            b.endpoint_id == active_ep
                                                && b.model_id == active_model
                                        })
                                    },
                                    move || {
                                        store.bind_primary_role(
                                            target_ep.clone(),
                                            model_id.clone(),
                                        )
                                    },
                                )
                            },
                        ))
                }
            },
        ))
}

fn chat_transcript_view(store: Store) -> impl IntoElement {
    view()
        .flex_1()
        .min_h(px(0.0))
        .overflow_hidden()
        .relative()
        .child(message_list(store))
        .child(no_agent_welcome(store))
        .child(empty_suggestions(store))
        .child(jump_to_bottom(store))
}

fn message_list(store: Store) -> impl IntoElement {
    let mut list = virtual_list(
        move || store.thread_count(),
        move |at| thread_row(store, at),
    )
    .keys(move || store.thread_keys())
    .inverted()
    .estimated_item_size(px(88.0))
    .content_padding(px(14.0))
    .row_gap(px(8.0))
    .flex_1()
    .on_scroll(move |event: &ScrollEvent| {
        store.note_scroll(
            event.offset.y.0,
            event.content_size.height.0,
            event.size.height.0,
        );
    });
    if let Some(transcript_ref) = &store.transcript {
        list = list.element_ref(transcript_ref);
    }
    list
}

fn thread_row(store: Store, at: Position) -> impl IntoElement {
    // Read `at.index()` inside reactive closures so recycled/shifted inverted rows track their new index.
    view().w_full().child(
        when(
            move || matches!(store.thread_entry_at(at.index()), Some(ThreadEntry::Approval(_))),
            move || approval_card(store, at),
        )
        .otherwise(move || message_bubble_row(store, at)),
    )
}

fn message_bubble_row(store: Store, at: Position) -> impl IntoElement {
    let is_user = move || {
        matches!(
            store.thread_entry_at(at.index()),
            Some(ThreadEntry::Message(ref msg)) if msg.is_user()
        )
    };
    when(is_user, move || user_bubble(store, at)).otherwise(move || assistant_bubble(store, at))
}

fn current_message(store: Store, at: Position) -> Option<Message> {
    match store.thread_entry_at(at.index()) {
        Some(ThreadEntry::Message(msg)) => Some(msg),
        _ => None,
    }
}

fn current_approval(store: Store, at: Position) -> Option<Approval> {
    match store.thread_entry_at(at.index()) {
        Some(ThreadEntry::Approval(ap)) => Some(ap),
        _ => None,
    }
}

fn user_bubble(store: Store, at: Position) -> impl IntoElement {
    view().w_full().flex_row().justify_end().child(
        view()
            .max_w(relative(0.84))
            .gap(px(4.0))
            .px(px(14.0))
            .py(px(10.0))
            .rounded(px(18.0))
            .bg(move || theme().primary)
            .child(when(
                move || {
                    current_message(store, at)
                        .and_then(|m| m.source_badge())
                        .is_some()
                },
                move || {
                    text(move || {
                        current_message(store, at)
                            .and_then(|m| m.source_badge())
                            .unwrap_or("")
                            .to_owned()
                    })
                    .text_size(px(11.0))
                    .font_weight(FontWeight::SEMIBOLD)
                    .text_color(move || theme().primary_foreground)
                },
            ))
            .child(
                text(move || {
                    current_message(store, at)
                        .map(|m| m.display_text())
                        .unwrap_or_default()
                })
                .select_text()
                .text_size(px(14.0))
                .text_color(move || theme().primary_foreground),
            ),
    )
}

fn assistant_bubble(store: Store, at: Position) -> impl IntoElement {
    view().w_full().flex_row().justify_start().child(
        view()
            .max_w(relative(0.88))
            .gap(px(4.0))
            .px(px(14.0))
            .py(px(10.0))
            .rounded(px(18.0))
            .border_1()
            .border_color(move || {
                if current_message(store, at).is_some_and(|m| m.status == "error") {
                    if ui::is_dark(store) {
                        rgb(0x881337)
                    } else {
                        rgb(0xfecdd3)
                    }
                } else {
                    rgba(0x00000000)
                }
            })
            .bg(move || {
                if current_message(store, at).is_some_and(|m| m.status == "error") {
                    if ui::is_dark(store) {
                        rgb(0x2d0f18).into()
                    } else {
                        rgb(0xfff1f2).into()
                    }
                } else {
                    theme().muted
                }
            })
            .child(
                text(move || {
                    current_message(store, at)
                        .map(|m| m.bubble_text())
                        .unwrap_or_default()
                })
                .select_text()
                .text_size(px(14.0))
                .text_color(move || theme().foreground),
            )
            .child(when(
                move || {
                    current_message(store, at).is_some_and(|m| {
                        m.is_streaming()
                            || m.status == "error"
                            || m.status == "canceled"
                            || !m.upstream_model.is_empty()
                    })
                },
                move || {
                    ui::quiet(move || {
                        let Some(m) = current_message(store, at) else {
                            return String::new();
                        };
                        match m.status.as_str() {
                            "streaming" => "Streaming live…".to_owned(),
                            "error" => "Generation failed".to_owned(),
                            "canceled" => "Canceled".to_owned(),
                            _ => m.upstream_model,
                        }
                    })
                },
            )),
    )
}

fn approval_card(store: Store, at: Position) -> impl IntoElement {
    view().w_full().flex_row().justify_start().child(
        view()
            .w_full()
            .max_w(px(520.0))
            .p(px(14.0))
            .gap(px(8.0))
            .rounded(px(16.0))
            .border_1()
            .border_color(move || theme().border)
            .bg(move || theme().card)
            .shadow_sm()
            .child(
                view()
                    .flex_row()
                    .items_center()
                    .gap(px(8.0))
                    .child(ui::tinted("sparkle", "#f93598"))
                    .child(
                        text(move || {
                            current_approval(store, at)
                                .map(|ap| {
                                    if ap.tool_name.is_empty() {
                                        "Approval request".to_owned()
                                    } else {
                                        format!("Approval · {}", ap.tool_name)
                                    }
                                })
                                .unwrap_or_else(|| "Approval".to_owned())
                        })
                        .flex_1()
                        .text_size(px(13.0))
                        .font_weight(FontWeight::SEMIBOLD),
                    )
                    .child(
                        view()
                            .px(px(8.0))
                            .py(px(2.0))
                            .rounded(px(10.0))
                            .bg(move || theme().muted)
                            .child(
                                text(move || {
                                    current_approval(store, at)
                                        .map(|ap| ap.status)
                                        .unwrap_or_default()
                                })
                                .text_size(px(11.0))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(move || theme().muted_foreground),
                            ),
                    ),
            )
            .child(
                text(move || {
                    current_approval(store, at)
                        .map(|ap| ap.action_summary)
                        .unwrap_or_default()
                })
                .select_text()
                .text_size(px(13.0))
                .text_color(move || theme().foreground),
            )
            .child(when(
                move || {
                    current_approval(store, at)
                        .is_some_and(|ap| !ap.arguments_json.trim().is_empty())
                },
                move || {
                    view()
                        .p(px(8.0))
                        .rounded(px(8.0))
                        .bg(move || theme().muted)
                        .child(
                            text(move || {
                                current_approval(store, at)
                                    .map(|ap| ap.arguments_json)
                                    .unwrap_or_default()
                            })
                            .select_text()
                            .text_size(px(11.0))
                            .number_of_lines(4)
                            .text_color(move || theme().muted_foreground),
                        )
                },
            ))
            .child(when(
                move || current_approval(store, at).is_some_and(|ap| ap.can_decide()),
                move || {
                    view()
                        .flex_row()
                        .gap(px(8.0))
                        .pt(px(2.0))
                        .child(ui::text_button(
                            "Approve",
                            true,
                            || true,
                            move || {
                                if let Some(ap) = current_approval(store, at) {
                                    store.decide_approval(ap.id, "approve");
                                }
                            },
                        ))
                        .child(ui::text_button(
                            "Reject",
                            false,
                            || true,
                            move || {
                                if let Some(ap) = current_approval(store, at) {
                                    store.decide_approval(ap.id, "reject");
                                }
                            },
                        ))
                },
            )),
    )
}

fn no_agent_welcome(store: Store) -> impl IntoElement {
    when(
        move || {
            store.route.get() == Route::Chat && store.selected_agent.get().is_none()
        },
        move || {
            view()
                .absolute()
                .top(px(0.0))
                .left(px(0.0))
                .right(px(0.0))
                .bottom(px(0.0))
                .px(px(24.0))
                .items_center()
                .justify_center()
                .gap(px(14.0))
                .child(empty_mark())
                .child(
                    text("Your agent, your friend.")
                        .text_size(px(24.0))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_center(),
                )
                .child(ui::quiet(move || {
                    if store.is_connected() {
                        "Connected to philo-server. Create a bot or configure model endpoints to begin."
                            .to_owned()
                    } else {
                        "Connect to a Cloud or Local philo-server URL in Settings to sync your bots."
                            .to_owned()
                    }
                }))
                .child(
                    view()
                        .flex_row()
                        .gap(px(10.0))
                        .child(ui::text_button(
                            "New bot",
                            true,
                            || true,
                            move || store.open_new_agent(),
                        ))
                        .child(ui::text_button(
                            "Server settings",
                            false,
                            || true,
                            move || store.open_settings(),
                        )),
                )
        },
    )
}

fn empty_suggestions(store: Store) -> impl IntoElement {
    when(
        move || store.shows_suggestions(),
        move || {
            let cards = starter_cards();
            let chips = starter_chips();
            view()
                .absolute()
                .top(px(0.0))
                .left(px(0.0))
                .right(px(0.0))
                .bottom(px(0.0))
                .px(px(20.0))
                .pt(px(20.0))
                .pb(px(8.0))
                .items_center()
                .child(
                    view()
                        .flex_1()
                        .w_full()
                        .min_h(px(0.0))
                        .items_center()
                        .justify_center()
                        .gap(px(14.0))
                        .child(empty_mark())
                        .child(
                            text(move || format!("Chat with {}", store.active_agent_name()))
                                .text_size(px(24.0))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_center(),
                        )
                        .child(ui::quiet(
                            "Pick a starter prompt or type below to message your server-hosted bot.",
                        ))
                        .child(
                            view()
                                .w_full()
                                .max_w(px(620.0))
                                .gap(px(10.0))
                                .child(suggestion_row(store, &cards[0], &cards[1]))
                                .child(suggestion_row(store, &cards[2], &cards[3])),
                        ),
                )
                .child(
                    view()
                        .w_full()
                        .flex_row()
                        .flex_wrap()
                        .justify_center()
                        .gap(px(8.0))
                        .pt(px(8.0))
                        .children(
                            chips
                                .iter()
                                .copied()
                                .map(|chip| suggestion_chip(store, chip)),
                        ),
                )
        },
    )
}

fn empty_mark() -> impl IntoElement {
    view()
        .size(px(48.0))
        .rounded(px(16.0))
        .items_center()
        .justify_center()
        .bg(move || theme().card)
        .shadow_sm()
        .child(ui::tinted_size("sparkle", "#f93598", 22.0))
}

fn suggestion_row(
    store: Store,
    left: &'static StarterPrompt,
    right: &'static StarterPrompt,
) -> impl IntoElement {
    view()
        .w_full()
        .flex_row()
        .gap(px(10.0))
        .child(suggestion_card(store, left))
        .child(suggestion_card(store, right))
}

fn suggestion_card(store: Store, card: &'static StarterPrompt) -> impl IntoElement {
    button()
        .flex_1()
        .min_w(px(0.0))
        .min_h(px(102.0))
        .p(px(14.0))
        .rounded(px(16.0))
        .bg(move || theme().card)
        .border_1()
        .border_color(move || theme().border)
        .cursor_pointer()
        .hover(|style| style.bg(move || theme().accent))
        .focus(|style| {
            style
                .outline(px(2.0))
                .outline_offset(px(2.0))
                .outline_color(move || theme().ring)
        })
        .accessibility_label(card.title)
        .on_press(move || store.fill_composer(card.prompt))
        .child(
            view()
                .w_full()
                .gap(px(6.0))
                .child(ui::tinted(card.icon, card.color))
                .child(
                    text(card.title)
                        .text_size(px(14.0))
                        .font_weight(FontWeight::SEMIBOLD)
                        .number_of_lines(1),
                )
                .child(
                    text(card.detail)
                        .text_size(px(12.0))
                        .text_color(move || theme().muted_foreground)
                        .number_of_lines(2),
                ),
        )
}

fn suggestion_chip(store: Store, prompt: &'static str) -> impl IntoElement {
    button()
        .px(px(14.0))
        .py(px(7.0))
        .rounded(px(18.0))
        .bg(move || theme().card)
        .border_1()
        .border_color(move || theme().border)
        .cursor_pointer()
        .hover(|style| style.bg(move || theme().accent))
        .focus(|style| {
            style
                .outline(px(2.0))
                .outline_offset(px(2.0))
                .outline_color(move || theme().ring)
        })
        .accessibility_label(prompt)
        .on_press(move || store.fill_composer(prompt))
        .child(
            text(prompt)
                .text_size(px(12.0))
                .font_weight(FontWeight::MEDIUM),
        )
}

fn jump_to_bottom(store: Store) -> impl IntoElement {
    when(
        move || {
            store.away_from_bottom.get()
                && store.route.get() == Route::Chat
                && store.thread_count() > 0
        },
        move || {
            view()
                .absolute()
                .left(px(0.0))
                .right(px(0.0))
                .bottom(px(12.0))
                .items_center()
                .pointer_events(PointerEvents::BoxNone)
                .child(ui::icon_button(
                    store,
                    "Jump to latest",
                    "down",
                    ui::Circle::White,
                    || true,
                    move || store.jump_bottom(),
                ))
        },
    )
}

fn composer(store: Store) -> impl IntoElement {
    let can_send = move || !store.draft.get().trim().is_empty() && !store.sending.get();
    let mut composer_input = input()
        .placeholder("Message")
        .value(move || store.draft.get())
        .on_change(move |v: &str| store.draft.set(v.to_owned()))
        .on_submit(move |_: &str| store.send())
        .multiline(true)
        .submit_behavior(SubmitBehavior::Submit)
        .return_key_type(ReturnKeyType::Send)
        .flex_1()
        .max_h(px(120.0))
        .border(px(0.0))
        .bg(move || theme().card)
        .text_size(px(15.0))
        .text_color(move || theme().foreground)
        .test_id("composer");
    if let Some(comp_ref) = &store.composer {
        composer_input = composer_input.element_ref(comp_ref);
    }
    view()
        .px(px(12.0))
        .pb(px(12.0))
        .pt(px(2.0))
        .child(
            view()
                .gap(px(8.0))
                .px(px(14.0))
                .pt(px(10.0))
                .pb(px(8.0))
                .rounded(px(24.0))
                .border_1()
                .border_color(move || theme().border)
                .bg(move || theme().card)
                .shadow_lg()
                .focus_within(|style| style.border_color(move || theme().ring))
                .child(composer_input)
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .gap(px(8.0))
                        .child(when(
                            move || !store.messages.with(Vec::is_empty),
                            move || {
                                button()
                                    .accessibility_label("Compact session context")
                                    .px(px(10.0))
                                    .py(px(4.0))
                                    .rounded(px(12.0))
                                    .cursor_pointer()
                                    .bg(move || theme().muted)
                                    .hover(|style| style.bg(move || theme().accent))
                                    .on_press(move || store.compact_current_session())
                                    .child(ui::quiet("Compact"))
                            },
                        ))
                        .child(when(
                            move || store.rebuilt_from_snapshot.get(),
                            || ui::quiet("Synced from snapshot"),
                        ))
                        .child(view().flex_1())
                        .child(ui::icon_button(
                            store,
                            "Send message",
                            "up",
                            ui::Circle::Send,
                            can_send,
                            move || store.send(),
                        )),
                ),
        )
}

fn settings_card() -> View {
    view()
        .p(px(16.0))
        .rounded(px(18.0))
        .border_1()
        .border_color(move || theme().border)
        .bg(move || theme().card)
}
