use std::collections::VecDeque;
use std::ffi::OsString;
use std::fs::{self, File, OpenOptions};
use std::io::{Read, Write};
use std::net::{IpAddr, Ipv4Addr, SocketAddr, TcpListener};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use aura_astral_driver::ipc::{
    default_ipc_endpoint, start_ipc_server, AstralIpcServerHandle, OverlayCallback,
    OverlayUserActionEvent, PeerPidPolicy,
};
use aura_astral_driver::{AstralOsDriver, AstralRuntime};
use reqwest::Client;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use subtle::ConstantTimeEq;
use tokio::process::{Child, Command};
use tokio::task::JoinHandle;
use zeroize::Zeroizing;

use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{is_valid_fingerprint, KeychainService};
use crate::mesh::HybridMeshConfig;
use crate::profiles::{
    canonicalize_base_url, is_loopback_url, validate_workspace_allowlist, DeviceRole,
    WorkspaceAllowlistEntry,
};
use crate::transport::{
    desktop_platform_name, generate_identity_nonce_hex, read_bounded_json,
    verify_server_identity_proof, IdentityProof, MAX_CONTROL_JSON_BYTES,
};

pub const EXIT_CODE_RESTART_REQUESTED: i32 = 75;
const CRASH_WINDOW: Duration = Duration::from_secs(60);
const MAX_CRASHES_IN_WINDOW: usize = 3;
const DEFAULT_GRACEFUL_STOP_TIMEOUT: Duration = Duration::from_secs(5);
const WATCHER_POLL_INTERVAL: Duration = Duration::from_millis(50);
const NODE_CONFIG_FILENAME: &str = "node.json";
const NODE_CREDENTIALS_FILENAME: &str = "node-credentials.json";
const DEFAULT_REMOTE_EXEC_CAPABILITIES: &[&str] = &[
    "remote.workspace_read",
    "remote.workspace_write",
    "remote.exec",
];
const SIDECAR_REMOVED_ENV_VARS: &[&str] = &[
    "AURA_CONFIG",
    "AURA_CONFIG_PATH",
    "AURA_LISTEN_ADDRESS",
    "AURA_WORKSPACE_ROOT",
    "AURA_SAFE_MODE",
    "AURA_MESH_ENABLED",
    "AURA_MESH_NODE_NAME",
    "AURA_MESH_ROLE",
    "AURA_MESH_RELAY_URL",
    "AURA_NODE_CREDENTIALS_PATH",
];

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct NodeWorkspaceFileEntry {
    alias: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    label: String,
    root_path: String,
    #[serde(default)]
    read_only: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct NodeConfigFile {
    role: String,
    #[serde(default)]
    remote_exec_enabled: bool,
    #[serde(skip_serializing_if = "Vec::is_empty", default)]
    capabilities: Vec<String>,
    #[serde(skip_serializing_if = "Vec::is_empty", default)]
    workspaces: Vec<NodeWorkspaceFileEntry>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct NodeCredentialsFile {
    pub server_url: String,
    pub server_pubkey_b64: String,
    pub fingerprint: String,
    pub device_id: String,
    pub bearer_token: String,
    #[serde(default)]
    pub device_pubkey_b64: String,
    #[serde(default)]
    pub device_privkey_b64: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub role: String,
}

pub struct NodeCredentialsSource<'a> {
    pub profile_id: &'a str,
    pub server_url: &'a str,
    pub role: DeviceRole,
    pub fallback_device_id: Option<&'a str>,
    pub fallback_fingerprint: Option<&'a str>,
    pub fallback_server_pubkey_b64: Option<&'a str>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ContainmentProfileInfo {
    pub profile: String,
    pub sandbox_posture: String,
    pub os: String,
    pub full_sandbox_isolation: bool,
    pub badge_label: String,
}

pub fn honest_containment_profile_for_os(os: &str) -> ContainmentProfileInfo {
    if os.eq_ignore_ascii_case("linux") {
        ContainmentProfileInfo {
            profile: "linux-sandbox".to_string(),
            sandbox_posture: "linux_landlock".to_string(),
            os: "linux".to_string(),
            full_sandbox_isolation: true,
            badge_label: "Linux Sandbox — Landlock & Seccomp Containment Active".to_string(),
        }
    } else {
        ContainmentProfileInfo {
            profile: "core-limited".to_string(),
            sandbox_posture: "host_os_core".to_string(),
            os: os.to_ascii_lowercase(),
            full_sandbox_isolation: false,
            badge_label: "Core Profile — Host-OS Sandbox Limited; Full Landlock Isolation on Linux"
                .to_string(),
        }
    }
}

pub fn honest_containment_profile() -> ContainmentProfileInfo {
    honest_containment_profile_for_os(std::env::consts::OS)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DaemonLifecycleState {
    Stopped,
    Running,
    SafeMode,
    SafeModeRequired,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DaemonRuntimeMode {
    None,
    LocalServer,
    ExecutorTunnel,
}

pub fn ensure_role_allows_local_server(role: DeviceRole) -> Result<(), DesktopError> {
    if role == DeviceRole::ExecutorNode {
        return Err(DesktopError::invalid_argument(
            "executor_node role runs outbound tunnel only and must never spawn local aura server",
        ));
    }
    Ok(())
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum BackoffDecision {
    RestartAfter(Duration),
    RequireSafeMode,
}

#[derive(Debug, Default)]
pub struct CrashBackoffTracker {
    crashes: VecDeque<Instant>,
}

impl CrashBackoffTracker {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn record_crash(&mut self, now: Instant) -> BackoffDecision {
        while let Some(&front) = self.crashes.front() {
            if now.duration_since(front) > CRASH_WINDOW {
                self.crashes.pop_front();
            } else {
                break;
            }
        }
        self.crashes.push_back(now);
        if self.crashes.len() >= MAX_CRASHES_IN_WINDOW {
            BackoffDecision::RequireSafeMode
        } else {
            let secs = 1u64 << (self.crashes.len().saturating_sub(1));
            BackoffDecision::RestartAfter(Duration::from_secs(secs))
        }
    }

    pub fn crash_count_in_window(&self, now: Instant) -> usize {
        self.crashes
            .iter()
            .filter(|&&ts| now.duration_since(ts) <= CRASH_WINDOW)
            .count()
    }

    pub fn reset(&mut self) {
        self.crashes.clear();
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct DaemonStartIpcRequest {
    pub profile_id: String,
    #[serde(default)]
    pub workspace_root: Option<PathBuf>,
    #[serde(default = "default_loopback_bind")]
    pub bind_address: String,
    #[serde(default)]
    pub safe_mode: bool,
    #[serde(default)]
    pub hybrid_mesh: Option<HybridMeshConfig>,
}

#[derive(Debug, Clone)]
pub struct DaemonStartRequest {
    pub profile_id: String,
    pub sidecar_path: PathBuf,
    pub expected_sha256: String,
    pub profile_dir: PathBuf,
    pub workspace_root: PathBuf,
    pub bind_address: String,
    pub safe_mode: bool,
    pub hybrid_mesh: Option<HybridMeshConfig>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ExecutorTunnelStartIpcRequest {
    pub profile_id: String,
    pub primary_station_url: String,
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
}

#[derive(Debug, Clone)]
pub struct ExecutorTunnelStartRequest {
    pub profile_id: String,
    pub sidecar_path: PathBuf,
    pub expected_sha256: String,
    pub profile_dir: PathBuf,
    pub primary_station_url: String,
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
    pub node_credentials: NodeCredentialsFile,
}

#[derive(Debug, Clone)]
pub struct StandaloneMeshStartRequest {
    pub profile_id: String,
    pub sidecar_path: PathBuf,
    pub expected_sha256: String,
    pub profile_dir: PathBuf,
    pub workspace_root: PathBuf,
    pub bind_address: String,
    pub safe_mode: bool,
    pub hybrid_mesh: HybridMeshConfig,
    pub remote_exec_enabled: bool,
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
    pub node_credentials: Option<NodeCredentialsFile>,
}

fn default_loopback_bind() -> String {
    "127.0.0.1:0".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DaemonStatus {
    pub state: DaemonLifecycleState,
    pub runtime_mode: DaemonRuntimeMode,
    pub device_role: DeviceRole,
    pub local_server_running: bool,
    pub remote_exec_enabled: bool,
    pub pid: Option<u32>,
    pub bind_address: Option<String>,
    pub workspace_root: Option<String>,
    pub safe_mode: bool,
    pub crashes_in_window: usize,
    pub containment: ContainmentProfileInfo,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SetupClaimResult {
    pub device_id: String,
    pub owner_id: String,
    pub server_fingerprint: String,
    pub capabilities: Vec<String>,
}

#[derive(Debug, Deserialize)]
struct SetupStatusWire {
    unclaimed: bool,
    server_fingerprint: String,
}

#[derive(Debug, Serialize)]
struct SetupClaimWireRequest<'a> {
    setup_token: &'a str,
    device_name: &'a str,
    platform: &'a str,
    public_key_alg: &'a str,
    public_key_b64: &'a str,
    requested_capabilities: &'a [&'a str],
}

#[derive(Debug, Deserialize)]
struct SetupClaimWireResponse {
    device_id: String,
    owner_id: String,
    credential: String,
    capabilities: Vec<String>,
    server_fingerprint: String,
}

pub fn verify_sidecar_sha256(
    path: &Path,
    expected_sha256_hex: &str,
) -> Result<String, DesktopError> {
    let expected = expected_sha256_hex.trim().to_ascii_lowercase();
    if expected.len() != 64
        || !expected
            .bytes()
            .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
    {
        return Err(DesktopError::new(
            ErrorCode::SidecarInvalid,
            "expected sidecar SHA-256 digest must be 64 lowercase hex characters",
        ));
    }
    let meta = fs::symlink_metadata(path).map_err(|_| {
        DesktopError::new(ErrorCode::SidecarInvalid, "sidecar binary does not exist")
    })?;
    if !meta.file_type().is_file() {
        return Err(DesktopError::new(
            ErrorCode::SidecarInvalid,
            "sidecar path must be a regular file",
        ));
    }
    let mut file = File::open(path).map_err(|_| {
        DesktopError::new(ErrorCode::SidecarInvalid, "failed to open sidecar binary")
    })?;
    let mut hasher = Sha256::new();
    let mut buf = [0u8; 64 * 1024];
    loop {
        let n = file.read(&mut buf).map_err(|_| {
            DesktopError::new(ErrorCode::SidecarInvalid, "failed to read sidecar binary")
        })?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
    }
    let actual = hex::encode(hasher.finalize());
    if actual.as_bytes().ct_eq(expected.as_bytes()).unwrap_u8() != 1 {
        return Err(DesktopError::new(
            ErrorCode::SidecarHashMismatch,
            "sidecar SHA-256 verification failed",
        ));
    }
    Ok(actual)
}

pub fn resolve_loopback_bind(raw: &str) -> Result<SocketAddr, DesktopError> {
    let parsed: SocketAddr = raw.trim().parse().map_err(|_| {
        DesktopError::invalid_argument(
            "bind_address must be a valid 127.0.0.1:<port> socket address",
        )
    })?;
    if parsed.ip() != IpAddr::V4(Ipv4Addr::LOCALHOST) {
        return Err(DesktopError::invalid_argument(
            "local engine sidecar must bind strictly to 127.0.0.1",
        ));
    }
    if parsed.port() == 0 {
        let listener =
            TcpListener::bind(SocketAddr::from((Ipv4Addr::LOCALHOST, 0))).map_err(|_| {
                DesktopError::new(ErrorCode::DaemonFailed, "failed to allocate loopback port")
            })?;
        let addr = listener.local_addr().map_err(|_| {
            DesktopError::new(ErrorCode::DaemonFailed, "failed to inspect loopback port")
        })?;
        return Ok(addr);
    }
    Ok(parsed)
}

pub fn validate_loopback_bind_address(raw: &str) -> Result<SocketAddr, DesktopError> {
    let parsed: SocketAddr = raw.trim().parse().map_err(|_| {
        DesktopError::invalid_argument(
            "bind_address must be a valid 127.0.0.1:<port> socket address",
        )
    })?;
    if parsed.ip() != IpAddr::V4(Ipv4Addr::LOCALHOST) {
        return Err(DesktopError::invalid_argument(
            "local engine sidecar must bind strictly to 127.0.0.1",
        ));
    }
    Ok(parsed)
}

pub fn resolve_or_rebind_loopback_port(raw: &str) -> Result<(SocketAddr, bool), DesktopError> {
    let parsed = validate_loopback_bind_address(raw)?;
    if parsed.port() == 0 {
        let addr = resolve_loopback_bind("127.0.0.1:0")?;
        return Ok((addr, true));
    }
    if TcpListener::bind(parsed).is_ok() {
        return Ok((parsed, false));
    }
    let fresh = resolve_loopback_bind("127.0.0.1:0")?;
    Ok((fresh, true))
}

pub fn ensure_default_workspace_dir(profile_dir: &Path) -> Result<PathBuf, DesktopError> {
    ensure_private_dir(profile_dir)?;
    let default_ws = profile_dir.join("workspace");
    ensure_private_dir(&default_ws)?;
    default_ws.canonicalize().map_err(|_| {
        DesktopError::new(
            ErrorCode::DaemonFailed,
            "failed to canonicalize default workspace directory",
        )
    })
}

fn ensure_private_dir(dir: &Path) -> Result<(), DesktopError> {
    fs::create_dir_all(dir).map_err(|_| {
        DesktopError::new(
            ErrorCode::DaemonFailed,
            "failed to create profile directory",
        )
    })?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(dir, fs::Permissions::from_mode(0o700));
    }
    Ok(())
}

pub fn build_sidecar_server_env(
    profile_dir: &Path,
    bind_addr: SocketAddr,
    hybrid_mesh: Option<&HybridMeshConfig>,
) -> Result<Vec<(&'static str, OsString)>, DesktopError> {
    let data_dir = profile_dir.join("data").into_os_string();
    let config_dir = profile_dir.join("config").into_os_string();
    let listen_addr = OsString::from(bind_addr.to_string());
    let public_base_url = OsString::from(format!("http://{bind_addr}"));
    let mut envs = vec![
        ("AURA_STORAGE_PATH", data_dir),
        ("AURA_CHANNELS_APP_ENABLED", OsString::from("true")),
        ("AURA_CHANNELS_APP_LISTEN_ADDRESS", listen_addr),
        ("AURA_CHANNELS_APP_PUBLIC_BASE_URL", public_base_url),
        ("AURA_UPDATE_MODE", OsString::from("desktop_sidecar")),
        ("XDG_CONFIG_HOME", config_dir),
    ];
    if let Some(mesh) = hybrid_mesh {
        for (key, value) in mesh.env_vars()? {
            envs.push((key, OsString::from(value)));
        }
    }
    Ok(envs)
}

fn configure_server_cmd(
    cmd: &mut Command,
    envs: &[(&'static str, OsString)],
    safe_mode: bool,
    node_config_path: Option<&Path>,
    node_credentials_path: Option<&Path>,
) {
    cmd.arg("server");
    if safe_mode {
        cmd.arg("--safe-mode");
    }
    for key in SIDECAR_REMOVED_ENV_VARS {
        cmd.env_remove(key);
    }
    for (key, value) in envs {
        cmd.env(key, value);
    }
    if let Some(node_cfg) = node_config_path {
        cmd.env("AURA_NODE_CONFIG_PATH", node_cfg);
    } else {
        cmd.env_remove("AURA_NODE_CONFIG_PATH");
    }
    if let Some(node_creds) = node_credentials_path {
        cmd.env("AURA_NODE_CREDENTIALS_PATH", node_creds);
    } else {
        cmd.env_remove("AURA_NODE_CREDENTIALS_PATH");
    }
}

fn write_node_config_json(
    profile_dir: &Path,
    role: &str,
    workspaces: Vec<WorkspaceAllowlistEntry>,
) -> Result<PathBuf, DesktopError> {
    ensure_private_dir(profile_dir)?;
    let config = NodeConfigFile {
        role: role.to_string(),
        remote_exec_enabled: true,
        capabilities: DEFAULT_REMOTE_EXEC_CAPABILITIES
            .iter()
            .map(|cap| (*cap).to_string())
            .collect(),
        workspaces: workspaces
            .into_iter()
            .map(|entry| NodeWorkspaceFileEntry {
                alias: entry.alias,
                label: entry.label,
                root_path: entry.path,
                read_only: entry.read_only,
            })
            .collect(),
    };
    let mut bytes = serde_json::to_vec_pretty(&config)
        .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to encode node config"))?;
    bytes.push(b'\n');
    write_atomic_private_file(profile_dir, NODE_CONFIG_FILENAME, &bytes)
}

pub fn build_node_credentials_from_keychain(
    keychain: &KeychainService,
    src: &NodeCredentialsSource<'_>,
) -> Result<NodeCredentialsFile, DesktopError> {
    let allow_loopback = is_loopback_url(src.server_url)?;
    let server_url = canonicalize_base_url(src.server_url, allow_loopback)?;
    let bearer_token = keychain.load_bearer_token(src.profile_id)?;
    let fingerprint = keychain
        .load_pinned_fingerprint(src.profile_id)?
        .or_else(|| {
            src.fallback_fingerprint
                .map(|v| v.trim().to_ascii_lowercase())
        })
        .filter(|v| is_valid_fingerprint(v))
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::FingerprintMismatch,
                "profile has no valid pinned server fingerprint for node tunnel",
            )
        })?;
    let server_pubkey_b64 = keychain
        .load_server_pubkey_b64(src.profile_id)?
        .or_else(|| src.fallback_server_pubkey_b64.map(|v| v.trim().to_string()))
        .filter(|v| !v.is_empty())
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::IdentityMismatch,
                "profile has no verified server public key for node tunnel",
            )
        })?;
    let device_id = keychain
        .load_device_id(src.profile_id)?
        .or_else(|| src.fallback_device_id.map(|v| v.trim().to_string()))
        .filter(|v| !v.is_empty())
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::KeychainNotFound,
                "profile has no paired device_id for node tunnel",
            )
        })?;
    let (device_pubkey_b64, device_privkey_b64) =
        match keychain.load_ed25519_keypair_b64(src.profile_id)? {
            Some((pub_b64, priv_b64)) => (pub_b64, priv_b64.to_string()),
            None => (String::new(), String::new()),
        };

    Ok(NodeCredentialsFile {
        server_url,
        server_pubkey_b64,
        fingerprint,
        device_id,
        bearer_token: bearer_token.to_string(),
        device_pubkey_b64,
        device_privkey_b64,
        role: src.role.wire_role().to_string(),
    })
}

