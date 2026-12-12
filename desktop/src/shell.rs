use nsh_base::{button, input, theme};
use nsh_core::element::desktop::title_bar;
use nsh_core::prelude::*;

use crate::model::{Agent, HandTask, MemoryFile, ScoredMemoryChunk, Timer, ToolActivitySummary};
use crate::pages;
use crate::store::{Route, Store};
use crate::ui;

const SIDEBAR: f32 = 260.0;
const RAIL: f32 = 68.0;
const DETAILS: f32 = 308.0;
const NARROW_WITH_DETAILS: f32 = 900.0;
const MEMORY_LAYERS: [&str; 4] = ["working", "semantic", "episodic", "procedural"];

pub fn shell(store: Store) -> impl IntoElement {
    view()
        .flex_1()
        .flex_row()
        .overflow_hidden()
        .bg(move || theme().background)
        .text_color(move || theme().foreground)
        .child(sidebar(store))
        .child(pages::column(store))
        .child(details(store))
}

fn bar_height() -> Points {
    let top = title_bar().top.0;
    px(top.max(52.0))
}

fn sidebar_is_rail(store: Store) -> bool {
    if store.sidebar_collapsed.get() {
        return true;
    }
    store.details_open.get() && try_os().is_some() && window().width.0 < NARROW_WITH_DETAILS
}

fn sidebar(store: Store) -> impl IntoElement {
    view()
        .w(move || {
            if sidebar_is_rail(store) {
                px(RAIL)
            } else {
                px(SIDEBAR)
            }
        })
        .flex_shrink_0()
        .h_full()
        .overflow_hidden()
        .bg(move || theme().sidebar)
        .border_r(px(0.5))
        .border_color(move || theme().sidebar_border)
        .child(
            when(move || sidebar_is_rail(store), move || rail(store))
                .otherwise(move || expanded(store)),
        )
}

fn expanded(store: Store) -> impl IntoElement {
    view()
        .flex_1()
        .min_h(px(0.0))
        .child(sidebar_header(store))
        .child(when(
            move || store.search_open.get(),
            move || search_field(store),
        ))
        .child(agent_scroll(store))
        .child(connection_row(store))
}

fn rail(store: Store) -> impl IntoElement {
    view()
        .flex_1()
        .min_h(px(0.0))
        .items_center()
        .gap(px(6.0))
        .child(view().w_full().h(move || bar_height()).window_drag(true))
        .child(ui::icon_button(
            store,
            "Search",
            "search",
            ui::Circle::Surface,
            || true,
            move || store.reveal_search(),
        ))
        .child(ui::icon_button(
            store,
            "New bot",
            "plus",
            ui::Circle::Surface,
            || true,
            move || store.open_new_agent(),
        ))
        .child(
            scroll().flex_1().min_h(px(0.0)).w_full().child(
                view()
                    .w_full()
                    .items_center()
                    .gap(px(6.0))
                    .py(px(10.0))
                    .child(each(
                        move || store.visible_agents(),
                        |agent| agent.id.clone(),
                        move |agent, _| {
                            let id = agent.with(|item| item.id.clone());
                            let shape = agent.with(Agent::shape);
                            button()
                                .accessibility_label(move || {
                                    Some(SharedString::from(agent.with(|item| item.name.clone())))
                                })
                                .rounded(px(14.0))
                                .p(px(4.0))
                                .cursor_pointer()
                                .transition_colors()
                                .border(px(0.5))
                                .border_color(move || {
                                    let selected = store.selected_agent.get();
                                    let active =
                                        agent.with(|item| Some(&item.id) == selected.as_ref());
                                    if active {
                                        theme().sidebar_border
                                    } else {
                                        rgba(0x00000000).into()
                                    }
                                })
                                .bg(move || {
                                    let selected = store.selected_agent.get();
                                    let active =
                                        agent.with(|item| Some(&item.id) == selected.as_ref());
                                    if active {
                                        theme().sidebar_accent
                                    } else {
                                        rgba(0x00000000).into()
                                    }
                                })
                                .hover(|style| style.bg(move || theme().sidebar_accent))
                                .focus(|style| {
                                    style
                                        .outline(px(1.5))
                                        .outline_color(move || theme().ring)
                                })
                                .on_press(move || store.select_agent(id.clone()))
                                .child(bot_avatar_with_presence(store, agent, shape, 34.0))
                        },
                    )),
            ),
        )
        .child(
            view()
                .w_full()
                .items_center()
                .gap(px(6.0))
                .py(px(10.0))
                .border_t(px(0.5))
                .border_color(move || theme().sidebar_border)
                .child(settings_gear_trigger(store, true))
                .child(ui::icon_button(
                    store,
                    "Expand sidebar",
                    "sidebar",
                    ui::Circle::Bare,
                    || true,
                    move || store.toggle_sidebar(),
                )),
        )
}

