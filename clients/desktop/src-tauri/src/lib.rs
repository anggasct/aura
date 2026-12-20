pub mod daemon;
pub mod desktop_ops;
pub mod error;
pub mod keychain;
pub mod mesh;
pub mod profiles;
pub mod transport;
pub mod tray;
pub mod updater;

use std::path::PathBuf;
use std::sync::Arc;

use serde::{Deserialize, Serialize};
use tauri::{AppHandle, Emitter, Manager, State};
use tauri_plugin_dialog::DialogExt;
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_updater::UpdaterExt;

use crate::daemon::{
    honest_containment_profile, ContainmentProfileInfo, DaemonStartRequest, DaemonStatus,
    DaemonSupervisor,
};
use crate::desktop_ops::{
    build_operator_notification, execute_panic_kill_switch, reveal_path_in_os,
    validate_workspace_folder, DispatchedNotification, HotkeyState, NotifyOperatorRequest,
    PanicKillSwitchReport, PanicKillSwitchRequest,
};
use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{KeychainService, OsKeyringStore, UnlockChallenge, UnlockSignature};
use crate::mesh::{HybridMeshConfig, MeshSyncStatus};
use crate::profiles::{DesktopProfile, ProfileStore, ProfileUpsertInput, ProfilesSnapshot};
use crate::transport::{
    ApiRequestInput, ApiResponseOutput, PairRemoteRequest, PairRemoteResult, TransportService,
    WsFrameSink, WsManager,
};
use crate::tray::{setup_system_tray, TrayController, TraySnapshot, TrayState, TRAY_ID};
use crate::updater::{
    parse_minisign_pubkey, UpdateInstallResult, UpdateManifest, UpdaterService, VerifiedUpdate,
};

const DEFAULT_UPDATER_PUBKEY_B64: &str =
    "dW50cnVzdGVkIGNvbW1lbnQ6IG1pbmlzaWduIHB1YmxpYyBrZXk6IEEwQTEyMzQ1Njc4OUFCQ0QKUldTUXJ4d2Z4ejFLZ2tVUnpWc1Z6VzV5Y0xRUnZ0N0h6b0t6Y1J0WTVsV05uM1R6R3B0Ugo=";

pub struct AppState {
    pub profiles: ProfileStore,
    pub keychain: KeychainService,
    pub transport: TransportService,
    pub ws: WsManager,
    pub daemon: DaemonSupervisor,
    pub tray: TrayController,
    pub hotkey: HotkeyState,
    pub updater: UpdaterService,
}