pub fn write_node_credentials_json(
    profile_dir: &Path,
    creds: &NodeCredentialsFile,
) -> Result<PathBuf, DesktopError> {
    let allow_loopback = is_loopback_url(&creds.server_url)?;
    let server_url = canonicalize_base_url(&creds.server_url, allow_loopback)?;
    let fingerprint = creds.fingerprint.trim().to_ascii_lowercase();
    if !is_valid_fingerprint(&fingerprint) {
        return Err(DesktopError::invalid_argument(
            "node credentials fingerprint must be sha256:<64-hex>",
        ));
    }
    let server_pubkey_b64 = creds.server_pubkey_b64.trim().to_string();
    let device_id = creds.device_id.trim().to_string();
    let bearer_token = creds.bearer_token.trim().to_string();
    if server_pubkey_b64.is_empty() || device_id.is_empty() || bearer_token.is_empty() {
        return Err(DesktopError::invalid_argument(
            "node credentials require server_pubkey_b64, device_id, and bearer_token",
        ));
    }
    ensure_private_dir(profile_dir)?;
    let normalized = NodeCredentialsFile {
        server_url,
        server_pubkey_b64,
        fingerprint,
        device_id,
        bearer_token,
        device_pubkey_b64: creds.device_pubkey_b64.trim().to_string(),
        device_privkey_b64: creds.device_privkey_b64.trim().to_string(),
        role: creds.role.trim().to_string(),
    };
    let mut bytes = Zeroizing::new(serde_json::to_vec_pretty(&normalized).map_err(|_| {
        DesktopError::new(ErrorCode::Internal, "failed to encode node credentials")
    })?);
    bytes.push(b'\n');
    write_atomic_private_file(profile_dir, NODE_CREDENTIALS_FILENAME, &bytes)
}

