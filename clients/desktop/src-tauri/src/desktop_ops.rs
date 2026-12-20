use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::Mutex;
use std::time::Duration;

use serde::{Deserialize, Serialize};

use crate::daemon::DaemonSupervisor;
use crate::error::{DesktopError, ErrorCode};
use crate::profiles::DesktopProfile;
use crate::transport::{TransportService, WsManager};

pub const DEFAULT_HOTKEY_MACOS: &str = "Cmd+Shift+Space";
pub const DEFAULT_HOTKEY_OTHER: &str = "Ctrl+Shift+Space";

pub fn default_summon_hotkey_for_os(os: &str) -> &'static str {
    if os.eq_ignore_ascii_case("macos") {
        DEFAULT_HOTKEY_MACOS
    } else {
        DEFAULT_HOTKEY_OTHER
    }
}

pub fn default_summon_hotkey() -> &'static str {
    default_summon_hotkey_for_os(std::env::consts::OS)
}

pub fn validate_hotkey(shortcut: &str) -> Result<String, DesktopError> {
    let trimmed = shortcut.trim();
    if trimmed.is_empty() || trimmed.len() > 64 {
        return Err(DesktopError::invalid_argument(
            "hotkey must be 1..=64 characters",
        ));
    }
    let parts: Vec<&str> = trimmed.split('+').map(str::trim).collect();
    if parts.len() < 2 || parts.iter().any(|p| p.is_empty()) {
        return Err(DesktopError::invalid_argument(
            "hotkey must include at least one modifier and one key",
        ));
    }
    let valid_modifiers = ["Cmd", "Ctrl", "Alt", "Shift", "Super", "CmdOrCtrl"];
    for modifier in &parts[..parts.len() - 1] {
        if !valid_modifiers
            .iter()
            .any(|m| m.eq_ignore_ascii_case(modifier))
        {
            return Err(DesktopError::invalid_argument(
                "hotkey contains unsupported modifier",
            ));
        }
    }
    Ok(parts.join("+"))
}

pub struct HotkeyState {
    shortcut: Mutex<String>,
}

impl Default for HotkeyState {
    fn default() -> Self {
        Self {
            shortcut: Mutex::new(default_summon_hotkey().to_string()),
        }
    }
}

