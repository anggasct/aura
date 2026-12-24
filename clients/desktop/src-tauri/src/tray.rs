use std::sync::Mutex;

use serde::{Deserialize, Serialize};
use tauri::menu::{MenuBuilder, MenuItemBuilder};
use tauri::tray::TrayIconBuilder;
use tauri::{App, Emitter, Manager};

use crate::astral::MAIN_WINDOW_LABEL;
use crate::desktop_ops::{execute_panic_kill_switch_with_station, PanicKillSwitchRequest};
use crate::error::{DesktopError, ErrorCode};
use crate::AppState;

pub const TRAY_ID: &str = "aura-tray";
pub const TRAY_MENU_SUMMON: &str = "tray_summon";
pub const TRAY_MENU_PROFILES: &str = "tray_profiles";
pub const TRAY_MENU_PROFILES_LABEL: &str = "Profiles & Projects";
pub const TRAY_MENU_PANIC: &str = "tray_panic_kill_switch";
pub const TRAY_MENU_DIAGNOSTICS: &str = "tray_diagnostics";
pub const TRAY_MENU_QUIT: &str = "tray_quit";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum TrayState {
    Idle,
    Active,
    ApprovalPending,
    MeshSync,
    Error,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TraySnapshot {
    pub state: TrayState,
    pub badge: String,
    pub tooltip: String,
}

impl TrayState {
    pub fn snapshot(self, detail: Option<&str>) -> TraySnapshot {
        let (badge, base_tooltip) = match self {
            TrayState::Idle => ("idle", "Aura — Idle"),
            TrayState::Active => ("active", "Aura — Active Turn"),
            TrayState::ApprovalPending => ("approval_pending", "Aura — Approval Pending"),
            TrayState::MeshSync => ("mesh_sync", "Aura — Hybrid Mesh Standby Synced"),
            TrayState::Error => ("error", "Aura — Attention Required"),
        };
        let tooltip = match detail.map(str::trim).filter(|s| !s.is_empty()) {
            Some(extra) => format!("{base_tooltip} ({extra})"),
            None => base_tooltip.to_string(),
        };
        TraySnapshot {
            state: self,
            badge: badge.to_string(),
            tooltip,
        }
    }
}

pub struct TrayController {
    snapshot: Mutex<TraySnapshot>,
}

impl Default for TrayController {
    fn default() -> Self {
        Self::new()
    }
}

impl TrayController {
    pub fn new() -> Self {
        Self {
            snapshot: Mutex::new(TrayState::Idle.snapshot(None)),
        }
    }

    pub fn update(
        &self,
        state: TrayState,
        detail: Option<&str>,
    ) -> Result<TraySnapshot, DesktopError> {
        let next = state.snapshot(detail);
        let mut guard = self
            .snapshot
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "tray state lock poisoned"))?;
        *guard = next.clone();
        Ok(next)
    }

    pub fn current(&self) -> Result<TraySnapshot, DesktopError> {
        let guard = self
            .snapshot
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "tray state lock poisoned"))?;
        Ok(guard.clone())
    }
}

pub fn setup_system_tray(app: &App) -> Result<(), tauri::Error> {
    let summon = MenuItemBuilder::with_id(TRAY_MENU_SUMMON, "Summon Aura").build(app)?;
    let profiles =
        MenuItemBuilder::with_id(TRAY_MENU_PROFILES, TRAY_MENU_PROFILES_LABEL).build(app)?;
    let panic =
        MenuItemBuilder::with_id(TRAY_MENU_PANIC, "Pause / Panic Kill-Switch").build(app)?;
    let diagnostics = MenuItemBuilder::with_id(TRAY_MENU_DIAGNOSTICS, "Diagnostics").build(app)?;
    let quit = MenuItemBuilder::with_id(TRAY_MENU_QUIT, "Quit").build(app)?;

    let menu = MenuBuilder::new(app)
        .items(&[&summon, &profiles, &panic, &diagnostics, &quit])
        .build()?;

    let _tray = TrayIconBuilder::with_id(TRAY_ID)
        .menu(&menu)
        .tooltip("Aura — Idle")
        .on_menu_event(|app_handle, event| match event.id().as_ref() {
            TRAY_MENU_SUMMON => {
                if let Some(win) = app_handle.get_webview_window("main") {
                    let _ = win.unminimize();
                    let _ = win.show();
                    let _ = win.set_focus();
                }
                let _ = app_handle.emit_to(MAIN_WINDOW_LABEL, "aura://tray-action", "summon");
            }
            TRAY_MENU_PROFILES => {
                let _ = app_handle.emit_to(MAIN_WINDOW_LABEL, "aura://tray-action", "profiles");
            }
            TRAY_MENU_PANIC => {
                let handle = app_handle.clone();
                tauri::async_runtime::spawn(async move {
                    let state = handle.state::<AppState>();
                    let active_profile = state.profiles.active().ok().flatten();
                    let report = execute_panic_kill_switch_with_station(
                        PanicKillSwitchRequest {
                            stop_local_daemon: true,
                            active_session_ids: vec![],
                            reason: Some("tray_panic_kill_switch".to_string()),
                        },
                        &state.ws,
                        &state.daemon,
                        active_profile.as_ref(),
                        Some(&state.transport),
                    )
                    .await;
                    let _ = state
                        .tray
                        .update(TrayState::Idle, Some("Panic kill-switch executed"));
                    if let Ok(ref rep) = report {
                        let _ = handle.emit_to(MAIN_WINDOW_LABEL, "aura://panic-executed", rep);
                    }
                    let _ = handle.emit_to(
                        MAIN_WINDOW_LABEL,
                        "aura://tray-action",
                        "panic_kill_switch",
                    );
                });
            }
            TRAY_MENU_DIAGNOSTICS => {
                let _ = app_handle.emit_to(MAIN_WINDOW_LABEL, "aura://tray-action", "diagnostics");
            }
            TRAY_MENU_QUIT => {
                let handle = app_handle.clone();
                tauri::async_runtime::spawn(async move {
                    let state = handle.state::<AppState>();
                    let _ = state.daemon.stop().await;
                    handle.exit(0);
                });
            }
            _ => {}
        })
        .build(app)?;

    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tray_profiles_menu_uses_canonical_projects_label() {
        assert_eq!(TRAY_MENU_PROFILES_LABEL, "Profiles & Projects");
    }

    #[test]
    fn tray_controller_updates_and_formats_snapshots() {
        let ctrl = TrayController::new();
        assert_eq!(ctrl.current().unwrap().state, TrayState::Idle);
        let snap = ctrl.update(TrayState::Active, Some("aura")).unwrap();
        assert_eq!(snap.badge, "active");
        assert_eq!(snap.tooltip, "Aura — Active Turn (aura)");
    }
}
