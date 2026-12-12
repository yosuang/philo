use nsh_base::{
    SelectEntry, SelectItem, button, collapsible, dialog, select, tab, tabs, theme,
};
use nsh_core::element::desktop::title_bar;
use nsh_core::prelude::*;

use crate::model::{
    DIALECT_ANTHROPIC_MESSAGES, DIALECT_OPENAI_CHAT, DIALECT_OPENAI_RESPONSES, DiscoveredModel,
    ModelEndpoint, SUPPORTED_DIALECTS,
};
use crate::store::{AppearanceChoice, SettingsTab, Store};
use crate::ui::{self, BadgeTone, ButtonSize, ButtonVariant, Circle};

const SETTINGS_TABS: [SettingsTab; 3] = [
    SettingsTab::General,
    SettingsTab::Server,
    SettingsTab::Models,
];

const APPEARANCES: [AppearanceChoice; 3] = [
    AppearanceChoice::System,
    AppearanceChoice::Light,
    AppearanceChoice::Dark,
];

const SETTINGS_SIDEBAR_W: f32 = 236.0;
const COMPACT_SETTINGS_W: f32 = 720.0;
const SETTINGS_CONTENT_MAX_W: f32 = 660.0;

/// Full-window independent Settings shell (Linear / Codex pattern).
/// Replaces the main Bot sidebar + chat chrome completely so there is only
/// one navigation column in the window.
pub fn window_shell(store: Store) -> impl IntoElement {
    let is_compact = move || try_os().is_some() && window().width.0 < COMPACT_SETTINGS_W;

    nsh_core::prelude::view()
        .flex_1()
        .min_h(px(0.0))
        .min_w(px(0.0))
        .h_full()
        .overflow_hidden()
        .bg(move || theme().background)
        .text_color(move || theme().foreground)
        .child(
            when(is_compact, move || compact_shell(store))
                .otherwise(move || split_shell(store)),
        )
        .child(when(
            move || store.endpoint_editor_open.get(),
            move || endpoint_editor_dialog(store),
        ))
}

fn bar_height() -> Points {
    px(52.0)
}

fn split_shell(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .flex_1()
        .min_h(px(0.0))
        .flex_row()
        .overflow_hidden()
        .child(settings_sidebar(store))
        .child(content_column(store))
}

fn settings_sidebar(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .w(px(SETTINGS_SIDEBAR_W))
        .flex_shrink_0()
        .h_full()
        .overflow_hidden()
        .bg(move || theme().sidebar)
        .border_r(px(0.5))
        .border_color(move || theme().sidebar_border)
        .child(
            // Traffic-light safe drag strip aligned with main window title bar
            nsh_core::prelude::view()
                .w_full()
                .h(move || bar_height())
                .flex_shrink_0()
                .window_drag(true),
        )
        .child(
            nsh_core::prelude::view()
                .flex_1()
                .min_h(px(0.0))
                .px(px(12.0))
                .pb(px(12.0))
                .gap(px(14.0))
                .child(back_to_app_button(store))
                .child(
                    nsh_core::prelude::view()
                        .flex_1()
                        .gap(px(6.0))
                        .child(
                            text("Settings")
                                .px(px(10.0))
                                .text_size(px(11.5))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(move || theme().muted_foreground),
                        )
                        .child(
                            tabs()
                                .gap(px(2.0))
                                .indicator_style(|s| {
                                    s.left(px(0.0))
                                        .right(px(0.0))
                                        .rounded(px(9.0))
                                        .border(px(0.5))
                                        .border_color(move || theme().sidebar_border)
                                        .bg(move || theme().sidebar_accent)
                                })
                                .children(SETTINGS_TABS.into_iter().map(|entry| {
                                    let selected = move || store.settings_tab.get() == entry;
                                    tab()
                                        .selected(selected)
                                        .on_press(move |_: &()| store.settings_tab.set(entry))
                                        .w_full()
                                        .h(px(34.0))
                                        .flex_row()
                                        .items_center()
                                        .gap(px(9.0))
                                        .px(px(10.0))
                                        .rounded(px(9.0))
                                        .hover(|s| {
                                            s.bg(move || theme().sidebar_accent.opacity(0.55))
                                        })
                                        .focus(|style| {
                                            style
                                                .outline(px(1.5))
                                                .outline_offset(px(1.0))
                                                .outline_color(move || theme().ring)
                                        })
                                        .child(tab_icon(store, entry, selected))
                                        .child(
                                            text(entry.label())
                                                .flex_1()
                                                .text_size(px(13.0))
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(move || {
                                                    if selected() {
                                                        theme().sidebar_foreground
                                                    } else {
                                                        theme().muted_foreground
                                                    }
                                                }),
                                        )
                                        .child(when(
                                            move || {
                                                entry == SettingsTab::Models
                                                    && !store.endpoints.with(Vec::is_empty)
                                            },
                                            move || {
                                                text(move || {
                                                    store.endpoints.with(|v| v.len().to_string())
                                                })
                                                .text_size(px(11.0))
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(move || theme().muted_foreground)
                                            },
                                        ))
                                })),
                        ),
                ),
        )
        .child(sidebar_status_footer(store))
}

fn back_to_app_button(store: Store) -> impl IntoElement {
    button()
        .accessibility_label("Back to chat")
        .w_full()
        .h(px(32.0))
        .px(px(10.0))
        .rounded(px(8.0))
        .flex_row()
        .items_center()
        .gap(px(7.0))
        .transition_colors()
        .hover(|s| s.bg(move || theme().sidebar_accent))
        .active(|s| s.opacity(0.84))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.0))
                .outline_color(move || theme().ring)
        })
        .on_press(move || store.open_chat())
        .child(ui::glyph_muted(store, "arrow-left", 14.0))
        .child(
            text("Back to app")
                .text_size(px(13.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || theme().sidebar_foreground),
        )
}

fn sidebar_status_footer(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .px(px(10.0))
        .py(px(10.0))
        .border_t(px(0.5))
        .border_color(move || theme().sidebar_border)
        .child(
            button()
                .accessibility_label("Open server settings")
                .w_full()
                .px(px(8.0))
                .py(px(6.0))
                .rounded(px(8.0))
                .flex_row()
                .items_center()
                .gap(px(8.0))
                .transition_colors()
                .hover(|s| s.bg(move || theme().sidebar_accent))
                .focus(|style| {
                    style
                        .outline(px(1.5))
                        .outline_offset(px(1.0))
                        .outline_color(move || theme().ring)
                })
                .on_press(move || store.settings_tab.set(SettingsTab::Server))
                .child(ui::status_dot(move || store.connection_badge()))
                .child(
                    nsh_core::prelude::view()
                        .flex_1()
                        .min_w(px(0.0))
                        .gap(px(1.0))
                        .child(
                            text(move || store.connection_badge().to_owned())
                                .text_size(px(12.0))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(move || theme().sidebar_foreground)
                                .number_of_lines(1),
                        )
                        .child(
                            text(move || store.host_label())
                                .text_size(px(11.0))
                                .text_color(move || theme().muted_foreground)
                                .number_of_lines(1),
                        ),
                ),
        )
}