fn sidebar_header(store: Store) -> impl IntoElement {
    view()
        .h(move || bar_height())
        .flex_row()
        .items_center()
        .pl(move || title_bar().left + px(12.0))
        .pr(px(12.0))
        .gap(px(6.0))
        .window_drag(true)
        .child(view().flex_1().window_drag(true))
        .child(ui::icon_button(
            store,
            "Search",
            "search",
            ui::Circle::Surface,
            || true,
            move || store.open_search(),
        ))
        .child(ui::icon_button(
            store,
            "New bot",
            "plus",
            ui::Circle::Surface,
            || true,
            move || store.open_new_agent(),
        ))
}

fn search_field(store: Store) -> impl IntoElement {
    let mut input_el = ui::field("Search bots…")
        .test_id("search")
        .value(move || store.search_query.get())
        .on_change(move |val: &str| store.search_query.set(val.to_owned()))
        .w_full()
        .h(px(32.0))
        .rounded(px(10.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().card)
        .text_size(px(13.0))
        .focus(|style| style.border_color(move || theme().ring));
    if let Some(field_ref) = &store.search_field {
        input_el = input_el.element_ref(field_ref);
    }
    view()
        .on_layout(move |_frame: &Bounds<Points>| {
            if store.take_search_focus()
                && let Some(field_ref) = store.search_field
            {
                field_ref.focus();
            }
        })
        .px(px(10.0))
        .pb(px(8.0))
        .child(input_el)
}

fn agent_scroll(store: Store) -> impl IntoElement {
    scroll().flex_1().min_h(px(0.0)).child(
        view()
            .px(px(8.0))
            .pt(px(2.0))
            .pb(px(12.0))
            .gap(px(2.0))
            .child(when(
                move || !store.visible_agents().is_empty(),
                || {
                    view()
                        .px(px(10.0))
                        .pt(px(2.0))
                        .pb(px(4.0))
                        .child(
                            text("Bots")
                                .text_size(px(11.5))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(move || theme().muted_foreground),
                        )
                },
            ))
            .child(each(
                move || store.visible_agents(),
                |agent| agent.id.clone(),
                move |agent, _| agent_row(store, agent),
            ))
            .child(when(
                move || store.agents.with(Vec::is_empty),
                move || {
                    view()
                        .px(px(12.0))
                        .py(px(18.0))
                        .gap(px(8.0))
                        .child(ui::quiet(move || {
                            if store.is_connected() {
                                "No bots yet. Press + to create your first bot.".to_owned()
                            } else {
                                "Connect to a Cloud or Local server in Settings to load bots."
                                    .to_owned()
                            }
                        }))
                },
            ))
            .child(when(
                move || {
                    !store.agents.with(Vec::is_empty) && store.visible_agents().is_empty()
                },
                || {
                    view()
                        .px(px(12.0))
                        .py(px(16.0))
                        .child(ui::quiet("No bots match that search."))
                },
            )),
    )
}

fn bot_avatar_with_presence(
    store: Store,
    agent: ReadSignal<Agent>,
    shape: u8,
    size: f32,
) -> impl IntoElement {
    view()
        .relative()
        .size(px(size))
        .flex_shrink_0()
        .child(ui::blob(shape, size))
        .child(when(
            move || {
                let selected = store.selected_agent.get();
                store.streaming() && agent.with(|item| Some(&item.id) == selected.as_ref())
            },
            || {
                view()
                    .absolute()
                    .right(px(-1.0))
                    .bottom(px(-1.0))
                    .size(px(10.0))
                    .rounded_full()
                    .bg(rgb(0x16a34a))
                    .border(px(2.0))
                    .border_color(move || theme().sidebar)
            },
        ))
}

fn agent_row(store: Store, agent: ReadSignal<Agent>) -> impl IntoElement {
    let id = agent.with(|item| item.id.clone());
    let summary_id = id.clone();
    let shape = agent.with(Agent::shape);
    button()
        .accessibility_label(move || {
            Some(SharedString::from(agent.with(|item| item.name.clone())))
        })
        .w_full()
        .flex_row()
        .items_center()
        .gap(px(10.0))
        .px(px(9.0))
        .py(px(7.5))
        .rounded(px(12.0))
        .cursor_pointer()
        .transition_colors()
        .border(px(0.5))
        .border_color(move || {
            let selected = store.selected_agent.get();
            let active = agent.with(|item| Some(&item.id) == selected.as_ref());
            if active {
                theme().sidebar_border
            } else {
                rgba(0x00000000).into()
            }
        })
        .bg(move || {
            let selected = store.selected_agent.get();
            let active = agent.with(|item| Some(&item.id) == selected.as_ref());
            if active {
                theme().sidebar_accent
            } else {
                rgba(0x00000000).into()
            }
        })
        .hover(|style| style.bg(move || theme().sidebar_accent))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_color(move || theme().ring)
        })
        .on_press(move || store.select_agent(id.clone()))
        .child(bot_avatar_with_presence(store, agent, shape, 34.0))
        .child(
            view()
                .flex_1()
                .min_w(px(0.0))
                .gap(px(1.5))
                .child(
                    text(move || agent.with(|item| item.name.clone()))
                        .number_of_lines(1)
                        .text_size(px(13.5))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(move || theme().sidebar_foreground),
                )
                .child(
                    text(move || store.preview(&summary_id))
                        .number_of_lines(1)
                        .text_size(px(12.0))
                        .text_color(move || theme().muted_foreground),
                ),
        )
}

