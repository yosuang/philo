pub mod client;
pub mod model;
mod pages;
mod shell;
pub mod store;
mod ui;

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
    let store = Store::boot();
    effect(|| {
        set_title("Philo");
        set_frame(WindowFrame {
            width: Some(px(1024.0)),
            height: Some(px(748.0)),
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
        .bg(move || nsh_base::theme().background)
        .text_color(move || nsh_base::theme().foreground)
        .child(shell::shell(store))
}

fn install_menu(store: Store) {
    effect(move || {
        set_application_menu(vec![
            MenuItem::submenu(
                "File",
                [
                    MenuItem::new("New bot")
                        .shortcut("mod+n")
                        .on_select(move || store.open_new_agent()),
                    MenuItem::new("Settings")
                        .shortcut("mod+,")
                        .on_select(move || store.open_settings()),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Quit).label("Quit"),
                ],
            ),
            MenuItem::submenu(
                "Edit",
                [
                    MenuItem::role(MenuRole::Undo),
                    MenuItem::role(MenuRole::Redo),
                    MenuItem::separator(),
                    MenuItem::role(MenuRole::Cut),
                    MenuItem::role(MenuRole::Copy),
                    MenuItem::role(MenuRole::Paste),
                    MenuItem::role(MenuRole::SelectAll),
                ],
            ),
            MenuItem::submenu(
                "View",
                [
                    MenuItem::new("Light appearance")
                        .on_select(move || store.set_appearance(AppearanceChoice::Light)),
                    MenuItem::new("Dark appearance")
                        .on_select(move || store.set_appearance(AppearanceChoice::Dark)),
                    MenuItem::new("System appearance")
                        .on_select(move || store.set_appearance(AppearanceChoice::System)),
                    MenuItem::separator(),
                    MenuItem::new("Sidebar")
                        .shortcut("mod+shift+b")
                        .on_select(move || store.toggle_sidebar()),
                    MenuItem::new("Details")
                        .shortcut("mod+shift+d")
                        .on_select(move || store.toggle_details()),
                ],
            ),
        ]);
    });
}
