use std::collections::HashMap;
use std::fs;
use std::net::TcpListener as StdTcpListener;
#[cfg(unix)]
use std::path::Path;
use std::sync::Arc;
use std::time::{Duration, Instant};

use aura_desktop_lib::daemon::{
    ensure_default_workspace_dir, resolve_or_rebind_loopback_port, validate_loopback_bind_address,
    DaemonStartIpcRequest,
};
#[cfg(unix)]
use aura_desktop_lib::daemon::{perform_local_setup, DaemonStartRequest, DaemonSupervisor};
use aura_desktop_lib::error::ErrorCode;
use aura_desktop_lib::keychain::{KeychainService, MemorySecretStore};
use aura_desktop_lib::profiles::{
    ConnectionMode, DesktopProfile, DeviceRole, ProfileStore, ProfileUpsertInput,
};
use aura_desktop_lib::transport::{ApiRequestInput, TransportService};
use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signer, SigningKey};
use sha2::{Digest, Sha256};
use tempfile::tempdir;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;

#[cfg(unix)]
fn sha256_file_hex(path: &Path) -> String {
    let bytes = fs::read(path).unwrap();
    hex::encode(Sha256::digest(&bytes))
}

#[cfg(unix)]
fn write_fake_sidecar_script(dir: &Path, token: &str) -> std::path::PathBuf {
    use std::os::unix::fs::PermissionsExt;

    let script_path = dir.join("fake-aura");
    let script = format!(
        "#!/bin/sh\n\
         if [ \"$1\" = \"setup\" ] && [ \"$2\" = \"link\" ] && [ \"$3\" = \"--json\" ]; then\n\
           printf '{{\"url\":\"%s/setup?token={token}\",\"deep_link\":\"aura://setup?token={token}\",\"expires_at\":\"2027-01-01T00:00:00Z\"}}\\n' \"$AURA_CHANNELS_APP_PUBLIC_BASE_URL\"\n\
           exit 0\n\
         fi\n\
         sleep 30\n"
    );
    fs::write(&script_path, script).unwrap();
    fs::set_permissions(&script_path, fs::Permissions::from_mode(0o755)).unwrap();
    script_path
}

fn sign_identity_response(
    signing_key: &SigningKey,
    nonce_hex: &str,
    public_base_url: &str,
) -> String {
    let verifying = signing_key.verifying_key();
    let pub_bytes = verifying.to_bytes();
    let pub_b64 = BASE64.encode(pub_bytes);
    let fp = format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes)));
    let nonce_bytes = hex::decode(nonce_hex).unwrap();
    let mut msg = Vec::new();
    msg.extend_from_slice(b"aura-app-identity-v1");
    msg.push(0);
    msg.extend_from_slice(&nonce_bytes);
    msg.push(0);
    msg.extend_from_slice(public_base_url.as_bytes());
    let sig = signing_key.sign(&msg);
    serde_json::json!({
        "protocol_version": 1,
        "fingerprint": fp,
        "public_key_ed25519": pub_b64,
        "public_base_url": public_base_url,
        "nonce": nonce_hex,
        "signature": BASE64.encode(sig.to_bytes()),
        "api_level": 2,
        "boot_id": "boot-local-1"
    })
    .to_string()
}

