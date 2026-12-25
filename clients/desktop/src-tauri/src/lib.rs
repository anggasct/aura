pub mod astral;
pub mod crash_report;
pub mod daemon;
pub mod desktop_ops;
pub mod error;
pub mod keychain;
pub mod mesh;
pub mod profiles;
pub mod transport;
pub mod tray;
pub mod updater;

use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

use aura_astral_driver::ipc::OverlayUserActionEvent;
use aura_astral_driver::{AstralRuntime, OsPermissionStatus, RunningApp};
use serde::Serialize;
use tauri::{AppHandle, Emitter, Manager, RunEvent, State, WebviewWindow};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
use tauri_plugin_global_shortcut::{GlobalShortcutExt, ShortcutState};
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_updater::{Update, UpdaterExt};

use crate::astral::{
    ensure_main_window, ensure_overlay_window, handle_overlay_action, open_permission_settings,
    AstralController, AstralOverlayActionResult, AstralPermissionKind, OverlayExclusionTestResult,
    MAIN_WINDOW_LABEL,
};
use crate::daemon::{
    build_node_credentials_from_keychain, ensure_default_workspace_dir,
    ensure_role_allows_local_server, honest_containment_profile, perform_local_setup,
    perform_loopback_setup_claim, remove_profile_node_credentials, ContainmentProfileInfo,
    DaemonStartIpcRequest, DaemonStartRequest, DaemonStatus, DaemonSupervisor,
    ExecutorTunnelStartIpcRequest, ExecutorTunnelStartRequest, NodeCredentialsFile,
    NodeCredentialsSource, SetupClaimResult, StandaloneMeshStartRequest,
};
use crate::desktop_ops::{
    build_operator_notification, default_summon_hotkey, execute_panic_kill_switch_with_station,
    reveal_path_in_os, validate_hotkey, validate_workspace_folder, DispatchedNotification,
    HotkeyState, NotifyOperatorRequest, PanicKillSwitchReport, PanicKillSwitchRequest,
};
use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{
    validate_profile_id, KeychainService, OsKeyringStore, UnlockChallenge, UnlockSignature,
    UserPresencePrompter,
};
use crate::mesh::{HybridMeshConfig, MeshSyncStatus};
use crate::profiles::{
    ConnectionMode, DesktopProfile, DeviceRole, DeviceRoleSnapshot, DeviceRoleUpdateInput,
    ProfileStore, ProfileUpsertInput, ProfilesSnapshot,
};
use crate::transport::{
    ApiRequestInput, ApiResponseOutput, PairRemoteRequest, PairRemoteResult,
    PairRemoteStartRequest, PairRemoteStarted, PairRemoteWaitRequest, TransportService,
    WsFrameSink, WsManager,
};
use crate::tray::{setup_system_tray, TrayController, TraySnapshot, TrayState, TRAY_ID};
use crate::updater::{
    ensure_strictly_newer_version, execute_verified_install_sequence, pinned_updater_pubkey,
    pinned_updater_pubkey_b64, run_staged_install_with_restore, validate_pinned_download_url,
    validate_pinned_endpoint_url, DownloadedUpdatePayload, UpdateChannel, UpdateInstallResult,
    UpdateProgressEvent, UpdateProgressPhase, UpdaterService, VerifiedUpdate,
    UPDATE_PROGRESS_EVENT,
};

pub struct StagedTauriUpdate {
    pub channel: UpdateChannel,
    pub summary: VerifiedUpdate,
    pub update: Update,
}

pub struct AppState {
    pub config_dir: PathBuf,
    pub profiles: ProfileStore,
    pub keychain: KeychainService,
    pub transport: TransportService,
    pub ws: WsManager,
    pub daemon: DaemonSupervisor,
    pub tray: TrayController,
    pub hotkey: HotkeyState,
    pub updater: UpdaterService,
    pub staged_tauri_update: tokio::sync::Mutex<Option<Arc<StagedTauriUpdate>>>,
    pub astral: Arc<AstralController>,
}

impl AppState {
    pub fn build(config_dir: PathBuf) -> Result<Self, DesktopError> {
        Self::build_internal(config_dir, None)
    }

    pub fn build_with_app(
        config_dir: PathBuf,
        app_handle: AppHandle,
    ) -> Result<Self, DesktopError> {
        Self::build_internal(config_dir, Some(app_handle))
    }

