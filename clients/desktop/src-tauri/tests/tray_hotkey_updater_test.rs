use std::fs;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use aura_desktop_lib::daemon::DaemonSupervisor;
use aura_desktop_lib::desktop_ops::{
    build_operator_notification, default_summon_hotkey_for_os, execute_panic_kill_switch,
    validate_path_within_workspaces, HotkeyState, NotifyOperatorRequest, PanicKillSwitchRequest,
};
use aura_desktop_lib::error::ErrorCode;
use aura_desktop_lib::keychain::{KeychainService, MemorySecretStore};
use aura_desktop_lib::profiles::{ConnectionMode, ProfileStore, ProfileUpsertInput};
use aura_desktop_lib::transport::{IdentityProof, TransportService, WsFrameSink, WsManager};
use aura_desktop_lib::tray::{TrayController, TrayState};
use aura_desktop_lib::updater::{
    build_update_manifest_payload, embedded_tauri_config_json,
    extract_updater_endpoints_from_config, parse_minisign_pubkey, pinned_updater_pubkey,
    pinned_updater_pubkey_b64, validate_pinned_download_url, validate_pinned_endpoint_url,
    UpdateChannel, UpdateManifest, UpdaterService, PREVIEW_UPDATER_ENDPOINT,
    STABLE_UPDATER_ENDPOINT,
};
use aura_desktop_lib::AppState;
use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signer, SigningKey};
use futures_util::StreamExt;
use rand::rngs::OsRng;
use sha2::{Digest, Sha256};
use tempfile::tempdir;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio::sync::Notify;
use tokio_tungstenite::accept_async;
use tokio_tungstenite::tungstenite::Message;

#[test]
fn tray_states_hotkey_and_workspace_reveal_scoping() {
    let tray = TrayController::new();
    assert_eq!(tray.current().unwrap().state, TrayState::Idle);

    let pending = tray
        .update(TrayState::ApprovalPending, Some("1 pending"))
        .unwrap();
    assert_eq!(pending.badge, "approval_pending");
    assert!(pending.tooltip.contains("Approval Pending"));

    let mesh = tray.update(TrayState::MeshSync, None).unwrap();
    assert_eq!(mesh.badge, "mesh_sync");

    assert_eq!(default_summon_hotkey_for_os("macos"), "Cmd+Shift+Space");
    assert_eq!(default_summon_hotkey_for_os("linux"), "Ctrl+Shift+Space");
    assert_eq!(default_summon_hotkey_for_os("windows"), "Ctrl+Shift+Space");

    let hotkeys = HotkeyState::default();
    assert_eq!(hotkeys.set("Ctrl+Alt+A").unwrap(), "Ctrl+Alt+A");
    assert_eq!(
        hotkeys.set("Space").unwrap_err().code,
        ErrorCode::InvalidArgument
    );

    let dir = tempdir().unwrap();
    let ws = dir.path().join("allowed-ws");
    let inside = ws.join("src");
    let outside = dir.path().join("outside");
    fs::create_dir_all(&inside).unwrap();
    fs::create_dir_all(&outside).unwrap();

    validate_path_within_workspaces(&inside, std::slice::from_ref(&ws)).unwrap();
    assert_eq!(
        validate_path_within_workspaces(&outside, &[ws])
            .unwrap_err()
            .code,
        ErrorCode::InvalidArgument
    );
}

#[test]
fn notifications_deep_link_without_auto_approving() {
    let ok = build_operator_notification(NotifyOperatorRequest {
        title: "Approval Required".to_string(),
        body: "Tool execution awaits your confirmation".to_string(),
        deep_link_route: "/ops/approvals/tok-42".to_string(),
        session_id: Some("sess-1".to_string()),
        approval_token_id: Some("tok-42".to_string()),
        auto_approve: false,
    })
    .unwrap();
    assert!(!ok.auto_approve);
    assert_eq!(ok.deep_link_route, "/ops/approvals/tok-42");

    let forbidden = build_operator_notification(NotifyOperatorRequest {
        title: "Approval Required".to_string(),
        body: "Attempt auto approve".to_string(),
        deep_link_route: "/ops/approvals/tok-42".to_string(),
        session_id: None,
        approval_token_id: Some("tok-42".to_string()),
        auto_approve: true,
    })
    .unwrap_err();
    assert_eq!(forbidden.code, ErrorCode::InvalidArgument);

    let bad_route = build_operator_notification(NotifyOperatorRequest {
        title: "Bad".to_string(),
        body: "Bad route".to_string(),
        deep_link_route: "https://evil.example/phish".to_string(),
        session_id: None,
        approval_token_id: None,
        auto_approve: false,
    })
    .unwrap_err();
    assert_eq!(bad_route.code, ErrorCode::InvalidArgument);
}

