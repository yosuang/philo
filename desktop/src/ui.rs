use nsh_base::{alert_dialog, button, input, switch, theme};
use nsh_core::element::Image;
use nsh_core::prelude::*;

use crate::store::{AppearanceChoice, Store};

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Circle {
    Surface,
    Send,
    Bare,
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum ButtonVariant {
    Primary,
    Secondary,
    Outline,
    Ghost,
    Destructive,
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum ButtonSize {
    Sm,
    Md,
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum BadgeTone {
    Neutral,
    Success,
    Info,
}

pub fn semantic_success() -> AdaptiveColor {
    theme()
        .color("success")
        .unwrap_or_else(|| rgb(0x16a34a).into())
}

pub fn semantic_info() -> AdaptiveColor {
    theme()
        .color("info")
        .unwrap_or_else(|| rgb(0x2563eb).into())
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
        .size(px(8.0))
        .rounded_full()
        .flex_shrink_0()
        .bg(move || match badge() {
            "Cloud" => rgb(0x2563eb).into(),
            "Local server" => rgb(0x16a34a).into(),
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
    let size_px = match circle {
        Circle::Bare => 28.0,
        Circle::Surface => 30.0,
        Circle::Send => 32.0,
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
                    text(label)
                        .text_size(px(11.5))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(move || theme().popover_foreground),
                ),
        )
        .child(
            button()
                .accessibility_label(label)
                .size(px(size_px))
                .rounded_full()
                .flex_row()
                .items_center()
                .justify_center()
                .cursor_pointer()
                .transition_colors()
                .border(if circle == Circle::Surface {
                    px(0.5)
                } else {
                    px(0.0)
                })
                .border_color(move || theme().border)
                .bg(move || match circle {
                    Circle::Surface => theme().card,
                    Circle::Send => theme().primary,
                    Circle::Bare => rgba(0x00000000).into(),
                })
                .hover(|style| {
                    style.bg(move || match circle {
                        Circle::Surface => theme().accent,
                        Circle::Send => theme().primary,
                        Circle::Bare => theme().accent,
                    })
                })
                .style_when(move || bare, |style| style.shadow_none())
                .focus(|style| {
                    style
                        .outline(px(1.5))
                        .outline_offset(px(1.5))
                        .outline_color(move || theme().ring)
                })
                .disabled(move || !enabled())
                .disabled_style(|style| style.opacity(0.32))
                .on_press(on_press)
                .child(glyph_size(store, icon_name, send, if send { 15.0 } else { 15.0 })),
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
        .px(px(15.0))
        .py(px(7.0))
        .rounded_full()
        .cursor_pointer()
        .transition_colors()
        .border(px(0.5))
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
                theme().card
            }
        })
        .hover(move |style| {
            if filled {
                style.opacity(0.88)
            } else {
                style.bg(move || theme().accent)
            }
        })
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.5))
                .outline_color(move || theme().ring)
        })
        .disabled(move || !enabled())
        .disabled_style(|style| style.opacity(0.4))
        .on_press(on_press)
        .child(
            text(label)
                .text_size(px(13.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || {
                    if filled {
                        theme().primary_foreground
                    } else {
                        theme().foreground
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
        .px(px(11.0))
        .py(px(5.5))
        .rounded_full()
        .cursor_pointer()
        .transition_colors()
        .border(px(0.5))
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
        .hover(|style| style.opacity(0.9))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.5))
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
        .text_size(px(13.5))
        .text_color(move || theme().foreground)
        .px(px(12.0))
        .py(px(8.0))
        .rounded(px(10.0))
        .border(px(0.5))
        .border_color(move || theme().input)
        .bg(move || theme().card)
        .focus(|style| style.border_color(move || theme().ring))
}

/// Desktop action button styled to match Philo's Grok Bot Sand theme.
pub fn action_button(
    label: impl IntoReactive<SharedString>,
    variant: ButtonVariant,
    size: ButtonSize,
    enabled: impl Fn() -> bool + 'static,
    on_press: impl Fn() + 'static,
) -> impl IntoElement {
    let height = match size {
        ButtonSize::Sm => px(28.0),
        ButtonSize::Md => px(32.0),
    };
    let pad_x = match size {
        ButtonSize::Sm => px(10.0),
        ButtonSize::Md => px(14.0),
    };
    let radius = match size {
        ButtonSize::Sm => px(7.0),
        ButtonSize::Md => px(8.0),
    };
    let font_size = match size {
        ButtonSize::Sm => px(12.0),
        ButtonSize::Md => px(13.0),
    };

    button()
        .h(height)
        .px(pad_x)
        .rounded(radius)
        .flex_row()
        .items_center()
        .justify_center()
        .gap(px(6.0))
        .transition_colors()
        .border(px(0.5))
        .border_color(move || match variant {
            ButtonVariant::Primary => theme().primary,
            ButtonVariant::Secondary => theme().border,
            ButtonVariant::Outline => theme().input,
            ButtonVariant::Ghost => rgba(0x00000000).into(),
            ButtonVariant::Destructive => theme().destructive.opacity(0.35),
        })
        .bg(move || match variant {
            ButtonVariant::Primary => theme().primary,
            ButtonVariant::Secondary => theme().secondary,
            ButtonVariant::Outline => theme().card,
            ButtonVariant::Ghost => rgba(0x00000000).into(),
            ButtonVariant::Destructive => theme().destructive.opacity(0.09),
        })
        .hover(move |style| match variant {
            ButtonVariant::Primary => style.opacity(0.88),
            ButtonVariant::Secondary | ButtonVariant::Outline | ButtonVariant::Ghost => {
                style.bg(move || theme().accent)
            }
            ButtonVariant::Destructive => {
                style.bg(move || theme().destructive.opacity(0.16))
            }
        })
        .active(|style| style.opacity(0.82))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.5))
                .outline_color(move || theme().ring)
        })
        .disabled(move || !enabled())
        .disabled_style(|style| style.opacity(0.4))
        .on_press(on_press)
        .child(
            text(label)
                .text_size(font_size)
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || match variant {
                    ButtonVariant::Primary => theme().primary_foreground,
                    ButtonVariant::Secondary => theme().secondary_foreground,
                    ButtonVariant::Outline | ButtonVariant::Ghost => theme().foreground,
                    ButtonVariant::Destructive => theme().destructive,
                }),
        )
}