fn settings_gear_trigger(store: Store, compact: bool) -> impl IntoElement {
    let toggle_settings = move || {
        if store.route.get() == Route::Settings {
            store.open_chat();
        } else {
            store.open_settings();
        }
    };
    view()
        .tooltip(
            view()
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(8.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().popover)
                .shadow_sm()
                .child(
                    text(move || {
                        if store.is_connected() {
                            format!(
                                "Settings · {} ({})",
                                store.connection_badge(),
                                store.host_label()
                            )
                        } else {
                            "Settings · Offline".to_owned()
                        }
                    })
                    .text_size(px(11.5))
                    .font_weight(FontWeight::MEDIUM)
                    .text_color(move || theme().popover_foreground),
                ),
        )
        .child(
            when(
                move || !compact && !store.is_connected(),
                move || {
                    button()
                        .accessibility_label("Settings (Offline)")
                        .flex_row()
                        .items_center()
                        .gap(px(6.0))
                        .px(px(9.0))
                        .py(px(5.0))
                        .rounded_full()
                        .cursor_pointer()
                        .transition_colors()
                        .border(px(0.5))
                        .border_color(move || theme().border)
                        .bg(move || theme().card)
                        .hover(|style| style.bg(move || theme().sidebar_accent))
                        .focus(|style| {
                            style
                                .outline(px(1.5))
                                .outline_offset(px(1.5))
                                .outline_color(move || theme().ring)
                        })
                        .on_press(toggle_settings)
                        .child(ui::glyph_muted(store, "gear", 15.0))
                        .child(view().size(px(6.5)).rounded_full().bg(rgb(0xd97706)))
                        .child(
                            text("Offline")
                                .text_size(px(12.0))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(move || theme().foreground),
                        )
                },
            )
            .otherwise(move || {
                button()
                    .accessibility_label("Settings")
                    .relative()
                    .size(px(30.0))
                    .rounded_full()
                    .flex_row()
                    .items_center()
                    .justify_center()
                    .cursor_pointer()
                    .transition_colors()
                    .bg(move || {
                        if store.route.get() == Route::Settings {
                            theme().sidebar_accent
                        } else {
                            rgba(0x00000000).into()
                        }
                    })
                    .hover(|style| style.bg(move || theme().sidebar_accent))
                    .focus(|style| {
                        style
                            .outline(px(1.5))
                            .outline_offset(px(1.5))
                            .outline_color(move || theme().ring)
                    })
                    .on_press(toggle_settings)
                    .child(ui::glyph_muted(store, "gear", 16.0))
                    .child(when(
                        move || compact && !store.is_connected(),
                        || {
                            view()
                                .absolute()
                                .right(px(3.0))
                                .top(px(3.0))
                                .size(px(7.0))
                                .rounded_full()
                                .bg(rgb(0xd97706))
                        },
                    ))
            }),
        )
}