impl AppState {
    pub fn build(config_dir: PathBuf) -> Result<Self, DesktopError> {
        let keychain = KeychainService::new(Arc::new(OsKeyringStore::default()));
        let profiles = ProfileStore::open(&config_dir)?;
        let transport = TransportService::new(keychain.clone())?;
        let ws = WsManager::new(keychain.clone());
        let daemon = DaemonSupervisor::default();
        let tray = TrayController::new();
        let hotkey = HotkeyState::default();
        let pubkey = parse_minisign_pubkey(DEFAULT_UPDATER_PUBKEY_B64).unwrap_or([0u8; 32]);
        let updater = UpdaterService::new(pubkey, env!("CARGO_PKG_VERSION"));
        Ok(Self {
            profiles,
            keychain,
            transport,
            ws,
            daemon,
            tray,
            hotkey,
            updater,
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
        let _ = self.app.emit(
            "aura://ws-text",
            WsTextEvent {
                connection_id: connection_id.to_string(),
                text,
            },
        );
    }

    fn on_binary(&self, connection_id: &str, bytes: Vec<u8>) {
        let _ = self.app.emit(
            "aura://ws-binary",
            WsBinaryEvent {
                connection_id: connection_id.to_string(),
                bytes,
            },
        );
    }

    fn on_closed(&self, connection_id: &str, reason: String) {
        let _ = self.app.emit(
            "aura://ws-closed",
            WsClosedEvent {
                connection_id: connection_id.to_string(),
                reason,
            },
        );
    }
}

#[tauri::command]
fn profiles_list(state: State<'_, AppState>) -> Result<ProfilesSnapshot, DesktopError> {
    state.profiles.list()
}

#[tauri::command]
fn profile_upsert(
    state: State<'_, AppState>,
    input: ProfileUpsertInput,
) -> Result<DesktopProfile, DesktopError> {
    state.profiles.upsert(input)
}

#[tauri::command]
fn profile_delete(
    state: State<'_, AppState>,
    profile_id: String,
) -> Result<ProfilesSnapshot, DesktopError> {
    state.profiles.delete(&profile_id, &state.keychain)
}

#[tauri::command]
fn profile_switch(
    state: State<'_, AppState>,
    profile_id: String,
) -> Result<DesktopProfile, DesktopError> {
    state.profiles.switch(&profile_id)
}

#[tauri::command]
async fn keychain_pair_remote(
    state: State<'_, AppState>,
    request: PairRemoteRequest,
) -> Result<PairRemoteResult, DesktopError> {
    state
        .transport
        .pair_remote(request, Some(&state.profiles))
        .await
}

#[tauri::command]
async fn daemon_start(
    state: State<'_, AppState>,
    request: DaemonStartRequest,
) -> Result<DaemonStatus, DesktopError> {
    state.daemon.start(request).await
}

#[tauri::command]
async fn daemon_stop(state: State<'_, AppState>) -> Result<DaemonStatus, DesktopError> {
    state.daemon.stop().await
}

#[tauri::command]
fn daemon_status(state: State<'_, AppState>) -> Result<DaemonStatus, DesktopError> {
    state.daemon.status()
}

#[tauri::command]
async fn daemon_restart_safe_mode(
    state: State<'_, AppState>,
) -> Result<DaemonStatus, DesktopError> {
    state.daemon.restart_safe_mode().await
}

#[tauri::command]
async fn api_request(
    state: State<'_, AppState>,
    input: ApiRequestInput,
) -> Result<ApiResponseOutput, DesktopError> {
    let profile = state.profiles.get(&input.profile_id)?;
    state.transport.api_request(&profile, input).await
}

#[tauri::command]
async fn ws_connect(
    app: AppHandle,
    state: State<'_, AppState>,
    connection_id: String,
    profile_id: String,
    path: String,
) -> Result<(), DesktopError> {
    let profile = state.profiles.get(&profile_id)?;
    let sink = Arc::new(TauriWsSink { app });
    state
        .ws
        .connect(&connection_id, &profile, &state.transport, &path, sink)
        .await
}

#[tauri::command]
async fn ws_send_text(
    state: State<'_, AppState>,
    connection_id: String,
    text: String,
) -> Result<(), DesktopError> {
    state.ws.send_text(&connection_id, text).await
}

#[tauri::command]
async fn ws_send_binary(
    state: State<'_, AppState>,
    connection_id: String,
    bytes: Vec<u8>,
) -> Result<(), DesktopError> {
    state.ws.send_binary(&connection_id, bytes).await
}

#[tauri::command]
async fn ws_close(state: State<'_, AppState>, connection_id: String) -> Result<(), DesktopError> {
    state.ws.close(&connection_id).await
}

#[tauri::command]
fn sign_unlock_challenge(
    state: State<'_, AppState>,
    profile_id: String,
    challenge: UnlockChallenge,
    user_presence_confirmed: bool,
) -> Result<UnlockSignature, DesktopError> {
    state
        .keychain
        .sign_unlock_challenge(&profile_id, &challenge, user_presence_confirmed)
}

#[tauri::command]
async fn workspace_pick_folder(app: AppHandle) -> Result<Option<String>, DesktopError> {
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
fn workspace_reveal_in_os(path: String) -> Result<(), DesktopError> {
    reveal_path_in_os(&PathBuf::from(path))
}

#[tauri::command]
fn tray_update_state(
    app: AppHandle,
    state: State<'_, AppState>,
    tray_state: TrayState,
    detail: Option<String>,
) -> Result<TraySnapshot, DesktopError> {
    let snapshot = state.tray.update(tray_state, detail.as_deref())?;
    if let Some(tray) = app.tray_by_id(TRAY_ID) {
        let _ = tray.set_tooltip(Some(&snapshot.tooltip));
    }
    Ok(snapshot)
}

#[tauri::command]
fn hotkey_set(state: State<'_, AppState>, shortcut: String) -> Result<String, DesktopError> {
    state.hotkey.set(&shortcut)
}

#[tauri::command]
fn notify_operator(
    app: AppHandle,
    request: NotifyOperatorRequest,
) -> Result<DispatchedNotification, DesktopError> {
    let dispatched = build_operator_notification(request)?;
    let _ = app
        .notification()
        .builder()
        .title(&dispatched.title)
        .body(&dispatched.body)
        .show();
    let _ = app.emit("aura://notification-dispatched", &dispatched);
    Ok(dispatched)
}

#[tauri::command]
async fn panic_kill_switch(
    app: AppHandle,
    state: State<'_, AppState>,
    request: PanicKillSwitchRequest,
) -> Result<PanicKillSwitchReport, DesktopError> {
    let report = execute_panic_kill_switch(request, &state.ws, &state.daemon).await?;
    let _ = state
        .tray
        .update(TrayState::Idle, Some("Panic kill-switch executed"));
    let _ = app.emit("aura://panic-executed", &report);
    Ok(report)
}

#[derive(Debug, Deserialize)]
struct UpdaterCheckInput {
    #[serde(default)]
    manifest: Option<UpdateManifest>,
}

#[tauri::command]
async fn updater_check(
    app: AppHandle,
    state: State<'_, AppState>,
    input: Option<UpdaterCheckInput>,
) -> Result<Option<VerifiedUpdate>, DesktopError> {
    if let Some(manifest) = input.and_then(|i| i.manifest) {
        let verified = state.updater.stage_verified_manifest(&manifest)?;
        return Ok(Some(verified));
    }
    let updater = app
        .updater()
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "updater plugin unavailable"))?;
    let maybe_update = updater
        .check()
        .await
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "signed update check failed"))?;
    Ok(maybe_update.map(|u| VerifiedUpdate {
        version: u.version,
        url: u.download_url.to_string(),
        pub_date: u.date.map(|d| d.to_string()).unwrap_or_default(),
        notes: u.body.unwrap_or_default(),
        verified: true,
    }))
}

