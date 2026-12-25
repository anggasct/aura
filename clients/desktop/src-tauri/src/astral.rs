use std::process::Command;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use aura_astral_driver::{
    default_os_driver, AstralOsDriver, OsPermissionStatus, OverlayCursor, OverlayHighlight,
    OverlayState, RectI32, RunningApp, SessionMode,
};
use serde::{Deserialize, Serialize};
use tauri::{
    AppHandle, Emitter, LogicalPosition, LogicalSize, Manager, WebviewUrl, WebviewWindow,
    WebviewWindowBuilder,
};

use crate::error::{DesktopError, ErrorCode};

pub const MAIN_WINDOW_LABEL: &str = "main";
pub const OVERLAY_WINDOW_LABEL: &str = "astral-overlay";
pub const OVERLAY_CANVAS_WINDOW_LABEL: &str = "astral-overlay-canvas";
pub const OVERLAY_STATE_EVENT: &str = "aura://astral-overlay-state";
pub const OVERLAY_USER_ACTION_EVENT: &str = "aura://astral-overlay-action";
pub const FOCUS_APPROVAL_EVENT: &str = "aura://astral-focus-approval";

const PILL_WINDOW_WIDTH: f64 = 520.0;
const PILL_WINDOW_HEIGHT: f64 = 72.0;
const PILL_TOP_MARGIN: f64 = 12.0;

pub const MAIN_ONLY_COMMANDS: &[&str] = &[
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
];

pub const OVERLAY_ONLY_COMMANDS: &[&str] = &["astral_overlay_action"];

pub fn ensure_main_window(window_label: &str) -> Result<(), DesktopError> {
    if window_label == MAIN_WINDOW_LABEL {
        Ok(())
    } else {
        Err(DesktopError::new(
            ErrorCode::CapabilityViolation,
            "command is restricted to the main desktop window",
        ))
    }
}