fn connection_row(store: Store) -> impl IntoElement {
    view()
        .h(px(48.0))
        .flex_row()
        .items_center()
        .justify_between()
        .px(px(10.0))
        .border_t(px(0.5))
        .border_color(move || theme().sidebar_border)
        .child(settings_gear_trigger(store, false))
        .child(ui::icon_button(
            store,
            "Collapse sidebar",
            "sidebar",
            ui::Circle::Bare,
            || true,
            move || store.toggle_sidebar(),
        ))
}

fn details(store: Store) -> impl IntoElement {
    when(
        move || store.details_open.get(),
        move || {
            view()
                .w(px(DETAILS))
                .flex_shrink_0()
                .h_full()
                .overflow_hidden()
                .bg(move || theme().sidebar)
                .border_l(px(0.5))
                .border_color(move || theme().border)
                .child(details_bar(store))
                .child(
                    scroll().flex_1().min_h(px(0.0)).child(
                        view()
                            .px(px(14.0))
                            .pb(px(24.0))
                            .gap(px(14.0))
                            .child(identity(store))
                            .child(tabs(store))
                            .child(
                                when(
                                    move || store.memory_tab.get(),
                                    move || memory_and_timers_tab(store),
                                )
                                .otherwise(move || activity_tab(store)),
                            ),
                    ),
                )
        },
    )
}

fn details_bar(store: Store) -> impl IntoElement {
    view()
        .h(move || bar_height())
        .flex_row()
        .items_center()
        .px(px(12.0))
        .pr(move || title_bar().right + px(12.0))
        .window_drag(true)
        .child(when(
            move || store.selected_agent.get().is_some(),
            move || {
                button()
                    .accessibility_label("Manage bot")
                    .flex_row()
                    .items_center()
                    .gap(px(5.0))
                    .px(px(9.0))
                    .py(px(5.0))
                    .rounded_full()
                    .cursor_pointer()
                    .transition_colors()
                    .hover(|style| style.bg(move || theme().accent))
                    .on_press(move || store.open_edit_agent())
                    .child(ui::glyph_muted(store, "edit", 13.0))
                    .child(
                        text("Manage")
                            .text_size(px(12.0))
                            .font_weight(FontWeight::MEDIUM)
                            .text_color(move || theme().muted_foreground),
                    )
            },
        ))
        .child(view().flex_1().window_drag(true))
        .child(ui::icon_button(
            store,
            "Close details",
            "close",
            ui::Circle::Bare,
            || true,
            move || store.close_details(),
        ))
}

fn identity(store: Store) -> impl IntoElement {
    view()
        .items_center()
        .gap(px(6.0))
        .pt(px(2.0))
        .child(ui::blob_live(move || store.active_agent_shape(), 62.0))
        .child(
            text(move || store.active_agent_name())
                .text_size(px(16.5))
                .font_weight(FontWeight::SEMIBOLD)
                .number_of_lines(1),
        )
        .child(
            ui::quiet(move || {
                let model = store
                    .active_agent()
                    .map(|a| a.default_model_id)
                    .filter(|m| !m.trim().is_empty())
                    .or_else(|| store.primary_binding().map(|b| b.model_id));
                let sock = store.socket_label.get();
                match model {
                    Some(m) if !m.is_empty() => format!("{m} · {sock}"),
                    _ => sock,
                }
            })
            .text_center()
            .number_of_lines(2),
        )
        .child(when(
            move || {
                store
                    .current_session
                    .get()
                    .is_some_and(|sess| !sess.taints.is_empty())
            },
            move || {
                view()
                    .flex_row()
                    .flex_wrap()
                    .justify_center()
                    .gap(px(4.0))
                    .pt(px(2.0))
                    .child(each(
                        move || {
                            store
                                .current_session
                                .get()
                                .map(|sess| sess.taints)
                                .unwrap_or_default()
                        },
                        |taint| taint.clone(),
                        move |taint, _| {
                            view()
                                .px(px(8.0))
                                .py(px(2.5))
                                .rounded_full()
                                .bg(move || {
                                    if ui::is_dark(store) {
                                        rgb(0x3f1219)
                                    } else {
                                        rgb(0xfff1f2)
                                    }
                                })
                                .border(px(0.5))
                                .border_color(move || {
                                    if ui::is_dark(store) {
                                        rgb(0x7f1d1d)
                                    } else {
                                        rgb(0xfecdd3)
                                    }
                                })
                                .child(
                                    text(move || format!("taint: {}", taint.get()))
                                        .text_size(px(11.0))
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(move || {
                                            if ui::is_dark(store) {
                                                rgb(0xfca5a5)
                                            } else {
                                                rgb(0xb91c1c)
                                            }
                                        }),
                                )
                        },
                    ))
            },
        ))
}