/// Compact button with a leading icon, built on `nsh_base::button`.
pub fn icon_text_button(
    store: Store,
    icon_name: &'static str,
    label: impl IntoReactive<SharedString>,
    variant: ButtonVariant,
    size: ButtonSize,
    enabled: impl Fn() -> bool + 'static,
    on_press: impl Fn() + 'static,
) -> impl IntoElement {
    let height = match size {
        ButtonSize::Sm => px(28.0),
        ButtonSize::Md => px(32.0),
    };
    let pad_x = match size {
        ButtonSize::Sm => px(10.0),
        ButtonSize::Md => px(12.0),
    };
    let radius = match size {
        ButtonSize::Sm => px(7.0),
        ButtonSize::Md => px(8.0),
    };
    let font_size = match size {
        ButtonSize::Sm => px(12.0),
        ButtonSize::Md => px(13.0),
    };
    let on_primary = variant == ButtonVariant::Primary;
    let is_destructive = variant == ButtonVariant::Destructive;

    button()
        .h(height)
        .px(pad_x)
        .rounded(radius)
        .flex_row()
        .items_center()
        .justify_center()
        .gap(px(6.0))
        .transition_colors()
        .border(px(0.5))
        .border_color(move || match variant {
            ButtonVariant::Primary => theme().primary,
            ButtonVariant::Secondary => theme().border,
            ButtonVariant::Outline => theme().input,
            ButtonVariant::Ghost => rgba(0x00000000).into(),
            ButtonVariant::Destructive => theme().destructive.opacity(0.35),
        })
        .bg(move || match variant {
            ButtonVariant::Primary => theme().primary,
            ButtonVariant::Secondary => theme().secondary,
            ButtonVariant::Outline => theme().card,
            ButtonVariant::Ghost => rgba(0x00000000).into(),
            ButtonVariant::Destructive => theme().destructive.opacity(0.09),
        })
        .hover(move |style| match variant {
            ButtonVariant::Primary => style.opacity(0.88),
            ButtonVariant::Secondary | ButtonVariant::Outline | ButtonVariant::Ghost => {
                style.bg(move || theme().accent)
            }
            ButtonVariant::Destructive => {
                style.bg(move || theme().destructive.opacity(0.16))
            }
        })
        .active(|style| style.opacity(0.82))
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.5))
                .outline_color(move || theme().ring)
        })
        .disabled(move || !enabled())
        .disabled_style(|style| style.opacity(0.4))
        .on_press(on_press)
        .child(if is_destructive {
            glyph_destructive(store, icon_name, 14.0)
        } else {
            glyph_size(store, icon_name, on_primary, 14.0)
        })
        .child(
            text(label)
                .text_size(font_size)
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || match variant {
                    ButtonVariant::Primary => theme().primary_foreground,
                    ButtonVariant::Secondary => theme().secondary_foreground,
                    ButtonVariant::Outline | ButtonVariant::Ghost => theme().foreground,
                    ButtonVariant::Destructive => theme().destructive,
                }),
        )
}

