use nsh_base::{button, input, theme};
use nsh_core::prelude::*;

use crate::store::{AppearanceChoice, Store};

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Circle {
    White,
    Send,
    Bare,
}

pub fn blob(shape: u8, size: f32) -> impl IntoElement {
    image(blob_uri(shape))
        .size(px(size))
        .object_fit(ResizeMode::Contain)
        .flex_shrink_0()
}

pub fn blob_live(shape: impl Fn() -> u8 + 'static, size: f32) -> impl IntoElement {
    image(move || blob_uri(shape()))
        .size(px(size))
        .object_fit(ResizeMode::Contain)
        .flex_shrink_0()
}

pub fn status_dot(badge: impl Fn() -> &'static str + 'static) -> impl IntoElement {
    view()
        .size(px(9.0))
        .rounded(px(5.0))
        .flex_shrink_0()
        .bg(move || match badge() {
            "Cloud" => rgb(0x3b82c4).into(),
            "Local server" => rgb(0x2f9d78).into(),
            _ => theme().muted_foreground,
        })
}

pub fn icon_button(
    store: Store,
    label: &'static str,
    icon_name: &'static str,
    circle: Circle,
    enabled: impl Fn() -> bool + 'static,
    on_press: impl Fn() + 'static,
) -> impl IntoElement {
    let bare = circle == Circle::Bare;
    let send = circle == Circle::Send;
    view()
        .tooltip(
            view()
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(8.0))
                .bg(move || theme().popover)
                .child(
                    text(label)
                        .text_size(px(12.0))
                        .text_color(move || theme().popover_foreground),
                ),
        )
        .child(
            button()
                .accessibility_label(label)
                .size(if bare { px(28.0) } else { px(34.0) })
                .rounded(px(17.0))
                .flex_row()
                .items_center()
                .justify_center()
                .cursor_pointer()
                .bg(move || match circle {
                    Circle::White => theme().card,
                    Circle::Send => theme().primary,
                    Circle::Bare => rgba(0x00000000).into(),
                })
                .shadow_sm()
                .style_when(move || bare, |style| style.shadow_none())
                .hover(|style| {
                    style.bg(move || match circle {
                        Circle::White => theme().accent,
                        Circle::Send => theme().primary,
                        Circle::Bare => rgba(0x00000000).into(),
                    })
                })
                .focus(|style| {
                    style
                        .outline(px(2.0))
                        .outline_offset(px(2.0))
                        .outline_color(move || theme().ring)
                })
                .disabled(move || !enabled())
                .disabled_style(|style| style.opacity(0.4))
                .on_press(on_press)
                .child(glyph(store, icon_name, send)),
        )
}

pub fn text_button(
    label: &'static str,
    filled: bool,
    enabled: impl Fn() -> bool + 'static,
    on_press: impl Fn() + 'static,
) -> impl IntoElement {
    button()
        .accessibility_label(label)
        .px(px(16.0))
        .py(px(8.0))
        .rounded(px(18.0))
        .cursor_pointer()
        .border_1()
        .border_color(move || {
            if filled {
                theme().primary
            } else {
                theme().border
            }
        })
        .bg(move || {
            if filled {
                theme().primary
            } else {
                theme().secondary
            }
        })
        .hover(|style| style.opacity(0.92))
        .focus(|style| {
            style
                .outline(px(2.0))
                .outline_offset(px(2.0))
                .outline_color(move || theme().ring)
        })
        .disabled(move || !enabled())
        .disabled_style(|style| style.opacity(0.45))
        .on_press(on_press)
        .child(
            text(label)
                .text_size(px(13.0))
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(move || {
                    if filled {
                        theme().primary_foreground
                    } else {
                        theme().secondary_foreground
                    }
                }),
        )
}