pub fn remove_profile_node_credentials(profile_dir: &Path) {
    let creds_path = profile_dir.join(NODE_CREDENTIALS_FILENAME);
    if creds_path.exists() {
        let _ = fs::remove_file(&creds_path);
    }
}

pub fn write_standalone_node_config(
    profile_dir: &Path,
    workspaces: &[WorkspaceAllowlistEntry],
) -> Result<PathBuf, DesktopError> {
    let validated = if workspaces.is_empty() {
        Vec::new()
    } else {
        validate_workspace_allowlist(workspaces)?
    };
    write_node_config_json(profile_dir, "standalone", validated)
}

pub fn write_executor_node_config(
    profile_dir: &Path,
    primary_station_url: &str,
    workspaces: &[WorkspaceAllowlistEntry],
) -> Result<PathBuf, DesktopError> {
    let allow_loopback = is_loopback_url(primary_station_url)?;
    let _ = canonicalize_base_url(primary_station_url, allow_loopback)?;
    let validated = validate_workspace_allowlist(workspaces)?;
    if validated.is_empty() {
        return Err(DesktopError::invalid_argument(
            "executor_node role requires at least one validated workspace allowlist entry",
        ));
    }
    write_node_config_json(profile_dir, "executor", validated)
}

fn write_atomic_private_file(
    dir: &Path,
    filename: &str,
    bytes: &[u8],
) -> Result<PathBuf, DesktopError> {
    let target_path = dir.join(filename);
    let tmp_path = dir.join(format!(
        "{filename}.tmp-{}",
        hex::encode(rand::random::<[u8; 8]>())
    ));
    let mut opts = OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600);
    }
    let mut file = opts.open(&tmp_path).map_err(|_| {
        DesktopError::new(ErrorCode::DaemonFailed, "failed to create temp config file")
    })?;
    if file
        .write_all(bytes)
        .and_then(|()| file.sync_all())
        .is_err()
    {
        drop(file);
        let _ = fs::remove_file(&tmp_path);
        return Err(DesktopError::new(
            ErrorCode::DaemonFailed,
            "failed to write config file",
        ));
    }
    drop(file);
    if fs::rename(&tmp_path, &target_path).is_err() {
        let _ = fs::remove_file(&tmp_path);
        return Err(DesktopError::new(
            ErrorCode::DaemonFailed,
            "failed to install config file",
        ));
    }
    #[cfg(unix)]
    if let Ok(d) = fs::File::open(dir) {
        let _ = d.sync_all();
    }
    Ok(target_path)
}

#[derive(Debug, Clone)]
enum LastRuntimeRequest {
    LocalServer(DaemonStartRequest),
    StandaloneMesh(StandaloneMeshStartRequest),
    ExecutorTunnel(ExecutorTunnelStartRequest),
}

impl LastRuntimeRequest {
    fn workspace_root(&self) -> Option<String> {
        match self {
            LastRuntimeRequest::LocalServer(r) => {
                Some(r.workspace_root.to_string_lossy().into_owned())
            }
            LastRuntimeRequest::StandaloneMesh(r) => {
                Some(r.workspace_root.to_string_lossy().into_owned())
            }
            LastRuntimeRequest::ExecutorTunnel(r) => r.workspaces.first().map(|w| w.path.clone()),
        }
    }
}

struct RunningDaemon {
    generation: u64,
    runtime_mode: DaemonRuntimeMode,
    device_role: DeviceRole,
    remote_exec_enabled: bool,
    child: Child,
    pid: u32,
    bind_addr: Option<SocketAddr>,
    workspace_root: Option<PathBuf>,
    safe_mode: bool,
    last_request: LastRuntimeRequest,
    astral_ipc: Option<AstralIpcServerHandle>,
    #[cfg(windows)]
    _job_handle: WindowsJobGuard,
}

impl Drop for RunningDaemon {
    fn drop(&mut self) {
        #[cfg(unix)]
        unsafe {
            libc::kill(-(self.pid as libc::pid_t), libc::SIGTERM);
        }
    }
}

#[cfg(windows)]
struct WindowsJobGuard(windows_sys::Win32::Foundation::HANDLE);

#[cfg(windows)]
unsafe impl Send for WindowsJobGuard {}

#[cfg(windows)]
impl Drop for WindowsJobGuard {
    fn drop(&mut self) {
        if !self.0.is_null() {
            unsafe {
                windows_sys::Win32::Foundation::CloseHandle(self.0);
            }
        }
    }
}

struct SupervisorInner {
    running: Option<RunningDaemon>,
    watcher: Option<JoinHandle<()>>,
    runtime_handle: Option<tokio::runtime::Handle>,
    last_request: Option<LastRuntimeRequest>,
    backoff: CrashBackoffTracker,
    safe_mode_required: bool,
    restart_pending: bool,
    grace_timeout: Duration,
}

#[cfg(unix)]
struct InheritedBootstrapPipe {
    read_fd: std::os::unix::io::RawFd,
}

#[cfg(unix)]
impl InheritedBootstrapPipe {
    fn create(payload: &[u8]) -> Result<Self, DesktopError> {
        let mut fds = [0i32; 2];
        if unsafe { libc::pipe(fds.as_mut_ptr()) } != 0 {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to create astral ipc bootstrap pipe",
            ));
        }
        let read_fd = fds[0];
        let write_fd = fds[1];
        if unsafe { libc::fcntl(read_fd, libc::F_SETFD, libc::FD_CLOEXEC) } != 0
            || unsafe { libc::fcntl(write_fd, libc::F_SETFD, libc::FD_CLOEXEC) } != 0
        {
            unsafe {
                libc::close(read_fd);
                libc::close(write_fd);
            }
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to configure CLOEXEC on astral ipc bootstrap pipe",
            ));
        }
        let mut written = 0usize;
        while written < payload.len() {
            let n = unsafe {
                libc::write(
                    write_fd,
                    payload[written..].as_ptr().cast::<libc::c_void>(),
                    payload.len() - written,
                )
            };
            if n < 0 {
                if std::io::Error::last_os_error().kind() == std::io::ErrorKind::Interrupted {
                    continue;
                }
                unsafe {
                    libc::close(read_fd);
                    libc::close(write_fd);
                }
                return Err(DesktopError::new(
                    ErrorCode::DaemonFailed,
                    "failed to write astral ipc bootstrap payload",
                ));
            }
            if n == 0 {
                unsafe {
                    libc::close(read_fd);
                    libc::close(write_fd);
                }
                return Err(DesktopError::new(
                    ErrorCode::DaemonFailed,
                    "short write on astral ipc bootstrap pipe",
                ));
            }
            written += n as usize;
        }
        unsafe {
            libc::close(write_fd);
        }
        Ok(Self { read_fd })
    }

    fn child_fd_arg(&self) -> i64 {
        i64::from(self.read_fd)
    }
}

#[cfg(unix)]
impl Drop for InheritedBootstrapPipe {
    fn drop(&mut self) {
        if self.read_fd >= 0 {
            unsafe {
                libc::close(self.read_fd);
            }
            self.read_fd = -1;
        }
    }
}

#[cfg(windows)]
struct InheritedBootstrapPipe {
    read_handle: windows_sys::Win32::Foundation::HANDLE,
}

#[cfg(windows)]
unsafe impl Send for InheritedBootstrapPipe {}

#[cfg(windows)]
impl InheritedBootstrapPipe {
    fn create(payload: &[u8]) -> Result<Self, DesktopError> {
        use windows_sys::Win32::Foundation::{
            CloseHandle, SetHandleInformation, HANDLE, HANDLE_FLAG_INHERIT,
        };
        use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
        use windows_sys::Win32::Storage::FileSystem::WriteFile;
        use windows_sys::Win32::System::Pipes::CreatePipe;

        let mut read_handle: HANDLE = std::ptr::null_mut();
        let mut write_handle: HANDLE = std::ptr::null_mut();
        let sa = SECURITY_ATTRIBUTES {
            nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: std::ptr::null_mut(),
            bInheritHandle: 1,
        };
        if unsafe { CreatePipe(&mut read_handle, &mut write_handle, &sa, 4096) } == 0 {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to create Windows astral ipc bootstrap pipe",
            ));
        }
        if unsafe { SetHandleInformation(write_handle, HANDLE_FLAG_INHERIT, 0) } == 0 {
            unsafe {
                CloseHandle(read_handle);
                CloseHandle(write_handle);
            }
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to configure Windows bootstrap pipe inheritance",
            ));
        }
        let mut written: u32 = 0;
        let ok = unsafe {
            WriteFile(
                write_handle,
                payload.as_ptr(),
                payload.len() as u32,
                &mut written,
                std::ptr::null_mut(),
            )
        };
        unsafe {
            CloseHandle(write_handle);
        }
        if ok == 0 || written as usize != payload.len() {
            unsafe {
                CloseHandle(read_handle);
            }
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to write Windows astral ipc bootstrap payload",
            ));
        }
        Ok(Self { read_handle })
    }

    fn child_fd_arg(&self) -> i64 {
        self.read_handle as isize as i64
    }
}

