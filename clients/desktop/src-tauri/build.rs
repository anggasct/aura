use std::env;
use std::fs;
use std::path::Path;

const APP_COMMANDS: &[&str] = &[
    "profiles_list",
    "profile_upsert",
    "profile_delete",
    "profile_switch",
    "profile_disconnect",
    "device_role_get",
    "device_role_update",
    "keychain_pair_remote",
    "keychain_pair_remote_start",
    "keychain_pair_remote_wait",
    "keychain_pair_remote_cancel",
    "daemon_start",
    "executor_tunnel_start",
    "daemon_setup_claim",
    "daemon_setup_local",
    "daemon_stop",
    "daemon_status",
    "daemon_restart_safe_mode",
    "api_request",
    "api_request_cancel",
    "ws_connect",
    "ws_send_text",
    "ws_send_binary",
    "ws_close",
    "sign_unlock_challenge",
    "workspace_pick_folder",
    "workspace_reveal_in_os",
    "tray_update_state",
    "hotkey_set",
    "notify_operator",
    "panic_kill_switch",
    "updater_check",
    "updater_install",
    "diagnostics_peek_pending_crash",
    "diagnostics_clear_pending_crash",
    "diagnostics_take_pending_crash",
    "containment_profile",
    "hybrid_mesh_status",
    "astral_get_permission_status",
    "astral_list_running_apps",
    "astral_open_permission_settings",
    "astral_test_overlay_exclusion",
    "astral_overlay_action",
];

fn main() {
    println!("cargo:rerun-if-env-changed=AURA_SIDECAR_SHA256");
    let digest_path = Path::new("binaries/aura.sha256");
    println!("cargo:rerun-if-changed={}", digest_path.display());

    if env::var("AURA_SIDECAR_SHA256").is_err() {
        if let Ok(raw) = fs::read_to_string(digest_path) {
            let trimmed = raw.split_whitespace().next().unwrap_or("").trim();
            if trimmed.len() == 64 && trimmed.chars().all(|c| c.is_ascii_hexdigit()) {
                println!(
                    "cargo:rustc-env=AURA_SIDECAR_SHA256={}",
                    trimmed.to_ascii_lowercase()
                );
            }
        }
    }

    if env::var("PROFILE").as_deref() != Ok("release") {
        if let Ok(target) = env::var("TARGET") {
            let bin_name = if target.contains("windows") {
                format!("aura-{target}.exe")
            } else {
                format!("aura-{target}")
            };
            let sidecar_path = Path::new("binaries").join(bin_name);
            if !sidecar_path.exists() {
                let _ = fs::create_dir_all("binaries");
                let _ = fs::write(&sidecar_path, b"aura-sidecar-dev-placeholder\n");
            }
        }
    }

    let attributes = tauri_build::Attributes::new()
        .app_manifest(tauri_build::AppManifest::new().commands(APP_COMMANDS));
    if let Err(err) = tauri_build::try_build(attributes) {
        eprintln!("failed to run tauri-build: {err}");
        std::process::exit(1);
    }
}
