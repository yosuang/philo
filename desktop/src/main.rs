#![cfg_attr(target_os = "windows", windows_subsystem = "windows")]

#[cfg(target_os = "linux")]
use nsh_platform_linux as platform;
#[cfg(target_os = "macos")]
use nsh_platform_macos as platform;
#[cfg(target_os = "windows")]
use nsh_platform_windows as platform;

#[cfg(target_os = "macos")]
const MACOS_APP_ICON: &[u8] = include_bytes!("../icons/Philo.icns");

#[cfg(target_os = "macos")]
fn load_macos_app_icon() -> Option<platform::objc2::rc::Retained<platform::objc2_app_kit::NSImage>> {
    use platform::{objc2::AnyThread, objc2_app_kit::NSImage, objc2_foundation::NSData};

    let data = NSData::with_bytes(MACOS_APP_ICON);
    NSImage::initWithData(NSImage::alloc(), &data)
}

#[cfg(target_os = "macos")]
fn apply_macos_app_icon() {
    use platform::{
        objc2::MainThreadMarker,
        objc2_app_kit::{NSApplication, NSApplicationActivationPolicy},
    };

    let Some(mtm) = MainThreadMarker::new() else {
        return;
    };
    let Some(icon) = load_macos_app_icon() else {
        log::warn!("failed to decode embedded macOS app icon");
        return;
    };
    let app = NSApplication::sharedApplication(mtm);
    app.setActivationPolicy(NSApplicationActivationPolicy::Regular);
    // SAFETY: `icon` is a valid, freshly initialized `NSImage` on the main thread.
    unsafe { app.setApplicationIconImage(Some(&icon)) };
}

#[cfg(any(target_os = "linux", target_os = "macos", target_os = "windows"))]
fn main() -> impl std::process::Termination {
    env_logger::init();
    #[cfg(target_os = "macos")]
    apply_macos_app_icon();
    platform::run_app(
        platform::AppSource::Rust(platform::Root::of::<philo::App>()),
        platform::AppOptions {
            title: "Philo".to_owned(),
            #[cfg(any(target_os = "linux", target_os = "windows"))]
            app_id: "com.example.philo".to_owned(),
            size: (1120, 760),
            ..Default::default()
        },
    )
}

#[cfg(not(any(target_os = "linux", target_os = "macos", target_os = "windows")))]
compile_error!("Run this binary on macOS, Windows, or Linux.");

#[cfg(all(test, target_os = "macos"))]
mod tests {
    use super::load_macos_app_icon;

    #[test]
    fn embedded_macos_app_icon_decodes_to_non_empty_image() {
        let icon = load_macos_app_icon().expect("embedded Philo.icns should decode as NSImage");
        let size = icon.size();
        assert!(size.width > 0.0 && size.height > 0.0, "unexpected icon size: {size:?}");
        assert!(
            !icon.representations().is_empty(),
            "decoded NSImage should contain at least one representation"
        );
    }
}