    fn build_internal(
        config_dir: PathBuf,
        app_handle: Option<AppHandle>,
    ) -> Result<Self, DesktopError> {
        let keychain = KeychainService::new(Arc::new(OsKeyringStore::default()));
        let profiles = ProfileStore::open(&config_dir)?;
        let transport = TransportService::new(keychain.clone())?;
        let ws = WsManager::new(keychain.clone());
        let astral = Arc::new(AstralController::new());
        let astral_runtime = Arc::new(AstralRuntime::new(astral.driver()));
        let overlay_cb = app_handle.map(|handle| {
            let controller = Arc::clone(&astral);
            let cb: aura_astral_driver::ipc::OverlayCallback = Arc::new(move |overlay_state| {
                let _ = controller.update_overlay_state(&handle, &overlay_state);
            });
            cb
        });
        let daemon = DaemonSupervisor::with_astral(
            std::time::Duration::from_secs(5),
            astral_runtime,
            overlay_cb,
        );
        let tray = TrayController::new();
        let hotkey = HotkeyState::default();
        let pubkey = pinned_updater_pubkey()?;
        let updater = UpdaterService::new(pubkey, env!("CARGO_PKG_VERSION"));
        Ok(Self {
            config_dir,
            profiles,
            keychain,
            transport,
            ws,
            daemon,
            tray,
            hotkey,
            updater,
            staged_tauri_update: tokio::sync::Mutex::new(None),
            astral,
        })
    }
}

struct TauriWsSink {
    app: AppHandle,
}

#[derive(Clone, Serialize)]
struct WsTextEvent {
    connection_id: String,
    text: String,
}

#[derive(Clone, Serialize)]
struct WsBinaryEvent {
    connection_id: String,
    bytes: Vec<u8>,
}

#[derive(Clone, Serialize)]
struct WsClosedEvent {
    connection_id: String,
    reason: String,
}

impl WsFrameSink for TauriWsSink {
    fn on_text(&self, connection_id: &str, text: String) {
        let _ = self.app.emit_to(
            MAIN_WINDOW_LABEL,
            "aura://ws-text",
            WsTextEvent {
                connection_id: connection_id.to_string(),
                text,
            },
        );
    }

    fn on_binary(&self, connection_id: &str, bytes: Vec<u8>) {
        let _ = self.app.emit_to(
            MAIN_WINDOW_LABEL,
            "aura://ws-binary",
            WsBinaryEvent {
                connection_id: connection_id.to_string(),
                bytes,
            },
        );
    }

    fn on_closed(&self, connection_id: &str, reason: String) {
        let _ = self.app.emit_to(
            MAIN_WINDOW_LABEL,
            "aura://ws-closed",
            WsClosedEvent {
                connection_id: connection_id.to_string(),
                reason,
            },
        );
    }
}

struct TauriDialogPrompter {
    app: AppHandle,
}

impl UserPresencePrompter for TauriDialogPrompter {
    fn confirm(&self, summary: &str) -> Result<bool, DesktopError> {
        let accepted = self
            .app
            .dialog()
            .message(summary)
            .title("Aura Security Confirmation")
            .kind(MessageDialogKind::Warning)
            .buttons(MessageDialogButtons::OkCancel)
            .blocking_show();
        Ok(accepted)
    }
}

fn resolve_bundled_sidecar_path(app: &AppHandle) -> Result<PathBuf, DesktopError> {
    let exe = std::env::current_exe().map_err(|_| {
        DesktopError::new(
            ErrorCode::SidecarInvalid,
            "failed to locate desktop executable directory",
        )
    })?;
    let exe_dir = exe.parent().ok_or_else(|| {
        DesktopError::new(
            ErrorCode::SidecarInvalid,
            "desktop executable has no parent directory",
        )
    })?;
    let bin_name = if cfg!(windows) { "aura.exe" } else { "aura" };
    let direct = exe_dir.join(bin_name);
    if direct.is_file() {
        return Ok(direct);
    }
    if let Ok(resource_dir) = app.path().resource_dir() {
        let in_resources = resource_dir.join("binaries").join(bin_name);
        if in_resources.is_file() {
            return Ok(in_resources);
        }
    }
    Err(DesktopError::new(
        ErrorCode::SidecarInvalid,
        "bundled aura sidecar binary not found in application bundle",
    ))
}

fn register_summon_shortcut(app: &AppHandle, shortcut: &str) -> Result<(), DesktopError> {
    app.global_shortcut()
        .on_shortcut(shortcut, |app_handle, _shortcut, event| {
            if event.state == ShortcutState::Pressed {
                if let Some(win) = app_handle.get_webview_window("main") {
                    let visible = win.is_visible().unwrap_or(false);
                    let focused = win.is_focused().unwrap_or(false);
                    if visible && focused {
                        let _ = win.hide();
                    } else {
                        let _ = win.unminimize();
                        let _ = win.show();
                        let _ = win.set_focus();
                        let _ = app_handle.emit_to(MAIN_WINDOW_LABEL, "aura://quick-summon", true);
                    }
                }
            }
        })
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::Internal,
                "failed to register global quick-summon shortcut",
            )
        })
}

#[tauri::command]
fn profiles_list(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<ProfilesSnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    state.profiles.list()
}