fn tabs(store: Store) -> impl IntoElement {
    view()
        .w_full()
        .flex_row()
        .p(px(2.5))
        .gap(px(2.0))
        .rounded(px(11.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().muted)
        .child(tab_button(store, "Activity", false))
        .child(tab_button(store, "Memory & Timers", true))
}

fn tab_button(store: Store, label: &'static str, memory_on: bool) -> impl IntoElement {
    button()
        .flex_1()
        .flex_row()
        .items_center()
        .justify_center()
        .py(px(5.5))
        .px(px(10.0))
        .rounded(px(8.5))
        .cursor_pointer()
        .transition_colors()
        .border(px(0.5))
        .border_color(move || {
            if store.memory_tab.get() == memory_on {
                theme().border
            } else {
                rgba(0x00000000).into()
            }
        })
        .bg(move || {
            if store.memory_tab.get() == memory_on {
                theme().card
            } else {
                rgba(0x00000000).into()
            }
        })
        .shadow_sm()
        .style_when(
            move || store.memory_tab.get() != memory_on,
            |style| style.shadow_none(),
        )
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_color(move || theme().ring)
        })
        .accessibility_label(label)
        .on_press(move || store.show_memory_tab(memory_on))
        .child(
            text(label)
                .text_size(px(12.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || {
                    if store.memory_tab.get() == memory_on {
                        theme().foreground
                    } else {
                        theme().muted_foreground
                    }
                }),
        )
}

fn activity_tab(store: Store) -> impl IntoElement {
    view()
        .gap(px(12.0))
        .child(hands_card(store))
        .child(hand_tasks_section(store))
        .child(trajectory_section(store))
}

fn hands_card(store: Store) -> impl IntoElement {
    view()
        .gap(px(6.0))
        .child(ui::section_label("Bot's computer"))
        .child(
            card()
                .gap(px(8.0))
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .child(ui::quiet("Sandbox").flex_1())
                        .child(
                            text(move || {
                                store
                                    .active_agent()
                                    .map(|a| {
                                        if a.sandbox_driver.is_empty() {
                                            "none".to_owned()
                                        } else {
                                            a.sandbox_driver
                                        }
                                    })
                                    .unwrap_or_else(|| "none".to_owned())
                            })
                            .text_size(px(12.0))
                            .font_weight(FontWeight::MEDIUM),
                        ),
                )
                .child(
                    view()
                        .pt(px(8.0))
                        .border_t(px(0.5))
                        .border_color(move || theme().border)
                        .flex_row()
                        .items_center()
                        .child(ui::quiet("Coding").flex_1())
                        .child(
                            text(move || {
                                store
                                    .active_agent()
                                    .map(|a| {
                                        if a.coding_driver.is_empty() {
                                            "disabled".to_owned()
                                        } else {
                                            a.coding_driver
                                        }
                                    })
                                    .unwrap_or_else(|| "disabled".to_owned())
                            })
                            .text_size(px(12.0))
                            .font_weight(FontWeight::MEDIUM),
                        ),
                ),
        )
}

fn hand_tasks_section(store: Store) -> impl IntoElement {
    when(
        move || !store.hand_tasks.with(Vec::is_empty),
        move || {
            view()
                .gap(px(6.0))
                .child(ui::section_label("Hand tasks"))
                .child(card().gap(px(4.0)).child(each(
                    move || store.hand_tasks.get(),
                    |task| task.id.clone(),
                    move |task, _| hand_task_row(store, task),
                )))
        },
    )
}