#[cfg(windows)]
impl Drop for InheritedBootstrapPipe {
    fn drop(&mut self) {
        if !self.read_handle.is_null() {
            unsafe {
                windows_sys::Win32::Foundation::CloseHandle(self.read_handle);
            }
            self.read_handle = std::ptr::null_mut();
        }
    }
}

#[derive(Clone)]
pub struct DaemonSupervisor {
    inner: Arc<Mutex<SupervisorInner>>,
    next_gen: Arc<AtomicU64>,
    astral_runtime: Option<Arc<AstralRuntime<dyn AstralOsDriver>>>,
    astral_overlay_cb: Option<OverlayCallback>,
}

impl Default for DaemonSupervisor {
    fn default() -> Self {
        Self::new(DEFAULT_GRACEFUL_STOP_TIMEOUT)
    }
}

impl DaemonSupervisor {
    pub fn new(grace_timeout: Duration) -> Self {
        Self {
            inner: Arc::new(Mutex::new(SupervisorInner {
                running: None,
                watcher: None,
                runtime_handle: None,
                last_request: None,
                backoff: CrashBackoffTracker::new(),
                safe_mode_required: false,
                restart_pending: false,
                grace_timeout,
            })),
            next_gen: Arc::new(AtomicU64::new(1)),
            astral_runtime: None,
            astral_overlay_cb: None,
        }
    }

    pub fn with_astral(
        grace_timeout: Duration,
        runtime: Arc<AstralRuntime<dyn AstralOsDriver>>,
        overlay_cb: Option<OverlayCallback>,
    ) -> Self {
        Self {
            inner: Arc::new(Mutex::new(SupervisorInner {
                running: None,
                watcher: None,
                runtime_handle: None,
                last_request: None,
                backoff: CrashBackoffTracker::new(),
                safe_mode_required: false,
                restart_pending: false,
                grace_timeout,
            })),
            next_gen: Arc::new(AtomicU64::new(1)),
            astral_runtime: Some(runtime),
            astral_overlay_cb: overlay_cb,
        }
    }

    pub fn publish_astral_overlay_action(&self, event: OverlayUserActionEvent) {
        if let Ok(guard) = self.inner.lock() {
            if let Some(ref running) = guard.running {
                if let Some(ref ipc) = running.astral_ipc {
                    ipc.publish_overlay_user_action(event);
                }
            }
        }
    }

    fn prepare_astral_ipc_bootstrap(
        &self,
    ) -> Result<Option<(AstralIpcServerHandle, InheritedBootstrapPipe)>, DesktopError> {
        let Some(ref runtime) = self.astral_runtime else {
            return Ok(None);
        };
        let suffix = hex::encode(rand::random::<[u8; 8]>());
        let token = Zeroizing::new(hex::encode(rand::random::<[u8; 32]>()));
        let endpoint = default_ipc_endpoint(&suffix);
        let handle = start_ipc_server(
            endpoint,
            token,
            Arc::clone(runtime),
            self.astral_overlay_cb.clone(),
            PeerPidPolicy::BoundChild,
        )
        .map_err(|err| DesktopError::new(ErrorCode::DaemonFailed, err.message()))?;
        let payload = handle
            .bootstrap_json()
            .map_err(|err| DesktopError::new(ErrorCode::DaemonFailed, err.message()))?;
        let pipe = InheritedBootstrapPipe::create(payload.as_bytes())?;
        Ok(Some((handle, pipe)))
    }