/// Crisp desktop-density text input matching `Select` trigger geometry.
pub fn settings_input(placeholder: &'static str) -> Input {
    input()
        .placeholder(placeholder)
        .h(px(34.0))
        .text_size(px(13.0))
        .text_color(move || theme().foreground)
        .px(px(10.0))
        .rounded(px(8.0))
        .border(px(0.5))
        .border_color(move || theme().input)
        .bg(move || theme().background)
        .focus(|style| {
            style
                .border_color(move || theme().ring)
                .outline(px(1.5))
                .outline_offset(px(1.0))
                .outline_color(move || theme().ring.opacity(0.3))
        })
}

/// Native `nsh_base::switch` with smooth color and thumb transitions.
pub fn toggle_switch(
    checked: impl Fn() -> bool + 'static,
    accessibility_label: &'static str,
    on_change: impl Fn(&bool) + 'static,
) -> impl IntoElement {
    switch()
        .checked(checked)
        .accessibility_label(accessibility_label)
        .on_change(on_change)
        .flex_shrink_0()
        .focus(|style| {
            style
                .outline(px(1.5))
                .outline_offset(px(1.5))
                .outline_color(move || theme().ring)
        })
        .track_style(|s| {
            s.w(px(38.0))
                .h(px(22.0))
                .p(px(2.0))
                .rounded_full()
                .bg(move || theme().input)
                .transition_colors()
                .checked(|s| s.bg(move || theme().primary))
        })
        .thumb_style(|s| {
            s.size(px(18.0))
                .rounded_full()
                .bg(rgb(0xffffff))
                .shadow_sm()
                .transition_transform()
                .checked(|s| s.translate_x(px(16.0)).bg(move || theme().primary_foreground))
        })
}

/// Compact semantic badge for statuses, dialects, and role identifiers.
pub fn badge(label: impl IntoReactive<SharedString>, tone: BadgeTone) -> impl IntoElement {
    view()
        .px(px(7.0))
        .py(px(2.0))
        .rounded(px(6.0))
        .border(px(0.5))
        .border_color(move || match tone {
            BadgeTone::Neutral => theme().border,
            BadgeTone::Success => semantic_success().opacity(0.3),
            BadgeTone::Info => semantic_info().opacity(0.3),
        })
        .bg(move || match tone {
            BadgeTone::Neutral => theme().muted,
            BadgeTone::Success => semantic_success().opacity(0.11),
            BadgeTone::Info => semantic_info().opacity(0.11),
        })
        .child(
            text(label)
                .text_size(px(11.0))
                .font_weight(FontWeight::MEDIUM)
                .text_color(move || match tone {
                    BadgeTone::Neutral => theme().muted_foreground,
                    BadgeTone::Success => semantic_success(),
                    BadgeTone::Info => semantic_info(),
                }),
        )
}