#[tauri::command]
fn profile_upsert(
    window: WebviewWindow,
    state: State<'_, AppState>,
    input: ProfileUpsertInput,
) -> Result<DesktopProfile, DesktopError> {
    ensure_main_window(window.label())?;
    let profile_id = input.id.clone();
    let result = state.profiles.upsert(input)?;
    state.transport.invalidate_profile(&profile_id);
    Ok(result)
}

#[tauri::command]
fn profile_delete(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: String,
) -> Result<ProfilesSnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    state.transport.invalidate_profile(&profile_id);
    remove_profile_node_credentials(&state.config_dir.join("profiles").join(&profile_id));
    state.profiles.delete(&profile_id, &state.keychain)
}

#[tauri::command]
async fn profile_switch(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: String,
) -> Result<DesktopProfile, DesktopError> {
    ensure_main_window(window.label())?;
    let _ = state.ws.close_all().await;
    state.transport.invalidate_profile(&profile_id);
    state.profiles.switch(&profile_id)
}

#[tauri::command]
async fn profile_disconnect(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: Option<String>,
    clear_credentials: Option<bool>,
) -> Result<ProfilesSnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    let resolved_id = match profile_id {
        Some(id) => id,
        None => {
            state
                .profiles
                .active()?
                .ok_or_else(|| DesktopError::new(ErrorCode::ProfileNotFound, "no active profile"))?
                .id
        }
    };
    validate_profile_id(&resolved_id)?;
    let _ = state.ws.close_all().await;
    let should_clear = clear_credentials.unwrap_or(false);
    state
        .transport
        .disconnect_profile(&resolved_id, should_clear)?;
    if should_clear {
        remove_profile_node_credentials(&state.config_dir.join("profiles").join(&resolved_id));
    }
    state.profiles.list()
}

async fn resolve_profile_node_credentials(
    state: &AppState,
    profile: &DesktopProfile,
    server_url: &str,
    role: DeviceRole,
) -> Result<NodeCredentialsFile, DesktopError> {
    let mut server_pubkey = state.keychain.load_server_pubkey_b64(&profile.id)?;
    if server_pubkey.is_none() {
        let pinned = state.transport.resolve_authoritative_fingerprint(profile);
        if let Ok(fp) = pinned {
            if let Ok(verified) = state
                .transport
                .verify_server_identity(server_url, Some(&fp))
                .await
            {
                let _ = state
                    .keychain
                    .store_server_pubkey_b64(&profile.id, &verified.public_key_ed25519);
                server_pubkey = Some(verified.public_key_ed25519);
            }
        }
    }
    build_node_credentials_from_keychain(
        &state.keychain,
        &NodeCredentialsSource {
            profile_id: &profile.id,
            server_url,
            role,
            fallback_device_id: profile.device_id.as_deref(),
            fallback_fingerprint: profile.pinned_fingerprint.as_deref(),
            fallback_server_pubkey_b64: server_pubkey.as_deref(),
        },
    )
}

#[tauri::command]
fn device_role_get(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: Option<String>,
) -> Result<DeviceRoleSnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    let resolved_id = match profile_id {
        Some(id) => id,
        None => {
            state
                .profiles
                .active()?
                .ok_or_else(|| DesktopError::new(ErrorCode::ProfileNotFound, "no active profile"))?
                .id
        }
    };
    state.profiles.get_device_role_config(&resolved_id)
}

#[tauri::command]
fn device_role_update(
    window: WebviewWindow,
    state: State<'_, AppState>,
    input: DeviceRoleUpdateInput,
) -> Result<DeviceRoleSnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    let profile_id = input.profile_id.clone();
    let updated = state.profiles.update_device_role_config(input)?;
    if !updated.remote_exec_enabled || updated.device_role == DeviceRole::Companion {
        remove_profile_node_credentials(&state.config_dir.join("profiles").join(&profile_id));
    }
    state.transport.invalidate_profile(&profile_id);
    Ok(updated)
}

#[tauri::command]
async fn keychain_pair_remote(
    window: WebviewWindow,
    state: State<'_, AppState>,
    request: PairRemoteRequest,
) -> Result<PairRemoteResult, DesktopError> {
    ensure_main_window(window.label())?;
    state
        .transport
        .pair_remote(request, Some(&state.profiles))
        .await
}

#[tauri::command]
async fn keychain_pair_remote_start(
    window: WebviewWindow,
    state: State<'_, AppState>,
    request: PairRemoteStartRequest,
) -> Result<PairRemoteStarted, DesktopError> {
    ensure_main_window(window.label())?;
    state.transport.pair_remote_start(request).await
}

#[tauri::command]
async fn keychain_pair_remote_wait(
    window: WebviewWindow,
    state: State<'_, AppState>,
    request: PairRemoteWaitRequest,
) -> Result<PairRemoteResult, DesktopError> {
    ensure_main_window(window.label())?;
    state
        .transport
        .pair_remote_wait(request, Some(&state.profiles))
        .await
}