#[test]
fn updater_rejects_tampered_downgrade_unsigned_or_non_https_manifests() {
    let signing_key = SigningKey::generate(&mut OsRng);
    let pubkey = signing_key.verifying_key().to_bytes();
    let updater = UpdaterService::new(pubkey, "0.1.0");

    let version = "0.2.0";
    let url = "https://github.com/anggasct/aura/releases/download/v0.2.0/aura-macos.app.tar.gz";
    let pub_date = "2026-12-20T12:00:00Z";
    let payload = build_update_manifest_payload(version, url, pub_date).unwrap();
    let sig = signing_key.sign(&payload);

    let valid = UpdateManifest {
        version: version.to_string(),
        url: url.to_string(),
        pub_date: pub_date.to_string(),
        notes: "Security & craft release".to_string(),
        signature_b64: BASE64.encode(sig.to_bytes()),
    };

    let downgrade_payload = build_update_manifest_payload("0.0.9", url, pub_date).unwrap();
    let downgrade_sig = signing_key.sign(&downgrade_payload);
    let downgrade = UpdateManifest {
        version: "0.0.9".to_string(),
        url: url.to_string(),
        pub_date: pub_date.to_string(),
        notes: "Downgrade attempt".to_string(),
        signature_b64: BASE64.encode(downgrade_sig.to_bytes()),
    };
    assert_eq!(
        updater
            .stage_verified_manifest(&downgrade)
            .unwrap_err()
            .code,
        ErrorCode::UpdateRejected
    );

    let mut tampered = valid.clone();
    tampered.url = "https://evil.example/aura-0.2.0.tar.gz".to_string();
    assert_eq!(
        updater.stage_verified_manifest(&tampered).unwrap_err().code,
        ErrorCode::UpdateRejected
    );

    let mut non_https = valid.clone();
    non_https.url =
        "http://github.com/anggasct/aura/releases/download/v0.2.0/aura-macos.app.tar.gz"
            .to_string();
    assert_eq!(
        updater
            .stage_verified_manifest(&non_https)
            .unwrap_err()
            .code,
        ErrorCode::UpdateRejected
    );

    let mut unsigned = valid.clone();
    unsigned.signature_b64 = String::new();
    assert_eq!(
        updater.stage_verified_manifest(&unsigned).unwrap_err().code,
        ErrorCode::UpdateRejected
    );

    let verified = updater.stage_verified_manifest(&valid).unwrap();
    assert!(verified.verified);
    assert_eq!(verified.version, "0.2.0");

    assert_eq!(
        updater.install_staged(false).unwrap_err().code,
        ErrorCode::UserPresenceRequired
    );
    let installed = updater.install_staged(true).unwrap();
    assert!(installed.installed);
    assert_eq!(installed.version, "0.2.0");

    let mut raw_minisign = Vec::with_capacity(42);
    raw_minisign.extend_from_slice(b"Ed");
    raw_minisign.extend_from_slice(&[1, 2, 3, 4, 5, 6, 7, 8]);
    raw_minisign.extend_from_slice(&pubkey);
    let minisign_text = format!(
        "untrusted comment: minisign public key\n{}\n",
        BASE64.encode(&raw_minisign)
    );
    let parsed = parse_minisign_pubkey(&BASE64.encode(minisign_text.as_bytes())).unwrap();
    assert_eq!(parsed, pubkey);

    let mut bad_prefix = raw_minisign.clone();
    bad_prefix[0] = b'R';
    bad_prefix[1] = b'W';
    let bad_minisign = format!(
        "untrusted comment: minisign public key\n{}\n",
        BASE64.encode(&bad_prefix)
    );
    assert_eq!(
        parse_minisign_pubkey(&BASE64.encode(bad_minisign.as_bytes()))
            .unwrap_err()
            .code,
        ErrorCode::UpdateRejected
    );
}

#[test]
fn app_state_uses_single_source_tauri_conf_pubkey_and_github_endpoints() {
    let dir = tempdir().unwrap();
    let state = AppState::build(dir.path().to_path_buf()).unwrap();
    let raw_conf = embedded_tauri_config_json();
    let conf_json: serde_json::Value = serde_json::from_str(raw_conf).unwrap();
    let expected_b64 = conf_json["plugins"]["updater"]["pubkey"].as_str().unwrap();

    assert_eq!(pinned_updater_pubkey_b64().unwrap(), expected_b64);
    let expected_key = parse_minisign_pubkey(expected_b64).unwrap();
    assert_eq!(*state.updater.pinned_pubkey(), expected_key);
    let pinned = pinned_updater_pubkey().unwrap();
    assert_eq!(*state.updater.pinned_pubkey(), pinned);

    let endpoints = extract_updater_endpoints_from_config(raw_conf).unwrap();
    assert_eq!(endpoints, vec![STABLE_UPDATER_ENDPOINT.to_string()]);
    let stable_url = UpdateChannel::Stable.endpoint_url();
    let preview_url = UpdateChannel::Preview.endpoint_url();
    assert_eq!(stable_url, STABLE_UPDATER_ENDPOINT);
    assert_eq!(preview_url, PREVIEW_UPDATER_ENDPOINT);
    assert!(validate_pinned_endpoint_url(STABLE_UPDATER_ENDPOINT).is_ok());
    assert!(validate_pinned_endpoint_url(PREVIEW_UPDATER_ENDPOINT).is_ok());
    let win_asset = "https://github.com/anggasct/aura/releases/download/v0.2.0/aura-setup.exe";
    assert!(validate_pinned_download_url(win_asset).is_ok());
    let bad_err =
        validate_pinned_download_url("https://releases.aura.kirana.dev/desktop/setup.exe")
            .unwrap_err();
    assert_eq!(bad_err.code, ErrorCode::UpdateRejected);
}