/// macOS / Grok Bot Sand grouped settings surface container.
pub fn group_card() -> View {
    view()
        .w_full()
        .rounded(px(12.0))
        .border(px(0.5))
        .border_color(move || theme().border)
        .bg(move || theme().card)
        .overflow_hidden()
}

/// Hairline divider between rows inside a `group_card`.
pub fn group_divider() -> View {
    view()
        .w_full()
        .h(px(0.5))
        .bg(move || theme().border)
}

/// Standard two-column grouped settings row: label + subtitle on the left, control on the right.
pub fn setting_row(
    title: &'static str,
    description: &'static str,
    trailing: impl IntoElement,
) -> impl IntoElement {
    view()
        .w_full()
        .flex_row()
        .items_center()
        .justify_between()
        .gap(px(16.0))
        .px(px(16.0))
        .py(px(13.0))
        .child(
            view()
                .flex_1()
                .min_w(px(0.0))
                .gap(px(2.0))
                .child(
                    text(title)
                        .text_size(px(13.5))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(move || theme().foreground),
                )
                .child(
                    text(description)
                        .text_size(px(12.0))
                        .text_color(move || theme().muted_foreground),
                ),
        )
        .child(trailing)
}

/// Native platform confirmation dialog (`nsh_base::alert_dialog`) for destructive actions.
pub fn confirm_destructive(
    title: impl Into<SharedString>,
    description: impl Into<SharedString>,
    confirm_label: &'static str,
    on_confirm: impl FnOnce() + 'static,
) {
    if try_os().is_none() {
        on_confirm();
        return;
    }
    let answer = alert_dialog()
        .title(title)
        .description(description)
        .cancel("cancel", "Cancel")
        .destructive("confirm", confirm_label)
        .show();
    std::mem::forget(spawn(async move {
        if answer
            .await
            .is_ok_and(|res| res.action.as_deref() == Some("confirm"))
        {
            on_confirm();
        }
    }));
}

pub fn section_label(label: &'static str) -> Text {
    text(label)
        .text_size(px(12.0))
        .font_weight(FontWeight::MEDIUM)
        .text_color(move || theme().muted_foreground)
}

pub fn quiet(label: impl IntoReactive<SharedString>) -> Text {
    text(label)
        .text_size(px(12.0))
        .text_color(move || theme().muted_foreground)
}