#[tauri::command]
async fn keychain_pair_remote_cancel(
    window: WebviewWindow,
    state: State<'_, AppState>,
    request_id: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    state.transport.pair_remote_cancel(&request_id).await
}

#[tauri::command]
async fn daemon_start(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    request: DaemonStartIpcRequest,
) -> Result<DaemonStatus, DesktopError> {
    ensure_main_window(window.label())?;
    validate_profile_id(&request.profile_id)?;
    let profile = state.profiles.get(&request.profile_id).ok();
    if let Some(ref p) = profile {
        ensure_role_allows_local_server(p.device_role)?;
    }
    let profile_dir = state.config_dir.join("profiles").join(&request.profile_id);
    let workspace_root = match request.workspace_root {
        Some(ref path) if !path.as_os_str().is_empty() => validate_workspace_folder(path)?,
        _ => ensure_default_workspace_dir(&profile_dir)?,
    };
    let expected_sha256 = DaemonSupervisor::compile_time_sidecar_sha256()
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::SidecarInvalid,
                "sidecar SHA-256 digest is not pinned in this build",
            )
        })?
        .to_string();
    let sidecar_path = resolve_bundled_sidecar_path(&app)?;

    let status = if let Some(p) = profile
        .as_ref()
        .filter(|p| p.device_role == DeviceRole::StandaloneMesh)
    {
        let mesh = request.hybrid_mesh.ok_or_else(|| {
            DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "standalone_mesh role requires standby hybrid_mesh configuration",
            )
        })?;
        let node_credentials = if p.remote_exec_enabled {
            resolve_profile_node_credentials(
                &state,
                p,
                &mesh.remote_primary_url,
                DeviceRole::StandaloneMesh,
            )
            .await
            .ok()
        } else {
            None
        };
        state
            .daemon
            .start_standalone_mesh(StandaloneMeshStartRequest {
                profile_id: request.profile_id.clone(),
                sidecar_path,
                expected_sha256,
                profile_dir,
                workspace_root,
                bind_address: request.bind_address,
                safe_mode: request.safe_mode,
                hybrid_mesh: mesh,
                remote_exec_enabled: p.remote_exec_enabled,
                workspaces: p.workspaces.clone(),
                node_credentials,
            })
            .await?
    } else {
        let internal_req = DaemonStartRequest {
            profile_id: request.profile_id.clone(),
            sidecar_path,
            expected_sha256,
            profile_dir,
            workspace_root,
            bind_address: request.bind_address,
            safe_mode: request.safe_mode,
            hybrid_mesh: request.hybrid_mesh,
        };
        state.daemon.start(internal_req).await?
    };

    if let (Some(ref p), Some(ref resolved_bind)) = (profile, status.bind_address.as_ref()) {
        if matches!(p.mode, ConnectionMode::Local | ConnectionMode::Hybrid) {
            let next_base_url = format!("http://{resolved_bind}");
            if p.base_url != next_base_url {
                let _ = state
                    .profiles
                    .update_base_url(&request.profile_id, &next_base_url);
                state.transport.invalidate_profile(&request.profile_id);
            }
        }
    }

    Ok(status)
}

#[tauri::command]
async fn executor_tunnel_start(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    request: ExecutorTunnelStartIpcRequest,
) -> Result<DaemonStatus, DesktopError> {
    ensure_main_window(window.label())?;
    validate_profile_id(&request.profile_id)?;
    let profile = state.profiles.get(&request.profile_id)?;
    if profile.device_role != DeviceRole::ExecutorNode {
        return Err(DesktopError::invalid_argument(
            "executor_tunnel_start requires a profile configured with executor_node role",
        ));
    }
    let expected_sha256 = DaemonSupervisor::compile_time_sidecar_sha256()
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::SidecarInvalid,
                "sidecar SHA-256 digest is not pinned in this build",
            )
        })?
        .to_string();
    let sidecar_path = resolve_bundled_sidecar_path(&app)?;
    let profile_dir = state.config_dir.join("profiles").join(&request.profile_id);
    let node_credentials = resolve_profile_node_credentials(
        &state,
        &profile,
        &request.primary_station_url,
        DeviceRole::ExecutorNode,
    )
    .await?;
    state
        .daemon
        .start_executor_tunnel(ExecutorTunnelStartRequest {
            profile_id: request.profile_id,
            sidecar_path,
            expected_sha256,
            profile_dir,
            primary_station_url: request.primary_station_url,
            workspaces: request.workspaces,
            node_credentials,
        })
        .await
}