fn content_column(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .flex_1()
        .min_w(px(0.0))
        .min_h(px(0.0))
        .h_full()
        .overflow_hidden()
        .child(
            // Clean window drag bar with subtle right close button
            nsh_core::prelude::view()
                .w_full()
                .h(move || bar_height())
                .flex_shrink_0()
                .flex_row()
                .items_center()
                .justify_end()
                .pr(move || title_bar().right + px(14.0))
                .window_drag(true)
                .child(ui::icon_button(
                    store,
                    "Close settings (Esc)",
                    "close",
                    Circle::Bare,
                    || true,
                    move || store.open_chat(),
                )),
        )
        .child(settings_notice_banner(store))
        .child(pane_scroll(store))
}

fn compact_shell(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .flex_1()
        .min_h(px(0.0))
        .overflow_hidden()
        .child(
            nsh_core::prelude::view()
                .w_full()
                .h(move || bar_height())
                .flex_shrink_0()
                .flex_row()
                .items_center()
                .justify_between()
                .pl(move || title_bar().left + px(12.0))
                .pr(move || title_bar().right + px(12.0))
                .border_b(px(0.5))
                .border_color(move || theme().border)
                .window_drag(true)
                .child(ui::icon_text_button(
                    store,
                    "arrow-left",
                    "Back",
                    ButtonVariant::Ghost,
                    ButtonSize::Sm,
                    || true,
                    move || store.open_chat(),
                ))
                .child(
                    text("Settings")
                        .text_size(px(13.5))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(move || theme().foreground),
                )
                .child(ui::icon_button(
                    store,
                    "Close settings",
                    "close",
                    Circle::Bare,
                    || true,
                    move || store.open_chat(),
                )),
        )
        .child(
            nsh_core::prelude::view()
                .w_full()
                .px(px(20.0))
                .py(px(10.0))
                .border_b(px(0.5))
                .border_color(move || theme().border)
                .child(
                    tabs()
                        .flex_row()
                        .self_start()
                        .gap(px(2.0))
                        .p(px(3.0))
                        .rounded(px(9.0))
                        .border(px(0.5))
                        .border_color(move || theme().border)
                        .bg(move || theme().muted)
                        .indicator_style(move |s| {
                            s.top(px(3.0))
                                .bottom(px(3.0))
                                .rounded(px(6.0))
                                .bg(move || {
                                    if ui::is_dark(store) {
                                        theme().accent
                                    } else {
                                        theme().card
                                    }
                                })
                                .shadow_sm()
                        })
                        .children(SETTINGS_TABS.into_iter().map(|entry| {
                            let selected = move || store.settings_tab.get() == entry;
                            tab()
                                .selected(selected)
                                .on_press(move |_: &()| store.settings_tab.set(entry))
                                .flex_row()
                                .items_center()
                                .gap(px(6.0))
                                .px(px(11.0))
                                .py(px(5.0))
                                .rounded(px(6.0))
                                .focus(|style| {
                                    style
                                        .outline(px(1.5))
                                        .outline_offset(px(1.0))
                                        .outline_color(move || theme().ring)
                                })
                                .child(tab_icon(store, entry, selected))
                                .child(
                                    text(entry.label())
                                        .text_size(px(12.0))
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(move || {
                                            if selected() {
                                                theme().foreground
                                            } else {
                                                theme().muted_foreground
                                            }
                                        }),
                                )
                        })),
                ),
        )
        .child(settings_notice_banner(store))
        .child(pane_scroll(store))
}

fn settings_notice_banner(store: Store) -> impl IntoElement {
    when(
        move || store.banner_text().is_some() && !store.endpoint_editor_open.get(),
        move || {
            nsh_core::prelude::view()
                .w_full()
                .items_center()
                .px(px(32.0))
                .pb(px(6.0))
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .max_w(px(SETTINGS_CONTENT_MAX_W))
                        .px(px(13.0))
                        .py(px(8.0))
                        .rounded(px(10.0))
                        .border(px(0.5))
                        .border_color(move || theme().border)
                        .bg(move || theme().card)
                        .flex_row()
                        .items_center()
                        .gap(px(8.0))
                        .child(
                            text(move || store.banner_text().unwrap_or_default())
                                .flex_1()
                                .number_of_lines(2)
                                .text_size(px(12.5))
                                .text_color(move || theme().foreground),
                        )
                        .child(ui::icon_button(
                            store,
                            "Dismiss notice",
                            "close",
                            Circle::Bare,
                            || true,
                            move || store.dismiss_banner(),
                        )),
                )
        },
    )
}

fn tab_icon(
    store: Store,
    entry: SettingsTab,
    selected: impl Fn() -> bool + 'static,
) -> impl IntoElement {
    let name = entry.icon();
    when(selected, move || ui::glyph_size(store, name, false, 15.0))
        .otherwise(move || ui::glyph_muted(store, name, 15.0))
}

fn pane_scroll(store: Store) -> impl IntoElement {
    scroll()
        .flex_1()
        .min_h(px(0.0))
        .min_w(px(0.0))
        .child(
            nsh_core::prelude::view()
                .w_full()
                .max_w(px(SETTINGS_CONTENT_MAX_W))
                .self_center()
                .px(px(32.0))
                .pt(px(8.0))
                .pb(px(36.0))
                .gap(px(24.0))
                .child(when(
                    move || store.settings_tab.get() == SettingsTab::General,
                    move || general_pane(store),
                ))
                .child(when(
                    move || store.settings_tab.get() == SettingsTab::Server,
                    move || server_pane(store),
                ))
                .child(when(
                    move || store.settings_tab.get() == SettingsTab::Models,
                    move || models_pane(store),
                )),
        )
}

fn pane_header(title: &'static str, subtitle: &'static str) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .gap(px(4.0))
        .child(
            text(title)
                .text_size(px(22.0))
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(move || theme().foreground),
        )
        .child(
            text(subtitle)
                .text_size(px(13.0))
                .text_color(move || theme().muted_foreground),
        )
}

fn pane_header_with_action(
    title: &'static str,
    subtitle: &'static str,
    trailing: impl IntoElement,
) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .flex_row()
        .items_start()
        .justify_between()
        .gap(px(16.0))
        .child(
            nsh_core::prelude::view()
                .flex_1()
                .min_w(px(0.0))
                .gap(px(4.0))
                .child(
                    text(title)
                        .text_size(px(22.0))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(move || theme().foreground),
                )
                .child(
                    text(subtitle)
                        .text_size(px(13.0))
                        .text_color(move || theme().muted_foreground),
                ),
        )
        .child(trailing)
}

