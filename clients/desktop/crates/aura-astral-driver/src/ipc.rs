use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::Value;
use subtle::ConstantTimeEq;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::sync::{broadcast, mpsc, oneshot};
use tokio::task::JoinSet;
use zeroize::{Zeroize, ZeroizeOnDrop, Zeroizing};

use crate::driver::{AstralOsDriver, AstralRuntime};
use crate::error::{AstralError, AstralErrorCode};
use crate::model::{
    ActionRequest, CaptureFormat, CaptureOptions, DriverEvent, OverlayState, PhysicalOverrideEvent,
    SecretInjectionRequest, SessionStartConfig, SnapshotOptions,
};

pub const ASTRAL_IPC_VERSION: &str = "astral.ipc.v1";
pub const FRAME_KIND_JSON: u8 = 0x01;
pub const FRAME_KIND_JSON_BINARY: u8 = 0x02;
pub const MAX_IPC_FRAME_BYTES: usize = 16 * 1024 * 1024;
const FRAME_HEADER_PREFIX_BYTES: usize = 5;
const IPC_AUTH_TIMEOUT: Duration = Duration::from_secs(5);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PeerPidPolicy {
    BoundChild,
    CurrentProcess,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct IpcFrame {
    pub kind: u8,
    pub json: Vec<u8>,
    pub binary: Vec<u8>,
}

impl Drop for IpcFrame {
    fn drop(&mut self) {
        self.json.zeroize();
        self.binary.zeroize();
    }
}

pub async fn write_frame<W: AsyncWrite + Unpin>(
    writer: &mut W,
    kind: u8,
    json: &[u8],
    binary: &[u8],
) -> Result<(), AstralError> {
    if kind != FRAME_KIND_JSON && kind != FRAME_KIND_JSON_BINARY {
        return Err(AstralError::invalid_argument("unsupported IPC frame kind"));
    }
    let total_len = FRAME_HEADER_PREFIX_BYTES
        .checked_add(json.len())
        .and_then(|n| n.checked_add(binary.len()))
        .ok_or_else(|| AstralError::invalid_argument("IPC frame length overflow"))?;
    if total_len > MAX_IPC_FRAME_BYTES {
        return Err(AstralError::invalid_argument(
            "IPC frame exceeds 16 MiB limit",
        ));
    }
    let total_u32 = u32::try_from(total_len)
        .map_err(|_| AstralError::invalid_argument("IPC frame length overflow"))?;
    let json_u32 = u32::try_from(json.len())
        .map_err(|_| AstralError::invalid_argument("IPC JSON length overflow"))?;

    let mut header = [0u8; 9];
    header[0..4].copy_from_slice(&total_u32.to_be_bytes());
    header[4] = kind;
    header[5..9].copy_from_slice(&json_u32.to_be_bytes());
    writer
        .write_all(&header)
        .await
        .map_err(|_| AstralError::driver_unavailable("failed to write IPC frame header"))?;
    writer
        .write_all(json)
        .await
        .map_err(|_| AstralError::driver_unavailable("failed to write IPC frame payload"))?;
    if !binary.is_empty() {
        writer
            .write_all(binary)
            .await
            .map_err(|_| AstralError::driver_unavailable("failed to write IPC binary payload"))?;
    }
    writer
        .flush()
        .await
        .map_err(|_| AstralError::driver_unavailable("failed to flush IPC frame"))?;
    Ok(())
}

pub async fn read_frame<R: AsyncRead + Unpin>(reader: &mut R) -> Result<IpcFrame, AstralError> {
    let mut len_buf = [0u8; 4];
    reader
        .read_exact(&mut len_buf)
        .await
        .map_err(|_| AstralError::driver_unavailable("IPC connection closed"))?;
    let total_len = u32::from_be_bytes(len_buf) as usize;
    if !(FRAME_HEADER_PREFIX_BYTES..=MAX_IPC_FRAME_BYTES).contains(&total_len) {
        return Err(AstralError::invalid_argument(
            "IPC frame length out of bounds",
        ));
    }

    let mut kind_and_json_len = [0u8; 5];
    reader
        .read_exact(&mut kind_and_json_len)
        .await
        .map_err(|_| AstralError::driver_unavailable("IPC frame truncated"))?;
    let kind = kind_and_json_len[0];
    if kind != FRAME_KIND_JSON && kind != FRAME_KIND_JSON_BINARY {
        return Err(AstralError::invalid_argument("unknown IPC frame kind"));
    }
    let json_len = u32::from_be_bytes([
        kind_and_json_len[1],
        kind_and_json_len[2],
        kind_and_json_len[3],
        kind_and_json_len[4],
    ]) as usize;
    let body_len = total_len - FRAME_HEADER_PREFIX_BYTES;
    if json_len > body_len {
        return Err(AstralError::invalid_argument(
            "IPC JSON length exceeds frame length",
        ));
    }
    let bin_len = body_len - json_len;
    if kind == FRAME_KIND_JSON && bin_len > 0 {
        return Err(AstralError::invalid_argument(
            "JSON-only IPC frame must not carry trailing binary bytes",
        ));
    }

    let mut json = vec![0u8; json_len];
    reader
        .read_exact(&mut json)
        .await
        .map_err(|_| AstralError::driver_unavailable("IPC JSON payload truncated"))?;
    let mut binary = vec![0u8; bin_len];
    if bin_len > 0 {
        reader
            .read_exact(&mut binary)
            .await
            .map_err(|_| AstralError::driver_unavailable("IPC binary payload truncated"))?;
    }
    Ok(IpcFrame { kind, json, binary })
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct IpcEnvelope {
    pub v: String,
    pub id: u64,
    #[serde(rename = "type")]
    pub msg_type: String,
    #[serde(default)]
    pub payload: Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct IpcErrorPayload {
    pub code: String,
    pub message: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct OverlayUserActionEvent {
    pub session_id: String,
    pub action: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub approval_id: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct IpcBootstrapPayload {
    pub ipc_addr: String,
    pub token: String,
}

impl Drop for IpcBootstrapPayload {
    fn drop(&mut self) {
        self.token.zeroize();
    }
}

#[derive(Debug, Deserialize, Zeroize, ZeroizeOnDrop)]
#[serde(deny_unknown_fields)]
struct AuthRequestPayload {
    token: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct SessionStopPayload {
    session_id: String,
    reason: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct SnapshotIpcPayload {
    session_id: String,
    max_nodes: u32,
    max_depth: u32,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct CaptureIpcPayload {
    session_id: String,
    #[serde(default)]
    force_keyframe: bool,
    format: CaptureFormat,
    #[serde(default)]
    max_width: Option<u32>,
    #[serde(default)]
    jpeg_quality: Option<u8>,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct InjectSecretMetadata {
    session_id: String,
    node_ref_id: String,
}

pub type OverlayCallback = Arc<dyn Fn(OverlayState) + Send + Sync>;

pub struct AstralIpcServerHandle {
    ipc_addr: String,
    socket_path: Option<PathBuf>,
    token: Zeroizing<String>,
    pid_tx: Mutex<Option<oneshot::Sender<u32>>>,
    overlay_action_tx: broadcast::Sender<OverlayUserActionEvent>,
    shutdown_tx: Option<oneshot::Sender<()>>,
    task: Option<tokio::task::JoinHandle<()>>,
}

impl AstralIpcServerHandle {
    pub fn ipc_addr(&self) -> &str {
        &self.ipc_addr
    }

    pub fn token(&self) -> &str {
        &self.token
    }

    pub fn bootstrap_json(&self) -> Result<Zeroizing<String>, AstralError> {
        let payload = IpcBootstrapPayload {
            ipc_addr: self.ipc_addr.clone(),
            token: self.token.as_str().to_string(),
        };
        let encoded = serde_json::to_string(&payload)
            .map_err(|_| AstralError::driver_unavailable("failed to encode IPC bootstrap"))?;
        Ok(Zeroizing::new(encoded))
    }

    pub fn bind_expected_pid(&self, pid: u32) {
        if let Ok(mut guard) = self.pid_tx.lock() {
            if let Some(tx) = guard.take() {
                let _ = tx.send(pid);
            }
        }
    }

    pub fn publish_overlay_user_action(&self, event: OverlayUserActionEvent) {
        let _ = self.overlay_action_tx.send(event);
    }

    pub async fn shutdown(mut self) {
        if let Some(tx) = self.shutdown_tx.take() {
            let _ = tx.send(());
        }
        if let Some(task) = self.task.take() {
            let _ = task.await;
        }
        if let Some(path) = self.socket_path.take() {
            let _ = std::fs::remove_file(path);
        }
    }
}

impl Drop for AstralIpcServerHandle {
    fn drop(&mut self) {
        if let Some(tx) = self.shutdown_tx.take() {
            let _ = tx.send(());
        }
        if let Some(task) = self.task.take() {
            task.abort();
        }
        if let Some(path) = self.socket_path.take() {
            let _ = std::fs::remove_file(path);
        }
    }
}

pub fn constant_time_token_eq(expected: &str, provided: &str) -> bool {
    if expected.is_empty() || expected.len() != provided.len() {
        return false;
    }
    bool::from(expected.as_bytes().ct_eq(provided.as_bytes()))
}

fn encode_response_envelope(
    id: u64,
    msg_type: &str,
    payload: Value,
) -> Result<Vec<u8>, AstralError> {
    serde_json::to_vec(&IpcEnvelope {
        v: ASTRAL_IPC_VERSION.to_string(),
        id,
        msg_type: msg_type.to_string(),
        payload,
    })
    .map_err(|_| AstralError::driver_unavailable("failed to encode IPC response"))
}

fn encode_error_envelope(id: u64, err: &AstralError) -> Result<Vec<u8>, AstralError> {
    let payload = serde_json::to_value(IpcErrorPayload {
        code: err.code().as_str().to_string(),
        message: err.message().to_string(),
    })
    .unwrap_or(Value::Null);
    encode_response_envelope(id, "error", payload)
}

async fn handle_authenticated_connection<S>(
    stream: S,
    runtime: Arc<AstralRuntime<dyn AstralOsDriver>>,
    token: Arc<Zeroizing<String>>,
    overlay_cb: Option<OverlayCallback>,
    mut overlay_action_rx: broadcast::Receiver<OverlayUserActionEvent>,
) where
    S: AsyncRead + AsyncWrite + Send + Unpin + 'static,
{
    let (mut reader, mut writer) = tokio::io::split(stream);

    let first_frame = match tokio::time::timeout(IPC_AUTH_TIMEOUT, read_frame(&mut reader)).await {
        Ok(Ok(frame)) => frame,
        _ => return,
    };
    let auth_env: IpcEnvelope = match serde_json::from_slice(&first_frame.json) {
        Ok(env) => env,
        Err(_) => {
            if let Ok(err_bytes) = encode_error_envelope(
                0,
                &AstralError::new(AstralErrorCode::IpcUnauthorized, "malformed auth envelope"),
            ) {
                let _ = tokio::time::timeout(
                    IPC_AUTH_TIMEOUT,
                    write_frame(&mut writer, FRAME_KIND_JSON, &err_bytes, &[]),
                )
                .await;
            }
            return;
        }
    };
    let auth_ok = auth_env.v == ASTRAL_IPC_VERSION
        && auth_env.msg_type == "auth"
        && serde_json::from_value::<AuthRequestPayload>(auth_env.payload)
            .map(|p| constant_time_token_eq(token.as_str(), &p.token))
            .unwrap_or(false);
    drop(first_frame);
    if !auth_ok {
        if let Ok(err_bytes) = encode_error_envelope(
            auth_env.id,
            &AstralError::new(
                AstralErrorCode::IpcUnauthorized,
                "invalid IPC authentication token",
            ),
        ) {
            let _ = tokio::time::timeout(
                IPC_AUTH_TIMEOUT,
                write_frame(&mut writer, FRAME_KIND_JSON, &err_bytes, &[]),
            )
            .await;
        }
        return;
    }

    if let Ok(ok_bytes) =
        encode_response_envelope(auth_env.id, "auth_ok", serde_json::json!({ "ok": true }))
    {
        match tokio::time::timeout(
            IPC_AUTH_TIMEOUT,
            write_frame(&mut writer, FRAME_KIND_JSON, &ok_bytes, &[]),
        )
        .await
        {
            Ok(Ok(())) => {}
            _ => return,
        }
    }

    let (out_tx, mut out_rx) = mpsc::channel::<(u8, Vec<u8>, Vec<u8>)>(64);
    let writer_task = tokio::spawn(async move {
        while let Some((kind, json, mut bin)) = out_rx.recv().await {
            let res = write_frame(&mut writer, kind, &json, &bin).await;
            bin.zeroize();
            if res.is_err() {
                break;
            }
        }
    });

    let mut event_rx = runtime.subscribe_events();
    let push_tx = out_tx.clone();
    let push_task = tokio::spawn(async move {
        loop {
            tokio::select! {
                recv = event_rx.recv() => {
                    match recv {
                        Ok(DriverEvent::PhysicalOverride(ev)) => {
                            if let Ok(val) = serde_json::to_value(&ev) {
                                if let Ok(json) = encode_response_envelope(0, "physical_override", val) {
                                    if push_tx.send((FRAME_KIND_JSON, json, Vec::new())).await.is_err() {
                                        break;
                                    }
                                }
                            }
                        }
                        Ok(DriverEvent::OverlayUserAction(ev)) => {
                            if let Ok(val) = serde_json::to_value(&ev) {
                                if let Ok(json) = encode_response_envelope(0, "overlay_user_action", val) {
                                    if push_tx.send((FRAME_KIND_JSON, json, Vec::new())).await.is_err() {
                                        break;
                                    }
                                }
                            }
                        }
                        Err(broadcast::error::RecvError::Lagged(_)) => continue,
                        Err(broadcast::error::RecvError::Closed) => break,
                    }
                }
                recv = overlay_action_rx.recv() => {
                    match recv {
                        Ok(ev) => {
                            if let Ok(val) = serde_json::to_value(&ev) {
                                if let Ok(json) = encode_response_envelope(0, "overlay_user_action", val) {
                                    if push_tx.send((FRAME_KIND_JSON, json, Vec::new())).await.is_err() {
                                        break;
                                    }
                                }
                            }
                        }
                        Err(broadcast::error::RecvError::Lagged(_)) => continue,
                        Err(broadcast::error::RecvError::Closed) => break,
                    }
                }
            }
        }
    });

    while let Ok(mut frame) = read_frame(&mut reader).await {
        let env: IpcEnvelope = match serde_json::from_slice(&frame.json) {
            Ok(env) => env,
            Err(_) => {
                if let Ok(json) = encode_error_envelope(
                    0,
                    &AstralError::invalid_argument("malformed IPC request envelope"),
                ) {
                    let _ = out_tx.send((FRAME_KIND_JSON, json, Vec::new())).await;
                }
                continue;
            }
        };
        if env.v != ASTRAL_IPC_VERSION {
            if let Ok(json) = encode_error_envelope(
                env.id,
                &AstralError::invalid_argument("unsupported IPC protocol version"),
            ) {
                let _ = out_tx.send((FRAME_KIND_JSON, json, Vec::new())).await;
            }
            continue;
        }
        let binary_attachment = std::mem::take(&mut frame.binary);
        let rt_blocking = Arc::clone(&runtime);
        let cb_blocking = overlay_cb.clone();
        let response = match tokio::task::spawn_blocking(move || {
            dispatch_request(&rt_blocking, cb_blocking.as_ref(), env, binary_attachment)
        })
        .await
        {
            Ok(resp) => resp,
            Err(_) => (
                FRAME_KIND_JSON,
                encode_error_envelope(
                    0,
                    &AstralError::driver_unavailable("IPC request worker failed"),
                )
                .unwrap_or_default(),
                Vec::new(),
            ),
        };
        if out_tx.send(response).await.is_err() {
            break;
        }
    }

    push_task.abort();
    let _ = push_task.await;
    drop(out_tx);
    let _ = writer_task.await;
}

fn dispatch_request(
    runtime: &AstralRuntime<dyn AstralOsDriver>,
    overlay_cb: Option<&OverlayCallback>,
    env: IpcEnvelope,
    mut binary_attachment: Vec<u8>,
) -> (u8, Vec<u8>, Vec<u8>) {
    let id = env.id;
    let outcome: Result<(u8, String, Value, Vec<u8>), AstralError> = match env.msg_type.as_str() {
        "os_status" => runtime.os_status().and_then(|status| {
            serde_json::to_value(status)
                .map(|v| (FRAME_KIND_JSON, "os_status_ok".to_string(), v, Vec::new()))
                .map_err(|_| AstralError::driver_unavailable("failed to serialize os_status"))
        }),
        "list_running_apps" => runtime.list_running_apps().and_then(|apps| {
            serde_json::to_value(serde_json::json!({ "apps": apps }))
                .map(|v| {
                    (
                        FRAME_KIND_JSON,
                        "list_running_apps_ok".to_string(),
                        v,
                        Vec::new(),
                    )
                })
                .map_err(|_| AstralError::driver_unavailable("failed to serialize running apps"))
        }),
        "session_start" => serde_json::from_value::<SessionStartConfig>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid session_start payload"))
            .and_then(|req| runtime.start_session(req))
            .map(|()| {
                (
                    FRAME_KIND_JSON,
                    "session_start_ok".to_string(),
                    serde_json::json!({ "ok": true }),
                    Vec::new(),
                )
            }),
        "session_stop" => serde_json::from_value::<SessionStopPayload>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid session_stop payload"))
            .and_then(|req| runtime.stop_session(&req.session_id, &req.reason))
            .map(|()| {
                (
                    FRAME_KIND_JSON,
                    "session_stop_ok".to_string(),
                    serde_json::json!({ "ok": true }),
                    Vec::new(),
                )
            }),
        "snapshot" => serde_json::from_value::<SnapshotIpcPayload>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid snapshot payload"))
            .and_then(|req| {
                runtime.snapshot(
                    &req.session_id,
                    SnapshotOptions {
                        max_nodes: req.max_nodes,
                        max_depth: req.max_depth,
                    },
                )
            })
            .and_then(|snap| {
                serde_json::to_value(snap)
                    .map(|v| (FRAME_KIND_JSON, "snapshot_ok".to_string(), v, Vec::new()))
                    .map_err(|_| AstralError::driver_unavailable("failed to serialize snapshot"))
            }),
        "capture" => serde_json::from_value::<CaptureIpcPayload>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid capture payload"))
            .and_then(|req| {
                runtime.capture_masked_frame(
                    &req.session_id,
                    CaptureOptions {
                        force_keyframe: req.force_keyframe,
                        format: req.format,
                        max_width: req.max_width,
                        jpeg_quality: req.jpeg_quality,
                    },
                )
            })
            .and_then(|captured| {
                let bytes = captured.image_bytes;
                let kind = if bytes.is_empty() {
                    FRAME_KIND_JSON
                } else {
                    FRAME_KIND_JSON_BINARY
                };
                serde_json::to_value(captured.frame)
                    .map(|v| (kind, "capture_ok".to_string(), v, bytes))
                    .map_err(|_| {
                        AstralError::driver_unavailable("failed to serialize captured frame")
                    })
            }),
        "perform_action" => serde_json::from_value::<ActionRequest>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid perform_action payload"))
            .and_then(|req| runtime.perform_action(&req))
            .map(|()| {
                (
                    FRAME_KIND_JSON,
                    "perform_action_ok".to_string(),
                    serde_json::json!({ "ok": true }),
                    Vec::new(),
                )
            }),
        "inject_secret" => serde_json::from_value::<InjectSecretMetadata>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid inject_secret payload"))
            .and_then(|meta| {
                let mut req = SecretInjectionRequest {
                    session_id: meta.session_id,
                    node_ref_id: meta.node_ref_id,
                    secret_bytes: std::mem::take(&mut binary_attachment),
                };
                let res = runtime.inject_secret(&mut req);
                req.secret_bytes.zeroize();
                res
            })
            .map(|()| {
                (
                    FRAME_KIND_JSON,
                    "inject_secret_ok".to_string(),
                    serde_json::json!({ "ok": true }),
                    Vec::new(),
                )
            }),
        "overlay_update" => serde_json::from_value::<OverlayState>(env.payload)
            .map_err(|_| AstralError::invalid_argument("invalid overlay_update payload"))
            .and_then(|state| {
                runtime.update_overlay(&state)?;
                if let Some(cb) = overlay_cb {
                    cb(state);
                }
                Ok((
                    FRAME_KIND_JSON,
                    "overlay_update_ok".to_string(),
                    serde_json::json!({ "ok": true }),
                    Vec::new(),
                ))
            }),
        _ => Err(AstralError::invalid_argument("unknown IPC message type")),
    };

    binary_attachment.zeroize();

    match outcome {
        Ok((kind, msg_type, payload, bin)) => {
            match encode_response_envelope(id, &msg_type, payload) {
                Ok(json) => (kind, json, bin),
                Err(err) => (
                    FRAME_KIND_JSON,
                    encode_error_envelope(id, &err).unwrap_or_default(),
                    Vec::new(),
                ),
            }
        }
        Err(err) => (
            FRAME_KIND_JSON,
            encode_error_envelope(id, &err).unwrap_or_default(),
            Vec::new(),
        ),
    }
}

#[cfg(unix)]
fn verify_unix_peer(stream: &tokio::net::UnixStream, expected_pid: u32) -> bool {
    if expected_pid == 0 {
        return false;
    }
    let Ok(cred) = stream.peer_cred() else {
        return false;
    };
    let expected_uid = unsafe { libc::geteuid() };
    if cred.uid() != expected_uid {
        return false;
    }
    cred.pid()
        .and_then(|p| u32::try_from(p).ok())
        .is_some_and(|pid| pid == expected_pid)
}

#[cfg(unix)]
fn ensure_private_unix_parent(socket_path: &std::path::Path) -> Result<(), AstralError> {
    use std::os::unix::fs::{DirBuilderExt, MetadataExt, PermissionsExt};

    let Some(parent) = socket_path.parent() else {
        return Err(AstralError::invalid_argument(
            "IPC socket path has no parent directory",
        ));
    };
    if !parent.exists() {
        let mut builder = std::fs::DirBuilder::new();
        builder.recursive(true).mode(0o700);
        builder.create(parent).map_err(|_| {
            AstralError::driver_unavailable("failed to create private IPC socket directory")
        })?;
    }
    let meta = std::fs::symlink_metadata(parent).map_err(|_| {
        AstralError::driver_unavailable("failed to inspect IPC socket parent directory")
    })?;
    if !meta.is_dir() || meta.file_type().is_symlink() {
        return Err(AstralError::driver_unavailable(
            "IPC socket parent must be a real directory",
        ));
    }
    let expected_uid = unsafe { libc::geteuid() };
    if meta.uid() != expected_uid {
        return Err(AstralError::driver_unavailable(
            "IPC socket parent directory is not owned by current user",
        ));
    }
    if meta.permissions().mode() & 0o077 != 0 {
        std::fs::set_permissions(parent, std::fs::Permissions::from_mode(0o700)).map_err(|_| {
            AstralError::driver_unavailable("failed to tighten IPC socket parent permissions")
        })?;
    }
    Ok(())
}

#[cfg(unix)]
pub fn start_ipc_server(
    socket_path: PathBuf,
    token: Zeroizing<String>,
    runtime: Arc<AstralRuntime<dyn AstralOsDriver>>,
    overlay_cb: Option<OverlayCallback>,
    pid_policy: PeerPidPolicy,
) -> Result<AstralIpcServerHandle, AstralError> {
    use std::os::unix::fs::PermissionsExt;

    if token.len() < 32 {
        return Err(AstralError::invalid_argument(
            "IPC auth token must be at least 32 characters",
        ));
    }
    ensure_private_unix_parent(&socket_path)?;
    if socket_path.exists() {
        let _ = std::fs::remove_file(&socket_path);
    }
    let listener = tokio::net::UnixListener::bind(&socket_path)
        .map_err(|_| AstralError::driver_unavailable("failed to bind Astral IPC Unix socket"))?;
    std::fs::set_permissions(&socket_path, std::fs::Permissions::from_mode(0o600)).map_err(
        |_| AstralError::driver_unavailable("failed to set 0600 permissions on Astral IPC socket"),
    )?;

    let ipc_addr = socket_path.to_string_lossy().into_owned();
    let (pid_tx, pid_rx) = match pid_policy {
        PeerPidPolicy::BoundChild => {
            let (tx, rx) = oneshot::channel::<u32>();
            (Some(tx), Some(rx))
        }
        PeerPidPolicy::CurrentProcess => (None, None),
    };
    let token_arc = Arc::new(Zeroizing::new(token.as_str().to_string()));
    let (overlay_action_tx, _) = broadcast::channel::<OverlayUserActionEvent>(32);
    let overlay_action_tx_loop = overlay_action_tx.clone();
    let (shutdown_tx, mut shutdown_rx) = oneshot::channel::<()>();

    let task = tokio::spawn(async move {
        let want_pid = match pid_rx {
            Some(rx) => {
                tokio::select! {
                    _ = &mut shutdown_rx => return,
                    res = rx => match res {
                        Ok(pid) if pid > 0 => pid,
                        _ => return,
                    }
                }
            }
            None => std::process::id(),
        };
        let mut connections = JoinSet::new();
        loop {
            tokio::select! {
                _ = &mut shutdown_rx => break,
                _ = connections.join_next(), if !connections.is_empty() => {}
                accepted = listener.accept() => {
                    match accepted {
                        Ok((stream, _addr)) => {
                            if !verify_unix_peer(&stream, want_pid) {
                                drop(stream);
                                continue;
                            }
                            let rt = Arc::clone(&runtime);
                            let tok = Arc::clone(&token_arc);
                            let cb = overlay_cb.clone();
                            let act_rx = overlay_action_tx_loop.subscribe();
                            connections.spawn(async move {
                                handle_authenticated_connection(stream, rt, tok, cb, act_rx).await;
                            });
                        }
                        Err(_) => break,
                    }
                }
            }
        }
        connections.abort_all();
        while connections.join_next().await.is_some() {}
    });

    Ok(AstralIpcServerHandle {
        ipc_addr,
        socket_path: Some(socket_path),
        token,
        pid_tx: Mutex::new(pid_tx),
        overlay_action_tx,
        shutdown_tx: Some(shutdown_tx),
        task: Some(task),
    })
}

#[cfg(windows)]
fn verify_windows_pipe_client_pid(
    server: &tokio::net::windows::named_pipe::NamedPipeServer,
    expected_pid: u32,
) -> bool {
    use std::os::windows::io::AsRawHandle;
    use windows_sys::Win32::Foundation::HANDLE;
    use windows_sys::Win32::System::Pipes::GetNamedPipeClientProcessId;

    if expected_pid == 0 {
        return false;
    }
    let mut client_pid: u32 = 0;
    let ok =
        unsafe { GetNamedPipeClientProcessId(server.as_raw_handle() as HANDLE, &mut client_pid) };
    ok != 0 && client_pid == expected_pid
}

#[cfg(windows)]
fn current_user_sid_sddl_wide() -> Result<Vec<u16>, AstralError> {
    use windows_sys::Win32::Foundation::{CloseHandle, LocalFree, HANDLE};
    use windows_sys::Win32::Security::Authorization::ConvertSidToStringSidW;
    use windows_sys::Win32::Security::{GetTokenInformation, TokenUser, TOKEN_QUERY, TOKEN_USER};
    use windows_sys::Win32::System::Threading::{GetCurrentProcess, OpenProcessToken};

    let mut token_handle: HANDLE = std::ptr::null_mut();
    let opened = unsafe { OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token_handle) };
    if opened == 0 || token_handle.is_null() {
        return Err(AstralError::driver_unavailable(
            "failed to open current process token for Named Pipe DACL",
        ));
    }

    let mut needed: u32 = 0;
    unsafe {
        GetTokenInformation(
            token_handle,
            TokenUser,
            std::ptr::null_mut(),
            0,
            &mut needed,
        );
    }
    let min_size = std::mem::size_of::<TOKEN_USER>();
    if (needed as usize) < min_size {
        unsafe {
            CloseHandle(token_handle);
        }
        return Err(AstralError::driver_unavailable(
            "failed to query current process user SID size",
        ));
    }
    let word_len = (needed as usize).div_ceil(std::mem::size_of::<usize>());
    let mut buf = vec![0usize; word_len];
    let ok = unsafe {
        GetTokenInformation(
            token_handle,
            TokenUser,
            buf.as_mut_ptr().cast::<std::ffi::c_void>(),
            needed,
            &mut needed,
        )
    };
    unsafe {
        CloseHandle(token_handle);
    }
    if ok == 0 {
        return Err(AstralError::driver_unavailable(
            "failed to read current process user SID",
        ));
    }
    let token_user = unsafe { &*(buf.as_ptr().cast::<TOKEN_USER>()) };
    let mut sid_wstr: *mut u16 = std::ptr::null_mut();
    let converted = unsafe { ConvertSidToStringSidW(token_user.User.Sid, &mut sid_wstr) };
    if converted == 0 || sid_wstr.is_null() {
        return Err(AstralError::driver_unavailable(
            "failed to format current user SID for Named Pipe DACL",
        ));
    }
    let mut len = 0usize;
    unsafe {
        while *sid_wstr.add(len) != 0 {
            len += 1;
        }
    }
    let sid_slice = unsafe { std::slice::from_raw_parts(sid_wstr, len) };
    let sid_str = String::from_utf16_lossy(sid_slice);
    unsafe {
        LocalFree(sid_wstr.cast());
    }
    let sddl = format!("D:P(A;;GA;;;{sid_str})");
    Ok(sddl.encode_utf16().chain(std::iter::once(0)).collect())
}

#[cfg(windows)]
fn create_owner_only_named_pipe(
    ipc_addr: &str,
    first_instance: bool,
    sddl_wide: &[u16],
) -> Result<tokio::net::windows::named_pipe::NamedPipeServer, AstralError> {
    use tokio::net::windows::named_pipe::ServerOptions;
    use windows_sys::Win32::Foundation::LocalFree;
    use windows_sys::Win32::Security::Authorization::{
        ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
    };
    use windows_sys::Win32::Security::{PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES};

    let mut sd: PSECURITY_DESCRIPTOR = std::ptr::null_mut();
    let ok = unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(
            sddl_wide.as_ptr(),
            SDDL_REVISION_1,
            &mut sd,
            std::ptr::null_mut(),
        )
    };
    if ok == 0 || sd.is_null() {
        return Err(AstralError::driver_unavailable(
            "failed to build owner-only Named Pipe security descriptor",
        ));
    }
    let mut sa = SECURITY_ATTRIBUTES {
        nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
        lpSecurityDescriptor: sd,
        bInheritHandle: 0,
    };
    let mut opts = ServerOptions::new();
    opts.reject_remote_clients(true);
    if first_instance {
        opts.first_pipe_instance(true);
    }
    let res = unsafe {
        opts.create_with_security_attributes_raw(
            ipc_addr,
            (&mut sa as *mut SECURITY_ATTRIBUTES).cast::<std::ffi::c_void>(),
        )
    };
    unsafe {
        LocalFree(sd.cast());
    }
    res.map_err(|_| AstralError::driver_unavailable("failed to create owner-only Astral IPC pipe"))
}

#[cfg(windows)]
pub fn start_ipc_server(
    pipe_name: PathBuf,
    token: Zeroizing<String>,
    runtime: Arc<AstralRuntime<dyn AstralOsDriver>>,
    overlay_cb: Option<OverlayCallback>,
    pid_policy: PeerPidPolicy,
) -> Result<AstralIpcServerHandle, AstralError> {
    if token.len() < 32 {
        return Err(AstralError::invalid_argument(
            "IPC auth token must be at least 32 characters",
        ));
    }
    let ipc_addr = pipe_name.to_string_lossy().into_owned();
    let sddl_wide = current_user_sid_sddl_wide()?;
    let mut server = create_owner_only_named_pipe(&ipc_addr, true, &sddl_wide)?;

    let (pid_tx, pid_rx) = match pid_policy {
        PeerPidPolicy::BoundChild => {
            let (tx, rx) = oneshot::channel::<u32>();
            (Some(tx), Some(rx))
        }
        PeerPidPolicy::CurrentProcess => (None, None),
    };
    let token_arc = Arc::new(Zeroizing::new(token.as_str().to_string()));
    let (overlay_action_tx, _) = broadcast::channel::<OverlayUserActionEvent>(32);
    let overlay_action_tx_loop = overlay_action_tx.clone();
    let (shutdown_tx, mut shutdown_rx) = oneshot::channel::<()>();
    let addr_loop = ipc_addr.clone();

    let task = tokio::spawn(async move {
        let want_pid = match pid_rx {
            Some(rx) => {
                tokio::select! {
                    _ = &mut shutdown_rx => return,
                    res = rx => match res {
                        Ok(pid) if pid > 0 => pid,
                        _ => return,
                    }
                }
            }
            None => std::process::id(),
        };
        let mut connections = JoinSet::new();
        loop {
            tokio::select! {
                _ = &mut shutdown_rx => break,
                _ = connections.join_next(), if !connections.is_empty() => {}
                connected = server.connect() => {
                    if connected.is_err() {
                        break;
                    }
                    let conn = server;
                    let next_server = create_owner_only_named_pipe(&addr_loop, false, &sddl_wide);
                    if verify_windows_pipe_client_pid(&conn, want_pid) {
                        let rt = Arc::clone(&runtime);
                        let tok = Arc::clone(&token_arc);
                        let cb = overlay_cb.clone();
                        let act_rx = overlay_action_tx_loop.subscribe();
                        connections.spawn(async move {
                            handle_authenticated_connection(conn, rt, tok, cb, act_rx).await;
                        });
                    }
                    match next_server {
                        Ok(s) => server = s,
                        Err(_) => break,
                    }
                }
            }
        }
        connections.abort_all();
        while connections.join_next().await.is_some() {}
    });

    Ok(AstralIpcServerHandle {
        ipc_addr,
        socket_path: None,
        token,
        pid_tx: Mutex::new(pid_tx),
        overlay_action_tx,
        shutdown_tx: Some(shutdown_tx),
        task: Some(task),
    })
}

pub fn default_ipc_endpoint(suffix: &str) -> PathBuf {
    #[cfg(unix)]
    {
        let uid = unsafe { libc::geteuid() };
        let base = std::env::var_os("XDG_RUNTIME_DIR")
            .map(PathBuf::from)
            .filter(|p| p.is_dir())
            .unwrap_or_else(std::env::temp_dir);
        base.join(format!("aura-astral-{uid}"))
            .join(format!("ipc-{}-{suffix}.sock", std::process::id()))
    }
    #[cfg(windows)]
    {
        PathBuf::from(format!(
            r"\\.\pipe\aura-astral-{}-{suffix}",
            std::process::id()
        ))
    }
}

pub fn encode_override_push_for_test(ev: &PhysicalOverrideEvent) -> Result<Vec<u8>, AstralError> {
    let val = serde_json::to_value(ev)
        .map_err(|_| AstralError::driver_unavailable("failed to serialize override event"))?;
    encode_response_envelope(0, "physical_override", val)
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used, reason = "IPC protocol unit tests")]

    use super::*;
    use crate::fake::FakeAstralDriver;
    use crate::model::{ActionKind, OverlayCursor, RectI32, SessionMode};

    #[cfg(unix)]
    async fn dial_test_ipc(addr: &str) -> tokio::net::UnixStream {
        tokio::net::UnixStream::connect(addr).await.unwrap()
    }

    #[cfg(windows)]
    async fn dial_test_ipc(addr: &str) -> tokio::net::windows::named_pipe::NamedPipeClient {
        tokio::net::windows::named_pipe::ClientOptions::new()
            .open(addr)
            .unwrap()
    }

    #[tokio::test]
    async fn ipc_server_rejects_bad_token_and_roundtrips_all_operations_and_override_push() {
        let fake = Arc::new(FakeAstralDriver::new());
        let driver_dyn: Arc<dyn AstralOsDriver> = fake.clone();
        let runtime = Arc::new(AstralRuntime::new(driver_dyn));
        let token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef".to_string();
        let endpoint = default_ipc_endpoint("test-roundtrip");

        let handle = start_ipc_server(
            endpoint.clone(),
            Zeroizing::new(token.clone()),
            Arc::clone(&runtime),
            None,
            PeerPidPolicy::CurrentProcess,
        )
        .unwrap();

        let mut bad_client = dial_test_ipc(handle.ipc_addr()).await;
        let bad_auth = encode_response_envelope(
            1,
            "auth",
            serde_json::json!({ "token": "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff" }),
        )
        .unwrap();
        write_frame(&mut bad_client, FRAME_KIND_JSON, &bad_auth, &[])
            .await
            .unwrap();
        let bad_resp = read_frame(&mut bad_client).await.unwrap();
        let bad_env: IpcEnvelope = serde_json::from_slice(&bad_resp.json).unwrap();
        assert_eq!(bad_env.msg_type, "error");
        assert_eq!(bad_env.payload["code"], "astral_ipc_unauthorized");
        assert!(read_frame(&mut bad_client).await.is_err());

        let mut client = dial_test_ipc(handle.ipc_addr()).await;
        let auth_req =
            encode_response_envelope(1, "auth", serde_json::json!({ "token": token })).unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &auth_req, &[])
            .await
            .unwrap();
        let auth_resp = read_frame(&mut client).await.unwrap();
        let auth_env: IpcEnvelope = serde_json::from_slice(&auth_resp.json).unwrap();
        assert_eq!(auth_env.msg_type, "auth_ok");

        let status_req = encode_response_envelope(2, "os_status", serde_json::json!({})).unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &status_req, &[])
            .await
            .unwrap();
        let status_resp = read_frame(&mut client).await.unwrap();
        let status_env: IpcEnvelope = serde_json::from_slice(&status_resp.json).unwrap();
        assert_eq!(status_env.msg_type, "os_status_ok");
        assert_eq!(status_env.payload["screen_recording_granted"], true);

        let start_req = encode_response_envelope(
            3,
            "session_start",
            serde_json::to_value(SessionStartConfig {
                session_id: "sess_ipc_1".to_string(),
                mode: SessionMode::Copilot,
                allowed_apps: vec!["com.example.browser".to_string()],
                sensitive_apps: vec![],
                builtin_denylist_enabled: true,
                mask_padding_px: 4,
                panic_hotkey: "Ctrl+Alt+Esc".to_string(),
                physical_override_px: 16,
            })
            .unwrap(),
        )
        .unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &start_req, &[])
            .await
            .unwrap();
        let start_resp = read_frame(&mut client).await.unwrap();
        let start_env: IpcEnvelope = serde_json::from_slice(&start_resp.json).unwrap();
        assert_eq!(start_env.msg_type, "session_start_ok");

        let cap_req = encode_response_envelope(
            4,
            "capture",
            serde_json::json!({
                "session_id": "sess_ipc_1",
                "force_keyframe": true,
                "format": "png",
                "max_width": 1280
            }),
        )
        .unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &cap_req, &[])
            .await
            .unwrap();
        let cap_resp = read_frame(&mut client).await.unwrap();
        assert_eq!(cap_resp.kind, FRAME_KIND_JSON_BINARY);
        assert!(!cap_resp.binary.is_empty());
        let cap_env: IpcEnvelope = serde_json::from_slice(&cap_resp.json).unwrap();
        assert_eq!(cap_env.msg_type, "capture_ok");
        assert_eq!(cap_env.payload["overlay_excluded"], true);

        let scroll_req = encode_response_envelope(
            5,
            "perform_action",
            serde_json::to_value(ActionRequest {
                session_id: "sess_ipc_1".to_string(),
                action_kind: ActionKind::Scroll,
                node_ref_id: "n1".to_string(),
                x: 100,
                y: 200,
                text: String::new(),
                key_combo: String::new(),
                scroll_dx: -12,
                scroll_dy: 48,
            })
            .unwrap(),
        )
        .unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &scroll_req, &[])
            .await
            .unwrap();
        let scroll_resp = read_frame(&mut client).await.unwrap();
        let scroll_env: IpcEnvelope = serde_json::from_slice(&scroll_resp.json).unwrap();
        assert_eq!(scroll_env.msg_type, "perform_action_ok");

        fake.set_snapshot(crate::model::AccessibilitySnapshot {
            focused_app: "com.example.browser".to_string(),
            focused_ref: "n_pwd".to_string(),
            elements: vec![crate::model::AccessibilityNode {
                ref_id: "n_pwd".to_string(),
                role: "password".to_string(),
                name: "Password".to_string(),
                app_id: "com.example.browser".to_string(),
                window_title: "Login".to_string(),
                bounds: RectI32 {
                    x: 10,
                    y: 10,
                    width: 100,
                    height: 24,
                },
                depth: 1,
                editable: true,
                password_field: true,
            }],
            truncated: false,
        });

        let secret_meta = encode_response_envelope(
            6,
            "inject_secret",
            serde_json::json!({ "session_id": "sess_ipc_1", "node_ref_id": "n_pwd" }),
        )
        .unwrap();
        write_frame(
            &mut client,
            FRAME_KIND_JSON_BINARY,
            &secret_meta,
            b"hunter2-secret",
        )
        .await
        .unwrap();
        let sec_resp = read_frame(&mut client).await.unwrap();
        let sec_env: IpcEnvelope = serde_json::from_slice(&sec_resp.json).unwrap();
        assert_eq!(sec_env.msg_type, "inject_secret_ok");

        let ov_req = encode_response_envelope(
            7,
            "overlay_update",
            serde_json::to_value(OverlayState {
                session_id: "sess_ipc_1".to_string(),
                mode: SessionMode::Copilot,
                visible: true,
                cursor: Some(OverlayCursor {
                    x: 10,
                    y: 20,
                    visible: true,
                    clicking: false,
                }),
                highlights: vec![],
                banner_text: "Active".to_string(),
                pending_approval_id: None,
                pending_approval_summary: None,
                pending_target_rect: Some(RectI32 {
                    x: 1,
                    y: 2,
                    width: 30,
                    height: 20,
                }),
            })
            .unwrap(),
        )
        .unwrap();
        write_frame(&mut client, FRAME_KIND_JSON, &ov_req, &[])
            .await
            .unwrap();
        let ov_resp = read_frame(&mut client).await.unwrap();
        let ov_env: IpcEnvelope = serde_json::from_slice(&ov_resp.json).unwrap();
        assert_eq!(ov_env.msg_type, "overlay_update_ok");

        fake.simulate_pointer(0, 0, 0);
        fake.simulate_pointer(100, 0, 0);
        let push_frame = read_frame(&mut client).await.unwrap();
        let push_env: IpcEnvelope = serde_json::from_slice(&push_frame.json).unwrap();
        assert_eq!(push_env.id, 0);
        assert_eq!(push_env.msg_type, "physical_override");
        assert_eq!(push_env.payload["session_id"], "sess_ipc_1");

        handle.shutdown().await;
        #[cfg(unix)]
        assert!(!endpoint.exists());
    }

    #[tokio::test]
    async fn read_frame_rejects_oversized_frame_without_allocating() {
        let oversized_len = (MAX_IPC_FRAME_BYTES as u32) + 1;
        let bytes = oversized_len.to_be_bytes();
        let mut cursor = std::io::Cursor::new(&bytes[..]);
        let err = read_frame(&mut cursor).await.unwrap_err();
        assert_eq!(err.code(), AstralErrorCode::InvalidArgument);
    }

    #[tokio::test]
    async fn bound_child_policy_rejects_mismatched_peer_pid() {
        let fake = Arc::new(FakeAstralDriver::new());
        let driver_dyn: Arc<dyn AstralOsDriver> = fake.clone();
        let runtime = Arc::new(AstralRuntime::new(driver_dyn));
        let token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef".to_string();
        let endpoint = default_ipc_endpoint("test-pid-mismatch");

        let handle = start_ipc_server(
            endpoint.clone(),
            Zeroizing::new(token.clone()),
            Arc::clone(&runtime),
            None,
            PeerPidPolicy::BoundChild,
        )
        .unwrap();
        let wrong_pid = std::process::id().wrapping_add(1).max(1);
        handle.bind_expected_pid(wrong_pid);

        let mut client = dial_test_ipc(handle.ipc_addr()).await;
        let auth_req =
            encode_response_envelope(1, "auth", serde_json::json!({ "token": token })).unwrap();
        let _ = write_frame(&mut client, FRAME_KIND_JSON, &auth_req, &[]).await;
        assert!(read_frame(&mut client).await.is_err());

        handle.shutdown().await;
    }
}