#[test]
fn daemon_start_ipc_allows_omitted_workspace_root_and_creates_default_dir() {
    let parsed: DaemonStartIpcRequest = serde_json::from_str(r#"{"profile_id":"local"}"#).unwrap();
    assert_eq!(parsed.profile_id, "local");
    assert!(parsed.workspace_root.is_none());
    assert_eq!(parsed.bind_address, "127.0.0.1:0");

    let tmp = tempdir().unwrap();
    let profile_dir = tmp.path().join("profiles").join("local");
    let ws_dir = ensure_default_workspace_dir(&profile_dir).unwrap();
    assert!(ws_dir.is_dir());
    assert!(ws_dir.starts_with(profile_dir.canonicalize().unwrap()));
    assert_eq!(fs::read_dir(&ws_dir).unwrap().count(), 0);
}

#[test]
fn validate_loopback_bind_address_rejects_non_loopback_before_stop() {
    assert!(validate_loopback_bind_address("127.0.0.1:0").is_ok());
    assert!(validate_loopback_bind_address("127.0.0.1:8285").is_ok());
    assert!(validate_loopback_bind_address("0.0.0.0:8285").is_err());
    assert!(validate_loopback_bind_address("192.168.1.20:8285").is_err());
    assert!(validate_loopback_bind_address("not-an-addr").is_err());
}

#[test]
fn occupied_port_reassigns_and_updates_profile_while_keeping_pinned_fingerprint() {
    let blocker = StdTcpListener::bind("127.0.0.1:0").unwrap();
    let occupied_addr = blocker.local_addr().unwrap();

    let (rebound, changed) = resolve_or_rebind_loopback_port(&occupied_addr.to_string()).unwrap();
    assert!(changed);
    assert_ne!(rebound.port(), occupied_addr.port());
    assert_ne!(rebound.port(), 0);

    let tmp = tempdir().unwrap();
    let fp = format!("sha256:{}", "a".repeat(64));
    let store = ProfileStore::open(tmp.path()).unwrap();
    store
        .upsert(ProfileUpsertInput {
            id: "local".to_string(),
            name: "This computer".to_string(),
            mode: ConnectionMode::Local,
            base_url: format!("http://{occupied_addr}"),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_local_1".to_string()),
            pinned_fingerprint: Some(fp.clone()),
        })
        .unwrap();

    let new_url = format!("http://{rebound}");
    let updated = store.update_base_url("local", &new_url).unwrap();
    assert_eq!(updated.base_url, new_url);
    assert_eq!(updated.pinned_fingerprint.as_deref(), Some(fp.as_str()));
    assert_eq!(updated.device_id.as_deref(), Some("dev_local_1"));

    drop(store);
    let reopened = ProfileStore::open(tmp.path()).unwrap();
    let persisted = reopened.get("local").unwrap();
    assert_eq!(persisted.base_url, new_url);
    assert_eq!(persisted.pinned_fingerprint.as_deref(), Some(fp.as_str()));
    assert_eq!(persisted.device_id.as_deref(), Some("dev_local_1"));
}

#[cfg(unix)]
#[tokio::test]
async fn local_setup_with_fake_sidecar_claims_and_persists_profile_across_restart() {
    let tmp = tempdir().unwrap();
    let profile_dir = tmp.path().join("profiles").join("local");
    let ws_dir = ensure_default_workspace_dir(&profile_dir).unwrap();
    let expected_token = "tok_local_setup_secret_42";
    let sidecar_path = write_fake_sidecar_script(tmp.path(), expected_token);
    let sidecar_sha = sha256_file_hex(&sidecar_path);

    let signing_key = SigningKey::from_bytes(&[9u8; 32]);
    let fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(signing_key.verifying_key().to_bytes()))
    );

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let server_addr = listener.local_addr().unwrap();
    let server_base = format!("http://{server_addr}");
    let fp_srv = fp.clone();
    let base_srv = server_base.clone();
    let token_srv = expected_token.to_string();

    let server_task = tokio::spawn(async move {
        let mut claimed = false;
        for _ in 0..4 {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut buf = vec![0u8; 8192];
            let n = stream.read(&mut buf).await.unwrap();
            let req = String::from_utf8_lossy(&buf[..n]);
            let first_line = req.lines().next().unwrap_or("");
            let body = if first_line.starts_with("GET /v1/app/setup/status") {
                serde_json::json!({
                    "unclaimed": !claimed,
                    "server_fingerprint": fp_srv
                })
                .to_string()
            } else if first_line.starts_with("GET /v1/app/identity?nonce=") {
                let nonce = first_line
                    .split("nonce=")
                    .nth(1)
                    .unwrap_or("")
                    .split_whitespace()
                    .next()
                    .unwrap_or("");
                sign_identity_response(&signing_key, nonce, &base_srv)
            } else if first_line.starts_with("POST /v1/app/setup/claim") {
                assert!(req.contains(&token_srv));
                claimed = true;
                serde_json::json!({
                    "device_id": "dev_desk_01",
                    "owner_id": "local-owner",
                    "credential": "aura_dev_desk_secret",
                    "capabilities": ["chat", "approvals", "config_admin"],
                    "server_fingerprint": fp_srv
                })
                .to_string()
            } else {
                r#"{"ok":true}"#.to_string()
            };
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            stream.write_all(resp.as_bytes()).await.unwrap();
            stream.shutdown().await.unwrap();
        }
    });

    let supervisor = DaemonSupervisor::new(Duration::from_millis(200));
    let started = supervisor
        .start(DaemonStartRequest {
            profile_id: "local".to_string(),
            sidecar_path: sidecar_path.clone(),
            expected_sha256: sidecar_sha.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws_dir,
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();
    assert!(started.local_server_running);
    assert!(started.bind_address.is_some());

    let mut ctx = supervisor.active_local_setup_context().unwrap();
    ctx.bind_addr = server_addr;

    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    let claimed = perform_local_setup(
        &ctx,
        "local",
        "Aura Desktop",
        &keychain,
        Duration::from_secs(5),
    )
    .await
    .unwrap();
    assert_eq!(claimed.device_id, "dev_desk_01");
    assert_eq!(claimed.server_fingerprint, fp);
    assert_eq!(
        keychain.load_bearer_token("local").unwrap().as_str(),
        "aura_dev_desk_secret"
    );

    let profiles = ProfileStore::open(tmp.path()).unwrap();
    profiles
        .upsert(ProfileUpsertInput {
            id: "local".to_string(),
            name: "This computer".to_string(),
            mode: ConnectionMode::Local,
            base_url: server_base.clone(),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some(claimed.device_id.clone()),
            pinned_fingerprint: Some(claimed.server_fingerprint.clone()),
        })
        .unwrap();

    supervisor.stop().await.unwrap();
    server_task.await.unwrap();

    let reopened = ProfileStore::open(tmp.path()).unwrap();
    let active = reopened.active().unwrap().unwrap();
    assert_eq!(active.id, "local");
    assert_eq!(active.base_url, server_base);
    assert_eq!(active.pinned_fingerprint.as_deref(), Some(fp.as_str()));
}

#[tokio::test]
async fn api_request_cancel_stops_inflight_slow_request_within_two_seconds() {
    let combined_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let combined_addr = combined_listener.local_addr().unwrap();
    let combined_base = format!("http://{combined_addr}");
    let combined_key = SigningKey::from_bytes(&[11u8; 32]);
    let combined_fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(combined_key.verifying_key().to_bytes()))
    );
    let combined_base_srv = combined_base.clone();
    let (check_started_tx, check_started_rx) = tokio::sync::oneshot::channel::<()>();
    let (check_closed_tx, check_closed_rx) = tokio::sync::oneshot::channel::<()>();

    let combined_server = tokio::spawn(async move {
        let mut check_started_tx = Some(check_started_tx);
        let mut check_closed_tx = Some(check_closed_tx);
        for _ in 0..2 {
            let (mut stream, _) = combined_listener.accept().await.unwrap();
            let mut req_buf = vec![0u8; 8192];
            let n = stream.read(&mut req_buf).await.unwrap();
            let req = String::from_utf8_lossy(&req_buf[..n]);
            let first_line = req.lines().next().unwrap_or("");
            if first_line.starts_with("GET /v1/app/identity?nonce=") {
                let nonce = first_line
                    .split("nonce=")
                    .nth(1)
                    .unwrap_or("")
                    .split_whitespace()
                    .next()
                    .unwrap_or("");
                let body = sign_identity_response(&combined_key, nonce, &combined_base_srv);
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    body.len(),
                    body
                );
                stream.write_all(resp.as_bytes()).await.unwrap();
                stream.shutdown().await.unwrap();
            } else {
                if let Some(tx) = check_started_tx.take() {
                    let _ = tx.send(());
                }
                let mut sink = [0u8; 64];
                loop {
                    match stream.read(&mut sink).await {
                        Ok(0) | Err(_) => {
                            if let Some(tx) = check_closed_tx.take() {
                                let _ = tx.send(());
                            }
                            break;
                        }
                        Ok(_) => {}
                    }
                }
            }
        }
    });

    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    keychain
        .store_bearer_token("prof_cancel", "aura_dev_cancel")
        .unwrap();
    keychain
        .store_pinned_fingerprint("prof_cancel", &combined_fp)
        .unwrap();
    let transport = Arc::new(TransportService::new(keychain).unwrap());
    let profile = DesktopProfile {
        id: "prof_cancel".to_string(),
        name: "Cancel Test".to_string(),
        mode: ConnectionMode::Local,
        base_url: combined_base,
        workspace_path: None,
        mesh_remote_url: None,
        device_id: Some("dev_cancel".to_string()),
        pinned_fingerprint: Some(combined_fp),
        device_role: DeviceRole::Companion,
        remote_exec_enabled: false,
        workspaces: Vec::new(),
        primary_station_url: None,
        created_at: "2026-12-25T00:00:00Z".to_string(),
        updated_at: "2026-12-25T00:00:00Z".to_string(),
    };

    let tr_req = Arc::clone(&transport);
    let req_handle = tokio::spawn(async move {
        tr_req
            .api_request(
                &profile,
                ApiRequestInput {
                    profile_id: "prof_cancel".to_string(),
                    method: "POST".to_string(),
                    path: "/v1/app/ai/check".to_string(),
                    headers: HashMap::new(),
                    body: Some(r#"{"provider":"ollama"}"#.to_string()),
                    body_base64: None,
                    response_encoding: None,
                    skip_identity_cache: false,
                    timeout_ms: Some(200_000),
                    request_id: Some("req_ai_check_1".to_string()),
                },
            )
            .await
    });

    tokio::time::timeout(Duration::from_secs(5), check_started_rx)
        .await
        .unwrap()
        .unwrap();

    let cancel_start = Instant::now();
    let cancelled = transport.cancel_api_request("req_ai_check_1").unwrap();
    assert!(cancelled);

    let err = tokio::time::timeout(Duration::from_secs(2), req_handle)
        .await
        .unwrap()
        .unwrap()
        .unwrap_err();
    assert_eq!(err.code, ErrorCode::TransportFailed);
    assert!(err.message.contains("cancelled"));
    assert!(cancel_start.elapsed() < Duration::from_secs(2));

    tokio::time::timeout(Duration::from_secs(2), check_closed_rx)
        .await
        .unwrap()
        .unwrap();
    combined_server.await.unwrap();
}