pub fn pill_choice(
    label: impl Into<SharedString>,
    active: impl Fn() -> bool + Clone + 'static,
    on_press: impl Fn() + 'static,
) -> impl IntoElement {
    let shared: SharedString = label.into();
    let active_border = active.clone();
    let active_bg = active.clone();
    let active_fg = active;
    button()
        .accessibility_label(shared.clone())
        .px(px(12.0))
        .py(px(6.0))
        .rounded(px(14.0))
        .cursor_pointer()
        .border_1()
        .border_color(move || {
            if active_border() {
                theme().primary
            } else {
                theme().border
            }
        })
        .bg(move || {
            if active_bg() {
                theme().primary
            } else {
                theme().card
            }
        })
        .hover(|style| style.opacity(0.92))
        .focus(|style| {
            style
                .outline(px(2.0))
                .outline_offset(px(2.0))
                .outline_color(move || theme().ring)
        })
        .on_press(on_press)
        .child(
            text(shared)
                .text_size(px(12.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || {
                    if active_fg() {
                        theme().primary_foreground
                    } else {
                        theme().foreground
                    }
                }),
        )
}

pub fn field(placeholder: &'static str) -> Input {
    input()
        .placeholder(placeholder)
        .text_size(px(14.0))
        .text_color(move || theme().foreground)
        .px(px(12.0))
        .py(px(8.0))
        .rounded(px(12.0))
        .border_1()
        .border_color(move || theme().input)
        .bg(move || theme().card)
        .focus(|style| style.border_color(move || theme().ring))
}

pub fn section_label(label: &'static str) -> Text {
    text(label)
        .text_size(px(13.0))
        .font_weight(FontWeight::MEDIUM)
        .text_color(move || theme().muted_foreground)
}

pub fn quiet(label: impl IntoReactive<SharedString>) -> Text {
    text(label)
        .text_size(px(12.0))
        .text_color(move || theme().muted_foreground)
}

pub fn tinted(name: &'static str, color: &'static str) -> impl IntoElement {
    tinted_size(name, color, 16.0)
}

pub fn tinted_size(name: &'static str, color: &'static str, size: f32) -> impl IntoElement {
    image(data_svg(&svg_body(name, color)))
        .size(px(size))
        .object_fit(ResizeMode::Contain)
        .flex_shrink_0()
}

pub fn tinted_live(spec: impl Fn() -> (&'static str, &'static str) + 'static) -> impl IntoElement {
    image(move || {
        let (name, color) = spec();
        data_svg(&svg_body(name, color))
    })
    .size(px(16.0))
    .object_fit(ResizeMode::Contain)
    .flex_shrink_0()
}

pub fn is_dark(store: Store) -> bool {
    match store.appearance.get() {
        AppearanceChoice::Dark => true,
        AppearanceChoice::Light => false,
        AppearanceChoice::System => try_os().is_some() && dark(),
    }
}

pub fn glyph(store: Store, name: &'static str, on_primary: bool) -> impl IntoElement {
    image(move || icon_uri(store, name, on_primary))
        .size(px(16.0))
        .object_fit(ResizeMode::Contain)
}

fn icon_uri(store: Store, name: &str, on_primary: bool) -> String {
    let dark_mode = is_dark(store);
    let color = if on_primary {
        if dark_mode { "#1a0a12" } else { "#ffffff" }
    } else if dark_mode {
        "#f4f4f5"
    } else {
        "#2a2a2a"
    };
    data_svg(&svg_body(name, color))
}

fn data_svg(body: &str) -> String {
    let mut uri = String::from("data:image/svg+xml,");
    for byte in body.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                uri.push(byte as char);
            }
            _ => uri.push_str(&format!("%{byte:02X}")),
        }
    }
    uri
}

