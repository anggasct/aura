use std::collections::HashMap;
use std::fs;
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use aura_desktop_lib::error::{DesktopError, ErrorCode};
use aura_desktop_lib::keychain::{
    build_unlock_message, KeychainService, MemorySecretStore, UnlockChallenge, UserPresencePrompter,
};
use aura_desktop_lib::profiles::{ConnectionMode, ProfileStore, ProfileUpsertInput};
use aura_desktop_lib::transport::{
    build_ws_url, verify_server_identity_proof, ApiRequestInput, IdentityProof, PairRemoteRequest,
    TransportService, WsFrameSink, WsManager,
};
use aura_desktop_lib::updater::audit_capabilities_json;
use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signature, Signer, SigningKey, VerifyingKey};
use futures_util::{SinkExt, StreamExt};
use rand::rngs::OsRng;
use sha2::{Digest, Sha256};
use tempfile::tempdir;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio::sync::Notify;
use tokio_tungstenite::accept_hdr_async;
use tokio_tungstenite::tungstenite::handshake::server::{Request, Response};
use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;
use tokio_tungstenite::tungstenite::protocol::CloseFrame;
use tokio_tungstenite::tungstenite::Message;

struct FixedPrompter(bool);
impl UserPresencePrompter for FixedPrompter {
    fn confirm(&self, _summary: &str) -> Result<bool, DesktopError> {
        Ok(self.0)
    }
}

fn sign_identity_proof(signing_key: &SigningKey, nonce_hex: &str, base_url: &str) -> IdentityProof {
    let pub_bytes = signing_key.verifying_key().to_bytes();
    let fp = format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes)));
    let nonce_bytes = hex::decode(nonce_hex).unwrap();
    let mut msg = Vec::new();
    msg.extend_from_slice(b"aura-app-identity-v1");
    msg.push(0);
    msg.extend_from_slice(&nonce_bytes);
    msg.push(0);
    msg.extend_from_slice(base_url.as_bytes());
    let sig = signing_key.sign(&msg);
    IdentityProof {
        protocol_version: 1,
        api_level: 2,
        boot_id: String::new(),
        fingerprint: fp,
        public_key_ed25519: BASE64.encode(pub_bytes),
        public_base_url: base_url.to_string(),
        nonce: nonce_hex.to_string(),
        signature: BASE64.encode(sig.to_bytes()),
    }
}