fn section_heading(title: &'static str) -> impl IntoElement {
    text(title)
        .text_size(px(12.0))
        .font_weight(FontWeight::SEMIBOLD)
        .text_color(move || theme().muted_foreground)
}

// ---------------------------------------------------------------------------
// General pane
// ---------------------------------------------------------------------------

fn general_pane(store: Store) -> impl IntoElement {
    let mod_key = if cfg!(target_os = "macos") { "⌘" } else { "Ctrl" };
    let shortcuts: [(&'static str, String); 6] = [
        ("New bot", format!("{mod_key} N")),
        ("Search bots", format!("{mod_key} F")),
        ("Open settings", format!("{mod_key} ,")),
        ("Toggle sidebar", format!("{mod_key} ⇧ B")),
        ("Toggle details", format!("{mod_key} ⇧ D")),
        ("Dismiss or go back", "Esc".to_owned()),
    ];

    nsh_core::prelude::view()
        .w_full()
        .gap(px(24.0))
        .child(pane_header(
            "General",
            "Appearance and desktop preferences.",
        ))
        .child(
            nsh_core::prelude::view()
                .w_full()
                .gap(px(8.0))
                .child(section_heading("Appearance"))
                .child(ui::group_card().child(ui::setting_row(
                    "Theme",
                    "Follow the system setting or pick light or dark.",
                    appearance_segmented(store),
                ))),
        )
        .child(
            nsh_core::prelude::view()
                .w_full()
                .gap(px(8.0))
                .child(section_heading("Keyboard shortcuts"))
                .child(
                    ui::group_card().children(shortcuts.into_iter().enumerate().map(
                        |(idx, (label, keys))| {
                            nsh_core::prelude::view()
                                .w_full()
                                .child(when(move || idx > 0, ui::group_divider))
                                .child(
                                    nsh_core::prelude::view()
                                        .w_full()
                                        .flex_row()
                                        .items_center()
                                        .justify_between()
                                        .px(px(16.0))
                                        .py(px(10.5))
                                        .child(
                                            text(label)
                                                .text_size(px(13.0))
                                                .text_color(move || theme().foreground),
                                        )
                                        .child(keycap(keys)),
                                )
                        },
                    )),
                ),
        )
}

fn appearance_segmented(store: Store) -> impl IntoElement {
    tabs()
        .flex_row()
        .flex_shrink_0()
        .gap(px(2.0))
        .p(px(3.0))
        .rounded(px(9.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().muted)
        .indicator_style(move |s| {
            s.top(px(3.0))
                .bottom(px(3.0))
                .rounded(px(6.0))
                .bg(move || {
                    if ui::is_dark(store) {
                        theme().accent
                    } else {
                        theme().card
                    }
                })
                .shadow_sm()
        })
        .children(APPEARANCES.into_iter().map(|choice| {
            let selected = move || store.appearance.get() == choice;
            let icon = match choice {
                AppearanceChoice::System => "monitor",
                AppearanceChoice::Light => "sun",
                AppearanceChoice::Dark => "moon",
            };
            tab()
                .selected(selected)
                .on_press(move |_: &()| store.set_appearance(choice))
                .flex_row()
                .items_center()
                .gap(px(5.0))
                .px(px(10.0))
                .py(px(5.0))
                .rounded(px(6.0))
                .focus(|style| {
                    style
                        .outline(px(1.5))
                        .outline_offset(px(1.0))
                        .outline_color(move || theme().ring)
                })
                .child(
                    when(selected, move || ui::glyph_size(store, icon, false, 13.0))
                        .otherwise(move || ui::glyph_muted(store, icon, 13.0)),
                )
                .child(
                    text(choice.label())
                        .text_size(px(12.0))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(move || {
                            if selected() {
                                theme().foreground
                            } else {
                                theme().muted_foreground
                            }
                        }),
                )
        }))
}

fn keycap(label: String) -> impl IntoElement {
    nsh_core::prelude::view()
        .px(px(7.0))
        .py(px(3.0))
        .rounded(px(6.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().muted)
        .child(
            text(label)
                .text_size(px(11.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || theme().muted_foreground),
        )
}

// ---------------------------------------------------------------------------
// Server pane
// ---------------------------------------------------------------------------

fn server_pane(store: Store) -> impl IntoElement {
    let show_token = signal(false);

    nsh_core::prelude::view()
        .w_full()
        .gap(px(24.0))
        .child(pane_header(
            "Server",
            "Connect to a local or remote philo-server instance.",
        ))
        .child(
            nsh_core::prelude::view()
                .w_full()
                .gap(px(8.0))
                .child(section_heading("Status"))
                .child(
                    ui::group_card().child(
                        nsh_core::prelude::view()
                            .w_full()
                            .flex_row()
                            .items_center()
                            .justify_between()
                            .gap(px(12.0))
                            .px(px(16.0))
                            .py(px(14.0))
                            .child(
                                nsh_core::prelude::view()
                                    .flex_1()
                                    .min_w(px(0.0))
                                    .gap(px(4.0))
                                    .child(
                                        nsh_core::prelude::view()
                                            .flex_row()
                                            .items_center()
                                            .gap(px(8.0))
                                            .child(ui::status_dot(move || store.connection_badge()))
                                            .child(
                                                text(move || store.connection_badge().to_owned())
                                                    .text_size(px(14.0))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(move || theme().foreground),
                                            )
                                            .child(when(
                                                move || {
                                                    store
                                                        .health
                                                        .get()
                                                        .is_some_and(|h| !h.driver.is_empty())
                                                },
                                                move || {
                                                    ui::badge(
                                                        move || {
                                                            store
                                                                .health
                                                                .get()
                                                                .map(|h| h.driver)
                                                                .unwrap_or_default()
                                                        },
                                                        BadgeTone::Neutral,
                                                    )
                                                },
                                            )),
                                    )
                                    .child(ui::quiet(move || {
                                        format!(
                                            "{} · {}",
                                            store.host_label(),
                                            store.socket_label.get()
                                        )
                                    })),
                            )
                            .child(when(
                                move || store.is_connected() || !store.auth_token.get().is_empty(),
                                move || {
                                    ui::action_button(
                                        "Disconnect",
                                        ButtonVariant::Destructive,
                                        ButtonSize::Sm,
                                        || true,
                                        move || {
                                            ui::confirm_destructive(
                                                "Disconnect from server?",
                                                "This clears the bearer token from memory and pauses live session sync.",
                                                "Disconnect",
                                                move || store.disconnect_and_clear_token(),
                                            );
                                        },
                                    )
                                },
                            )),
                    ),
                ),
        )
        .child(
            nsh_core::prelude::view()
                .w_full()
                .gap(px(8.0))
                .child(section_heading("Connection"))
                .child(
                    ui::group_card()
                        .child(
                            nsh_core::prelude::view()
                                .w_full()
                                .px(px(16.0))
                                .py(px(14.0))
                                .gap(px(6.0))
                                .child(
                                    text("Server URL")
                                        .text_size(px(13.0))
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(move || theme().foreground),
                                )
                                .child(
                                    ui::settings_input(
                                        "https://api.philo.sh or http://127.0.0.1:8080",
                                    )
                                    .test_id("server-url")
                                    .value(move || store.server_draft.get())
                                    .on_change(move |v: &str| store.server_draft.set(v.to_owned()))
                                    .on_submit(move |_: &str| store.save_connection()),
                                )
                                .child(ui::quiet(
                                    "Base HTTP(S) address of your philo-server instance.",
                                )),
                        )
                        .child(ui::group_divider())
                        .child(
                            nsh_core::prelude::view()
                                .w_full()
                                .px(px(16.0))
                                .py(px(14.0))
                                .gap(px(6.0))
                                .child(
                                    text("Bearer token")
                                        .text_size(px(13.0))
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(move || theme().foreground),
                                )
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_row()
                                        .items_center()
                                        .gap(px(6.0))
                                        .child(
                                            ui::settings_input("PHILO_ACTOR_TOKEN")
                                                .flex_1()
                                                .masked(move || !show_token.get())
                                                .test_id("bearer-token")
                                                .value(move || store.token_draft.get())
                                                .on_change(move |v: &str| {
                                                    store.token_draft.set(v.to_owned())
                                                })
                                                .on_submit(move |_: &str| store.save_connection()),
                                        )
                                        .child(visibility_toggle(store, show_token, "bearer token")),
                                )
                                .child(ui::quiet("Kept in memory only; never persisted to disk.")),
                        )
                        .child(ui::group_divider())
                        .child(
                            nsh_core::prelude::view()
                                .w_full()
                                .flex_row()
                                .items_center()
                                .justify_between()
                                .gap(px(12.0))
                                .px(px(16.0))
                                .py(px(11.0))
                                .bg(move || theme().muted)
                                .child(ui::quiet("Press Return in either field to reconnect."))
                                .child(ui::action_button(
                                    "Connect",
                                    ButtonVariant::Primary,
                                    ButtonSize::Md,
                                    move || !store.server_draft.get().trim().is_empty(),
                                    move || store.save_connection(),
                                )),
                        ),
                ),
        )
}

fn visibility_toggle(store: Store, visible: Signal<bool>, target: &'static str) -> impl IntoElement {
    button()
        .accessibility_label(move || {
            Some(SharedString::from(if visible.get() {
                format!("Hide {target}")
            } else {
                format!("Show {target}")
            }))
        })
        .size(px(34.0))
        .rounded(px(8.0))
        .flex_row()
        .items_center()
        .justify_center()
        .transition_colors()
        .border(px(0.5))
        .border_color(move || theme().input)
        .bg(move || theme().card)
        .hover(|s| s.bg(move || theme().accent))
        .active(|s| s.opacity(0.85))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.0))
                .outline_color(move || theme().ring)
        })
        .on_press(move || visible.update(|v| *v = !*v))
        .child(
            when(move || visible.get(), move || {
                ui::glyph_muted(store, "eye-off", 15.0)
            })
            .otherwise(move || ui::glyph_muted(store, "eye", 15.0)),
        )
}