    pub fn compile_time_sidecar_sha256() -> Option<&'static str> {
        option_env!("AURA_SIDECAR_SHA256")
    }

    pub async fn start(&self, mut req: DaemonStartRequest) -> Result<DaemonStatus, DesktopError> {
        {
            let guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            if guard.safe_mode_required && !req.safe_mode {
                return Err(DesktopError::new(
                    ErrorCode::DaemonSafeModeRequired,
                    "crash loop threshold reached; restart with --safe-mode required",
                ));
            }
        }

        if let Some(ref mesh) = req.hybrid_mesh {
            mesh.validate_standby()?;
        }

        verify_sidecar_sha256(&req.sidecar_path, &req.expected_sha256)?;
        validate_loopback_bind_address(&req.bind_address)?;
        self.stop().await?;
        let (bind_addr, _) = resolve_or_rebind_loopback_port(&req.bind_address)?;
        req.bind_address = bind_addr.to_string();
        ensure_private_dir(&req.profile_dir)?;
        ensure_private_dir(&req.profile_dir.join("data"))?;
        let mesh = req.hybrid_mesh.as_ref();
        let envs = build_sidecar_server_env(&req.profile_dir, bind_addr, mesh)?;

        let astral_boot = self.prepare_astral_ipc_bootstrap()?;
        let mut cmd = Command::new(&req.sidecar_path);
        configure_server_cmd(&mut cmd, &envs, req.safe_mode, None, None);
        #[cfg(unix)]
        let child_ipc_fd: Option<libc::c_int> = astral_boot
            .as_ref()
            .map(|(_, pipe)| pipe.read_fd as libc::c_int);
        if let Some((_, ref pipe)) = astral_boot {
            cmd.arg(format!("--astral-ipc-fd={}", pipe.child_fd_arg()));
        }
        cmd.kill_on_drop(true);

        #[cfg(unix)]
        unsafe {
            cmd.pre_exec(move || {
                if let Some(fd) = child_ipc_fd {
                    if libc::fcntl(fd, libc::F_SETFD, 0) != 0 {
                        return Err(std::io::Error::last_os_error());
                    }
                }
                if libc::setpgid(0, 0) != 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }

        let child = cmd.spawn().map_err(|_| {
            DesktopError::new(ErrorCode::DaemonFailed, "failed to spawn local sidecar")
        })?;
        let astral_ipc = match astral_boot {
            Some((handle, pipe)) => {
                drop(pipe);
                Some(handle)
            }
            None => None,
        };
        let pid = child.id().ok_or_else(|| {
            DesktopError::new(ErrorCode::DaemonFailed, "spawned sidecar has no pid")
        })?;
        if let Some(ref handle) = astral_ipc {
            handle.bind_expected_pid(pid);
        }

        #[cfg(windows)]
        let job_guard = assign_windows_job_object(pid)?;

        let generation = self.next_gen.fetch_add(1, Ordering::Relaxed);
        let device_role = if req.hybrid_mesh.is_some() {
            DeviceRole::StandaloneMesh
        } else {
            DeviceRole::Companion
        };
        let runtime_handle = tokio::runtime::Handle::try_current().ok();
        let status = {
            let mut guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            if req.safe_mode {
                guard.safe_mode_required = false;
                guard.backoff.reset();
            }
            let tracked = LastRuntimeRequest::LocalServer(req.clone());
            guard.runtime_handle = runtime_handle;
            guard.last_request = Some(tracked.clone());
            guard.running = Some(RunningDaemon {
                generation,
                runtime_mode: DaemonRuntimeMode::LocalServer,
                device_role,
                remote_exec_enabled: false,
                child,
                pid,
                bind_addr: Some(bind_addr),
                workspace_root: Some(req.workspace_root),
                safe_mode: req.safe_mode,
                last_request: tracked,
                astral_ipc,
                #[cfg(windows)]
                _job_handle: job_guard,
            });
            build_status(&guard)
        };

        self.spawn_exit_watcher(generation);
        Ok(status)
    }

    pub async fn start_standalone_mesh(
        &self,
        mut req: StandaloneMeshStartRequest,
    ) -> Result<DaemonStatus, DesktopError> {
        {
            let guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            if guard.safe_mode_required && !req.safe_mode {
                return Err(DesktopError::new(
                    ErrorCode::DaemonSafeModeRequired,
                    "crash loop threshold reached; restart with --safe-mode required",
                ));
            }
        }

        req.hybrid_mesh.validate_standby()?;
        verify_sidecar_sha256(&req.sidecar_path, &req.expected_sha256)?;
        validate_loopback_bind_address(&req.bind_address)?;
        self.stop().await?;
        let (bind_addr, _) = resolve_or_rebind_loopback_port(&req.bind_address)?;
        req.bind_address = bind_addr.to_string();
        ensure_private_dir(&req.profile_dir)?;
        ensure_private_dir(&req.profile_dir.join("data"))?;
        let mesh = Some(&req.hybrid_mesh);
        let envs = build_sidecar_server_env(&req.profile_dir, bind_addr, mesh)?;
        let (node_config_path, node_credentials_path) = if req.remote_exec_enabled {
            let cfg_path = write_standalone_node_config(&req.profile_dir, &req.workspaces)?;
            let creds_path = match req.node_credentials.as_ref() {
                Some(creds) => Some(write_node_credentials_json(&req.profile_dir, creds)?),
                None => {
                    remove_profile_node_credentials(&req.profile_dir);
                    None
                }
            };
            (Some(cfg_path), creds_path)
        } else {
            let stale = req.profile_dir.join(NODE_CONFIG_FILENAME);
            if stale.exists() {
                let _ = fs::remove_file(&stale);
            }
            remove_profile_node_credentials(&req.profile_dir);
            (None, None)
        };

        let astral_boot = self.prepare_astral_ipc_bootstrap()?;
        let mut cmd = Command::new(&req.sidecar_path);
        configure_server_cmd(
            &mut cmd,
            &envs,
            req.safe_mode,
            node_config_path.as_deref(),
            node_credentials_path.as_deref(),
        );
        #[cfg(unix)]
        let child_ipc_fd: Option<libc::c_int> = astral_boot
            .as_ref()
            .map(|(_, pipe)| pipe.read_fd as libc::c_int);
        if let Some((_, ref pipe)) = astral_boot {
            cmd.arg(format!("--astral-ipc-fd={}", pipe.child_fd_arg()));
        }
        cmd.kill_on_drop(true);

        #[cfg(unix)]
        unsafe {
            cmd.pre_exec(move || {
                if let Some(fd) = child_ipc_fd {
                    if libc::fcntl(fd, libc::F_SETFD, 0) != 0 {
                        return Err(std::io::Error::last_os_error());
                    }
                }
                if libc::setpgid(0, 0) != 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }

        let child = cmd.spawn().map_err(|_| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to spawn standalone sidecar",
            )
        })?;
        let astral_ipc = match astral_boot {
            Some((handle, pipe)) => {
                drop(pipe);
                Some(handle)
            }
            None => None,
        };
        let pid = child.id().ok_or_else(|| {
            DesktopError::new(ErrorCode::DaemonFailed, "spawned sidecar has no pid")
        })?;
        if let Some(ref handle) = astral_ipc {
            handle.bind_expected_pid(pid);
        }

        #[cfg(windows)]
        let job_guard = assign_windows_job_object(pid)?;

        let generation = self.next_gen.fetch_add(1, Ordering::Relaxed);
        let runtime_handle = tokio::runtime::Handle::try_current().ok();
        let tracked = LastRuntimeRequest::StandaloneMesh(req.clone());
        let status = {
            let mut guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            if req.safe_mode {
                guard.safe_mode_required = false;
                guard.backoff.reset();
            }
            guard.runtime_handle = runtime_handle;
            guard.last_request = Some(tracked.clone());
            guard.running = Some(RunningDaemon {
                generation,
                runtime_mode: DaemonRuntimeMode::LocalServer,
                device_role: DeviceRole::StandaloneMesh,
                remote_exec_enabled: req.remote_exec_enabled,
                child,
                pid,
                bind_addr: Some(bind_addr),
                workspace_root: Some(req.workspace_root),
                safe_mode: req.safe_mode,
                last_request: tracked,
                astral_ipc,
                #[cfg(windows)]
                _job_handle: job_guard,
            });
            build_status(&guard)
        };

        self.spawn_exit_watcher(generation);
        Ok(status)
    }

    pub async fn start_executor_tunnel(
        &self,
        req: ExecutorTunnelStartRequest,
    ) -> Result<DaemonStatus, DesktopError> {
        verify_sidecar_sha256(&req.sidecar_path, &req.expected_sha256)?;
        let config_path = write_executor_node_config(
            &req.profile_dir,
            &req.primary_station_url,
            &req.workspaces,
        )?;
        let creds_path = write_node_credentials_json(&req.profile_dir, &req.node_credentials)?;

        self.stop().await?;

        let mut cmd = Command::new(&req.sidecar_path);
        cmd.arg("node")
            .arg("run")
            .arg("--role")
            .arg("executor")
            .arg("--config")
            .arg(&config_path)
            .arg("--credentials")
            .arg(&creds_path);
        cmd.env("AURA_NODE_CONFIG_PATH", &config_path);
        cmd.env("AURA_NODE_CREDENTIALS_PATH", &creds_path);
        cmd.kill_on_drop(true);

        #[cfg(unix)]
        unsafe {
            cmd.pre_exec(|| {
                if libc::setpgid(0, 0) != 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }

        let child = cmd.spawn().map_err(|_| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to spawn outbound executor node tunnel",
            )
        })?;
        let pid = child.id().ok_or_else(|| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "spawned executor tunnel process has no pid",
            )
        })?;

        #[cfg(windows)]
        let job_guard = assign_windows_job_object(pid)?;

        let generation = self.next_gen.fetch_add(1, Ordering::Relaxed);
        let runtime_handle = tokio::runtime::Handle::try_current().ok();
        let tracked = LastRuntimeRequest::ExecutorTunnel(req.clone());
        let status = {
            let mut guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            guard.runtime_handle = runtime_handle;
            guard.last_request = Some(tracked.clone());
            guard.running = Some(RunningDaemon {
                generation,
                runtime_mode: DaemonRuntimeMode::ExecutorTunnel,
                device_role: DeviceRole::ExecutorNode,
                remote_exec_enabled: true,
                child,
                pid,
                bind_addr: None,
                workspace_root: req.workspaces.first().map(|w| PathBuf::from(&w.path)),
                safe_mode: false,
                last_request: tracked,
                astral_ipc: None,
                #[cfg(windows)]
                _job_handle: job_guard,
            });
            build_status(&guard)
        };

        self.spawn_exit_watcher(generation);
        Ok(status)
    }

    async fn restart_from_last(&self, req: LastRuntimeRequest) {
        match req {
            LastRuntimeRequest::LocalServer(r) => {
                let _ = self.start(r).await;
            }
            LastRuntimeRequest::StandaloneMesh(r) => {
                let _ = self.start_standalone_mesh(r).await;
            }
            LastRuntimeRequest::ExecutorTunnel(r) => {
                let _ = self.start_executor_tunnel(r).await;
            }
        }
    }

    fn spawn_exit_watcher(&self, watched_gen: u64) {
        enum WatcherAction {
            Restart {
                delay: Duration,
                req: Box<LastRuntimeRequest>,
                old_ipc: Option<AstralIpcServerHandle>,
            },
            StopSafeMode {
                old_ipc: Option<AstralIpcServerHandle>,
            },
        }

        let supervisor = self.clone();
        let handle = tokio::spawn(async move {
            loop {
                tokio::time::sleep(WATCHER_POLL_INTERVAL).await;
                let action: Option<WatcherAction> = {
                    let Ok(mut guard) = supervisor.inner.lock() else {
                        return;
                    };
                    let Some(ref mut proc) = guard.running else {
                        return;
                    };
                    if proc.generation != watched_gen {
                        return;
                    }
                    match proc.child.try_wait() {
                        Ok(Some(exit_status)) => {
                            let req = proc.last_request.clone();
                            let old_ipc = proc.astral_ipc.take();
                            guard.running = None;
                            guard.watcher = None;
                            if exit_status.code() == Some(EXIT_CODE_RESTART_REQUESTED) {
                                guard.restart_pending = true;
                                Some(WatcherAction::Restart {
                                    delay: Duration::ZERO,
                                    req: Box::new(req),
                                    old_ipc,
                                })
                            } else {
                                match guard.backoff.record_crash(Instant::now()) {
                                    BackoffDecision::RestartAfter(delay) => {
                                        guard.restart_pending = true;
                                        Some(WatcherAction::Restart {
                                            delay,
                                            req: Box::new(req),
                                            old_ipc,
                                        })
                                    }
                                    BackoffDecision::RequireSafeMode => {
                                        guard.safe_mode_required = true;
                                        guard.restart_pending = false;
                                        Some(WatcherAction::StopSafeMode { old_ipc })
                                    }
                                }
                            }
                        }
                        Ok(None) => None,
                        Err(_) => return,
                    }
                };
                match action {
                    Some(WatcherAction::StopSafeMode { old_ipc }) => {
                        if let Some(ipc) = old_ipc {
                            ipc.shutdown().await;
                        }
                        return;
                    }
                    Some(WatcherAction::Restart {
                        delay,
                        req,
                        old_ipc,
                    }) => {
                        if let Some(ipc) = old_ipc {
                            ipc.shutdown().await;
                        }
                        if !delay.is_zero() {
                            tokio::time::sleep(delay).await;
                        }
                        let should_restart = supervisor
                            .inner
                            .lock()
                            .map(|mut g| {
                                let ok = g.running.is_none()
                                    && !g.safe_mode_required
                                    && g.restart_pending;
                                g.restart_pending = false;
                                ok
                            })
                            .unwrap_or(false);
                        if should_restart {
                            supervisor.restart_from_last(*req).await;
                        }
                        return;
                    }
                    None => {}
                }
            }
        });
        if let Ok(mut guard) = self.inner.lock() {
            if let Some(prev) = guard.watcher.replace(handle) {
                prev.abort();
            }
        }
    }

    pub async fn stop(&self) -> Result<DaemonStatus, DesktopError> {
        let (running, watcher, grace) = {
            let mut guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            guard.restart_pending = false;
            guard.runtime_handle = None;
            (
                guard.running.take(),
                guard.watcher.take(),
                guard.grace_timeout,
            )
        };
        if let Some(handle) = watcher {
            handle.abort();
        }
        if let Some(mut proc) = running {
            terminate_process_group(&mut proc.child, proc.pid, grace).await;
            if let Some(ipc) = proc.astral_ipc.take() {
                ipc.shutdown().await;
            }
        }
        self.status()
    }

    pub async fn restart_safe_mode(&self) -> Result<DaemonStatus, DesktopError> {
        let last = {
            let guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            guard
                .running
                .as_ref()
                .map(|r| r.last_request.clone())
                .or_else(|| guard.last_request.clone())
                .ok_or_else(|| {
                    DesktopError::new(
                        ErrorCode::DaemonFailed,
                        "no previous daemon configuration available for safe-mode restart",
                    )
                })?
        };
        match last {
            LastRuntimeRequest::LocalServer(mut req) => {
                req.safe_mode = true;
                self.start(req).await
            }
            LastRuntimeRequest::StandaloneMesh(mut req) => {
                req.safe_mode = true;
                self.start_standalone_mesh(req).await
            }
            LastRuntimeRequest::ExecutorTunnel(_) => Err(DesktopError::invalid_argument(
                "executor_node role runs outbound tunnel only and cannot restart local aura server",
            )),
        }
    }

    pub async fn switch_workspace_root(
        &self,
        new_root: PathBuf,
    ) -> Result<DaemonStatus, DesktopError> {
        let last = {
            let guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            guard
                .running
                .as_ref()
                .map(|r| r.last_request.clone())
                .or_else(|| guard.last_request.clone())
                .ok_or_else(|| {
                    DesktopError::new(
                        ErrorCode::DaemonFailed,
                        "daemon must be configured before switching workspace root",
                    )
                })?
        };
        match last {
            LastRuntimeRequest::LocalServer(mut req) => {
                req.workspace_root = new_root;
                self.start(req).await
            }
            LastRuntimeRequest::StandaloneMesh(mut req) => {
                req.workspace_root = new_root;
                self.start_standalone_mesh(req).await
            }
            LastRuntimeRequest::ExecutorTunnel(_) => Err(DesktopError::invalid_argument(
                "executor_node role uses workspace allowlists and does not support local server workspace switching",
            )),
        }
    }

    pub fn record_crash_at(&self, now: Instant) -> Result<BackoffDecision, DesktopError> {
        let mut guard = self.inner.lock().map_err(|_| {
            DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
        })?;
        guard.running = None;
        let decision = guard.backoff.record_crash(now);
        if decision == BackoffDecision::RequireSafeMode {
            guard.safe_mode_required = true;
        }
        Ok(decision)
    }

    pub fn active_local_setup_context(&self) -> Result<LocalSetupContext, DesktopError> {
        let guard = self.inner.lock().map_err(|_| {
            DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
        })?;
        let running = guard.running.as_ref().ok_or_else(|| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "local daemon must be running before local setup",
            )
        })?;
        let bind_addr = running.bind_addr.ok_or_else(|| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "local daemon has no loopback bind address",
            )
        })?;
        match &running.last_request {
            LastRuntimeRequest::LocalServer(req) => Ok(LocalSetupContext {
                sidecar_path: req.sidecar_path.clone(),
                expected_sha256: req.expected_sha256.clone(),
                profile_dir: req.profile_dir.clone(),
                bind_addr,
                hybrid_mesh: req.hybrid_mesh.clone(),
            }),
            LastRuntimeRequest::StandaloneMesh(req) => Ok(LocalSetupContext {
                sidecar_path: req.sidecar_path.clone(),
                expected_sha256: req.expected_sha256.clone(),
                profile_dir: req.profile_dir.clone(),
                bind_addr,
                hybrid_mesh: Some(req.hybrid_mesh.clone()),
            }),
            LastRuntimeRequest::ExecutorTunnel(_) => Err(DesktopError::invalid_argument(
                "executor_node tunnel does not run a local setup server",
            )),
        }
    }

    pub fn status(&self) -> Result<DaemonStatus, DesktopError> {
        struct PendingExitWork {
            restart: Option<(Duration, Box<LastRuntimeRequest>)>,
            old_ipc: Option<AstralIpcServerHandle>,
            prev_watcher: Option<JoinHandle<()>>,
            rt: tokio::runtime::Handle,
        }

        let mut exit_work: Option<PendingExitWork> = None;
        let status = {
            let mut guard = self.inner.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "daemon supervisor lock poisoned")
            })?;
            let rt_handle = tokio::runtime::Handle::try_current()
                .ok()
                .or_else(|| guard.runtime_handle.clone());
            if let Some(ref mut proc) = guard.running {
                if let Some(rt) = rt_handle {
                    if let Ok(Some(exit_status)) = proc.child.try_wait() {
                        let req = proc.last_request.clone();
                        let old_ipc = proc.astral_ipc.take();
                        let prev_watcher = guard.watcher.take();
                        guard.running = None;
                        if exit_status.code() == Some(EXIT_CODE_RESTART_REQUESTED) {
                            guard.restart_pending = true;
                            exit_work = Some(PendingExitWork {
                                restart: Some((Duration::ZERO, Box::new(req))),
                                old_ipc,
                                prev_watcher,
                                rt,
                            });
                        } else {
                            match guard.backoff.record_crash(Instant::now()) {
                                BackoffDecision::RestartAfter(delay) => {
                                    guard.restart_pending = true;
                                    exit_work = Some(PendingExitWork {
                                        restart: Some((delay, Box::new(req))),
                                        old_ipc,
                                        prev_watcher,
                                        rt,
                                    });
                                }
                                BackoffDecision::RequireSafeMode => {
                                    guard.safe_mode_required = true;
                                    guard.restart_pending = false;
                                    exit_work = Some(PendingExitWork {
                                        restart: None,
                                        old_ipc,
                                        prev_watcher,
                                        rt,
                                    });
                                }
                            }
                        }
                    }
                }
            }
            build_status(&guard)
        };
        if let Some(PendingExitWork {
            restart,
            old_ipc,
            prev_watcher,
            rt,
        }) = exit_work
        {
            if let Some(handle) = prev_watcher {
                handle.abort();
            }
            let supervisor = self.clone();
            rt.spawn(async move {
                if let Some(ipc) = old_ipc {
                    ipc.shutdown().await;
                }
                if let Some((delay, req)) = restart {
                    if !delay.is_zero() {
                        tokio::time::sleep(delay).await;
                    }
                    let should_restart = supervisor
                        .inner
                        .lock()
                        .map(|mut g| {
                            let ok =
                                g.running.is_none() && !g.safe_mode_required && g.restart_pending;
                            g.restart_pending = false;
                            ok
                        })
                        .unwrap_or(false);
                    if should_restart {
                        supervisor.restart_from_last(*req).await;
                    }
                }
            });
        }
        Ok(status)
    }
}