fn hand_task_row(store: Store, task: ReadSignal<HandTask>) -> impl IntoElement {
    let key = format!("hand:{}", task.with(|item| item.id.clone()));
    let press_key = key.clone();
    let open_key = key.clone();
    button()
        .w_full()
        .py(px(6.0))
        .px(px(6.0))
        .rounded(px(9.0))
        .cursor_pointer()
        .transition_colors()
        .hover(|style| style.bg(move || theme().accent))
        .on_press(move || store.toggle_expanded(press_key.clone()))
        .child(
            view()
                .w_full()
                .gap(px(3.0))
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .gap(px(6.0))
                        .child(ui::tinted("clock", "#3b7bbf"))
                        .child(
                            text(move || {
                                task.with(|t| format!("{} ({})", t.slot, t.driver))
                            })
                            .flex_1()
                            .text_size(px(12.5))
                            .font_weight(FontWeight::MEDIUM)
                            .number_of_lines(1),
                        )
                        .child(ui::quiet(move || task.with(|t| t.status.clone()))),
                )
                .child(
                    text(move || task.with(|t| t.summary.clone()))
                        .text_size(px(11.5))
                        .text_color(move || theme().muted_foreground)
                        .number_of_lines(2),
                )
                .child(when(
                    move || {
                        store.is_expanded(&open_key)
                            && task.with(|t| !t.result_json.trim().is_empty())
                    },
                    move || {
                        view()
                            .mt(px(4.0))
                            .p(px(8.0))
                            .rounded(px(8.0))
                            .bg(move || theme().muted)
                            .child(
                                text(move || task.with(|t| t.result_json.clone()))
                                    .select_text()
                                    .text_size(px(11.0))
                                    .text_color(move || theme().foreground),
                            )
                    },
                )),
        )
}

fn trajectory_section(store: Store) -> impl IntoElement {
    view()
        .gap(px(6.0))
        .child(ui::section_label("Tool & thinking activity"))
        .child(
            when(
                move || store.activities().is_empty(),
                || {
                    card().child(ui::quiet(
                        "No tool calls or thinking blocks in this conversation yet.",
                    ))
                },
            )
            .otherwise(move || {
                card().gap(px(2.0)).child(each(
                    move || store.activities(),
                    |item| item.id.clone(),
                    move |item, _| trajectory_row(store, item),
                ))
            }),
        )
}

fn trajectory_row(store: Store, row: ReadSignal<ToolActivitySummary>) -> impl IntoElement {
    let key = format!("act:{}", row.with(|item| item.id.clone()));
    let press_key = key.clone();
    let check_key = key.clone();
    let chevron_key = key;
    button()
        .accessibility_label(move || {
            Some(SharedString::from(
                row.with(|item| format!("{} ({})", item.title, item.status)),
            ))
        })
        .w_full()
        .py(px(6.0))
        .px(px(6.0))
        .rounded(px(9.0))
        .cursor_pointer()
        .transition_colors()
        .hover(|style| style.bg(move || theme().accent))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_color(move || theme().ring)
        })
        .on_press(move || store.toggle_expanded(press_key.clone()))
        .child(
            view()
                .w_full()
                .gap(px(4.0))
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .gap(px(8.0))
                        .child(ui::tinted_live(move || {
                            row.with(|item| {
                                let icon = if item.kind == "thinking" {
                                    "sparkle"
                                } else {
                                    "terminal"
                                };
                                let color = if item.is_error {
                                    "#dc2626"
                                } else if item.kind == "thinking" {
                                    "#d97736"
                                } else {
                                    "#2b8a6e"
                                };
                                (icon, color)
                            })
                        }))
                        .child(
                            view()
                                .flex_1()
                                .min_w(px(0.0))
                                .child(
                                    text(move || row.with(|item| item.title.clone()))
                                        .number_of_lines(1)
                                        .text_size(px(12.5))
                                        .font_weight(FontWeight::MEDIUM),
                                )
                                .child(
                                    text(move || row.with(|item| item.status.clone()))
                                        .number_of_lines(1)
                                        .text_size(px(11.0))
                                        .text_color(move || theme().muted_foreground),
                                ),
                        )
                        .child(
                            when(
                                move || store.is_expanded(&chevron_key),
                                move || ui::glyph_muted(store, "chevron-down", 13.0),
                            )
                            .otherwise(move || ui::glyph_muted(store, "chevron-right", 13.0)),
                        ),
                )
                .child(when(
                    move || store.is_expanded(&check_key),
                    move || {
                        view()
                            .p(px(8.0))
                            .rounded(px(8.0))
                            .bg(move || theme().muted)
                            .child(
                                text(move || row.with(|item| item.detail.clone()))
                                    .select_text()
                                    .text_size(px(11.0))
                                    .text_color(move || theme().foreground),
                            )
                    },
                )),
        )
}