// ---------------------------------------------------------------------------
// Models pane
// ---------------------------------------------------------------------------

fn models_pane(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .gap(px(24.0))
        .child(pane_header_with_action(
            "Models",
            "Configure providers and set the default brain model.",
            ui::icon_text_button(
                store,
                "plus",
                "Add endpoint",
                ButtonVariant::Primary,
                ButtonSize::Md,
                || true,
                move || store.open_new_endpoint(),
            ),
        ))
        .child(primary_model_section(store))
        .child(endpoints_section(store))
}

fn primary_model_section(store: Store) -> impl IntoElement {
    let manual_model = signal(false);

    let has_discovered = move || {
        let ep_id = store.binding_endpoint_id.get();
        store
            .discovered_models
            .with(|map| map.get(&ep_id).is_some_and(|list| !list.is_empty()))
    };

    let is_dirty = move || {
        let ep = store.binding_endpoint_id.get();
        let model = store.binding_model_id.get();
        let ep = ep.trim();
        let model = model.trim();
        if ep.is_empty() || model.is_empty() {
            return false;
        }
        match store.primary_binding() {
            Some(active) => active.endpoint_id != ep || active.model_id != model,
            None => true,
        }
    };

    nsh_core::prelude::view()
        .w_full()
        .gap(px(8.0))
        .child(section_heading("Default model"))
        .child(
            ui::group_card()
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .items_center()
                        .justify_between()
                        .gap(px(12.0))
                        .px(px(16.0))
                        .py(px(12.0))
                        .child(
                            nsh_core::prelude::view()
                                .flex_row()
                                .items_center()
                                .gap(px(8.0))
                                .child(
                                    text("Primary brain")
                                        .text_size(px(13.5))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(move || theme().foreground),
                                )
                                .child(ui::badge("brain.primary", BadgeTone::Neutral)),
                        )
                        .child(
                            when(
                                move || store.primary_binding().is_some(),
                                move || {
                                    ui::badge(
                                        move || {
                                            store
                                                .primary_binding()
                                                .map(|b| format!("{} / {}", b.endpoint_id, b.model_id))
                                                .unwrap_or_default()
                                        },
                                        BadgeTone::Success,
                                    )
                                },
                            )
                            .otherwise(|| ui::badge("Not configured", BadgeTone::Neutral)),
                        ),
                )
                .child(ui::group_divider())
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .gap(px(12.0))
                        .px(px(16.0))
                        .py(px(14.0))
                        .child(
                            nsh_core::prelude::view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(6.0))
                                .child(ui::section_label("Endpoint"))
                                .child(
                                    when(
                                        move || !store.endpoints.with(Vec::is_empty),
                                        move || endpoint_select(store),
                                    )
                                    .otherwise(move || {
                                        ui::settings_input("Endpoint ID")
                                            .value(move || store.binding_endpoint_id.get())
                                            .on_change(move |v: &str| {
                                                store.binding_endpoint_id.set(v.to_owned())
                                            })
                                    }),
                                ),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(6.0))
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_row()
                                        .items_center()
                                        .justify_between()
                                        .child(ui::section_label("Model"))
                                        .child(when(has_discovered, move || {
                                            button()
                                                .on_press(move || manual_model.update(|v| *v = !*v))
                                                .px(px(5.0))
                                                .py(px(1.0))
                                                .rounded(px(5.0))
                                                .hover(|s| s.bg(move || theme().accent))
                                                .child(
                                                    text(move || {
                                                        if manual_model.get() {
                                                            "Pick from list"
                                                        } else {
                                                            "Type custom ID"
                                                        }
                                                    })
                                                    .text_size(px(11.0))
                                                    .font_weight(FontWeight::MEDIUM)
                                                    .text_color(move || theme().foreground),
                                                )
                                        })),
                                )
                                .child(
                                    when(
                                        move || has_discovered() && !manual_model.get(),
                                        move || discovered_model_select(store),
                                    )
                                    .otherwise(move || {
                                        ui::settings_input("e.g. deepseek/deepseek-flash")
                                            .value(move || store.binding_model_id.get())
                                            .on_change(move |v: &str| {
                                                store.binding_model_id.set(v.to_owned())
                                            })
                                            .on_submit(move |_: &str| store.save_primary_binding())
                                    }),
                                ),
                        ),
                )
                .child(ui::group_divider())
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .items_center()
                        .justify_between()
                        .gap(px(12.0))
                        .px(px(16.0))
                        .py(px(11.0))
                        .bg(move || theme().muted)
                        .child(ui::quiet("Used by all bots unless overridden per bot."))
                        .child(
                            when(is_dirty, move || {
                                ui::action_button(
                                    "Save default",
                                    ButtonVariant::Primary,
                                    ButtonSize::Sm,
                                    || true,
                                    move || store.save_primary_binding(),
                                )
                            })
                            .otherwise(move || {
                                ui::action_button(
                                    "Save default",
                                    ButtonVariant::Secondary,
                                    ButtonSize::Sm,
                                    move || {
                                        !store.binding_endpoint_id.get().trim().is_empty()
                                            && !store.binding_model_id.get().trim().is_empty()
                                    },
                                    move || store.save_primary_binding(),
                                )
                            }),
                        ),
                ),
        )
}