#[tokio::test]
async fn reused_request_id_drop_does_not_evict_newer_inflight_cancel_entry() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base = format!("http://{addr}");
    let key = SigningKey::from_bytes(&[13u8; 32]);
    let fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(key.verifying_key().to_bytes()))
    );
    let base_srv = base.clone();
    let (req1_started_tx, req1_started_rx) = tokio::sync::oneshot::channel::<()>();
    let (req2_started_tx, req2_started_rx) = tokio::sync::oneshot::channel::<()>();

    let server = tokio::spawn(async move {
        let mut req1_tx = Some(req1_started_tx);
        let mut req2_tx = Some(req2_started_tx);
        for _ in 0..3 {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut req_buf = vec![0u8; 8192];
            let n = stream.read(&mut req_buf).await.unwrap();
            let req = String::from_utf8_lossy(&req_buf[..n]);
            let first_line = req.lines().next().unwrap_or("");
            if first_line.starts_with("GET /v1/app/identity?nonce=") {
                let nonce = first_line
                    .split("nonce=")
                    .nth(1)
                    .unwrap_or("")
                    .split_whitespace()
                    .next()
                    .unwrap_or("");
                let body = sign_identity_response(&key, nonce, &base_srv);
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    body.len(),
                    body
                );
                stream.write_all(resp.as_bytes()).await.unwrap();
                stream.shutdown().await.unwrap();
            } else {
                if let Some(tx) = req1_tx.take() {
                    let _ = tx.send(());
                } else if let Some(tx) = req2_tx.take() {
                    let _ = tx.send(());
                }
                tokio::spawn(async move {
                    let mut sink = [0u8; 64];
                    while matches!(stream.read(&mut sink).await, Ok(n) if n > 0) {}
                });
            }
        }
    });

    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    keychain
        .store_bearer_token("prof_reuse", "aura_dev_reuse")
        .unwrap();
    keychain
        .store_pinned_fingerprint("prof_reuse", &fp)
        .unwrap();
    let transport = Arc::new(TransportService::new(keychain).unwrap());
    let profile = DesktopProfile {
        id: "prof_reuse".to_string(),
        name: "Reuse Test".to_string(),
        mode: ConnectionMode::Local,
        base_url: base,
        workspace_path: None,
        mesh_remote_url: None,
        device_id: Some("dev_reuse".to_string()),
        pinned_fingerprint: Some(fp),
        device_role: DeviceRole::Companion,
        remote_exec_enabled: false,
        workspaces: Vec::new(),
        primary_station_url: None,
        created_at: "2026-12-25T00:00:00Z".to_string(),
        updated_at: "2026-12-25T00:00:00Z".to_string(),
    };

    let tr1 = Arc::clone(&transport);
    let p1 = profile.clone();
    let handle1 = tokio::spawn(async move {
        tr1.api_request(
            &p1,
            ApiRequestInput {
                profile_id: "prof_reuse".to_string(),
                method: "POST".to_string(),
                path: "/v1/app/ai/check".to_string(),
                headers: HashMap::new(),
                body: Some(r#"{"provider":"ollama"}"#.to_string()),
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: Some(200_000),
                request_id: Some("shared_req_id".to_string()),
            },
        )
        .await
    });

    tokio::time::timeout(Duration::from_secs(5), req1_started_rx)
        .await
        .unwrap()
        .unwrap();

    let tr2 = Arc::clone(&transport);
    let p2 = profile.clone();
    let handle2 = tokio::spawn(async move {
        tr2.api_request(
            &p2,
            ApiRequestInput {
                profile_id: "prof_reuse".to_string(),
                method: "POST".to_string(),
                path: "/v1/app/ai/check".to_string(),
                headers: HashMap::new(),
                body: Some(r#"{"provider":"ollama"}"#.to_string()),
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: Some(200_000),
                request_id: Some("shared_req_id".to_string()),
            },
        )
        .await
    });

    let err1 = tokio::time::timeout(Duration::from_secs(2), handle1)
        .await
        .unwrap()
        .unwrap()
        .unwrap_err();
    assert_eq!(err1.code, ErrorCode::TransportFailed);
    assert!(err1.message.contains("cancelled"));

    tokio::time::timeout(Duration::from_secs(5), req2_started_rx)
        .await
        .unwrap()
        .unwrap();

    let cancelled_second = transport.cancel_api_request("shared_req_id").unwrap();
    assert!(cancelled_second);

    let err2 = tokio::time::timeout(Duration::from_secs(2), handle2)
        .await
        .unwrap()
        .unwrap()
        .unwrap_err();
    assert_eq!(err2.code, ErrorCode::TransportFailed);
    assert!(err2.message.contains("cancelled"));
    server.await.unwrap();
}