fn memory_and_timers_tab(store: Store) -> impl IntoElement {
    view()
        .gap(px(14.0))
        .child(timers_section(store))
        .child(memories_section(store))
}

fn timers_section(store: Store) -> impl IntoElement {
    view()
        .gap(px(6.0))
        .child(ui::section_label("Routines & timers"))
        .child(
            when(
                move || store.timers.with(Vec::is_empty),
                || card().child(ui::quiet("No active timers on this session.")),
            )
            .otherwise(move || {
                card().gap(px(6.0)).child(each(
                    move || store.timers.get(),
                    |timer| timer.id.clone(),
                    move |timer, _| timer_row(store, timer),
                ))
            }),
        )
        .child(
            card()
                .gap(px(7.0))
                .child(ui::quiet("Add reminder timer"))
                .child(
                    ui::field("Timer name")
                        .value(move || store.timer_name.get())
                        .on_change(move |v: &str| store.timer_name.set(v.to_owned())),
                )
                .child(
                    ui::field("Delay seconds (60) or cron (*/5 * * * *)")
                        .value(move || store.timer_schedule.get())
                        .on_change(move |v: &str| store.timer_schedule.set(v.to_owned())),
                )
                .child(
                    ui::field("Wake prompt")
                        .value(move || store.timer_prompt.get())
                        .on_change(move |v: &str| store.timer_prompt.set(v.to_owned())),
                )
                .child(view().flex_row().pt(px(2.0)).child(ui::text_button(
                    "Add timer",
                    false,
                    move || store.selected_session.get().is_some(),
                    move || store.add_timer(),
                ))),
        )
}

fn timer_row(store: Store, timer_sig: ReadSignal<Timer>) -> impl IntoElement {
    let id = timer_sig.with(|t| t.id.clone());
    view()
        .flex_row()
        .items_center()
        .gap(px(8.0))
        .py(px(4.0))
        .child(ui::tinted("clock", "#3b7bbf"))
        .child(
            view()
                .flex_1()
                .min_w(px(0.0))
                .gap(px(2.0))
                .child(
                    text(move || timer_sig.with(|t| t.name.clone()))
                        .text_size(px(12.5))
                        .font_weight(FontWeight::MEDIUM)
                        .number_of_lines(1),
                )
                .child(ui::quiet(move || {
                    timer_sig.with(|t| {
                        if t.cron_expr.is_empty() {
                            format!("Next: {}", t.next_fire_at)
                        } else {
                            format!("Cron: {}", t.cron_expr)
                        }
                    })
                }))
                .child(
                    text(move || timer_sig.with(|t| t.prompt.clone()))
                        .text_size(px(11.0))
                        .text_color(move || theme().muted_foreground)
                        .number_of_lines(2),
                ),
        )
        .child(ui::icon_button(
            store,
            "Delete timer",
            "trash",
            ui::Circle::Bare,
            || true,
            move || store.remove_timer(id.clone()),
        ))
}