fn endpoint_select(store: Store) -> impl IntoElement {
    let title = move || {
        let current = store.binding_endpoint_id.get();
        store.endpoints.with(|list| {
            list.iter()
                .find(|ep| ep.id == current)
                .map(endpoint_display_name)
                .unwrap_or_else(|| {
                    if current.trim().is_empty() {
                        "Select an endpoint".to_owned()
                    } else {
                        current
                    }
                })
        })
    };

    select()
        .items(move || {
            store.endpoints.with(|list| {
                list.iter()
                    .map(|ep| SelectItem::new(ep.id.clone(), endpoint_display_name(ep)))
                    .collect::<Vec<_>>()
            })
        })
        .value(move || {
            let cur = store.binding_endpoint_id.get();
            if cur.is_empty() {
                None
            } else {
                Some(SharedString::from(cur))
            }
        })
        .on_change(move |next: &Option<SharedString>| {
            if let Some(id) = next {
                store.binding_endpoint_id.set(id.to_string());
            }
        })
        .accessibility_label("Default model endpoint")
        .offset(px(4.0))
        .popup_style(|s| {
            s.p(px(4.0))
                .rounded(px(10.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().popover)
                .shadow_md()
        })
        .item_class("rounded-md focus:bg-accent selected:font-medium disabled:opacity-50")
        .trigger(select_trigger(
            store,
            title,
            move || store.binding_endpoint_id.get().trim().is_empty(),
        ))
        .render_item(|item: &SelectEntry| {
            nsh_core::prelude::view()
                .flex_row()
                .items_center()
                .px(px(8.0))
                .py(px(6.0))
                .child(
                    text(item.title.clone())
                        .text_size(px(13.0))
                        .text_color(move || theme().popover_foreground)
                        .number_of_lines(1),
                )
        })
}

fn discovered_model_select(store: Store) -> impl IntoElement {
    let title = move || {
        let ep_id = store.binding_endpoint_id.get();
        let current = store.binding_model_id.get();
        store.discovered_models.with(|map| {
            map.get(&ep_id)
                .and_then(|list| list.iter().find(|m| m.id == current))
                .map(|m| m.label().to_owned())
                .unwrap_or_else(|| {
                    if current.trim().is_empty() {
                        "Pick a discovered model".to_owned()
                    } else {
                        current
                    }
                })
        })
    };

    select()
        .items(move || {
            let ep_id = store.binding_endpoint_id.get();
            store.discovered_models.with(|map| {
                map.get(&ep_id)
                    .map(|list| {
                        list.iter()
                            .map(|m| SelectItem::new(m.id.clone(), m.label().to_owned()))
                            .collect::<Vec<_>>()
                    })
                    .unwrap_or_default()
            })
        })
        .value(move || {
            let cur = store.binding_model_id.get();
            if cur.is_empty() {
                None
            } else {
                Some(SharedString::from(cur))
            }
        })
        .on_change(move |next: &Option<SharedString>| {
            if let Some(id) = next {
                store.binding_model_id.set(id.to_string());
            }
        })
        .searchable(true)
        .search_placeholder("Filter models…")
        .search_accessibility_label("Filter discovered models")
        .search_style(|s| {
            s.m(px(4.0))
                .h(px(30.0))
                .px(px(8.0))
                .rounded(px(6.0))
                .border(px(0.5))
                .border_color(move || theme().input)
                .bg(move || theme().background)
                .text_size(px(12.0))
                .text_color(move || theme().foreground)
        })
        .empty(
            nsh_core::prelude::view()
                .px(px(8.0))
                .py(px(14.0))
                .items_center()
                .child(ui::quiet("No matching models")),
        )
        .accessibility_label("Default model ID")
        .offset(px(4.0))
        .popup_style(|s| {
            s.p(px(4.0))
                .rounded(px(10.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().popover)
                .shadow_md()
        })
        .item_class("rounded-md focus:bg-accent selected:font-medium disabled:opacity-50")
        .trigger(select_trigger(
            store,
            title,
            move || store.binding_model_id.get().trim().is_empty(),
        ))
        .render_item(|item: &SelectEntry| {
            nsh_core::prelude::view()
                .flex_row()
                .items_center()
                .px(px(8.0))
                .py(px(6.0))
                .child(
                    text(item.title.clone())
                        .text_size(px(13.0))
                        .text_color(move || theme().popover_foreground)
                        .number_of_lines(1),
                )
        })
}

fn select_trigger(
    store: Store,
    label: impl Fn() -> String + 'static,
    placeholder: impl Fn() -> bool + 'static,
) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .h(px(34.0))
        .flex_row()
        .items_center()
        .justify_between()
        .gap(px(8.0))
        .px(px(10.0))
        .rounded(px(8.0))
        .border(px(0.5))
        .border_color(move || theme().input)
        .bg(move || theme().background)
        .hover(|s| s.bg(move || theme().accent.opacity(0.6)))
        .focus(|style| {
            style
                .border_color(move || theme().ring)
                .outline(px(1.5))
                .outline_offset(px(1.0))
                .outline_color(move || theme().ring.opacity(0.3))
        })
        .child(
            text(label)
                .flex_1()
                .number_of_lines(1)
                .text_size(px(13.0))
                .text_color(move || {
                    if placeholder() {
                        theme().muted_foreground
                    } else {
                        theme().foreground
                    }
                }),
        )
        .child(ui::glyph_muted(store, "chevron-down", 14.0))
}

fn endpoints_section(store: Store) -> impl IntoElement {
    nsh_core::prelude::view()
        .w_full()
        .gap(px(8.0))
        .child(
            nsh_core::prelude::view()
                .w_full()
                .flex_row()
                .items_center()
                .gap(px(8.0))
                .child(section_heading("Model endpoints"))
                .child(when(
                    move || !store.endpoints.with(Vec::is_empty),
                    move || {
                        ui::badge(
                            move || store.endpoints.with(|list| list.len().to_string()),
                            BadgeTone::Neutral,
                        )
                    },
                )),
        )
        .child(
            when(
                move || store.endpoints.with(Vec::is_empty),
                move || {
                    ui::group_card().child(
                        nsh_core::prelude::view()
                            .w_full()
                            .px(px(24.0))
                            .py(px(28.0))
                            .items_center()
                            .gap(px(10.0))
                            .child(
                                nsh_core::prelude::view()
                                    .size(px(40.0))
                                    .rounded(px(10.0))
                                    .bg(move || theme().muted)
                                    .items_center()
                                    .justify_center()
                                    .child(ui::glyph_muted(store, "cpu", 18.0)),
                            )
                            .child(
                                text("No model endpoints yet")
                                    .text_size(px(14.0))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(move || theme().foreground),
                            )
                            .child(
                                text("Add an Anthropic Messages, OpenAI Responses, or OpenAI Chat endpoint to connect models.")
                                    .text_size(px(12.0))
                                    .text_center()
                                    .max_w(px(360.0))
                                    .text_color(move || theme().muted_foreground),
                            )
                            .child(
                                nsh_core::prelude::view()
                                    .pt(px(4.0))
                                    .child(ui::icon_text_button(
                                        store,
                                        "plus",
                                        "Add endpoint",
                                        ButtonVariant::Secondary,
                                        ButtonSize::Sm,
                                        || true,
                                        move || store.open_new_endpoint(),
                                    )),
                            ),
                    )
                },
            )
            .otherwise(move || {
                ui::group_card().child(each(
                    move || store.endpoints.get(),
                    |ep| ep.id.clone(),
                    move |ep, idx| endpoint_row(store, ep, idx),
                ))
            }),
        )
}

fn endpoint_row(
    store: Store,
    ep: ReadSignal<ModelEndpoint>,
    idx: ReadSignal<usize>,
) -> impl IntoElement {
    let ep_id = ep.with(|e| e.id.clone());
    let discover_id = ep_id.clone();
    let discovering_id = ep_id.clone();
    let discovering_btn_id = ep_id.clone();
    let active_ep_id = ep_id.clone();
    let delete_id = ep_id.clone();
    let models_open_id = ep_id.clone();
    let models_list_id = ep_id.clone();
    let models_count_id = ep_id.clone();
    let bind_ep_id = ep_id;

    let is_discovering = move || {
        store.discovering_endpoint.get().as_deref() == Some(discovering_id.as_str())
    };
    let is_discovering_enabled = move || {
        store.discovering_endpoint.get().as_deref() != Some(discovering_btn_id.as_str())
    };
    let has_models = move || {
        store
            .discovered_models
            .with(|map| map.get(&models_open_id).is_some_and(|list| !list.is_empty()))
    };

    nsh_core::prelude::view()
        .w_full()
        .child(when(move || idx.get() > 0, ui::group_divider))
        .child(
            collapsible()
                .open(has_models)
                .reveal(true)
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .items_center()
                        .justify_between()
                        .gap(px(12.0))
                        .px(px(16.0))
                        .py(px(13.0))
                        .child(
                            nsh_core::prelude::view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(4.0))
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_row()
                                        .flex_wrap()
                                        .items_center()
                                        .gap(px(6.0))
                                        .child(
                                            text(move || ep.with(|e| e.label.clone()))
                                                .text_size(px(14.0))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(move || theme().foreground)
                                                .number_of_lines(1),
                                        )
                                        .child(ui::badge(
                                            move || ep.with(|e| dialect_title(&e.dialect).to_owned()),
                                            BadgeTone::Neutral,
                                        ))
                                        .child(when(
                                            move || {
                                                store
                                                    .primary_binding()
                                                    .is_some_and(|b| b.endpoint_id == active_ep_id)
                                            },
                                            || ui::badge("Default", BadgeTone::Success),
                                        ))
                                        .child(when(
                                            move || ep.with(|e| e.allow_plain_http),
                                            || ui::badge("HTTP", BadgeTone::Info),
                                        )),
                                )
                                .child(
                                    text(move || {
                                        ep.with(|e| {
                                            if e.label.eq_ignore_ascii_case(&e.id) {
                                                e.base_url.clone()
                                            } else {
                                                format!("{} · {}", e.id, e.base_url)
                                            }
                                        })
                                    })
                                    .text_size(px(12.0))
                                    .text_color(move || theme().muted_foreground)
                                    .number_of_lines(1),
                                ),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .flex_row()
                                .items_center()
                                .flex_shrink_0()
                                .gap(px(4.0))
                                .child(ui::icon_text_button(
                                    store,
                                    "refresh",
                                    move || {
                                        if is_discovering() {
                                            "Discovering…"
                                        } else {
                                            "Discover"
                                        }
                                    },
                                    ButtonVariant::Outline,
                                    ButtonSize::Sm,
                                    is_discovering_enabled,
                                    move || store.discover_endpoint_models(discover_id.clone()),
                                ))
                                .child(ui::icon_button(
                                    store,
                                    "Edit endpoint",
                                    "edit",
                                    Circle::Bare,
                                    || true,
                                    move || {
                                        let snapshot = ep.get();
                                        store.open_edit_endpoint(&snapshot);
                                    },
                                ))
                                .child(delete_endpoint_button(store, ep, delete_id)),
                        ),
                )
                .content(
                    nsh_core::prelude::view()
                        .w_full()
                        .px(px(16.0))
                        .pb(px(14.0))
                        .child(
                            nsh_core::prelude::view()
                                .w_full()
                                .p(px(10.0))
                                .rounded(px(8.0))
                                .border(px(0.5))
                                .border_color(move || theme().border)
                                .bg(move || theme().muted)
                                .gap(px(8.0))
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_row()
                                        .items_center()
                                        .justify_between()
                                        .child(ui::quiet(move || {
                                            let count = store.discovered_models.with(|map| {
                                                map.get(&models_count_id).map_or(0, Vec::len)
                                            });
                                            format!("{count} discovered models")
                                        }))
                                        .child(ui::quiet("Click to set as default")),
                                )
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_row()
                                        .flex_wrap()
                                        .gap(px(6.0))
                                        .child(each(
                                            move || {
                                                store.discovered_models.with(|map| {
                                                    map.get(&models_list_id)
                                                        .cloned()
                                                        .unwrap_or_default()
                                                })
                                            },
                                            |m| m.id.clone(),
                                            move |m: ReadSignal<DiscoveredModel>, _| {
                                                model_chip(store, bind_ep_id.clone(), m)
                                            },
                                        )),
                                ),
                        ),
                ),
        )
}

