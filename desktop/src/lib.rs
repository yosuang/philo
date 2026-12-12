pub mod client;
pub mod model;
mod pages;
mod settings;
mod shell;
pub mod store;
mod ui;

use nsh_base::text_view::{TextViewPart, TextViewParts};
use nsh_base::theme;
use nsh_core::desktop::{MenuRole, TitleBarStyle, WindowFrame};
use nsh_core::element::desktop::{
    MenuItem, set_application_menu, set_frame, set_title, set_title_bar,
};
use nsh_core::prelude::*;

use crate::store::{AppearanceChoice, Store};

#[native_module("philo/native")]
fn native(registry: &mut Registry) {
    registry.register::<App>();
}

#[component]
pub fn App() -> impl IntoElement {
    let _ = env_logger::try_init();
    if let Ok(theme) = nsh_base::Theme::from_json(include_str!("../theme.json")) {
        set_tokens(theme.into_tokens());
    }
    provide_context(grok_markdown_parts());
    let store = Store::boot();
    effect(|| {
        set_title("Philo");
        set_frame(WindowFrame {
            width: Some(px(1120.0)),
            height: Some(px(760.0)),
            ..WindowFrame::default()
        });
        set_title_bar(TitleBarStyle::Hidden, Some(px(52.0)));
    });
    install_menu(store);
    on_key("escape", move |_| store.dismiss_top());
    on_key("mod+f", move |_| store.open_search());
    on_key("mod+n", move |_| store.open_new_agent());
    on_key("mod+,", move |_| store.open_settings());
    view()
        .flex_1()
        .bg(move || theme().background)
        .text_color(move || theme().foreground)
        .child(shell::shell(store))
}

fn grok_markdown_parts() -> TextViewParts {
    TextViewParts::new()
        .part(TextViewPart::Root, |s| {
            s.gap(px(8.0))
                .text_size(px(14.5))
                .line_height(px(22.0))
                .text_color(move || theme().foreground)
        })
        .part(TextViewPart::Heading1, |s| {
            s.text_size(px(18.0))
                .line_height(px(25.0))
                .font_weight(FontWeight::SEMIBOLD)
        })
        .part(TextViewPart::Heading2, |s| {
            s.text_size(px(16.0))
                .line_height(px(23.0))
                .font_weight(FontWeight::SEMIBOLD)
        })
        .part(TextViewPart::Heading3, |s| {
            s.text_size(px(14.5))
                .line_height(px(21.0))
                .font_weight(FontWeight::SEMIBOLD)
        })
        .part(TextViewPart::Code, |s| {
            s.rounded(px(5.0))
                .px(px(5.0))
                .py(px(1.0))
                .bg(move || theme().accent)
                .text_size(px(13.0))
        })
        .part(TextViewPart::CodeBlock, |s| {
            s.rounded(px(12.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().card)
                .text_size(px(12.5))
                .line_height(px(20.0))
        })
        .part(TextViewPart::CodeBlockCode, |s| {
            s.px(px(13.0)).py(px(11.0))
        })
        .part(TextViewPart::Table, |s| {
            s.rounded(px(12.0))
                .border(px(0.5))
                .border_color(move || theme().border)
                .bg(move || theme().card)
        })
        .part(TextViewPart::Blockquote, |s| {
            s.border_l(px(2.0))
                .border_color(move || theme().border)
                .pl(px(12.0))
                .text_color(move || theme().muted_foreground)
        })
}

fn install_menu(store: Store) {
    effect(move || {
        let appearance = store.appearance.get();
        let sidebar_shown = !store.sidebar_collapsed.get();
        let details_shown = store.details_open.get();

        let edit_menu = MenuItem::submenu(
            "Edit",
            [
                MenuItem::role(MenuRole::Undo),
                MenuItem::role(MenuRole::Redo),
                MenuItem::separator(),
                MenuItem::role(MenuRole::Cut),
                MenuItem::role(MenuRole::Copy),
                MenuItem::role(MenuRole::Paste),
                MenuItem::role(MenuRole::SelectAll),
                MenuItem::separator(),
                MenuItem::new("Find…")
                    .shortcut("mod+f")
                    .on_select(move || store.open_search()),
            ],
        );

        let view_menu = MenuItem::submenu(
            "View",
            [
                MenuItem::new("Light Appearance")
                    .checked(appearance == AppearanceChoice::Light)
                    .on_select(move || store.set_appearance(AppearanceChoice::Light)),
                MenuItem::new("Dark Appearance")
                    .checked(appearance == AppearanceChoice::Dark)
                    .on_select(move || store.set_appearance(AppearanceChoice::Dark)),
                MenuItem::new("System Appearance")
                    .checked(appearance == AppearanceChoice::System)
                    .on_select(move || store.set_appearance(AppearanceChoice::System)),
                MenuItem::separator(),
                MenuItem::new("Sidebar")
                    .shortcut("mod+shift+b")
                    .checked(sidebar_shown)
                    .on_select(move || store.toggle_sidebar()),
                MenuItem::new("Details")
                    .shortcut("mod+shift+d")
                    .checked(details_shown)
                    .on_select(move || store.toggle_details()),
                MenuItem::separator(),
                MenuItem::role(MenuRole::ToggleFullScreen),
            ],
        );

        #[cfg(target_os = "macos")]
        let menus = vec![
            // First submenu is always the macOS application menu.
            MenuItem::submenu(
                "Philo",
                [
                    MenuItem::role(MenuRole::About),
                    MenuItem::separator(),
                    MenuItem::new("Settings…")
                        .shortcut("mod+,")
                        .on_select(move || store.open_settings()),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Hide),
                    MenuItem::role(MenuRole::HideOthers),
                    MenuItem::role(MenuRole::ShowAll),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Quit),
                ],
            ),
            MenuItem::submenu(
                "File",
                [
                    MenuItem::new("New Bot…")
                        .shortcut("mod+n")
                        .on_select(move || store.open_new_agent()),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Close),
                ],
            ),
            edit_menu,
            view_menu,
            MenuItem::submenu(
                "Window",
                [
                    MenuItem::role(MenuRole::Minimize),
                    MenuItem::role(MenuRole::Zoom),
                ],
            ),
        ];

        #[cfg(not(target_os = "macos"))]
        let menus = vec![
            MenuItem::submenu(
                "File",
                [
                    MenuItem::new("New Bot…")
                        .shortcut("mod+n")
                        .on_select(move || store.open_new_agent()),
                    MenuItem::new("Settings…")
                        .shortcut("mod+,")
                        .on_select(move || store.open_settings()),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Quit),
                ],
            ),
            edit_menu,
            view_menu,
        ];

        set_application_menu(menus);
    });
}