#[tauri::command]
async fn updater_install(
    state: State<'_, AppState>,
    confirmed_by_operator: bool,
) -> Result<UpdateInstallResult, DesktopError> {
    state.updater.install_staged(confirmed_by_operator)
}

#[tauri::command]
fn containment_profile() -> ContainmentProfileInfo {
    honest_containment_profile()
}

#[tauri::command]
fn hybrid_mesh_status(
    remote_primary_url: String,
    node_name: String,
    group_id: String,
    fencing_epoch: u64,
    pending_queue_count: u64,
) -> Result<MeshSyncStatus, DesktopError> {
    let cfg = HybridMeshConfig::new_standby(&remote_primary_url, &node_name, &group_id, false)?;
    cfg.status_summary(fencing_epoch, pending_queue_count)
}

pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_global_shortcut::Builder::new().build())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .setup(|app| {
            let config_dir = app.path().app_config_dir()?;
            let state =
                AppState::build(config_dir).map_err(|err| std::io::Error::other(err.message))?;
            app.manage(state);
            setup_system_tray(app)?;
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            profiles_list,
            profile_upsert,
            profile_delete,
            profile_switch,
            keychain_pair_remote,
            daemon_start,
            daemon_stop,
            daemon_status,
            daemon_restart_safe_mode,
            api_request,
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
            containment_profile,
            hybrid_mesh_status,
        ])
        .run(tauri::generate_context!())
        .expect("error while running Aura Desktop");
}