fn delete_endpoint_button(
    store: Store,
    ep: ReadSignal<ModelEndpoint>,
    delete_id: String,
) -> impl IntoElement {
    nsh_core::prelude::view()
        .tooltip(
            nsh_core::prelude::view()
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(8.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().popover)
                .shadow_sm()
                .child(
                    text("Delete endpoint")
                        .text_size(px(11.5))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(move || theme().popover_foreground),
                ),
        )
        .child(
            button()
                .accessibility_label("Delete endpoint")
                .size(px(28.0))
                .rounded_full()
                .flex_row()
                .items_center()
                .justify_center()
                .transition_colors()
                .hover(|s| s.bg(move || theme().destructive.opacity(0.12)))
                .active(|s| s.opacity(0.8))
                .focus(|style| {
                    style
                        .outline(px(1.5))
                        .outline_offset(px(1.5))
                        .outline_color(move || theme().ring)
                })
                .on_press(move || {
                    let label = ep.with(|e| e.label.clone());
                    let id = delete_id.clone();
                    ui::confirm_destructive(
                        format!("Delete \"{label}\"?"),
                        "Bots bound to this model endpoint will need another endpoint before replying.",
                        "Delete",
                        move || store.remove_model_endpoint(id),
                    );
                })
                .child(ui::glyph_destructive(store, "trash", 15.0)),
        )
}