struct NoopSink;
impl WsFrameSink for NoopSink {
    fn on_text(&self, _connection_id: &str, _text: String) {}
    fn on_binary(&self, _connection_id: &str, _bytes: Vec<u8>) {}
    fn on_closed(&self, _connection_id: &str, _reason: String) {}
}

#[tokio::test]
async fn panic_kill_switch_broadcasts_valid_hub_frames_and_stops_daemon() {
    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    let transport = TransportService::new(keychain.clone()).unwrap();
    let ws = WsManager::new(keychain.clone());
    let daemon = DaemonSupervisor::new(Duration::from_secs(2));

    let server_key = SigningKey::generate(&mut OsRng);
    let pub_bytes = server_key.verifying_key().to_bytes();
    let fp = format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes)));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");
    let base_url_clone = base_url.clone();
    let received_frames = Arc::new(Mutex::new(Vec::<String>::new()));
    let received_clone = received_frames.clone();
    let frame_notify = Arc::new(Notify::new());
    let frame_notify_clone = frame_notify.clone();

    let server = tokio::spawn(async move {
        let (mut id_sock, _) = listener.accept().await.unwrap();
        let mut buf = vec![0u8; 4096];
        let n = id_sock.read(&mut buf).await.unwrap();
        let req_text = String::from_utf8_lossy(&buf[..n]);
        let target = req_text
            .lines()
            .next()
            .unwrap()
            .split_whitespace()
            .nth(1)
            .unwrap();
        let nonce = target.trim_start_matches("/v1/app/identity?nonce=");
        let nonce_bytes = hex::decode(nonce).unwrap();
        let mut msg = Vec::new();
        msg.extend_from_slice(b"aura-app-identity-v1");
        msg.push(0);
        msg.extend_from_slice(&nonce_bytes);
        msg.push(0);
        msg.extend_from_slice(base_url_clone.as_bytes());
        let sig = server_key.sign(&msg);
        let proof = IdentityProof {
            protocol_version: 1,
            api_level: 2,
            boot_id: String::new(),
            fingerprint: format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes))),
            public_key_ed25519: BASE64.encode(pub_bytes),
            public_base_url: base_url_clone,
            nonce: nonce.to_string(),
            signature: BASE64.encode(sig.to_bytes()),
        };
        let body = serde_json::to_string(&proof).unwrap();
        let resp = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        );
        id_sock.write_all(resp.as_bytes()).await.unwrap();
        let _ = id_sock.shutdown().await;

        let (ws_sock, _) = listener.accept().await.unwrap();
        let mut stream = accept_async(ws_sock).await.unwrap();
        while let Some(Ok(Message::Text(txt))) = stream.next().await {
            received_clone.lock().unwrap().push(txt.to_string());
            frame_notify_clone.notify_waiters();
        }
    });

    keychain
        .store_bearer_token("panicprof", "aura_dev_panic")
        .unwrap();
    keychain.store_pinned_fingerprint("panicprof", &fp).unwrap();

    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "panicprof".to_string(),
            name: "Panic Test".to_string(),
            mode: ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev-p".to_string()),
            pinned_fingerprint: Some(fp),
        })
        .unwrap();

    ws.connect(
        "p1",
        &profile,
        &transport,
        "/v1/app/realtime",
        Arc::new(NoopSink),
    )
    .await
    .unwrap();

    let report = execute_panic_kill_switch(
        PanicKillSwitchRequest {
            stop_local_daemon: true,
            active_session_ids: vec!["sess-alpha".to_string()],
            reason: Some("emergency".to_string()),
        },
        &ws,
        &daemon,
    )
    .await
    .unwrap();

    assert_eq!(report.abort_event, "desktop.control.abort");
    assert_eq!(report.notified_ws_connections, 1);
    assert_eq!(report.cancelled_sessions, vec!["sess-alpha".to_string()]);
    assert!(report.local_daemon_stopped);

    tokio::time::timeout(Duration::from_secs(3), async {
        loop {
            if received_frames.lock().unwrap().len() >= 3 {
                break;
            }
            frame_notify.notified().await;
        }
    })
    .await
    .unwrap();

    let frames = received_frames.lock().unwrap().clone();
    assert!(frames.iter().any(|f| {
        let v: serde_json::Value = serde_json::from_str(f).unwrap();
        v["stream"] == "desktop" && v["type"] == "desktop.control.abort"
    }));
    assert!(frames.iter().any(|f| {
        let v: serde_json::Value = serde_json::from_str(f).unwrap();
        v["stream"] == "chat" && v["type"] == "turn.cancel" && v["session_id"] == "sess-alpha"
    }));

    ws.close("p1").await.unwrap();
    server.abort();
}