#[tauri::command]
async fn daemon_setup_claim(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: String,
    setup_token: String,
    device_name: String,
) -> Result<SetupClaimResult, DesktopError> {
    ensure_main_window(window.label())?;
    validate_profile_id(&profile_id)?;
    let status = state.daemon.status()?;
    let bind_raw = status.bind_address.ok_or_else(|| {
        DesktopError::new(
            ErrorCode::DaemonFailed,
            "local daemon must be running before setup claim",
        )
    })?;
    let bind_addr: SocketAddr = bind_raw.parse().map_err(|_| {
        DesktopError::new(
            ErrorCode::DaemonFailed,
            "local daemon bind address is invalid",
        )
    })?;
    let claimed = perform_loopback_setup_claim(
        bind_addr,
        &profile_id,
        &setup_token,
        &device_name,
        &state.keychain,
    )
    .await?;
    let _ = state.profiles.update_pairing_metadata(
        &profile_id,
        &claimed.device_id,
        &claimed.server_fingerprint,
    );
    Ok(claimed)
}

#[tauri::command]
async fn daemon_setup_local(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: String,
    device_name: Option<String>,
) -> Result<SetupClaimResult, DesktopError> {
    ensure_main_window(window.label())?;
    validate_profile_id(&profile_id)?;
    let ctx = state.daemon.active_local_setup_context()?;
    let resolved_name = device_name
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("Aura Desktop");
    let claimed = perform_local_setup(
        &ctx,
        &profile_id,
        resolved_name,
        &state.keychain,
        std::time::Duration::from_secs(15),
    )
    .await?;
    let _ = state.profiles.update_pairing_metadata(
        &profile_id,
        &claimed.device_id,
        &claimed.server_fingerprint,
    );
    state.transport.invalidate_profile(&profile_id);
    Ok(claimed)
}