fn model_chip(
    store: Store,
    ep_id: String,
    model: ReadSignal<DiscoveredModel>,
) -> impl IntoElement {
    let model_id = model.with(|m| m.id.clone());
    let label = model.with(|m| m.label().to_owned());
    let check_ep = ep_id.clone();
    let check_model = model_id.clone();
    let is_active = computed(move || {
        store
            .primary_binding()
            .is_some_and(|b| b.endpoint_id == check_ep && b.model_id == check_model)
    });

    button()
        .accessibility_label(label.clone())
        .flex_row()
        .items_center()
        .gap(px(5.0))
        .px(px(9.0))
        .py(px(5.0))
        .rounded(px(7.0))
        .transition_colors()
        .border(px(0.5))
        .border_color(move || {
            if is_active.get() {
                theme().primary
            } else {
                theme().border
            }
        })
        .bg(move || {
            if is_active.get() {
                theme().primary
            } else {
                theme().card
            }
        })
        .hover(move |s| {
            s.bg(move || {
                if is_active.get() {
                    theme().primary.opacity(0.9)
                } else {
                    theme().accent
                }
            })
        })
        .active(|s| s.opacity(0.85))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.0))
                .outline_color(move || theme().ring)
        })
        .on_press(move || store.bind_primary_role(ep_id.clone(), model_id.clone()))
        .child(when(move || is_active.get(), move || {
            ui::glyph_size(store, "check-plain", true, 12.0)
        }))
        .child(
            text(label)
                .text_size(px(12.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || {
                    if is_active.get() {
                        theme().primary_foreground
                    } else {
                        theme().foreground
                    }
                }),
        )
}

// ---------------------------------------------------------------------------
// Add / Edit Model Endpoint modal (`nsh_base::dialog`)
// ---------------------------------------------------------------------------