fn build_status(inner: &SupervisorInner) -> DaemonStatus {
    let crashes = inner.backoff.crash_count_in_window(Instant::now());
    match &inner.running {
        Some(proc) => DaemonStatus {
            state: if proc.safe_mode {
                DaemonLifecycleState::SafeMode
            } else {
                DaemonLifecycleState::Running
            },
            runtime_mode: proc.runtime_mode,
            device_role: proc.device_role,
            local_server_running: proc.runtime_mode == DaemonRuntimeMode::LocalServer,
            remote_exec_enabled: proc.remote_exec_enabled,
            pid: Some(proc.pid),
            bind_address: proc.bind_addr.map(|a| a.to_string()),
            workspace_root: proc
                .workspace_root
                .as_ref()
                .map(|w| w.to_string_lossy().into_owned()),
            safe_mode: proc.safe_mode,
            crashes_in_window: crashes,
            containment: honest_containment_profile(),
        },
        None => DaemonStatus {
            state: if inner.safe_mode_required {
                DaemonLifecycleState::SafeModeRequired
            } else {
                DaemonLifecycleState::Stopped
            },
            runtime_mode: DaemonRuntimeMode::None,
            device_role: DeviceRole::Companion,
            local_server_running: false,
            remote_exec_enabled: false,
            pid: None,
            bind_address: None,
            workspace_root: inner
                .last_request
                .as_ref()
                .and_then(LastRuntimeRequest::workspace_root),
            safe_mode: false,
            crashes_in_window: crashes,
            containment: honest_containment_profile(),
        },
    }
}

async fn terminate_process_group(child: &mut Child, pid: u32, grace: Duration) {
    #[cfg(unix)]
    {
        let pgid = -(pid as libc::pid_t);
        unsafe {
            libc::kill(pgid, libc::SIGTERM);
        }
        let exited = tokio::time::timeout(grace, child.wait()).await;
        if exited.is_err() {
            unsafe {
                libc::kill(pgid, libc::SIGKILL);
            }
            let _ = child.wait().await;
        }
    }
    #[cfg(not(unix))]
    {
        let _ = (pid, grace);
        let _ = child.kill().await;
        let _ = child.wait().await;
    }
}

#[cfg(windows)]
fn assign_windows_job_object(pid: u32) -> Result<WindowsJobGuard, DesktopError> {
    use windows_sys::Win32::System::JobObjects::{
        AssignProcessToJobObject, CreateJobObjectW, JobObjectExtendedLimitInformation,
        SetInformationJobObject, JOBOBJECT_EXTENDED_LIMIT_INFORMATION,
        JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
    };
    use windows_sys::Win32::System::Threading::{
        OpenProcess, PROCESS_SET_QUOTA, PROCESS_TERMINATE,
    };

    unsafe {
        let job = CreateJobObjectW(std::ptr::null(), std::ptr::null());
        if job.is_null() {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to create Windows Job Object",
            ));
        }
        let guard = WindowsJobGuard(job);
        let mut info: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = std::mem::zeroed();
        info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        let ok = SetInformationJobObject(
            job,
            JobObjectExtendedLimitInformation,
            &info as *const _ as *const std::ffi::c_void,
            std::mem::size_of::<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>() as u32,
        );
        if ok == 0 {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to configure Windows Job Object",
            ));
        }
        let proc_handle = OpenProcess(PROCESS_SET_QUOTA | PROCESS_TERMINATE, 0, pid);
        if proc_handle.is_null() {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to open child process for Job Object assignment",
            ));
        }
        let assigned = AssignProcessToJobObject(job, proc_handle);
        windows_sys::Win32::Foundation::CloseHandle(proc_handle);
        if assigned == 0 {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to assign child process to Windows Job Object",
            ));
        }
        Ok(guard)
    }
}