fn svg_body(name: &str, color: &str) -> String {
    match name {
        "search" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round'><circle cx='11' cy='11' r='6.5'/><path d='M16 16.5L20 20.5'/></svg>"
        ),
        "plus" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round'><path d='M12 5.5v13M5.5 12h13'/></svg>"
        ),
        "close" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round'><path d='M7 7l10 10M17 7L7 17'/></svg>"
        ),
        "up" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2.4' stroke-linecap='round' stroke-linejoin='round'><path d='M12 18V7M7 11.5L12 6.5l5 5'/></svg>"
        ),
        "down" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'><path d='M6 9.5l6 6 6-6'/></svg>"
        ),
        "grid" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='{color}'><rect x='4' y='4' width='6.2' height='6.2' rx='1.4'/><rect x='13.8' y='4' width='6.2' height='6.2' rx='1.4'/><rect x='4' y='13.8' width='6.2' height='6.2' rx='1.4'/><rect x='13.8' y='13.8' width='6.2' height='6.2' rx='1.4'/></svg>"
        ),
        "chevron-right" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><path d='M9 6l6 6-6 6'/></svg>"
        ),
        "chevron-down" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><path d='M6 9l6 6 6-6'/></svg>"
        ),
        "sparkle" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='{color}'><path d='M12 2l1.6 6.2L20 10l-6.4 1.8L12 18l-1.6-6.2L4 10l6.4-1.8L12 2z'/></svg>"
        ),
        "check" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2.4' stroke-linecap='round' stroke-linejoin='round'><circle cx='12' cy='12' r='9'/><path d='M8 12.2l2.4 2.4L16 9.2'/></svg>"
        ),
        "clock" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round'><circle cx='12' cy='12' r='8'/><path d='M12 8v4.5l3 2'/></svg>"
        ),
        "sliders" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round'><path d='M4 7h10M18 7h2M14 5v4M4 17h4M12 17h8M8 15v4'/></svg>"
        ),
        "edit" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><path d='M15.5 5.5l3 3L8 19H5v-3L15.5 5.5z'/></svg>"
        ),
        "stop" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='{color}'><rect x='7' y='7' width='10' height='10' rx='2'/></svg>"
        ),
        "server" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><rect x='3.5' y='4.5' width='17' height='6' rx='2'/><rect x='3.5' y='13.5' width='17' height='6' rx='2'/><circle cx='7.5' cy='7.5' r='1' fill='{color}'/><circle cx='7.5' cy='16.5' r='1' fill='{color}'/></svg>"
        ),
        "trash" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><path d='M5 7h14M9 7V5h6v2M7 7l1 12h8l1-12'/></svg>"
        ),
        _ => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24'><circle cx='12' cy='12' r='3' fill='{color}'/></svg>"
        ),
    }
}

fn blob_uri(shape: u8) -> String {
    let body = match shape % 4 {
        0 => {
            "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><path fill='#f93598' d='M18 30c0-8 6-14 14-14 6 0 10 3 12 7 6 1 10 6 10 12 0 7-6 12-13 12H20c-7 0-12-5-12-12 0-5 3-9 8-11 0-1 1-3 2-4z'/><circle cx='24' cy='32' r='4' fill='#fff'/><circle cx='36' cy='30' r='4' fill='#fff'/></svg>"
        }
        1 => {
            "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><path fill='#2f9d78' d='M14 36c0-12 8-22 18-22 8 0 14 4 18 10 6 2 10 8 10 14 0 10-8 16-18 16H28C18 54 14 46 14 36z'/><circle cx='26' cy='34' r='4' fill='#fff'/><circle cx='38' cy='34' r='4' fill='#fff'/></svg>"
        }
        2 => {
            "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><circle cx='32' cy='32' r='22' fill='#3b82c4'/><circle cx='24' cy='29' r='4.5' fill='#fff'/><circle cx='38' cy='31' r='4.5' fill='#fff'/></svg>"
        }
        _ => {
            "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><path fill='#7c6ad6' d='M32 10c12 0 22 9 22 21s-10 21-22 21-22-9-22-21 10-21 22-21z'/><circle cx='25' cy='31' r='4.5' fill='#fff'/><circle cx='39' cy='31' r='4.5' fill='#fff'/></svg>"
        }
    };
    data_svg(body)
}