impl HotkeyState {
    pub fn set(&self, shortcut: &str) -> Result<String, DesktopError> {
        let normalized = validate_hotkey(shortcut)?;
        let mut guard = self
            .shortcut
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "hotkey state lock poisoned"))?;
        *guard = normalized.clone();
        Ok(normalized)
    }

    pub fn current(&self) -> Result<String, DesktopError> {
        let guard = self
            .shortcut
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "hotkey state lock poisoned"))?;
        Ok(guard.clone())
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct NotifyOperatorRequest {
    pub title: String,
    pub body: String,
    pub deep_link_route: String,
    #[serde(default)]
    pub session_id: Option<String>,
    #[serde(default)]
    pub approval_token_id: Option<String>,
    #[serde(default)]
    pub auto_approve: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DispatchedNotification {
    pub title: String,
    pub body: String,
    pub deep_link_route: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub session_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub approval_token_id: Option<String>,
    pub auto_approve: bool,
}

pub fn build_operator_notification(
    req: NotifyOperatorRequest,
) -> Result<DispatchedNotification, DesktopError> {
    if req.auto_approve {
        return Err(DesktopError::invalid_argument(
            "notifications are strictly forbidden from auto-approving actions",
        ));
    }
    let title = req.title.trim();
    let body = req.body.trim();
    let route = req.deep_link_route.trim();
    if title.is_empty() || body.is_empty() {
        return Err(DesktopError::invalid_argument(
            "notification title and body are required",
        ));
    }
    if !route.starts_with('/') || route.starts_with("//") || route.contains("..") {
        return Err(DesktopError::invalid_argument(
            "deep_link_route must be a safe relative Aura route",
        ));
    }
    Ok(DispatchedNotification {
        title: title.to_string(),
        body: body.to_string(),
        deep_link_route: route.to_string(),
        session_id: req.session_id.filter(|s| !s.trim().is_empty()),
        approval_token_id: req.approval_token_id.filter(|s| !s.trim().is_empty()),
        auto_approve: false,
    })
}

#[derive(Debug, Clone, Deserialize)]
pub struct PanicKillSwitchRequest {
    #[serde(default)]
    pub stop_local_daemon: bool,
    #[serde(default)]
    pub active_session_ids: Vec<String>,
    #[serde(default)]
    pub reason: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PanicKillSwitchReport {
    pub abort_event: String,
    pub notified_ws_connections: usize,
    pub cancelled_sessions: Vec<String>,
    pub local_daemon_stopped: bool,
    pub remote_panic_dispatched: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_panic_device_id: Option<String>,
}

pub async fn execute_panic_kill_switch(
    req: PanicKillSwitchRequest,
    ws: &WsManager,
    daemon: &DaemonSupervisor,
) -> Result<PanicKillSwitchReport, DesktopError> {
    execute_panic_kill_switch_with_station(req, ws, daemon, None, None).await
}

pub async fn execute_panic_kill_switch_with_station(
    req: PanicKillSwitchRequest,
    ws: &WsManager,
    daemon: &DaemonSupervisor,
    active_profile: Option<&DesktopProfile>,
    transport: Option<&TransportService>,
) -> Result<PanicKillSwitchReport, DesktopError> {
    let reason = req
        .reason
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("operator_panic_kill_switch");

    let abort_payload = serde_json::json!({
        "stream": "desktop",
        "type": "desktop.control.abort",
        "session_id": "",
        "payload": {
            "reason": reason,
        },
    })
    .to_string();
    let notified = ws.broadcast_text(&abort_payload).await;

    let mut cancelled = Vec::new();
    for sid in &req.active_session_ids {
        let trimmed = sid.trim();
        if trimmed.is_empty() {
            continue;
        }
        let desktop_abort = serde_json::json!({
            "stream": "desktop",
            "type": "desktop.control.abort",
            "session_id": trimmed,
            "payload": {
                "reason": reason,
            },
        })
        .to_string();
        let _ = ws.broadcast_text(&desktop_abort).await;

        let cancel_payload = serde_json::json!({
            "stream": "chat",
            "type": "turn.cancel",
            "session_id": trimmed,
            "payload": {
                "session_id": trimmed,
                "reason": reason,
            },
        })
        .to_string();
        let _ = ws.broadcast_text(&cancel_payload).await;
        cancelled.push(trimmed.to_string());
    }

    let remote_panic_fut = async {
        if let (Some(profile), Some(tx)) = (active_profile, transport) {
            if let Some(ref dev_id) = profile.device_id {
                if let Ok(Ok(resp)) = tokio::time::timeout(
                    Duration::from_secs(4),
                    tx.dispatch_node_panic(profile, dev_id, reason),
                )
                .await
                {
                    if (200..300).contains(&resp.status) {
                        return (true, Some(dev_id.clone()));
                    }
                }
            }
        }
        (false, None)
    };

    let stop_local_fut = async {
        if req.stop_local_daemon {
            daemon.stop().await?;
            Ok::<bool, DesktopError>(true)
        } else {
            Ok::<bool, DesktopError>(false)
        }
    };

    let (stop_res, (remote_panic_dispatched, remote_panic_device_id)) =
        tokio::join!(stop_local_fut, remote_panic_fut);
    let daemon_stopped = stop_res?;

    Ok(PanicKillSwitchReport {
        abort_event: "desktop.control.abort".to_string(),
        notified_ws_connections: notified,
        cancelled_sessions: cancelled,
        local_daemon_stopped: daemon_stopped,
        remote_panic_dispatched,
        remote_panic_device_id,
    })
}

pub fn validate_workspace_folder(path: &Path) -> Result<PathBuf, DesktopError> {
    let canonical = path.canonicalize().map_err(|_| {
        DesktopError::invalid_argument("workspace folder does not exist or cannot be resolved")
    })?;
    if !canonical.is_dir() {
        return Err(DesktopError::invalid_argument(
            "workspace path must be a directory",
        ));
    }
    Ok(canonical)
}

pub fn validate_path_within_workspaces(
    path: &Path,
    allowed_roots: &[PathBuf],
) -> Result<PathBuf, DesktopError> {
    if allowed_roots.is_empty() {
        return Err(DesktopError::invalid_argument(
            "no configured workspace root available for reveal",
        ));
    }
    let canonical = path
        .canonicalize()
        .map_err(|_| DesktopError::invalid_argument("path does not exist or cannot be resolved"))?;
    let within_any = allowed_roots.iter().any(|root| {
        root.canonicalize()
            .map(|canon_root| canonical.starts_with(&canon_root))
            .unwrap_or(false)
    });
    if !within_any {
        return Err(DesktopError::invalid_argument(
            "path is outside configured workspace roots",
        ));
    }
    Ok(canonical)
}

pub fn format_windows_explorer_target(raw: &str) -> String {
    if let Some(rest) = raw.strip_prefix(r"\\?\") {
        if let Some(unc) = rest.strip_prefix(r"UNC\") {
            return format!(r"\\{unc}");
        }
        if let Some(unc) = rest.strip_prefix(r"unc\") {
            return format!(r"\\{unc}");
        }
        return rest.to_string();
    }
    raw.to_string()
}

pub fn reveal_path_in_os(path: &Path, allowed_roots: &[PathBuf]) -> Result<(), DesktopError> {
    let canonical = validate_path_within_workspaces(path, allowed_roots)?;
    let path_str = canonical.to_string_lossy();
    if !canonical.is_absolute() || path_str.starts_with('-') {
        return Err(DesktopError::invalid_argument(
            "canonical path is not safe to reveal",
        ));
    }

    #[cfg(target_os = "windows")]
    {
        let target = format_windows_explorer_target(&path_str);
        Command::new("explorer")
            .arg(format!("/select,{target}"))
            .spawn()
            .map(|_| ())
            .map_err(|_| {
                DesktopError::new(
                    ErrorCode::Internal,
                    "failed to reveal path in OS file manager",
                )
            })
    }

    #[cfg(not(target_os = "windows"))]
    {
        #[cfg(target_os = "macos")]
        let status = Command::new("open")
            .arg("-R")
            .arg("--")
            .arg(&canonical)
            .status();
        #[cfg(all(unix, not(target_os = "macos")))]
        let status = {
            let target = if canonical.is_dir() {
                canonical.as_path()
            } else {
                canonical.parent().unwrap_or(canonical.as_path())
            };
            Command::new("xdg-open").arg("--").arg(target).status()
        };

        match status {
            Ok(s) if s.success() => Ok(()),
            _ => Err(DesktopError::new(
                ErrorCode::Internal,
                "failed to reveal path in OS file manager",
            )),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn format_windows_explorer_target_strips_verbatim_prefixes() {
        assert_eq!(
            format_windows_explorer_target(r"\\?\C:\Users\alice\repo\main.rs"),
            r"C:\Users\alice\repo\main.rs"
        );
        assert_eq!(
            format_windows_explorer_target(r"\\?\UNC\fileserver\share\repo\main.rs"),
            r"\\fileserver\share\repo\main.rs"
        );
        assert_eq!(
            format_windows_explorer_target(r"\\?\unc\fileserver\share\file.txt"),
            r"\\fileserver\share\file.txt"
        );
        assert_eq!(
            format_windows_explorer_target(r"C:\Users\alice\repo\main.rs"),
            r"C:\Users\alice\repo\main.rs"
        );
    }
}