#[derive(Debug, Clone)]
pub struct LocalSetupContext {
    pub sidecar_path: PathBuf,
    pub expected_sha256: String,
    pub profile_dir: PathBuf,
    pub bind_addr: SocketAddr,
    pub hybrid_mesh: Option<HybridMeshConfig>,
}

#[derive(Debug, Deserialize)]
struct SetupLinkCliResponse {
    #[serde(default)]
    url: String,
    #[serde(default)]
    deep_link: String,
}

fn extract_setup_token_from_uri(raw: &str) -> Option<String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return None;
    }
    let parsed = url::Url::parse(trimmed).ok()?;
    for (key, value) in parsed.query_pairs() {
        if key == "token" && !value.trim().is_empty() {
            return Some(value.trim().to_string());
        }
    }
    None
}

pub async fn wait_for_loopback_setup_status(
    bind_addr: SocketAddr,
    timeout: Duration,
) -> Result<(), DesktopError> {
    if bind_addr.ip() != IpAddr::V4(Ipv4Addr::LOCALHOST) {
        return Err(DesktopError::invalid_argument(
            "local setup wait is permitted strictly over 127.0.0.1 loopback",
        ));
    }
    let client = Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(2))
        .build()
        .map_err(|_| {
            DesktopError::new(ErrorCode::Internal, "failed to create setup wait client")
        })?;
    let url = format!("http://{bind_addr}/v1/app/setup/status");
    let deadline = Instant::now() + timeout;
    loop {
        if let Ok(resp) = client.get(&url).send().await {
            if resp.status().is_success() {
                return Ok(());
            }
            if resp.status().as_u16() == 410 {
                return Err(DesktopError::new(
                    ErrorCode::TransportFailed,
                    "local daemon is already claimed",
                ));
            }
        }
        if Instant::now() >= deadline {
            return Err(DesktopError::new(
                ErrorCode::DaemonFailed,
                "local daemon did not become ready for setup in time",
            ));
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
}

pub async fn fetch_local_setup_token_from_sidecar(
    ctx: &LocalSetupContext,
) -> Result<Zeroizing<String>, DesktopError> {
    verify_sidecar_sha256(&ctx.sidecar_path, &ctx.expected_sha256)?;
    let envs = build_sidecar_server_env(&ctx.profile_dir, ctx.bind_addr, ctx.hybrid_mesh.as_ref())?;
    let mut cmd = Command::new(&ctx.sidecar_path);
    cmd.args(["setup", "link", "--json"]);
    for key in SIDECAR_REMOVED_ENV_VARS {
        cmd.env_remove(key);
    }
    for (key, value) in &envs {
        cmd.env(key, value);
    }
    cmd.kill_on_drop(true);
    let output = tokio::time::timeout(Duration::from_secs(15), cmd.output())
        .await
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "bundled aura setup link command timed out",
            )
        })?
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "failed to run bundled aura setup link command",
            )
        })?;
    if !output.status.success() {
        return Err(DesktopError::new(
            ErrorCode::DaemonFailed,
            "bundled aura setup link command failed",
        ));
    }
    if output.stdout.len() > MAX_CONTROL_JSON_BYTES {
        return Err(DesktopError::new(
            ErrorCode::DaemonFailed,
            "setup link output exceeded maximum size",
        ));
    }
    let parsed: SetupLinkCliResponse = serde_json::from_slice(&output.stdout).map_err(|_| {
        DesktopError::new(
            ErrorCode::DaemonFailed,
            "malformed JSON from bundled aura setup link",
        )
    })?;
    let token = extract_setup_token_from_uri(&parsed.url)
        .or_else(|| extract_setup_token_from_uri(&parsed.deep_link))
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::DaemonFailed,
                "setup link output did not contain a setup token",
            )
        })?;
    Ok(Zeroizing::new(token))
}

pub async fn perform_local_setup(
    ctx: &LocalSetupContext,
    profile_id: &str,
    device_name: &str,
    keychain: &KeychainService,
    wait_timeout: Duration,
) -> Result<SetupClaimResult, DesktopError> {
    wait_for_loopback_setup_status(ctx.bind_addr, wait_timeout).await?;
    let token = fetch_local_setup_token_from_sidecar(ctx).await?;
    perform_loopback_setup_claim(
        ctx.bind_addr,
        profile_id,
        token.as_str(),
        device_name,
        keychain,
    )
    .await
}

pub async fn perform_loopback_setup_claim(
    bind_addr: SocketAddr,
    profile_id: &str,
    setup_token: &str,
    device_name: &str,
    keychain: &KeychainService,
) -> Result<SetupClaimResult, DesktopError> {
    if bind_addr.ip() != IpAddr::V4(Ipv4Addr::LOCALHOST) {
        return Err(DesktopError::invalid_argument(
            "setup claim is permitted strictly over 127.0.0.1 loopback",
        ));
    }
    let client = Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(10))
        .build()
        .map_err(|_| {
            DesktopError::new(ErrorCode::Internal, "failed to create setup HTTP client")
        })?;

    let base = format!("http://{bind_addr}");
    let nonce = generate_identity_nonce_hex();
    let id_resp = client
        .get(format!("{base}/v1/app/identity?nonce={nonce}"))
        .send()
        .await
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::TransportFailed,
                "loopback identity proof request failed",
            )
        })?;
    if !id_resp.status().is_success() {
        return Err(DesktopError::new(
            ErrorCode::IdentityMismatch,
            "loopback server identity endpoint rejected request",
        ));
    }
    let id_proof: IdentityProof = read_bounded_json(
        id_resp,
        MAX_CONTROL_JSON_BYTES,
        ErrorCode::IdentityMismatch,
        "malformed loopback server identity response",
    )
    .await?;
    let verified_id = verify_server_identity_proof(&id_proof, &nonce, &base, None)?;

    let status_resp = client
        .get(format!("{base}/v1/app/setup/status"))
        .send()
        .await
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::TransportFailed,
                "loopback setup status request failed",
            )
        })?;
    if !status_resp.status().is_success() {
        return Err(DesktopError::new(
            ErrorCode::TransportFailed,
            "loopback setup is not unclaimed",
        ));
    }
    let status: SetupStatusWire = read_bounded_json(
        status_resp,
        MAX_CONTROL_JSON_BYTES,
        ErrorCode::TransportFailed,
        "malformed setup status response",
    )
    .await?;
    if !status.unclaimed {
        return Err(DesktopError::new(
            ErrorCode::TransportFailed,
            "local daemon is already claimed",
        ));
    }
    if status
        .server_fingerprint
        .to_ascii_lowercase()
        .as_bytes()
        .ct_eq(verified_id.fingerprint.as_bytes())
        .unwrap_u8()
        != 1
    {
        return Err(DesktopError::new(
            ErrorCode::FingerprintMismatch,
            "setup status server fingerprint does not match verified Ed25519 identity",
        ));
    }

    let pubkey_b64 = keychain.generate_or_load_ed25519_pubkey(profile_id)?;
    let caps = ["chat", "approvals", "canvas", "voice", "config_admin"];
    let claim_resp = client
        .post(format!("{base}/v1/app/setup/claim"))
        .json(&SetupClaimWireRequest {
            setup_token,
            device_name,
            platform: desktop_platform_name(),
            public_key_alg: "ed25519",
            public_key_b64: &pubkey_b64,
            requested_capabilities: &caps,
        })
        .send()
        .await
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::TransportFailed,
                "loopback setup claim request failed",
            )
        })?;
    if !claim_resp.status().is_success() {
        return Err(DesktopError::new(
            ErrorCode::TransportFailed,
            format!(
                "loopback setup claim failed with status {}",
                claim_resp.status().as_u16()
            ),
        ));
    }
    let claimed: SetupClaimWireResponse = read_bounded_json(
        claim_resp,
        MAX_CONTROL_JSON_BYTES,
        ErrorCode::TransportFailed,
        "malformed setup claim response",
    )
    .await?;
    if claimed
        .server_fingerprint
        .to_ascii_lowercase()
        .as_bytes()
        .ct_eq(verified_id.fingerprint.as_bytes())
        .unwrap_u8()
        != 1
    {
        return Err(DesktopError::new(
            ErrorCode::FingerprintMismatch,
            "setup claim server fingerprint mismatch",
        ));
    }

    keychain.store_bearer_token(profile_id, &claimed.credential)?;
    keychain.store_pinned_fingerprint(profile_id, &verified_id.fingerprint)?;
    keychain.store_server_pubkey_b64(profile_id, &verified_id.public_key_ed25519)?;
    keychain.store_device_id(profile_id, &claimed.device_id)?;

    Ok(SetupClaimResult {
        device_id: claimed.device_id,
        owner_id: claimed.owner_id,
        server_fingerprint: verified_id.fingerprint,
        capabilities: claimed.capabilities,
    })
}

#[cfg(test)]
mod tests {
    use std::collections::HashMap;

    use tempfile::tempdir;

    use super::*;

    fn assert_env(map: &HashMap<&str, OsString>, key: &str, want: impl Into<OsString>) {
        assert_eq!(map.get(key), Some(&want.into()));
    }