fn memories_section(store: Store) -> impl IntoElement {
    view()
        .gap(px(6.0))
        .child(ui::section_label("Memory (/memories/)"))
        .child(
            view()
                .flex_row()
                .items_center()
                .gap(px(6.0))
                .child(
                    ui::field("Search memories…")
                        .flex_1()
                        .value(move || store.memory_query.get())
                        .on_change(move |v: &str| store.memory_query.set(v.to_owned()))
                        .on_submit(move |_: &str| store.run_memory_search()),
                )
                .child(ui::icon_button(
                    store,
                    "Run memory search",
                    "search",
                    ui::Circle::Surface,
                    || true,
                    move || store.run_memory_search(),
                )),
        )
        .child(when(
            move || !store.memory_hits.with(Vec::is_empty),
            move || {
                card().gap(px(6.0)).child(each(
                    move || store.memory_hits.get(),
                    |hit| hit.chunk.id.clone(),
                    |hit, _| memory_hit_row(hit),
                ))
            },
        ))
        .child(
            when(
                move || store.memories.with(Vec::is_empty),
                || card().child(ui::quiet("No memory files saved for this bot yet.")),
            )
            .otherwise(move || {
                card().gap(px(2.0)).child(each(
                    move || store.memories.get(),
                    |file| file.path.clone(),
                    move |file, _| memory_file_row(store, file),
                ))
            }),
        )
        .child(
            card()
                .gap(px(7.0))
                .child(ui::quiet("Write memory file"))
                .child(
                    ui::field("/memories/notes.md")
                        .value(move || store.memory_path.get())
                        .on_change(move |v: &str| store.memory_path.set(v.to_owned())),
                )
                .child(
                    view()
                        .flex_row()
                        .flex_wrap()
                        .gap(px(4.0))
                        .children(MEMORY_LAYERS.into_iter().map(|layer| {
                            ui::pill_choice(
                                layer,
                                move || store.memory_layer.get() == layer,
                                move || store.memory_layer.set(layer.to_owned()),
                            )
                        })),
                )
                .child(
                    input()
                        .placeholder("Markdown memory content")
                        .multiline(true)
                        .min_h(px(64.0))
                        .px(px(10.0))
                        .py(px(8.0))
                        .rounded(px(10.0))
                        .border(px(0.5))
                        .border_color(move || theme().input)
                        .bg(move || theme().card)
                        .text_size(px(12.0))
                        .text_color(move || theme().foreground)
                        .focus(|style| style.border_color(move || theme().ring))
                        .value(move || store.memory_content.get())
                        .on_change(move |v: &str| store.memory_content.set(v.to_owned())),
                )
                .child(view().flex_row().pt(px(2.0)).child(ui::text_button(
                    "Save memory",
                    false,
                    move || store.selected_agent.get().is_some(),
                    move || store.save_memory_file(),
                ))),
        )
}

fn memory_hit_row(hit: ReadSignal<ScoredMemoryChunk>) -> impl IntoElement {
    view()
        .py(px(4.0))
        .gap(px(2.0))
        .child(
            text(move || {
                hit.with(|h| format!("{} ({:.3})", h.chunk.file_path, h.rrf_score))
            })
            .text_size(px(12.0))
            .font_weight(FontWeight::MEDIUM)
            .number_of_lines(1),
        )
        .child(
            text(move || hit.with(|h| h.chunk.content.clone()))
                .text_size(px(11.0))
                .text_color(move || theme().muted_foreground)
                .number_of_lines(3),
        )
}

fn memory_file_row(store: Store, file: ReadSignal<MemoryFile>) -> impl IntoElement {
    let key = format!("mem:{}", file.with(|f| f.path.clone()));
    let press_key = key.clone();
    let check_key = key;
    button()
        .w_full()
        .py(px(6.0))
        .px(px(6.0))
        .rounded(px(9.0))
        .cursor_pointer()
        .transition_colors()
        .hover(|style| style.bg(move || theme().accent))
        .on_press(move || store.toggle_expanded(press_key.clone()))
        .child(
            view()
                .w_full()
                .gap(px(4.0))
                .child(
                    view()
                        .flex_row()
                        .items_center()
                        .gap(px(6.0))
                        .child(
                            text(move || file.with(|f| f.path.clone()))
                                .flex_1()
                                .text_size(px(12.0))
                                .font_weight(FontWeight::MEDIUM)
                                .number_of_lines(1),
                        )
                        .child(ui::quiet(move || {
                            file.with(|f| format!("{} v{}", f.layer, f.version))
                        })),
                )
                .child(when(
                    move || store.is_expanded(&check_key),
                    move || {
                        view()
                            .p(px(8.0))
                            .rounded(px(8.0))
                            .bg(move || theme().muted)
                            .child(
                                text(move || file.with(|f| f.content.clone()))
                                    .select_text()
                                    .text_size(px(11.0))
                                    .text_color(move || theme().foreground),
                            )
                    },
                )),
        )
}

fn card() -> View {
    view()
        .p(px(12.0))
        .gap(px(2.0))
        .rounded(px(14.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().card)
}