async fn spawn_mock_aura_http(
    server_key: SigningKey,
    issued_token: String,
    expected_device_id: String,
) -> (String, tokio::task::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");
    let base_url_clone = base_url.clone();

    let handle = tokio::spawn(async move {
        let mut poll_count = 0usize;
        loop {
            let Ok((mut socket, _)) = listener.accept().await else {
                break;
            };
            let mut buf = vec![0u8; 8192];
            let Ok(n) = socket.read(&mut buf).await else {
                continue;
            };
            if n == 0 {
                continue;
            }
            let req_text = String::from_utf8_lossy(&buf[..n]).to_string();
            let first_line = req_text.lines().next().unwrap_or("");
            let parts: Vec<&str> = first_line.split_whitespace().collect();
            let method = parts.first().copied().unwrap_or("");
            let target = parts.get(1).copied().unwrap_or("");

            let (status, body) = if method == "GET" && target.starts_with("/v1/app/identity?nonce=")
            {
                let nonce = target.trim_start_matches("/v1/app/identity?nonce=");
                let proof = sign_identity_proof(&server_key, nonce, &base_url_clone);
                ("200 OK", serde_json::to_string(&proof).unwrap())
            } else if method == "POST" && target == "/v1/app/pair/redeem" {
                (
                    "202 Accepted",
                    serde_json::json!({
                        "request_id": "req-123",
                        "poll_token": "poll-secret-xyz",
                        "expires_at": "2099-01-01T00:00:00Z"
                    })
                    .to_string(),
                )
            } else if method == "GET" && target == "/v1/app/pair/status/req-123" {
                poll_count += 1;
                if poll_count == 1 {
                    (
                        "200 OK",
                        serde_json::json!({
                            "request_id": "req-123",
                            "state": "pending"
                        })
                        .to_string(),
                    )
                } else {
                    (
                        "200 OK",
                        serde_json::json!({
                            "request_id": "req-123",
                            "state": "approved",
                            "device_id": expected_device_id,
                            "credential": issued_token
                        })
                        .to_string(),
                    )
                }
            } else if method == "GET" && target == "/v1/app/web/me" {
                let expected_auth = format!("authorization: bearer {}", issued_token);
                let has_auth = req_text
                    .lines()
                    .any(|l| l.to_ascii_lowercase().trim() == expected_auth.to_ascii_lowercase());
                let has_spoofed = req_text
                    .lines()
                    .any(|l| l.to_ascii_lowercase().starts_with("x-forwarded-for:"));
                if has_auth && !has_spoofed {
                    (
                        "200 OK",
                        serde_json::json!({
                            "device_id": expected_device_id,
                            "ok": true
                        })
                        .to_string(),
                    )
                } else {
                    (
                        "401 Unauthorized",
                        r#"{"error":"unauthorized"}"#.to_string(),
                    )
                }
            } else {
                ("404 Not Found", r#"{"error":"not_found"}"#.to_string())
            };

            let resp = format!(
                "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nSet-Cookie: should_strip=1\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            let _ = socket.write_all(resp.as_bytes()).await;
            let _ = socket.shutdown().await;
        }
    });

    (base_url, handle)
}

#[tokio::test]
async fn keychain_zero_leak_pairing_and_proxied_api_request() {
    let dir = tempdir().unwrap();
    let mem_store = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem_store.clone());
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let transport = TransportService::new(keychain.clone()).unwrap();

    let server_key = SigningKey::generate(&mut OsRng);
    let expected_fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(server_key.verifying_key().to_bytes()))
    );
    let secret_token = "aura_dev_super_secret_token_9999".to_string();
    let (base_url, server_task) = spawn_mock_aura_http(
        server_key,
        secret_token.clone(),
        "dev-desktop-01".to_string(),
    )
    .await;

    let bad_hybrid = profiles
        .upsert(ProfileUpsertInput {
            id: "badhybrid".to_string(),
            name: "Bad Hybrid".to_string(),
            mode: ConnectionMode::Hybrid,
            base_url: "https://remote.example.com".to_string(),
            workspace_path: None,
            mesh_remote_url: Some("https://aura.kirana.dev".to_string()),
            device_id: None,
            pinned_fingerprint: None,
        })
        .unwrap_err();
    assert_eq!(bad_hybrid.code, ErrorCode::InvalidArgument);

    profiles
        .upsert(ProfileUpsertInput {
            id: "home".to_string(),
            name: "Home Aura".to_string(),
            mode: ConnectionMode::Local,
            base_url: base_url.clone(),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: None,
            pinned_fingerprint: None,
        })
        .unwrap();

    let paired = transport
        .pair_remote(
            PairRemoteRequest {
                profile_id: "home".to_string(),
                base_url: base_url.clone(),
                setup_code: "ABCD-1234".to_string(),
                device_name: "ThinkPad".to_string(),
                expected_fingerprint: Some(expected_fp.clone()),
                requested_capabilities: vec!["chat".to_string(), "approvals".to_string()],
                poll_timeout_secs: 5,
                poll_interval_ms: 25,
            },
            Some(&profiles),
        )
        .await
        .unwrap();

    assert!(paired.paired);
    assert_eq!(paired.device_id, "dev-desktop-01");
    assert_eq!(paired.server_fingerprint, expected_fp);

    let paired_json = serde_json::to_string(&paired).unwrap();
    assert!(!paired_json.contains(&secret_token));

    let profiles_disk = fs::read_to_string(dir.path().join("profiles.json")).unwrap();
    assert!(!profiles_disk.contains(&secret_token));
    assert!(!profiles_disk.contains("ed25519_seed"));

    let profile = profiles.get("home").unwrap();
    let mut spoof_headers = HashMap::new();
    spoof_headers.insert("X-Forwarded-For".to_string(), "1.2.3.4".to_string());
    let resp = transport
        .api_request(
            &profile,
            ApiRequestInput {
                profile_id: "home".to_string(),
                method: "GET".to_string(),
                path: "/v1/app/web/me".to_string(),
                headers: spoof_headers,
                body: None,
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
        .unwrap();

    assert_eq!(resp.status, 200);
    assert!(!resp.headers.contains_key("set-cookie"));
    assert!(resp.body.contains("dev-desktop-01"));

    let bad_query = transport
        .api_request(
            &profile,
            ApiRequestInput {
                profile_id: "home".to_string(),
                method: "GET".to_string(),
                path: "/v1/app/web/me?token=leak".to_string(),
                headers: HashMap::new(),
                body: None,
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
        .unwrap_err();
    assert_eq!(bad_query.code, ErrorCode::InvalidArgument);

    let mut tampered_profile = profile.clone();
    tampered_profile.pinned_fingerprint = Some(format!("sha256:{}", "0".repeat(64)));
    let mismatch = transport
        .resolve_authoritative_fingerprint(&tampered_profile)
        .unwrap_err();
    assert_eq!(mismatch.code, ErrorCode::FingerprintMismatch);

    assert_eq!(
        build_ws_url("http://aura.kirana.dev", "/v1/app/realtime")
            .unwrap_err()
            .code,
        ErrorCode::InvalidArgument
    );

    profiles.delete("home", &keychain).unwrap();
    assert!(mem_store.snapshot_keys().is_empty());

    server_task.abort();
}

#[test]
fn ed25519_identity_proof_and_fingerprint_pinning_fail_closed() {
    let server_key = SigningKey::generate(&mut OsRng);
    let nonce = "0123456789abcdef0123456789abcdef";
    let url = "https://aura.kirana.dev";
    let proof = sign_identity_proof(&server_key, nonce, url);

    let verified =
        verify_server_identity_proof(&proof, nonce, url, Some(&proof.fingerprint)).unwrap();
    assert_eq!(verified.fingerprint, proof.fingerprint);

    let wrong_pin = "sha256:0000000000000000000000000000000000000000000000000000000000000000";
    let err = verify_server_identity_proof(&proof, nonce, url, Some(wrong_pin)).unwrap_err();
    assert_eq!(err.code, ErrorCode::FingerprintMismatch);

    let mut tampered_sig = proof.clone();
    tampered_sig.signature = BASE64.encode([0u8; 64]);
    let err = verify_server_identity_proof(&tampered_sig, nonce, url, None).unwrap_err();
    assert_eq!(err.code, ErrorCode::SignatureInvalid);

    let err = verify_server_identity_proof(&proof, "fedcba9876543210fedcba9876543210", url, None)
        .unwrap_err();
    assert_eq!(err.code, ErrorCode::IdentityMismatch);
}

#[test]
fn canonical_unlock_challenge_signing_requires_user_presence() {
    let mem_store = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem_store);
    let pub_b64 = keychain.generate_or_load_ed25519_pubkey("work").unwrap();
    let pub_bytes: [u8; 32] = BASE64.decode(&pub_b64).unwrap().try_into().unwrap();
    let vk = VerifyingKey::from_bytes(&pub_bytes).unwrap();

    let digest = "a".repeat(64);
    let nonce = "b".repeat(32);

    let challenges = vec![
        UnlockChallenge::Approval {
            token_id: "tok-1".to_string(),
            device_id: "dev-1".to_string(),
            arguments_digest: digest.clone(),
            preview_digest: digest.clone(),
            nonce: nonce.clone(),
            action: "approve".to_string(),
        },
        UnlockChallenge::Operation {
            operation_id: "sessions.rewind".to_string(),
            device_id: "dev-1".to_string(),
            request_digest: digest.clone(),
            preview_digest: String::new(),
            nonce: nonce.clone(),
        },
        UnlockChallenge::ConfigApply {
            device_id: "dev-1".to_string(),
            nonce: nonce.clone(),
            base_revision: 7,
            payload_sha256: digest,
        },
        UnlockChallenge::ReviewerResume {
            device_id: "dev-1".to_string(),
            nonce,
        },
    ];

    let deny = FixedPrompter(false);
    let allow = FixedPrompter(true);

    for challenge in challenges {
        let denied = keychain
            .sign_unlock_challenge_with_prompter("work", &challenge, &deny)
            .unwrap_err();
        assert_eq!(denied.code, ErrorCode::UserPresenceRequired);

        let signed = keychain
            .sign_unlock_challenge_with_prompter("work", &challenge, &allow)
            .unwrap();
        assert_eq!(signed.sig_format, "ed25519");
        let sig_bytes: [u8; 64] = BASE64
            .decode(&signed.signature_b64)
            .unwrap()
            .try_into()
            .unwrap();
        let sig = Signature::from_bytes(&sig_bytes);
        let msg = build_unlock_message(&challenge).unwrap();
        vk.verify_strict(&msg, &sig).unwrap();
    }
}

#[test]
fn capabilities_default_json_enforces_least_privilege() {
    let cap_path = Path::new(env!("CARGO_MANIFEST_DIR")).join("capabilities/default.json");
    let raw = fs::read_to_string(&cap_path).unwrap();
    let granted = audit_capabilities_json(&raw).unwrap();
    assert!(!granted.is_empty());

    for forbidden in [
        r#"{"permissions":["shell:allow-execute"]}"#,
        r#"{"permissions":["fs:allow-read-all"]}"#,
        r#"{"permissions":["http:default"]}"#,
        r#"{"permissions":["core:*"]}"#,
    ] {
        let err = audit_capabilities_json(forbidden).unwrap_err();
        assert_eq!(err.code, ErrorCode::CapabilityViolation);
    }
}

struct RecordingSink {
    texts: Mutex<Vec<String>>,
    binaries: Mutex<Vec<Vec<u8>>>,
    closed_reasons: Mutex<Vec<String>>,
    notify: Notify,
}

impl WsFrameSink for RecordingSink {
    fn on_text(&self, _connection_id: &str, text: String) {
        self.texts.lock().unwrap().push(text);
        self.notify.notify_waiters();
    }

    fn on_binary(&self, _connection_id: &str, bytes: Vec<u8>) {
        self.binaries.lock().unwrap().push(bytes);
        self.notify.notify_waiters();
    }

    fn on_closed(&self, _connection_id: &str, reason: String) {
        self.closed_reasons.lock().unwrap().push(reason);
        self.notify.notify_waiters();
    }
}

#[tokio::test]
async fn multiplexed_ws_attaches_keychain_bearer_and_relays_text_and_binary() {
    let mem_store = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem_store);
    let transport = TransportService::new(keychain.clone()).unwrap();
    let ws = WsManager::new(keychain.clone());

    let server_key = SigningKey::generate(&mut OsRng);
    let fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(server_key.verifying_key().to_bytes()))
    );
    let token = "aura_dev_ws_secret_42";

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");
    let base_url_clone = base_url.clone();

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
        let proof = sign_identity_proof(&server_key, nonce, &base_url_clone);
        let body = serde_json::to_string(&proof).unwrap();
        let resp = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        );
        id_sock.write_all(resp.as_bytes()).await.unwrap();
        let _ = id_sock.shutdown().await;

        let (ws_sock, _) = listener.accept().await.unwrap();
        let expected_auth = format!("Bearer {token}");
        let mut ws_stream = accept_hdr_async(ws_sock, move |req: &Request, resp: Response| {
            let auth = req
                .headers()
                .get("authorization")
                .and_then(|v| v.to_str().ok())
                .unwrap_or("");
            assert_eq!(auth, expected_auth);
            Ok(resp)
        })
        .await
        .unwrap();

        while let Some(Ok(msg)) = ws_stream.next().await {
            match msg {
                Message::Text(t) => {
                    ws_stream
                        .send(Message::Text(format!("echo:{t}").into()))
                        .await
                        .unwrap();
                }
                Message::Binary(b) => {
                    ws_stream.send(Message::Binary(b)).await.unwrap();
                }
                Message::Close(_) => break,
                _ => {}
            }
        }
    });

    keychain.store_bearer_token("wsprof", token).unwrap();
    keychain.store_pinned_fingerprint("wsprof", &fp).unwrap();

    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "wsprof".to_string(),
            name: "WS Profile".to_string(),
            mode: ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev-ws".to_string()),
            pinned_fingerprint: Some(fp),
        })
        .unwrap();

    let sink = Arc::new(RecordingSink {
        texts: Mutex::new(Vec::new()),
        binaries: Mutex::new(Vec::new()),
        closed_reasons: Mutex::new(Vec::new()),
        notify: Notify::new(),
    });

    ws.connect(
        "conn-1",
        &profile,
        &transport,
        "/v1/app/realtime",
        sink.clone(),
    )
    .await
    .unwrap();
    assert_eq!(ws.active_count(), 1);
    ws.send_text("conn-1", r#"{"type":"ping"}"#.to_string())
        .await
        .unwrap();
    ws.send_binary("conn-1", vec![0x10, 0x01, 0x02, 0x03])
        .await
        .unwrap();

    tokio::time::timeout(Duration::from_secs(3), async {
        loop {
            let ready =
                !sink.texts.lock().unwrap().is_empty() && !sink.binaries.lock().unwrap().is_empty();
            if ready {
                break;
            }
            sink.notify.notified().await;
        }
    })
    .await
    .unwrap();

    assert_eq!(
        sink.texts.lock().unwrap().as_slice(),
        &[r#"echo:{"type":"ping"}"#.to_string()]
    );
    assert_eq!(
        sink.binaries.lock().unwrap().as_slice(),
        &[vec![0x10, 0x01, 0x02, 0x03]]
    );

    ws.close("conn-1").await.unwrap();
    assert_eq!(ws.active_count(), 0);
    server.abort();
}

#[tokio::test]
async fn proxied_api_request_decodes_body_base64_matching_sha256() {
    let mem_store = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem_store);
    let transport = TransportService::new(keychain.clone()).unwrap();

    let server_key = SigningKey::generate(&mut OsRng);
    let fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(server_key.verifying_key().to_bytes()))
    );
    let token = "aura_dev_upload_secret";
    let raw_bytes: Vec<u8> = vec![
        0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0x80, 0xfe, 0x01, 0x02,
    ];
    let expected_sha = hex::encode(Sha256::digest(&raw_bytes));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");
    let base_url_clone = base_url.clone();
    let expected_sha_clone = expected_sha.clone();

    let server = tokio::spawn(async move {
        for _ in 0..2 {
            let Ok((mut socket, _)) = listener.accept().await else {
                break;
            };
            let mut req_buf = Vec::new();
            let mut tmp = [0u8; 4096];
            loop {
                let n = socket.read(&mut tmp).await.unwrap();
                if n == 0 {
                    break;
                }
                req_buf.extend_from_slice(&tmp[..n]);
                if let Some(pos) = req_buf.windows(4).position(|w| w == b"\r\n\r\n") {
                    let header_end = pos + 4;
                    let header_str = String::from_utf8_lossy(&req_buf[..header_end]).to_string();
                    let content_len = header_str
                        .lines()
                        .find_map(|line| {
                            let (k, v) = line.split_once(':')?;
                            if k.eq_ignore_ascii_case("content-length") {
                                v.trim().parse::<usize>().ok()
                            } else {
                                None
                            }
                        })
                        .unwrap_or(0);
                    while req_buf.len() < header_end + content_len {
                        let more = socket.read(&mut tmp).await.unwrap();
                        if more == 0 {
                            break;
                        }
                        req_buf.extend_from_slice(&tmp[..more]);
                    }
                    let first_line = header_str.lines().next().unwrap_or("");
                    let parts: Vec<&str> = first_line.split_whitespace().collect();
                    let method = parts.first().copied().unwrap_or("");
                    let target = parts.get(1).copied().unwrap_or("");
                    let end = (header_end + content_len).min(req_buf.len());
                    let body_slice = &req_buf[header_end..end];

                    let (status, resp_body) =
                        if method == "GET" && target.starts_with("/v1/app/identity?nonce=") {
                            let nonce = target.trim_start_matches("/v1/app/identity?nonce=");
                            let proof = sign_identity_proof(&server_key, nonce, &base_url_clone);
                            ("200 OK", serde_json::to_string(&proof).unwrap())
                        } else if method == "POST" && target == "/v1/app/attachments" {
                            let got_sha = hex::encode(Sha256::digest(body_slice));
                            if got_sha == expected_sha_clone {
                                (
                                    "200 OK",
                                    serde_json::json!({
                                        "sha256": got_sha,
                                        "size": body_slice.len()
                                    })
                                    .to_string(),
                                )
                            } else {
                                (
                                    "400 Bad Request",
                                    serde_json::json!({
                                        "error": {
                                            "code": "sha256_mismatch",
                                            "message": "content sha256 mismatch"
                                        }
                                    })
                                    .to_string(),
                                )
                            }
                        } else {
                            ("404 Not Found", r#"{"error":"not_found"}"#.to_string())
                        };

                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resp_body}",
                        resp_body.len()
                    );
                    let _ = socket.write_all(resp.as_bytes()).await;
                    let _ = socket.shutdown().await;
                    break;
                }
            }
        }
    });

    keychain.store_bearer_token("binprof", token).unwrap();
    keychain.store_pinned_fingerprint("binprof", &fp).unwrap();

    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "binprof".to_string(),
            name: "Binary Upload".to_string(),
            mode: ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev-bin".to_string()),
            pinned_fingerprint: Some(fp),
        })
        .unwrap();

    let invalid_err = transport
        .api_request(
            &profile,
            ApiRequestInput {
                profile_id: "binprof".to_string(),
                method: "POST".to_string(),
                path: "/v1/app/attachments".to_string(),
                headers: HashMap::new(),
                body: None,
                body_base64: Some("not!valid!base64".to_string()),
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
        .unwrap_err();
    assert_eq!(invalid_err.code, ErrorCode::InvalidArgument);

    let mut headers = HashMap::new();
    headers.insert("Content-Type".to_string(), "image/png".to_string());
    headers.insert("X-Aura-Content-SHA256".to_string(), expected_sha.clone());
    let resp = transport
        .api_request(
            &profile,
            ApiRequestInput {
                profile_id: "binprof".to_string(),
                method: "POST".to_string(),
                path: "/v1/app/attachments".to_string(),
                headers,
                body: None,
                body_base64: Some(BASE64.encode(&raw_bytes)),
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
        .unwrap();
    assert_eq!(resp.status, 200);
    assert!(resp.body.contains(&expected_sha));

    server.abort();
}

#[tokio::test]
async fn ws_close_code_4001_emits_device_revoked_reason() {
    let mem_store = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem_store);
    let transport = TransportService::new(keychain.clone()).unwrap();
    let ws = WsManager::new(keychain.clone());

    let server_key = SigningKey::generate(&mut OsRng);
    let fp = format!(
        "sha256:{}",
        hex::encode(Sha256::digest(server_key.verifying_key().to_bytes()))
    );
    let token = "aura_dev_ws_revoke";

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");
    let base_url_clone = base_url.clone();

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
        let proof = sign_identity_proof(&server_key, nonce, &base_url_clone);
        let body = serde_json::to_string(&proof).unwrap();
        let resp = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        );
        id_sock.write_all(resp.as_bytes()).await.unwrap();
        let _ = id_sock.shutdown().await;

        let (ws_sock, _) = listener.accept().await.unwrap();
        let mut ws_stream = accept_hdr_async(ws_sock, |req: &Request, resp: Response| {
            assert_eq!(
                req.uri().path_and_query().map(|pq| pq.as_str()),
                Some("/v1/app/realtime?hub_epoch=epoch-1&last_ws_seq=9")
            );
            Ok(resp)
        })
        .await
        .unwrap();

        ws_stream
            .send(Message::Close(Some(CloseFrame {
                code: CloseCode::from(4001u16),
                reason: String::from("device_revoked").into(),
            })))
            .await
            .unwrap();
    });

    keychain.store_bearer_token("wsrev", token).unwrap();
    keychain.store_pinned_fingerprint("wsrev", &fp).unwrap();

    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "wsrev".to_string(),
            name: "WS Revoke".to_string(),
            mode: ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev-rev".to_string()),
            pinned_fingerprint: Some(fp),
        })
        .unwrap();

    let sink = Arc::new(RecordingSink {
        texts: Mutex::new(Vec::new()),
        binaries: Mutex::new(Vec::new()),
        closed_reasons: Mutex::new(Vec::new()),
        notify: Notify::new(),
    });

    ws.connect(
        "conn-rev",
        &profile,
        &transport,
        "/v1/app/realtime?hub_epoch=epoch-1&last_ws_seq=9",
        sink.clone(),
    )
    .await
    .unwrap();

    tokio::time::timeout(Duration::from_secs(3), async {
        loop {
            if !sink.closed_reasons.lock().unwrap().is_empty() {
                break;
            }
            sink.notify.notified().await;
        }
    })
    .await
    .unwrap();

    assert_eq!(
        sink.closed_reasons.lock().unwrap().as_slice(),
        &["device_revoked".to_string()]
    );
    server.abort();
}