pub fn tinted(name: &'static str, color: &'static str) -> impl IntoElement {
    tinted_size(name, color, 15.0)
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
    .size(px(15.0))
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

pub fn glyph_size(
    store: Store,
    name: &'static str,
    on_primary: bool,
    size: f32,
) -> Image {
    image(move || icon_uri(store, name, on_primary))
        .size(px(size))
        .object_fit(ResizeMode::Contain)
        .flex_shrink_0()
}

pub fn glyph_muted(store: Store, name: &'static str, size: f32) -> Image {
    image(move || {
        let color = if is_dark(store) { "#95928b" } else { "#736f68" };
        data_svg(&svg_body(name, color))
    })
    .size(px(size))
    .object_fit(ResizeMode::Contain)
    .flex_shrink_0()
}

pub fn glyph_destructive(store: Store, name: &'static str, size: f32) -> Image {
    image(move || {
        let color = if is_dark(store) { "#ef4444" } else { "#dc2626" };
        data_svg(&svg_body(name, color))
    })
    .size(px(size))
    .object_fit(ResizeMode::Contain)
    .flex_shrink_0()
}

fn icon_uri(store: Store, name: &str, on_primary: bool) -> String {
    let dark_mode = is_dark(store);
    let color = if on_primary {
        if dark_mode { "#141413" } else { "#fafaf9" }
    } else if dark_mode {
        "#e7e5e0"
    } else {
        "#292724"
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
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round'><circle cx='11' cy='11' r='6.5'/><path d='M16 16l4 4'/></svg>"
        ),
        "plus" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.9' stroke-linecap='round'><path d='M12 5.5v13M5.5 12h13'/></svg>"
        ),
        "close" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.9' stroke-linecap='round'><path d='M7 7l10 10M17 7L7 17'/></svg>"
        ),
        "arrow-left" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.9' stroke-linecap='round' stroke-linejoin='round'><path d='M19 12H5M11 6l-6 6 6 6'/></svg>"
        ),
        "check-plain" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'><path d='M5 13l4.2 4.2L19 7.5'/></svg>"
        ),
        "cpu" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'><rect x='7' y='7' width='10' height='10' rx='2'/><path d='M9 3v4M15 3v4M9 17v4M15 17v4M3 9h4M3 15h4M17 9h4M17 15h4'/></svg>"
        ),
        "sun" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round'><circle cx='12' cy='12' r='4'/><path d='M12 2.5v2.2M12 19.3v2.2M4.9 4.9l1.6 1.6M17.5 17.5l1.6 1.6M2.5 12h2.2M19.3 12h2.2M4.9 19.1l1.6-1.6M17.5 6.5l1.6-1.6'/></svg>"
        ),
        "moon" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M20 14.5A8 8 0 1 1 9.5 4a6.4 6.4 0 0 0 10.5 10.5z'/></svg>"
        ),
        "monitor" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><rect x='3' y='4' width='18' height='12' rx='2'/><path d='M8 20h8M12 16v4'/></svg>"
        ),
        "refresh" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M20 11a8 8 0 1 0-2.1 5.4'/><path d='M20 4v7h-7'/></svg>"
        ),
        "eye" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M2.5 12s3.5-6 9.5-6 9.5 6 9.5 6-3.5 6-9.5 6-9.5-6-9.5-6z'/><circle cx='12' cy='12' r='2.8'/></svg>"
        ),
        "eye-off" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M10.6 6.2A9.8 9.8 0 0 1 12 6c6 0 9.5 6 9.5 6a17 17 0 0 1-3.1 3.8M6.6 8.3A16 16 0 0 0 2.5 12s3.5 6 9.5 6c1.5 0 2.9-.3 4.1-.9'/><path d='M3 3l18 18'/></svg>"
        ),
        "up" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'><path d='M12 18V6.5M7 11.5L12 6.5l5 5'/></svg>"
        ),
        "down" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><path d='M6.5 9.5l5.5 5.5 5.5-5.5'/></svg>"
        ),
        "sidebar" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.75' stroke-linecap='round' stroke-linejoin='round'><rect x='3.5' y='4.5' width='17' height='15' rx='3'/><path d='M9 4.5v15'/></svg>"
        ),
        "panel" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.75' stroke-linecap='round' stroke-linejoin='round'><rect x='3.5' y='4.5' width='17' height='15' rx='3'/><path d='M15 4.5v15'/></svg>"
        ),
        "terminal" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M5.5 8l4.5 4-4.5 4'/><path d='M12 16h6.5'/></svg>"
        ),
        "compact" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M5 7h14M7 12h10M9 17h6'/></svg>"
        ),
        "grid" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'><rect x='4.5' y='4.5' width='6' height='6' rx='1.5'/><rect x='13.5' y='4.5' width='6' height='6' rx='1.5'/><rect x='4.5' y='13.5' width='6' height='6' rx='1.5'/><rect x='13.5' y='13.5' width='6' height='6' rx='1.5'/></svg>"
        ),
        "chevron-right" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.9' stroke-linecap='round' stroke-linejoin='round'><path d='M9.5 6.5L15 12l-5.5 5.5'/></svg>"
        ),
        "chevron-down" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.9' stroke-linecap='round' stroke-linejoin='round'><path d='M6.5 9.5L12 15l5.5-5.5'/></svg>"
        ),
        "sparkle" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='{color}'><path d='M12 2.5l1.7 6.3L20 10.5l-6.3 1.7L12 18.5l-1.7-6.3L4 10.5l6.3-1.7L12 2.5z'/></svg>"
        ),
        "check" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'><circle cx='12' cy='12' r='8.5'/><path d='M8.5 12.2l2.3 2.3 4.7-4.8'/></svg>"
        ),
        "clock" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round'><circle cx='12' cy='12' r='8'/><path d='M12 7.8v4.4l2.8 1.8'/></svg>"
        ),
        "gear" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.85' stroke-linecap='round' stroke-linejoin='round'><path d='M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z'/><circle cx='12' cy='12' r='3'/></svg>"
        ),
        "sliders" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round'><path d='M4.5 7.5h9.5M18 7.5h1.5M14 5.5v4M4.5 16.5h3.5M12 16.5h7.5M8 14.5v4'/></svg>"
        ),
        "edit" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'><path d='M15.2 5.2l3.6 3.6L8.8 18.8H5.2v-3.6L15.2 5.2z'/></svg>"
        ),
        "stop" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='{color}'><rect x='7.5' y='7.5' width='9' height='9' rx='2'/></svg>"
        ),
        "server" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'><rect x='4' y='4.5' width='16' height='6' rx='2'/><rect x='4' y='13.5' width='16' height='6' rx='2'/><circle cx='7.5' cy='7.5' r='0.9' fill='{color}'/><circle cx='7.5' cy='16.5' r='0.9' fill='{color}'/></svg>"
        ),
        "trash" => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24' fill='none' stroke='{color}' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'><path d='M5.5 7h13M9.5 7V5.2h5V7M7.5 7l.8 11.5h7.4L16.5 7'/></svg>"
        ),
        _ => format!(
            "<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24'><circle cx='12' cy='12' r='3' fill='{color}'/></svg>"
        ),
    }
}