pub fn ensure_overlay_window(window_label: &str) -> Result<(), DesktopError> {
    if window_label == OVERLAY_WINDOW_LABEL {
        Ok(())
    } else {
        Err(DesktopError::new(
            ErrorCode::CapabilityViolation,
            "command is restricted to the astral-overlay window",
        ))
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AstralPermissionKind {
    ScreenRecording,
    Accessibility,
    InputMonitoring,
}

impl AstralPermissionKind {
    pub fn parse(raw: &str) -> Result<Self, DesktopError> {
        match raw.trim() {
            "screen_recording" => Ok(Self::ScreenRecording),
            "accessibility" => Ok(Self::Accessibility),
            "input_monitoring" => Ok(Self::InputMonitoring),
            _ => Err(DesktopError::invalid_argument(
                "permission must be one of screen_recording, accessibility, or input_monitoring",
            )),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AstralOverlayAction {
    Pause,
    Resume,
    Stop,
    FocusApproval,
}

impl AstralOverlayAction {
    pub fn parse(raw: &str) -> Result<Self, DesktopError> {
        match raw.trim() {
            "pause" => Ok(Self::Pause),
            "resume" => Ok(Self::Resume),
            "stop" => Ok(Self::Stop),
            "focus_approval" => Ok(Self::FocusApproval),
            "approve" => Err(DesktopError::new(
                ErrorCode::CapabilityViolation,
                "direct approval from the overlay window is prohibited; use focus_approval",
            )),
            _ => Err(DesktopError::invalid_argument(
                "overlay action must be one of pause, resume, stop, or focus_approval",
            )),
        }
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Pause => "pause",
            Self::Resume => "resume",
            Self::Stop => "stop",
            Self::FocusApproval => "focus_approval",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AstralOverlayActionPayload {
    pub session_id: String,
    pub action: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub approval_id: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AstralOverlayActionResult {
    pub accepted: bool,
    pub session_id: String,
    pub action: String,
    pub focused_main_window: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayExclusionTestResult {
    pub os: String,
    pub overlay_exclusion_supported: bool,
    pub overlay_excluded: bool,
    pub physical_mouse_hook_supported: bool,
    pub detail: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayHudEvent {
    pub session_id: String,
    pub mode: SessionMode,
    pub visible: bool,
    pub paused: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub cursor: Option<OverlayCursor>,
    pub highlights: Vec<OverlayHighlight>,
    pub banner_text: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pending_approval_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pending_approval_summary: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pending_target_rect: Option<RectI32>,
    pub physical_mouse_hook_supported: bool,
}

pub struct AstralController {
    driver: Arc<dyn AstralOsDriver>,
    overlay_visible: AtomicBool,
    overlay_excluded: AtomicBool,
    paused: AtomicBool,
    last_action: Mutex<Option<AstralOverlayActionPayload>>,
}

impl AstralController {
    pub fn new() -> Self {
        Self::with_driver(default_os_driver())
    }

    pub fn with_driver(driver: Arc<dyn AstralOsDriver>) -> Self {
        Self {
            driver,
            overlay_visible: AtomicBool::new(false),
            overlay_excluded: AtomicBool::new(false),
            paused: AtomicBool::new(false),
            last_action: Mutex::new(None),
        }
    }

    pub fn driver(&self) -> Arc<dyn AstralOsDriver> {
        Arc::clone(&self.driver)
    }

    pub fn is_overlay_visible(&self) -> bool {
        self.overlay_visible.load(Ordering::SeqCst)
    }

    pub fn is_overlay_excluded(&self) -> bool {
        self.overlay_excluded.load(Ordering::SeqCst)
    }

    pub fn permission_status(&self) -> Result<OsPermissionStatus, DesktopError> {
        self.driver
            .os_status()
            .map_err(|err| DesktopError::new(ErrorCode::Internal, err.message()))
    }

    pub fn list_running_apps(&self) -> Result<Vec<RunningApp>, DesktopError> {
        self.driver
            .list_running_apps()
            .map_err(|err| DesktopError::new(ErrorCode::Internal, err.message()))
    }

    pub fn build_hud_event(&self, state: &OverlayState) -> OverlayHudEvent {
        let physical_mouse_hook_supported = self
            .permission_status()
            .map(|s| s.physical_mouse_hook_supported)
            .unwrap_or(false);
        OverlayHudEvent {
            session_id: state.session_id.clone(),
            mode: state.mode,
            visible: state.visible,
            paused: self.paused.load(Ordering::SeqCst),
            cursor: state.cursor.clone(),
            highlights: state.highlights.clone(),
            banner_text: state.banner_text.clone(),
            pending_approval_id: state.pending_approval_id.clone(),
            pending_approval_summary: state.pending_approval_summary.clone(),
            pending_target_rect: state.pending_target_rect,
            physical_mouse_hook_supported,
        }
    }

    pub fn record_overlay_action(
        &self,
        session_id: &str,
        raw_action: &str,
        approval_id: Option<String>,
    ) -> Result<AstralOverlayActionPayload, DesktopError> {
        let trimmed_session = session_id.trim();
        if trimmed_session.is_empty() || trimmed_session.len() > 128 {
            return Err(DesktopError::invalid_argument(
                "session_id must be a non-empty string up to 128 characters",
            ));
        }
        let parsed = AstralOverlayAction::parse(raw_action)?;
        let clean_approval = approval_id.and_then(|raw| {
            let trimmed = raw.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });
        if parsed == AstralOverlayAction::FocusApproval && clean_approval.is_none() {
            return Err(DesktopError::invalid_argument(
                "approval_id is required when action is focus_approval",
            ));
        }
        match parsed {
            AstralOverlayAction::Pause => self.paused.store(true, Ordering::SeqCst),
            AstralOverlayAction::Resume | AstralOverlayAction::Stop => {
                self.paused.store(false, Ordering::SeqCst)
            }
            AstralOverlayAction::FocusApproval => {}
        }
        let payload = AstralOverlayActionPayload {
            session_id: trimmed_session.to_string(),
            action: parsed.as_str().to_string(),
            approval_id: clean_approval,
        };
        if let Ok(mut guard) = self.last_action.lock() {
            *guard = Some(payload.clone());
        }
        Ok(payload)
    }

    pub fn last_overlay_action(&self) -> Option<AstralOverlayActionPayload> {
        self.last_action.lock().ok().and_then(|guard| guard.clone())
    }

    fn primary_monitor_logical_bounds(app: &AppHandle) -> (f64, f64, f64, f64) {
        if let Ok(Some(monitor)) = app.primary_monitor() {
            let scale = monitor.scale_factor().max(1.0);
            let pos = monitor.position();
            let size = monitor.size();
            return (
                f64::from(pos.x) / scale,
                f64::from(pos.y) / scale,
                f64::from(size.width) / scale,
                f64::from(size.height) / scale,
            );
        }
        (0.0, 0.0, 1280.0, 800.0)
    }

    fn verify_window_exclusion(&self, status: &OsPermissionStatus, window: &WebviewWindow) -> bool {
        let protected_ok = window.set_content_protected(true).is_ok();
        let os_supports_content_protection = cfg!(any(target_os = "macos", target_os = "windows"));
        os_supports_content_protection && status.overlay_exclusion_supported && protected_ok
    }

    pub fn ensure_overlay_canvas_window(
        &self,
        app: &AppHandle,
    ) -> Result<WebviewWindow, DesktopError> {
        let (mx, my, mw, mh) = Self::primary_monitor_logical_bounds(app);
        if let Some(existing) = app.get_webview_window(OVERLAY_CANVAS_WINDOW_LABEL) {
            let _ = existing.set_position(LogicalPosition::new(mx, my));
            let _ = existing.set_size(LogicalSize::new(mw, mh));
            let _ = existing.set_ignore_cursor_events(true);
            let _ = existing.set_content_protected(true);
            return Ok(existing);
        }
        let window = WebviewWindowBuilder::new(
            app,
            OVERLAY_CANVAS_WINDOW_LABEL,
            WebviewUrl::App("overlay.html?surface=canvas".into()),
        )
        .title("Aura Astral Canvas")
        .position(mx, my)
        .inner_size(mw, mh)
        .transparent(true)
        .decorations(false)
        .always_on_top(true)
        .skip_taskbar(true)
        .shadow(false)
        .resizable(false)
        .focused(false)
        .visible(false)
        .content_protected(true)
        .build()
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::Internal,
                "failed to create transparent click-through canvas window",
            )
        })?;
        let _ = window.set_ignore_cursor_events(true);
        Ok(window)
    }

    pub fn ensure_overlay_window(&self, app: &AppHandle) -> Result<WebviewWindow, DesktopError> {
        let (mx, my, mw, _mh) = Self::primary_monitor_logical_bounds(app);
        let pill_w = PILL_WINDOW_WIDTH.min(mw.max(320.0));
        let pill_x = mx + ((mw - pill_w) / 2.0).max(0.0);
        let pill_y = my + PILL_TOP_MARGIN;
        if let Some(existing) = app.get_webview_window(OVERLAY_WINDOW_LABEL) {
            let _ = existing.set_position(LogicalPosition::new(pill_x, pill_y));
            let _ = existing.set_size(LogicalSize::new(pill_w, PILL_WINDOW_HEIGHT));
            let _ = existing.set_content_protected(true);
            return Ok(existing);
        }
        let window = WebviewWindowBuilder::new(
            app,
            OVERLAY_WINDOW_LABEL,
            WebviewUrl::App("overlay.html?surface=pill".into()),
        )
        .title("Aura Astral Controls")
        .position(pill_x, pill_y)
        .inner_size(pill_w, PILL_WINDOW_HEIGHT)
        .transparent(true)
        .decorations(false)
        .always_on_top(true)
        .skip_taskbar(true)
        .shadow(false)
        .resizable(false)
        .focused(false)
        .visible(false)
        .content_protected(true)
        .build()
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::Internal,
                "failed to create transparent overlay pill window",
            )
        })?;
        let excluded = self
            .permission_status()
            .map(|status| self.verify_window_exclusion(&status, &window))
            .unwrap_or(false);
        self.overlay_excluded.store(excluded, Ordering::SeqCst);
        Ok(window)
    }

    pub fn update_overlay_state(
        &self,
        app: &AppHandle,
        state: &OverlayState,
    ) -> Result<(), DesktopError> {
        let canvas = self.ensure_overlay_canvas_window(app)?;
        let pill = self.ensure_overlay_window(app)?;
        let _ = canvas.set_ignore_cursor_events(true);

        let excluded = self
            .permission_status()
            .map(|status| {
                self.verify_window_exclusion(&status, &canvas)
                    && self.verify_window_exclusion(&status, &pill)
            })
            .unwrap_or(false);
        self.overlay_excluded.store(excluded, Ordering::SeqCst);

        let hud_event = self.build_hud_event(state);
        let _ = app.emit_to(OVERLAY_CANVAS_WINDOW_LABEL, OVERLAY_STATE_EVENT, &hud_event);
        let _ = app.emit_to(OVERLAY_WINDOW_LABEL, OVERLAY_STATE_EVENT, &hud_event);

        let has_canvas_content = state.visible
            && (!state.highlights.is_empty()
                || state.pending_target_rect.is_some()
                || state.cursor.as_ref().is_some_and(|c| c.visible));
        let has_pill_content =
            state.visible && (!state.banner_text.is_empty() || state.pending_approval_id.is_some());

        if has_canvas_content {
            let _ = canvas.show();
        } else {
            let _ = canvas.hide();
        }
        if has_pill_content {
            let _ = pill.show();
        } else {
            let _ = pill.hide();
        }
        self.overlay_visible
            .store(has_canvas_content || has_pill_content, Ordering::SeqCst);
        Ok(())
    }

    pub fn test_overlay_exclusion(
        &self,
        app: &AppHandle,
    ) -> Result<OverlayExclusionTestResult, DesktopError> {
        let status = self.permission_status()?;
        let canvas = self.ensure_overlay_canvas_window(app)?;
        let pill = self.ensure_overlay_window(app)?;
        let canvas_excluded = self.verify_window_exclusion(&status, &canvas);
        let pill_excluded = self.verify_window_exclusion(&status, &pill);
        let excluded = canvas_excluded && pill_excluded;
        self.overlay_excluded.store(excluded, Ordering::SeqCst);
        let detail = if excluded {
            "Aura's overlay is protected and hidden from screen captures on this system."
                .to_string()
        } else if !status.overlay_exclusion_supported {
            "This display session does not support monitor-level overlay exclusion. Aura will use window-scoped capture or temporarily hide the overlay during capture.".to_string()
        } else {
            "Overlay capture protection could not be verified at the OS window layer on this display server. Aura will automatically hide the overlay before capturing keyframes.".to_string()
        };
        Ok(OverlayExclusionTestResult {
            os: status.os,
            overlay_exclusion_supported: status.overlay_exclusion_supported,
            overlay_excluded: excluded,
            physical_mouse_hook_supported: status.physical_mouse_hook_supported,
            detail,
        })
    }
}

impl Default for AstralController {
    fn default() -> Self {
        Self::new()
    }
}

pub fn open_permission_settings(permission: AstralPermissionKind) -> Result<(), DesktopError> {
    #[cfg(target_os = "macos")]
    {
        let uri = match permission {
            AstralPermissionKind::ScreenRecording => {
                "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
            }
            AstralPermissionKind::Accessibility => {
                "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
            }
            AstralPermissionKind::InputMonitoring => {
                "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent"
            }
        };
        Command::new("open")
            .arg(uri)
            .spawn()
            .map(|_| ())
            .map_err(|_| {
                DesktopError::new(
                    ErrorCode::Internal,
                    "failed to open macOS Privacy & Security settings",
                )
            })
    }
    #[cfg(target_os = "windows")]
    {
        let _ = permission;
        Command::new("explorer")
            .arg("ms-settings:privacy")
            .spawn()
            .map(|_| ())
            .map_err(|_| {
                DesktopError::new(
                    ErrorCode::Internal,
                    "failed to open Windows Privacy settings",
                )
            })
    }
    #[cfg(all(not(target_os = "macos"), not(target_os = "windows")))]
    {
        let _ = permission;
        let candidates: &[(&str, &[&str])] = &[
            ("gnome-control-center", &["privacy"]),
            ("systemsettings", &["kcm_privacy"]),
            ("systemsettings5", &["kcm_privacy"]),
            ("xfce4-settings-manager", &[]),
        ];
        for (program, args) in candidates {
            if Command::new(program).args(*args).spawn().is_ok() {
                return Ok(());
            }
        }
        Err(DesktopError::new(
            ErrorCode::Internal,
            "could not find a supported desktop privacy settings app on this Linux system; open your desktop environment's Privacy settings manually",
        ))
    }
}

pub fn handle_overlay_action(
    app: &AppHandle,
    controller: &AstralController,
    session_id: &str,
    raw_action: &str,
    approval_id: Option<String>,
) -> Result<AstralOverlayActionResult, DesktopError> {
    let payload = controller.record_overlay_action(session_id, raw_action, approval_id)?;
    let _ = app.emit_to(MAIN_WINDOW_LABEL, OVERLAY_USER_ACTION_EVENT, &payload);
    let mut focused_main_window = false;
    if payload.action == AstralOverlayAction::FocusApproval.as_str() {
        if let Some(main_win) = app.get_webview_window(MAIN_WINDOW_LABEL) {
            let _ = main_win.unminimize();
            let _ = main_win.show();
            let _ = main_win.set_focus();
            focused_main_window = true;
        }
        let _ = app.emit_to(MAIN_WINDOW_LABEL, FOCUS_APPROVAL_EVENT, &payload);
    }
    Ok(AstralOverlayActionResult {
        accepted: true,
        session_id: payload.session_id,
        action: payload.action,
        focused_main_window,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use aura_astral_driver::FakeAstralDriver;

    #[test]
    fn privileged_main_commands_reject_overlay_window_label() {
        let privileged = [
            "api_request",
            "api_request_cancel",
            "keychain_pair_remote",
            "keychain_pair_remote_start",
            "keychain_pair_remote_wait",
            "keychain_pair_remote_cancel",
            "daemon_start",
            "daemon_setup_local",
            "updater_install",
            "sign_unlock_challenge",
            "astral_open_permission_settings",
        ];
        for cmd in privileged {
            assert!(
                MAIN_ONLY_COMMANDS.contains(&cmd),
                "{cmd} must remain in MAIN_ONLY_COMMANDS"
            );
            let err = ensure_main_window(OVERLAY_WINDOW_LABEL).unwrap_err();
            assert_eq!(err.code, ErrorCode::CapabilityViolation);
            let canvas_err = ensure_main_window(OVERLAY_CANVAS_WINDOW_LABEL).unwrap_err();
            assert_eq!(canvas_err.code, ErrorCode::CapabilityViolation);
        }
        assert!(ensure_main_window(MAIN_WINDOW_LABEL).is_ok());
    }

    #[test]
    fn overlay_command_rejects_main_and_canvas_windows_and_direct_approve() {
        assert_eq!(
            ensure_overlay_window(MAIN_WINDOW_LABEL).unwrap_err().code,
            ErrorCode::CapabilityViolation
        );
        assert_eq!(
            ensure_overlay_window(OVERLAY_CANVAS_WINDOW_LABEL)
                .unwrap_err()
                .code,
            ErrorCode::CapabilityViolation
        );
        assert!(ensure_overlay_window(OVERLAY_WINDOW_LABEL).is_ok());

        let approve_err = AstralOverlayAction::parse("approve").unwrap_err();
        assert_eq!(approve_err.code, ErrorCode::CapabilityViolation);

        let unknown_err = AstralOverlayAction::parse("execute_shell").unwrap_err();
        assert_eq!(unknown_err.code, ErrorCode::InvalidArgument);

        for allowed in ["pause", "resume", "stop", "focus_approval"] {
            assert!(AstralOverlayAction::parse(allowed).is_ok());
        }
    }

    #[test]
    fn permission_settings_enforces_strict_three_value_allowlist() {
        assert_eq!(
            AstralPermissionKind::parse("screen_recording").unwrap(),
            AstralPermissionKind::ScreenRecording
        );
        assert_eq!(
            AstralPermissionKind::parse("accessibility").unwrap(),
            AstralPermissionKind::Accessibility
        );
        assert_eq!(
            AstralPermissionKind::parse("input_monitoring").unwrap(),
            AstralPermissionKind::InputMonitoring
        );
        assert_eq!(
            AstralPermissionKind::parse("full_disk_access")
                .unwrap_err()
                .code,
            ErrorCode::InvalidArgument
        );
        assert_eq!(
            AstralPermissionKind::parse("screen_recording; rm -rf /")
                .unwrap_err()
                .code,
            ErrorCode::InvalidArgument
        );
    }

    #[test]
    fn controller_records_actions_tracks_pause_state_and_enriches_hud_event() {
        let fake = Arc::new(FakeAstralDriver::new());
        let controller = AstralController::with_driver(fake);
        assert!(!controller.is_overlay_visible());
        assert!(!controller.is_overlay_excluded());

        let missing_id = controller
            .record_overlay_action("sess_1", "focus_approval", None)
            .unwrap_err();
        assert_eq!(missing_id.code, ErrorCode::InvalidArgument);

        let rejected_approve = controller
            .record_overlay_action("sess_1", "approve", Some("apr_1".to_string()))
            .unwrap_err();
        assert_eq!(rejected_approve.code, ErrorCode::CapabilityViolation);

        let paused = controller
            .record_overlay_action("sess_1", "pause", None)
            .unwrap();
        assert_eq!(paused.action, "pause");

        let hud = controller.build_hud_event(&OverlayState {
            session_id: "sess_1".to_string(),
            mode: SessionMode::Copilot,
            visible: true,
            cursor: Some(OverlayCursor {
                x: 100,
                y: 200,
                visible: true,
                clicking: false,
            }),
            highlights: vec![],
            banner_text: "Aura Co-Pilot".to_string(),
            pending_approval_id: None,
            pending_approval_summary: None,
            pending_target_rect: None,
        });
        assert!(hud.paused);
        assert!(hud.physical_mouse_hook_supported);

        let ok = controller
            .record_overlay_action("sess_1", "focus_approval", Some("apr_1".to_string()))
            .unwrap();
        assert_eq!(ok.action, "focus_approval");
        assert_eq!(ok.approval_id.as_deref(), Some("apr_1"));
        assert_eq!(controller.last_overlay_action(), Some(ok));
    }

    #[test]
    fn capability_files_enforce_strict_window_isolation_and_command_parity() {
        let default_raw = include_str!("../capabilities/default.json");
        let overlay_raw = include_str!("../capabilities/astral-overlay.json");
        let canvas_raw = include_str!("../capabilities/astral-overlay-canvas.json");
        let build_rs = include_str!("../build.rs");

        let default_cap: serde_json::Value = serde_json::from_str(default_raw).unwrap();
        let overlay_cap: serde_json::Value = serde_json::from_str(overlay_raw).unwrap();
        let canvas_cap: serde_json::Value = serde_json::from_str(canvas_raw).unwrap();

        assert_eq!(default_cap["windows"], serde_json::json!(["main"]));
        assert_eq!(
            overlay_cap["windows"],
            serde_json::json!(["astral-overlay"])
        );
        assert_eq!(
            overlay_cap["permissions"],
            serde_json::json!(["core:event:default", "allow-astral-overlay-action"])
        );
        assert_eq!(
            canvas_cap["windows"],
            serde_json::json!(["astral-overlay-canvas"])
        );
        assert_eq!(
            canvas_cap["permissions"],
            serde_json::json!(["core:event:default"])
        );

        let default_perms: Vec<&str> = default_cap["permissions"]
            .as_array()
            .unwrap()
            .iter()
            .filter_map(|v| v.as_str())
            .collect();
        assert!(!default_perms.contains(&"allow-astral-overlay-action"));

        for cmd in MAIN_ONLY_COMMANDS {
            let expected_perm = format!("allow-{}", cmd.replace('_', "-"));
            assert!(
                default_perms.contains(&expected_perm.as_str()),
                "default.json missing {expected_perm}"
            );
            assert!(
                build_rs.contains(&format!("\"{cmd}\"")),
                "build.rs APP_COMMANDS missing {cmd}"
            );
        }
        for cmd in OVERLAY_ONLY_COMMANDS {
            assert!(
                build_rs.contains(&format!("\"{cmd}\"")),
                "build.rs APP_COMMANDS missing {cmd}"
            );
        }

        let lib_rs = include_str!("lib.rs");
        for cmd in MAIN_ONLY_COMMANDS
            .iter()
            .chain(OVERLAY_ONLY_COMMANDS.iter())
        {
            assert!(
                lib_rs.contains(&format!("fn {cmd}(")),
                "lib.rs missing handler fn {cmd}"
            );
        }
    }

    #[test]
    fn main_window_events_never_use_global_emit_broadcast() {
        let lib_rs = include_str!("lib.rs");
        let tray_rs = include_str!("tray.rs");
        assert!(
            !lib_rs.contains(".emit("),
            "lib.rs must use emit_to(MAIN_WINDOW_LABEL, ...) instead of global emit()"
        );
        assert!(
            !tray_rs.contains(".emit("),
            "tray.rs must use emit_to(MAIN_WINDOW_LABEL, ...) instead of global emit()"
        );
    }
}
