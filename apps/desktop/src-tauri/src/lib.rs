mod direct;
#[cfg(test)]
mod legacy_routes;
use tauri::{
    Manager,
    menu::{Menu, MenuItem},
    tray::TrayIconBuilder,
};
use tauri_plugin_autostart::ManagerExt;
fn show(app: &tauri::AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.show();
        let _ = w.unminimize();
        let _ = w.set_focus();
    }
}
#[tauri::command]
fn startup(window: tauri::WebviewWindow, enabled: Option<bool>) -> Result<bool, String> {
    direct::main_only(&window)?;
    let app = window.app_handle();
    let auto = app.autolaunch();
    if let Some(on) = enabled {
        if on { auto.enable() } else { auto.disable() }.map_err(|e| e.to_string())?;
    }
    auto.is_enabled().map_err(|e| e.to_string())
}
pub fn run() {
    if std::env::args_os().nth(1).as_deref() == Some(std::ffi::OsStr::new("--verify-easytier")) {
        std::process::exit(if direct::verify_engine() { 0 } else { 1 });
    }
    tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _, _| show(app)))
        .plugin(tauri_plugin_autostart::Builder::new().arg("--tray").build())
        .setup(|app| {
            // Set the default only on a clean install, before the first engine
            // snapshot. Never override a prior choice or register a disk image.
            if !cfg!(debug_assertions) && !std::env::args().any(|a| a == "--tray") {
                if let Ok(dir) = app.path().app_config_dir() {
                    let installed = std::env::current_exe().is_ok_and(|exe| {
                        !cfg!(target_os = "macos")
                            || exe.starts_with("/Applications")
                            || app
                                .path()
                                .home_dir()
                                .is_ok_and(|home| exe.starts_with(home.join("Applications")))
                    });
                    if installed && !dir.join("devices-v3.json").exists() {
                        let _ = app.autolaunch().enable();
                    }
                }
            }
            let open = MenuItem::with_id(app, "open", "打开 LinkX", true, None::<&str>)?;
            let exit = MenuItem::with_id(app, "exit", "退出并断开连接", true, None::<&str>)?;
            let menu = Menu::with_items(app, &[&open, &exit])?;
            TrayIconBuilder::new()
                .icon(app.default_window_icon().unwrap().clone())
                .tooltip("LinkX")
                .menu(&menu)
                .on_menu_event(|app, e| match e.id().as_ref() {
                    "open" => show(app),
                    "exit" => {
                        direct::shutdown();
                        app.exit(0)
                    }
                    _ => {}
                })
                .build(app)?;
            if std::env::args().any(|a| a == "--tray") {
                if let Some(w) = app.get_webview_window("main") {
                    w.hide()?;
                }
            }
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            direct::direct,
            direct::open_service,
            direct::resolve_name,
            startup
        ])
        .on_window_event(|window, event| {
            if window.label() == "main" {
                if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                    api.prevent_close();
                    let _ = window.hide();
                }
            }
        })
        .build(tauri::generate_context!())
        .expect("error while running LinkX")
        .run(|app, e| match e {
            tauri::RunEvent::Exit => direct::shutdown(),
            #[cfg(target_os = "macos")]
            tauri::RunEvent::Reopen { .. } => show(app),
            _ => {
                let _ = app;
            }
        });
}