/// Grok Bot-inspired expressive character avatars: soft geometric silhouettes
/// with subtle depth and curious eyes so each Bot is recognizable at a glance.
fn blob_uri(shape: u8) -> String {
    let body = match shape % 4 {
        // Warm Terracotta / Amber companion
        0 => "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g0' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#e8894f'/><stop offset='100%' stop-color='#c9642c'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='28' fill='url(#g0)'/><ellipse cx='24' cy='16' rx='13' ry='6' fill='#ffffff' opacity='0.14'/><ellipse cx='23.5' cy='31' rx='3.8' ry='4.8' fill='#ffffff'/><ellipse cx='40.5' cy='31' rx='3.8' ry='4.8' fill='#ffffff'/><circle cx='24.6' cy='30.4' r='1.8' fill='#1c1917'/><circle cx='41.6' cy='30.4' r='1.8' fill='#1c1917'/></svg>",
        // Sage Emerald companion
        1 => "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g1' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#39a382'/><stop offset='100%' stop-color='#237a5f'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='22' fill='url(#g1)'/><ellipse cx='24' cy='15' rx='13' ry='6' fill='#ffffff' opacity='0.14'/><circle cx='24' cy='32' r='4.2' fill='#ffffff'/><circle cx='40' cy='32' r='4.2' fill='#ffffff'/><circle cx='25' cy='31.5' r='1.9' fill='#14231e'/><circle cx='41' cy='31.5' r='1.9' fill='#14231e'/></svg>",
        // Slate Sky companion
        2 => "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g2' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#518fd6'/><stop offset='100%' stop-color='#2f6bb3'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='28' fill='url(#g2)'/><ellipse cx='25' cy='16' rx='13' ry='6' fill='#ffffff' opacity='0.15'/><ellipse cx='23.5' cy='30.5' rx='3.6' ry='4.6' fill='#ffffff'/><ellipse cx='40.5' cy='30.5' rx='3.6' ry='4.6' fill='#ffffff'/><circle cx='24.4' cy='29.8' r='1.8' fill='#152130'/><circle cx='41.4' cy='29.8' r='1.8' fill='#152130'/></svg>",
        // Soft Indigo companion
        _ => "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g3' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#737be6'/><stop offset='100%' stop-color='#545bc4'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='24' fill='url(#g3)'/><ellipse cx='25' cy='15' rx='13' ry='6' fill='#ffffff' opacity='0.15'/><circle cx='24' cy='31.5' r='4.2' fill='#ffffff'/><circle cx='40' cy='31.5' r='4.2' fill='#ffffff'/><circle cx='25' cy='31' r='1.9' fill='#191b33'/><circle cx='41' cy='31' r='1.9' fill='#191b33'/></svg>",
    };
    data_svg(body)
}