fn endpoint_editor_dialog(store: Store) -> impl IntoElement {
    let show_api_key = signal(false);
    let is_editing = move || store.endpoint_editing_id.get().is_some();

    dialog()
        .animation(ModalAnimation::Fade)
        .label(move || {
            if is_editing() {
                "Edit model endpoint"
            } else {
                "Add model endpoint"
            }
        })
        .on_cancel(move || store.close_endpoint_editor())
        .flex_1()
        .child(
            nsh_core::prelude::view()
                .absolute()
                .inset_0()
                .bg(rgba(0x0000005c))
                .on_press(move || store.close_endpoint_editor()),
        )
        .child(
            nsh_core::prelude::view()
                .m(auto())
                .w(px(520.0))
                .max_w(relative(0.92))
                .rounded(px(14.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().card)
                .shadow_lg()
                .overflow_hidden()
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .items_center()
                        .justify_between()
                        .gap(px(12.0))
                        .px(px(20.0))
                        .py(px(15.0))
                        .border_b(px(0.5))
                        .border_color(move || theme().border)
                        .child(
                            nsh_core::prelude::view()
                                .flex_1()
                                .min_w(px(0.0))
                                .gap(px(2.0))
                                .child(
                                    text(move || {
                                        if is_editing() {
                                            "Edit model endpoint"
                                        } else {
                                            "Add model endpoint"
                                        }
                                    })
                                    .text_size(px(15.0))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(move || theme().foreground),
                                )
                                .child(ui::quiet(
                                    "Connect Anthropic Messages, OpenAI Responses, or OpenAI Chat APIs.",
                                )),
                        )
                        .child(ui::icon_button(
                            store,
                            "Close",
                            "close",
                            Circle::Bare,
                            || true,
                            move || store.close_endpoint_editor(),
                        )),
                )
                .child(when(
                    move || store.action_error.get().is_some(),
                    move || {
                        nsh_core::prelude::view()
                            .mx(px(20.0))
                            .mt(px(14.0))
                            .px(px(12.0))
                            .py(px(9.0))
                            .rounded(px(8.0))
                            .border(px(0.5))
                            .border_color(move || theme().destructive.opacity(0.35))
                            .bg(move || theme().destructive.opacity(0.08))
                            .child(
                                text(move || store.action_error.get().unwrap_or_default())
                                    .text_size(px(12.0))
                                    .text_color(move || theme().destructive),
                            )
                    },
                ))
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .px(px(20.0))
                        .py(px(16.0))
                        .gap(px(14.0))
                        .child(
                            nsh_core::prelude::view()
                                .flex_row()
                                .gap(px(10.0))
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_1()
                                        .min_w(px(0.0))
                                        .gap(px(5.0))
                                        .child(ui::section_label("Label"))
                                        .child(
                                            ui::settings_input("OpenAI, Anthropic, Local Ollama")
                                                .value(move || store.ep_label.get())
                                                .on_change(move |v: &str| {
                                                    store.ep_label.set(v.to_owned())
                                                }),
                                        ),
                                )
                                .child(
                                    nsh_core::prelude::view()
                                        .w(px(172.0))
                                        .gap(px(5.0))
                                        .child(ui::section_label("Endpoint ID (optional)"))
                                        .child(
                                            ui::settings_input("auto-generated")
                                                .disabled(is_editing)
                                                .disabled_style(|s| {
                                                    s.bg(move || theme().muted).opacity(0.75)
                                                })
                                                .value(move || store.ep_id.get())
                                                .on_change(move |v: &str| {
                                                    store.ep_id.set(v.to_owned())
                                                }),
                                        ),
                                ),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .gap(px(5.0))
                                .child(ui::section_label("API dialect"))
                                .child(dialect_select(store)),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .gap(px(5.0))
                                .child(ui::section_label("Base URL"))
                                .child(
                                    ui::settings_input("https://api.openai.com/v1")
                                        .value(move || store.ep_base_url.get())
                                        .on_change(move |v: &str| {
                                            store.ep_base_url.set(v.to_owned())
                                        }),
                                ),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .flex_row()
                                .gap(px(10.0))
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_1()
                                        .min_w(px(0.0))
                                        .gap(px(5.0))
                                        .child(ui::section_label("API key"))
                                        .child(
                                            nsh_core::prelude::view()
                                                .flex_row()
                                                .items_center()
                                                .gap(px(6.0))
                                                .child(
                                                    ui::settings_input(
                                                        "sk-… (blank keeps existing)",
                                                    )
                                                    .flex_1()
                                                    .masked(move || !show_api_key.get())
                                                    .value(move || store.ep_api_key.get())
                                                    .on_change(move |v: &str| {
                                                        store.ep_api_key.set(v.to_owned())
                                                    }),
                                                )
                                                .child(visibility_toggle(
                                                    store,
                                                    show_api_key,
                                                    "API key",
                                                )),
                                        ),
                                )
                                .child(
                                    nsh_core::prelude::view()
                                        .w(px(164.0))
                                        .gap(px(5.0))
                                        .child(ui::section_label("Session header"))
                                        .child(
                                            ui::settings_input("X-Session-Id")
                                                .value(move || store.ep_session_header.get())
                                                .on_change(move |v: &str| {
                                                    store.ep_session_header.set(v.to_owned())
                                                }),
                                        ),
                                ),
                        )
                        .child(
                            nsh_core::prelude::view()
                                .w_full()
                                .flex_row()
                                .items_center()
                                .justify_between()
                                .gap(px(12.0))
                                .px(px(12.0))
                                .py(px(10.0))
                                .rounded(px(8.0))
                                .border(px(0.5))
                                .border_color(move || theme().border)
                                .bg(move || theme().muted)
                                .child(
                                    nsh_core::prelude::view()
                                        .flex_1()
                                        .min_w(px(0.0))
                                        .gap(px(2.0))
                                        .child(
                                            text("Allow plain HTTP")
                                                .text_size(px(13.0))
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(move || theme().foreground),
                                        )
                                        .child(ui::quiet(
                                            "Allow unencrypted HTTP for local or LAN model servers.",
                                        )),
                                )
                                .child(ui::toggle_switch(
                                    move || store.ep_allow_http.get(),
                                    "Allow plain HTTP",
                                    move |next: &bool| store.ep_allow_http.set(*next),
                                )),
                        ),
                )
                .child(
                    nsh_core::prelude::view()
                        .w_full()
                        .flex_row()
                        .items_center()
                        .justify_end()
                        .gap(px(8.0))
                        .px(px(20.0))
                        .py(px(12.0))
                        .border_t(px(0.5))
                        .border_color(move || theme().border)
                        .bg(move || theme().muted)
                        .child(ui::action_button(
                            "Cancel",
                            ButtonVariant::Outline,
                            ButtonSize::Md,
                            || true,
                            move || store.close_endpoint_editor(),
                        ))
                        .child(ui::action_button(
                            move || {
                                if store.saving_endpoint.get() {
                                    "Saving…"
                                } else if is_editing() {
                                    "Save changes"
                                } else {
                                    "Add endpoint"
                                }
                            },
                            ButtonVariant::Primary,
                            ButtonSize::Md,
                            move || {
                                !store.saving_endpoint.get()
                                    && !store.ep_label.get().trim().is_empty()
                                    && !store.ep_base_url.get().trim().is_empty()
                            },
                            move || store.save_model_endpoint(),
                        )),
                ),
        )
}

fn dialect_select(store: Store) -> impl IntoElement {
    let title = move || {
        let cur = store.ep_dialect.get();
        dialect_title(&cur).to_owned()
    };

    select()
        .items(
            SUPPORTED_DIALECTS
                .into_iter()
                .map(|dialect| SelectItem::new(dialect, dialect_title(dialect)))
                .collect::<Vec<_>>(),
        )
        .value(move || Some(SharedString::from(store.ep_dialect.get())))
        .on_change(move |next: &Option<SharedString>| {
            if let Some(dialect) = next {
                store.ep_dialect.set(dialect.to_string());
            }
        })
        .accessibility_label("API dialect")
        .offset(px(4.0))
        .popup_style(|s| {
            s.p(px(4.0))
                .rounded(px(10.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().popover)
                .shadow_md()
        })
        .item_class("rounded-md focus:bg-accent selected:font-medium disabled:opacity-50")
        .trigger(select_trigger(store, title, || false))
        .render_item(|item: &SelectEntry| {
            nsh_core::prelude::view()
                .flex_row()
                .items_center()
                .justify_between()
                .gap(px(8.0))
                .px(px(8.0))
                .py(px(6.0))
                .child(
                    text(item.title.clone())
                        .text_size(px(13.0))
                        .text_color(move || theme().popover_foreground),
                )
                .child(
                    text(item.value.clone())
                        .text_size(px(11.0))
                        .text_color(move || theme().muted_foreground),
                )
        })
}

fn endpoint_display_name(ep: &ModelEndpoint) -> String {
    if ep.label.eq_ignore_ascii_case(&ep.id) {
        ep.label.clone()
    } else {
        format!("{} ({})", ep.label, ep.id)
    }
}

fn dialect_title(dialect: &str) -> &str {
    match dialect {
        DIALECT_ANTHROPIC_MESSAGES => "Anthropic Messages",
        DIALECT_OPENAI_RESPONSES => "OpenAI Responses",
        DIALECT_OPENAI_CHAT => "OpenAI Chat",
        other => other,
    }
}