#[tauri::command]
async fn daemon_stop(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<DaemonStatus, DesktopError> {
    ensure_main_window(window.label())?;
    state.daemon.stop().await
}

#[tauri::command]
fn daemon_status(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<DaemonStatus, DesktopError> {
    ensure_main_window(window.label())?;
    state.daemon.status()
}

#[tauri::command]
async fn daemon_restart_safe_mode(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<DaemonStatus, DesktopError> {
    ensure_main_window(window.label())?;
    if let Some(profile) = state.profiles.active()? {
        ensure_role_allows_local_server(profile.device_role)?;
    }
    state.daemon.restart_safe_mode().await
}

#[tauri::command]
async fn api_request(
    window: WebviewWindow,
    state: State<'_, AppState>,
    input: ApiRequestInput,
) -> Result<ApiResponseOutput, DesktopError> {
    ensure_main_window(window.label())?;
    let profile = state.profiles.get(&input.profile_id)?;
    state.transport.api_request(&profile, input).await
}

#[tauri::command]
fn api_request_cancel(
    window: WebviewWindow,
    state: State<'_, AppState>,
    request_id: String,
) -> Result<bool, DesktopError> {
    ensure_main_window(window.label())?;
    state.transport.cancel_api_request(&request_id)
}

#[tauri::command]
async fn ws_connect(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    connection_id: String,
    profile_id: String,
    path: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    let profile = state.profiles.get(&profile_id)?;
    let sink = Arc::new(TauriWsSink { app });
    state
        .ws
        .connect(&connection_id, &profile, &state.transport, &path, sink)
        .await
}

#[tauri::command]
async fn ws_send_text(
    window: WebviewWindow,
    state: State<'_, AppState>,
    connection_id: String,
    text: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    state.ws.send_text(&connection_id, text).await
}

#[tauri::command]
async fn ws_send_binary(
    window: WebviewWindow,
    state: State<'_, AppState>,
    connection_id: String,
    bytes: Vec<u8>,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    state.ws.send_binary(&connection_id, bytes).await
}

#[tauri::command]
async fn ws_close(
    window: WebviewWindow,
    state: State<'_, AppState>,
    connection_id: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    state.ws.close(&connection_id).await
}

#[tauri::command]
async fn sign_unlock_challenge(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    profile_id: String,
    challenge: UnlockChallenge,
) -> Result<UnlockSignature, DesktopError> {
    ensure_main_window(window.label())?;
    let keychain = state.keychain.clone();
    tokio::task::spawn_blocking(move || {
        let prompter = TauriDialogPrompter { app };
        keychain.sign_unlock_challenge_with_prompter(&profile_id, &challenge, &prompter)
    })
    .await
    .map_err(|_| {
        DesktopError::new(
            ErrorCode::Internal,
            "user presence confirmation task failed",
        )
    })?
}

#[tauri::command]
async fn workspace_pick_folder(
    window: WebviewWindow,
    app: AppHandle,
) -> Result<Option<String>, DesktopError> {
    ensure_main_window(window.label())?;
    let picked = tokio::task::spawn_blocking(move || app.dialog().file().blocking_pick_folder())
        .await
        .map_err(|_| DesktopError::new(ErrorCode::Internal, "folder picker task failed"))?;
    match picked {
        Some(file_path) => {
            let path_buf = file_path.into_path().map_err(|_| {
                DesktopError::invalid_argument("selected folder is not a local filesystem path")
            })?;
            let valid = validate_workspace_folder(&path_buf)?;
            Ok(Some(valid.to_string_lossy().into_owned()))
        }
        None => Ok(None),
    }
}

#[tauri::command]
fn workspace_reveal_in_os(
    window: WebviewWindow,
    state: State<'_, AppState>,
    path: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    let mut allowed_roots: Vec<PathBuf> = Vec::new();
    for p in state.profiles.list()?.profiles {
        if let Some(ws) = p.workspace_path {
            allowed_roots.push(PathBuf::from(ws));
        }
        for entry in p.workspaces {
            allowed_roots.push(PathBuf::from(entry.path));
        }
    }
    if let Ok(status) = state.daemon.status() {
        if let Some(ws) = status.workspace_root {
            allowed_roots.push(PathBuf::from(ws));
        }
    }
    reveal_path_in_os(&PathBuf::from(path), &allowed_roots)
}

#[tauri::command]
fn tray_update_state(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    tray_state: TrayState,
    detail: Option<String>,
) -> Result<TraySnapshot, DesktopError> {
    ensure_main_window(window.label())?;
    let snapshot = state.tray.update(tray_state, detail.as_deref())?;
    if let Some(tray) = app.tray_by_id(TRAY_ID) {
        let _ = tray.set_tooltip(Some(&snapshot.tooltip));
    }
    Ok(snapshot)
}

#[tauri::command]
fn hotkey_set(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    shortcut: String,
) -> Result<String, DesktopError> {
    ensure_main_window(window.label())?;
    let normalized = validate_hotkey(&shortcut)?;
    let previous = state.hotkey.current()?;
    if previous != normalized {
        let _ = app.global_shortcut().unregister(previous.as_str());
    }
    register_summon_shortcut(&app, &normalized)?;
    state.hotkey.set(&normalized)
}

#[tauri::command]
fn notify_operator(
    window: WebviewWindow,
    app: AppHandle,
    request: NotifyOperatorRequest,
) -> Result<DispatchedNotification, DesktopError> {
    ensure_main_window(window.label())?;
    let dispatched = build_operator_notification(request)?;
    let _ = app
        .notification()
        .builder()
        .title(&dispatched.title)
        .body(&dispatched.body)
        .show();
    let _ = app.emit_to(
        MAIN_WINDOW_LABEL,
        "aura://notification-dispatched",
        &dispatched,
    );
    Ok(dispatched)
}

#[tauri::command]
async fn panic_kill_switch(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    request: PanicKillSwitchRequest,
) -> Result<PanicKillSwitchReport, DesktopError> {
    ensure_main_window(window.label())?;
    let active_profile = state.profiles.active().ok().flatten();
    let report = execute_panic_kill_switch_with_station(
        request,
        &state.ws,
        &state.daemon,
        active_profile.as_ref(),
        Some(&state.transport),
    )
    .await?;
    let _ = state
        .tray
        .update(TrayState::Idle, Some("Panic kill-switch executed"));
    let _ = app.emit_to(MAIN_WINDOW_LABEL, "aura://panic-executed", &report);
    Ok(report)
}

#[tauri::command]
async fn updater_check(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    channel: Option<String>,
) -> Result<Option<VerifiedUpdate>, DesktopError> {
    ensure_main_window(window.label())?;
    let selected_channel = UpdateChannel::parse(channel.as_deref())?;
    let endpoint = validate_pinned_endpoint_url(selected_channel.endpoint_url())?;
    let pubkey_b64 = pinned_updater_pubkey_b64()?;
    let updater = app
        .updater_builder()
        .pubkey(pubkey_b64)
        .endpoints(vec![endpoint])
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::UpdateRejected,
                "failed to configure pinned updater endpoint",
            )
        })?
        .build()
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "updater plugin unavailable"))?;
    let maybe_update = updater
        .check()
        .await
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "signed update check failed"))?;
    let Some(update) = maybe_update else {
        *state.staged_tauri_update.lock().await = None;
        return Ok(None);
    };
    let url = validate_pinned_download_url(update.download_url.as_str())?;
    let _ = ensure_strictly_newer_version(&update.version, state.updater.current_version())?;
    let summary = VerifiedUpdate {
        version: update.version.clone(),
        url,
        pub_date: update.date.map(|d| d.to_string()).unwrap_or_default(),
        notes: update.body.clone().unwrap_or_default(),
        channel: selected_channel,
        verified: true,
    };
    *state.staged_tauri_update.lock().await = Some(Arc::new(StagedTauriUpdate {
        channel: selected_channel,
        summary: summary.clone(),
        update,
    }));
    Ok(Some(summary))
}