    #[test]
    fn sidecar_server_env_uses_canonical_aura_vars_without_aura_yaml() {
        let dir = tempdir().unwrap();
        let profile_dir = dir.path().join("profile");
        let url = "https://aura.kirana.dev";
        let mesh = HybridMeshConfig::new_standby(url, "ws-1", "grp-1", false).unwrap();
        let bind_addr: SocketAddr = "127.0.0.1:8285".parse().unwrap();

        let envs = build_sidecar_server_env(&profile_dir, bind_addr, Some(&mesh)).unwrap();
        let map: HashMap<&'static str, OsString> = envs.into_iter().collect();

        let want_listen = "127.0.0.1:8285";
        let want_base = "http://127.0.0.1:8285";
        assert_env(&map, "AURA_STORAGE_PATH", profile_dir.join("data"));
        assert_env(&map, "XDG_CONFIG_HOME", profile_dir.join("config"));
        assert_env(&map, "AURA_CHANNELS_APP_ENABLED", "true");
        assert_env(&map, "AURA_CHANNELS_APP_LISTEN_ADDRESS", want_listen);
        assert_env(&map, "AURA_CHANNELS_APP_PUBLIC_BASE_URL", want_base);
        assert_env(&map, "AURA_UPDATE_MODE", "desktop_sidecar");
        assert_env(&map, "AURA_MESH_ENABLED", "true");
        assert_env(&map, "AURA_MESH_NODE_NAME", "ws-1");
        assert_env(&map, "AURA_MESH_ROLE", "standby");
        assert_env(&map, "AURA_MESH_RELAY_URL", url);
        assert!(!map.contains_key("AURA_CONFIG"));
        assert!(!map.contains_key("AURA_CONFIG_PATH"));
        assert!(!map.contains_key("AURA_LISTEN_ADDRESS"));
        assert!(!map.contains_key("AURA_WORKSPACE_ROOT"));
        assert!(!profile_dir.join("aura.yaml").exists());
    }

    #[test]
    fn standalone_node_config_writes_strict_0600_node_json() {
        let dir = tempdir().unwrap();
        let profile_dir = dir.path().join("profile");
        let ws = dir.path().join("repo");
        fs::create_dir_all(&ws).unwrap();
        let want_ws = ws.canonicalize().unwrap().to_string_lossy().into_owned();

        let entry = WorkspaceAllowlistEntry {
            alias: "repo".to_string(),
            path: ws.to_string_lossy().into_owned(),
            read_only: true,
            label: "Main Repo".to_string(),
        };
        let node_path = write_standalone_node_config(&profile_dir, &[entry]).unwrap();
        let file_name = node_path.file_name().and_then(|n| n.to_str());
        assert_eq!(file_name, Some("node.json"));
        assert!(!profile_dir.join("node.yaml").exists());
        assert!(!profile_dir.join("aura.yaml").exists());

        let raw = fs::read_to_string(&node_path).unwrap();
        let parsed: NodeConfigFile = serde_json::from_str(&raw).unwrap();
        assert_eq!(parsed.role, "standalone");
        assert!(parsed.remote_exec_enabled);
        assert_eq!(
            parsed.capabilities,
            vec![
                "remote.workspace_read".to_string(),
                "remote.workspace_write".to_string(),
                "remote.exec".to_string(),
            ]
        );
        assert_eq!(parsed.workspaces.len(), 1);
        assert_eq!(parsed.workspaces[0].alias, "repo");
        assert_eq!(parsed.workspaces[0].label, "Main Repo");
        assert_eq!(parsed.workspaces[0].root_path, want_ws);
        assert!(parsed.workspaces[0].read_only);

        let value: serde_json::Value = serde_json::from_str(&raw).unwrap();
        assert!(value.get("version").is_none());
        assert!(value.get("primary_station_url").is_none());
        assert!(value.get("sandbox_posture").is_none());
        let ws_val = &value["workspaces"][0];
        assert!(ws_val.get("path").is_none());
        assert_eq!(ws_val["root_path"].as_str(), Some(want_ws.as_str()));

        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = fs::metadata(&node_path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }
    }

    #[test]
    fn executor_node_config_writes_strict_0600_node_json_without_dead_fields() {
        let dir = tempdir().unwrap();
        let profile_dir = dir.path().join("profile");
        let ws = dir.path().join("project");
        fs::create_dir_all(&ws).unwrap();
        let want_ws = ws.canonicalize().unwrap().to_string_lossy().into_owned();

        let entry = WorkspaceAllowlistEntry {
            alias: "proj".to_string(),
            path: ws.to_string_lossy().into_owned(),
            read_only: false,
            label: "Project".to_string(),
        };
        let url = "https://aura.kirana.dev";
        let node_path = write_executor_node_config(&profile_dir, url, &[entry]).unwrap();
        let file_name = node_path.file_name().and_then(|n| n.to_str());
        assert_eq!(file_name, Some("node.json"));
        assert!(!profile_dir.join("node.yaml").exists());
        assert!(!profile_dir.join("aura.yaml").exists());

        let raw = fs::read_to_string(&node_path).unwrap();
        let parsed: NodeConfigFile = serde_json::from_str(&raw).unwrap();
        assert_eq!(parsed.role, "executor");
        assert!(parsed.remote_exec_enabled);
        assert_eq!(
            parsed.capabilities,
            vec![
                "remote.workspace_read".to_string(),
                "remote.workspace_write".to_string(),
                "remote.exec".to_string(),
            ]
        );
        assert_eq!(parsed.workspaces.len(), 1);
        assert_eq!(parsed.workspaces[0].alias, "proj");
        assert_eq!(parsed.workspaces[0].label, "Project");
        assert_eq!(parsed.workspaces[0].root_path, want_ws);
        assert!(!parsed.workspaces[0].read_only);

        let value: serde_json::Value = serde_json::from_str(&raw).unwrap();
        assert!(value.get("version").is_none());
        assert!(value.get("primary_station_url").is_none());
        assert!(value.get("sandbox_posture").is_none());
        let ws_val = &value["workspaces"][0];
        assert!(ws_val.get("path").is_none());
        assert_eq!(ws_val["root_path"].as_str(), Some(want_ws.as_str()));

        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = fs::metadata(&node_path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }
    }

    #[test]
    fn node_credentials_materialize_with_strict_0600_and_validate_required_fields() {
        let dir = tempdir().unwrap();
        let profile_dir = dir.path().join("profile");
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem);
        let fp = format!("sha256:{}", "c".repeat(64));
        let server_pub =
            base64::Engine::encode(&base64::engine::general_purpose::STANDARD, [7u8; 32]);

        keychain
            .store_bearer_token("exec1", "aura_dev_exec_secret")
            .unwrap();
        keychain.store_pinned_fingerprint("exec1", &fp).unwrap();
        keychain
            .store_server_pubkey_b64("exec1", &server_pub)
            .unwrap();
        keychain.store_device_id("exec1", "dev_exec_01").unwrap();
        let dev_pub = keychain.generate_or_load_ed25519_pubkey("exec1").unwrap();

        let creds = build_node_credentials_from_keychain(
            &keychain,
            &NodeCredentialsSource {
                profile_id: "exec1",
                server_url: "https://aura.kirana.dev",
                role: DeviceRole::ExecutorNode,
                fallback_device_id: None,
                fallback_fingerprint: None,
                fallback_server_pubkey_b64: None,
            },
        )
        .unwrap();
        assert_eq!(creds.device_pubkey_b64, dev_pub);
        assert!(!creds.device_privkey_b64.is_empty());

        let creds_path = write_node_credentials_json(&profile_dir, &creds).unwrap();
        assert_eq!(
            creds_path.file_name().and_then(|n| n.to_str()),
            Some("node-credentials.json")
        );
        let raw = fs::read_to_string(&creds_path).unwrap();
        let value: serde_json::Value = serde_json::from_str(&raw).unwrap();
        assert_eq!(
            value["server_url"].as_str(),
            Some("https://aura.kirana.dev")
        );
        assert_eq!(
            value["server_pubkey_b64"].as_str(),
            Some(server_pub.as_str())
        );
        assert_eq!(value["fingerprint"].as_str(), Some(fp.as_str()));
        assert_eq!(value["device_id"].as_str(), Some("dev_exec_01"));
        assert_eq!(value["bearer_token"].as_str(), Some("aura_dev_exec_secret"));
        assert_eq!(value["role"].as_str(), Some("executor"));

        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = fs::metadata(&creds_path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }

        let mut bad_creds = creds;
        bad_creds.bearer_token.clear();
        let err = write_node_credentials_json(&profile_dir, &bad_creds).unwrap_err();
        assert_eq!(err.code, ErrorCode::InvalidArgument);
    }

    #[test]
    fn resolve_loopback_bind_enforces_ipv4_loopback_and_preserves_relay_sqlite_storage() {
        let addr = resolve_loopback_bind("127.0.0.1:0").unwrap();
        assert_eq!(addr.ip(), IpAddr::V4(Ipv4Addr::LOCALHOST));
        assert_ne!(addr.port(), 0);

        let fixed = resolve_loopback_bind("127.0.0.1:18443").unwrap();
        assert_eq!(fixed.ip(), IpAddr::V4(Ipv4Addr::LOCALHOST));
        assert_eq!(fixed.port(), 18443);

        for invalid in [
            "0.0.0.0:8285",
            "192.168.1.20:8285",
            "[::]:8285",
            "[::1]:8285",
        ] {
            let err = resolve_loopback_bind(invalid).unwrap_err();
            assert_eq!(err.code, ErrorCode::InvalidArgument);
        }

        let dir = tempdir().unwrap();
        let profile_dir = dir.path().join("local-profile");
        let envs = build_sidecar_server_env(&profile_dir, fixed, None).unwrap();
        let map: HashMap<&'static str, OsString> = envs.into_iter().collect();
        assert_env(&map, "AURA_STORAGE_PATH", profile_dir.join("data"));
        assert_env(&map, "AURA_CHANNELS_APP_LISTEN_ADDRESS", "127.0.0.1:18443");
        assert!(
            !map.keys().any(|k| k.starts_with("AURA_CHANNELS_APP_RELAY")),
            "sidecar env must not override SQLite-persisted relay config"
        );
    }
}