#[tauri::command]
async fn updater_install(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    confirmed_by_operator: bool,
    channel: Option<String>,
) -> Result<UpdateInstallResult, DesktopError> {
    ensure_main_window(window.label())?;
    if !confirmed_by_operator {
        return Err(DesktopError::new(
            ErrorCode::UserPresenceRequired,
            "explicit operator confirmation is required before installing an update",
        ));
    }
    let requested_channel = match channel.as_deref() {
        Some(raw) => Some(UpdateChannel::parse(Some(raw))?),
        None => None,
    };
    let current_version = state.updater.current_version().to_string();
    let daemon = state.daemon.clone();
    run_staged_install_with_restore(
        &state.staged_tauri_update,
        move |entry| {
            if requested_channel.is_some_and(|expected| entry.channel != expected) {
                return Err(DesktopError::new(
                    ErrorCode::UpdateRejected,
                    "staged update does not match requested release channel",
                ));
            }
            Ok(())
        },
        move |staged| async move {
            let _ = validate_pinned_download_url(staged.update.download_url.as_str())?;
            let _ = ensure_strictly_newer_version(&staged.update.version, &current_version)?;
            let app_for_download = app.clone();
            let app_for_emit = app.clone();
            let app_for_restart = app;
            let summary = staged.summary.clone();
            let staged_for_download = Arc::clone(&staged);
            let staged_for_install = staged;
            execute_verified_install_sequence(
                confirmed_by_operator,
                Some(summary),
                move || async move {
                    let downloaded = Arc::new(AtomicU64::new(0));
                    let total = Arc::new(AtomicU64::new(0));
                    let has_total = Arc::new(AtomicBool::new(false));
                    let downloaded_chunk = Arc::clone(&downloaded);
                    let total_chunk = Arc::clone(&total);
                    let has_total_chunk = Arc::clone(&has_total);
                    let app_chunk = app_for_download;
                    let bytes = staged_for_download
                        .update
                        .download(
                            move |chunk_length, content_length| {
                                let delta = u64::try_from(chunk_length).unwrap_or(u64::MAX);
                                let prev = downloaded_chunk.fetch_add(delta, Ordering::Relaxed);
                                let current = prev.saturating_add(delta);
                                let total_bytes = match content_length {
                                    Some(len) => {
                                        total_chunk.store(len, Ordering::Relaxed);
                                        has_total_chunk.store(true, Ordering::Relaxed);
                                        Some(len)
                                    }
                                    None if has_total_chunk.load(Ordering::Relaxed) => {
                                        Some(total_chunk.load(Ordering::Relaxed))
                                    }
                                    None => None,
                                };
                                let _ = app_chunk.emit_to(
                                    MAIN_WINDOW_LABEL,
                                    UPDATE_PROGRESS_EVENT,
                                    UpdateProgressEvent {
                                        downloaded_bytes: current,
                                        total_bytes,
                                        phase: UpdateProgressPhase::Downloading,
                                    },
                                );
                            },
                            || {},
                        )
                        .await
                        .map_err(|_| {
                            DesktopError::new(
                                ErrorCode::UpdateRejected,
                                "signed update download or verification failed",
                            )
                        })?;
                    let final_downloaded = downloaded.load(Ordering::Relaxed);
                    let final_total = if has_total.load(Ordering::Relaxed) {
                        Some(total.load(Ordering::Relaxed))
                    } else {
                        None
                    };
                    Ok(DownloadedUpdatePayload {
                        bytes,
                        downloaded_bytes: final_downloaded,
                        total_bytes: final_total,
                    })
                },
                move |event| {
                    let _ = app_for_emit.emit_to(MAIN_WINDOW_LABEL, UPDATE_PROGRESS_EVENT, event);
                },
                move || async move {
                    daemon.stop().await?;
                    Ok(())
                },
                move |bytes| async move {
                    staged_for_install.update.install(&bytes).map_err(|_| {
                        DesktopError::new(
                            ErrorCode::UpdateRejected,
                            "signed update installation failed",
                        )
                    })
                },
                move || {
                    tauri::async_runtime::spawn(async move {
                        tokio::task::yield_now().await;
                        app_for_restart.restart();
                    });
                },
            )
            .await
        },
    )
    .await
}

#[tauri::command]
fn diagnostics_peek_pending_crash(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<Option<crash_report::PendingCrashReport>, DesktopError> {
    ensure_main_window(window.label())?;
    crash_report::peek_pending_crash(&state.config_dir)
}

#[tauri::command]
fn diagnostics_clear_pending_crash(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    crash_report::clear_pending_crash(&state.config_dir)
}

#[tauri::command]
fn diagnostics_take_pending_crash(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<Option<crash_report::PendingCrashReport>, DesktopError> {
    ensure_main_window(window.label())?;
    crash_report::take_pending_crash(&state.config_dir)
}

#[tauri::command]
fn containment_profile(window: WebviewWindow) -> Result<ContainmentProfileInfo, DesktopError> {
    ensure_main_window(window.label())?;
    Ok(honest_containment_profile())
}

#[tauri::command]
fn hybrid_mesh_status(
    window: WebviewWindow,
    state: State<'_, AppState>,
    profile_id: Option<String>,
) -> Result<MeshSyncStatus, DesktopError> {
    ensure_main_window(window.label())?;
    let profile = match profile_id {
        Some(id) => state.profiles.get(&id)?,
        None => state
            .profiles
            .active()?
            .ok_or_else(|| DesktopError::new(ErrorCode::ProfileNotFound, "no active profile"))?,
    };
    if profile.mode != ConnectionMode::Hybrid {
        return Err(DesktopError::new(
            ErrorCode::MeshFencingViolation,
            "profile is not configured for hybrid sync mode",
        ));
    }
    let remote_url = profile.mesh_remote_url.as_deref().ok_or_else(|| {
        DesktopError::invalid_argument("hybrid profile is missing mesh_remote_url")
    })?;
    let cfg = HybridMeshConfig::new_standby(remote_url, &profile.id, "mesh-default", false)?;
    let _ = state.daemon.status()?;
    cfg.status_summary(0, 0)
}

#[tauri::command]
fn astral_get_permission_status(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<OsPermissionStatus, DesktopError> {
    ensure_main_window(window.label())?;
    state.astral.permission_status()
}

#[tauri::command]
fn astral_list_running_apps(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<Vec<RunningApp>, DesktopError> {
    ensure_main_window(window.label())?;
    state.astral.list_running_apps()
}

#[tauri::command]
fn astral_open_permission_settings(
    window: WebviewWindow,
    permission: String,
) -> Result<(), DesktopError> {
    ensure_main_window(window.label())?;
    let parsed = AstralPermissionKind::parse(&permission)?;
    open_permission_settings(parsed)
}

#[tauri::command]
fn astral_test_overlay_exclusion(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
) -> Result<OverlayExclusionTestResult, DesktopError> {
    ensure_main_window(window.label())?;
    state.astral.test_overlay_exclusion(&app)
}

#[tauri::command]
fn astral_overlay_action(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    session_id: String,
    action: String,
    approval_id: Option<String>,
) -> Result<AstralOverlayActionResult, DesktopError> {
    ensure_overlay_window(window.label())?;
    let res = handle_overlay_action(
        &app,
        &state.astral,
        &session_id,
        &action,
        approval_id.clone(),
    )?;
    state
        .daemon
        .publish_astral_overlay_action(OverlayUserActionEvent {
            session_id: res.session_id.clone(),
            action: res.action.clone(),
            approval_id,
        });
    Ok(res)
}

pub fn run() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_global_shortcut::Builder::new().build())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .setup(|app| {
            let config_dir = app.path().app_config_dir()?;
            crash_report::install_panic_hook(config_dir.clone());
            let state = AppState::build_with_app(config_dir, app.handle().clone())
                .map_err(|err| std::io::Error::other(err.message))?;
            app.manage(state);
            setup_system_tray(app)?;
            let _ = register_summon_shortcut(app.handle(), default_summon_hotkey());
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            profiles_list,
            profile_upsert,
            profile_delete,
            profile_switch,
            profile_disconnect,
            device_role_get,
            device_role_update,
            keychain_pair_remote,
            keychain_pair_remote_start,
            keychain_pair_remote_wait,
            keychain_pair_remote_cancel,
            daemon_start,
            executor_tunnel_start,
            daemon_setup_claim,
            daemon_setup_local,
            daemon_stop,
            daemon_status,
            daemon_restart_safe_mode,
            api_request,
            api_request_cancel,
            ws_connect,
            ws_send_text,
            ws_send_binary,
            ws_close,
            sign_unlock_challenge,
            workspace_pick_folder,
            workspace_reveal_in_os,
            tray_update_state,
            hotkey_set,
            notify_operator,
            panic_kill_switch,
            updater_check,
            updater_install,
            diagnostics_peek_pending_crash,
            diagnostics_clear_pending_crash,
            diagnostics_take_pending_crash,
            containment_profile,
            hybrid_mesh_status,
            astral_get_permission_status,
            astral_list_running_apps,
            astral_open_permission_settings,
            astral_test_overlay_exclusion,
            astral_overlay_action,
        ])
        .build(tauri::generate_context!())
        .expect("error while building Aura Desktop");

    app.run(|app_handle, event| {
        if matches!(event, RunEvent::ExitRequested { .. } | RunEvent::Exit) {
            let state = app_handle.state::<AppState>();
            tauri::async_runtime::block_on(async {
                let _ = state.daemon.stop().await;
            });
        }
    });
}
