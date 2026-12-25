#[cfg(unix)]
use std::collections::HashSet;
use std::fs;
use std::sync::Arc;
use std::time::{Duration, Instant};

#[cfg(unix)]
use aura_astral_driver::AstralRuntime;
#[cfg(unix)]
use aura_desktop_lib::astral::AstralController;
use aura_desktop_lib::daemon::{
    honest_containment_profile_for_os, perform_loopback_setup_claim, resolve_loopback_bind,
    verify_sidecar_sha256, BackoffDecision, CrashBackoffTracker, EXIT_CODE_RESTART_REQUESTED,
};
#[cfg(unix)]
use aura_desktop_lib::daemon::{DaemonLifecycleState, DaemonStartRequest, DaemonSupervisor};
use aura_desktop_lib::error::ErrorCode;
use aura_desktop_lib::keychain::{KeychainService, MemorySecretStore};
use aura_desktop_lib::transport::IdentityProof;
use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signer, SigningKey};
use rand::rngs::OsRng;
use sha2::{Digest, Sha256};
use tempfile::tempdir;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;

fn sha256_file_hex(path: &std::path::Path) -> String {
    let bytes = fs::read(path).unwrap();
    hex::encode(Sha256::digest(&bytes))
}

#[test]
fn sidecar_sha256_verification_fails_closed_on_mismatch() {
    let dir = tempdir().unwrap();
    let bin = dir.path().join("aura-sidecar");
    fs::write(&bin, b"genuine-aura-binary-bytes").unwrap();
    let good_digest = sha256_file_hex(&bin);

    assert_eq!(
        verify_sidecar_sha256(&bin, &good_digest).unwrap(),
        good_digest
    );

    let wrong_digest = "0".repeat(64);
    let err = verify_sidecar_sha256(&bin, &wrong_digest).unwrap_err();
    assert_eq!(err.code, ErrorCode::SidecarHashMismatch);

    let err = verify_sidecar_sha256(&bin, "not-hex").unwrap_err();
    assert_eq!(err.code, ErrorCode::SidecarInvalid);

    let err = verify_sidecar_sha256(&dir.path().join("missing"), &good_digest).unwrap_err();
    assert_eq!(err.code, ErrorCode::SidecarInvalid);
}

#[test]
fn loopback_bind_rejects_non_loopback_addresses() {
    assert!(resolve_loopback_bind("0.0.0.0:8285").is_err());
    assert!(resolve_loopback_bind("192.168.1.50:8285").is_err());
    let addr = resolve_loopback_bind("127.0.0.1:0").unwrap();
    assert!(addr.ip().is_loopback());
    assert_ne!(addr.port(), 0);
}

#[test]
fn exit_code_restart_requested_is_75() {
    assert_eq!(EXIT_CODE_RESTART_REQUESTED, 75);
}

#[test]
fn crash_backoff_transitions_to_safe_mode_after_three_crashes_in_60s() {
    let mut tracker = CrashBackoffTracker::new();
    let t0 = Instant::now();
    assert_eq!(
        tracker.record_crash(t0),
        BackoffDecision::RestartAfter(Duration::from_secs(1))
    );
    assert_eq!(
        tracker.record_crash(t0 + Duration::from_secs(10)),
        BackoffDecision::RestartAfter(Duration::from_secs(2))
    );
    assert_eq!(
        tracker.record_crash(t0 + Duration::from_secs(20)),
        BackoffDecision::RequireSafeMode
    );
}

#[test]
fn honest_containment_profile_differentiates_linux_vs_macos_windows() {
    let linux = honest_containment_profile_for_os("linux");
    assert_eq!(linux.profile, "linux-sandbox");
    assert!(linux.full_sandbox_isolation);

    let macos = honest_containment_profile_for_os("macos");
    assert_eq!(macos.profile, "core-limited");
    assert!(!macos.full_sandbox_isolation);
    assert!(macos.badge_label.contains("Host-OS Sandbox Limited"));

    let windows = honest_containment_profile_for_os("windows");
    assert_eq!(windows.profile, "core-limited");
    assert!(!windows.full_sandbox_isolation);
}

#[tokio::test]
async fn loopback_setup_claim_verifies_identity_and_stores_credentials_in_keychain() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let base_url = format!("http://{addr}");

    let server_key = SigningKey::generate(&mut OsRng);
    let pub_bytes = server_key.verifying_key().to_bytes();
    let fp = format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes)));
    let fp_clone = fp.clone();

    let server = tokio::spawn(async move {
        for _ in 0..3 {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut buf = vec![0u8; 4096];
            let n = sock.read(&mut buf).await.unwrap();
            let req = String::from_utf8_lossy(&buf[..n]);
            let first = req.lines().next().unwrap_or("");
            let target = first.split_whitespace().nth(1).unwrap_or("");
            let body = if target.starts_with("/v1/app/identity?nonce=") {
                let nonce = target.trim_start_matches("/v1/app/identity?nonce=");
                let nonce_bytes = hex::decode(nonce).unwrap();
                let mut msg = Vec::new();
                msg.extend_from_slice(b"aura-app-identity-v1");
                msg.push(0);
                msg.extend_from_slice(&nonce_bytes);
                msg.push(0);
                msg.extend_from_slice(base_url.as_bytes());
                let sig = server_key.sign(&msg);
                serde_json::to_string(&IdentityProof {
                    protocol_version: 1,
                    api_level: 2,
                    boot_id: "boot-local-1".to_string(),
                    fingerprint: fp_clone.clone(),
                    public_key_ed25519: BASE64.encode(pub_bytes),
                    public_base_url: base_url.clone(),
                    nonce: nonce.to_string(),
                    signature: BASE64.encode(sig.to_bytes()),
                })
                .unwrap()
            } else if target == "/v1/app/setup/status" {
                serde_json::json!({
                    "unclaimed": true,
                    "server_fingerprint": fp_clone,
                    "protocol_version": 1
                })
                .to_string()
            } else {
                serde_json::json!({
                    "device_id": "dev-local-1",
                    "owner_id": "owner-1",
                    "credential": "aura_dev_local_claim_secret",
                    "capabilities": ["chat", "approvals", "config_admin"],
                    "server_fingerprint": fp_clone,
                    "protocol_version": 1
                })
                .to_string()
            };
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            sock.write_all(resp.as_bytes()).await.unwrap();
            let _ = sock.shutdown().await;
        }
    });

    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    let claimed = perform_loopback_setup_claim(addr, "local", "setup-tok-1", "Laptop", &keychain)
        .await
        .unwrap();

    assert_eq!(claimed.device_id, "dev-local-1");
    assert_eq!(claimed.server_fingerprint, fp);
    assert_eq!(
        keychain.load_bearer_token("local").unwrap().as_str(),
        "aura_dev_local_claim_secret"
    );
    assert_eq!(keychain.load_pinned_fingerprint("local").unwrap(), Some(fp));
    server.abort();
}

#[cfg(unix)]
#[tokio::test]
async fn daemon_supervisor_workspace_switch_safe_mode_and_orphan_free_teardown() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("profile");
    let ws1 = dir.path().join("workspace-one");
    let ws2 = dir.path().join("workspace-two");
    fs::create_dir_all(&ws1).unwrap();
    fs::create_dir_all(&ws2).unwrap();

    let env_log = dir.path().join("sidecar.env");
    let script = dir.path().join("fake-aura");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "printf 'ARGS=%s\\nSTORAGE=%s\\nXDG=%s\\nENABLED=%s\\nLISTEN=%s\\nBASE=%s\\nCFG=%s\\nCFG_PATH=%s\\nLEGACY_LISTEN=%s\\nLEGACY_WS=%s\\n' ",
                "\"$*\" \"$AURA_STORAGE_PATH\" \"$XDG_CONFIG_HOME\" \"$AURA_CHANNELS_APP_ENABLED\" ",
                "\"$AURA_CHANNELS_APP_LISTEN_ADDRESS\" \"$AURA_CHANNELS_APP_PUBLIC_BASE_URL\" ",
                "\"$AURA_CONFIG\" \"$AURA_CONFIG_PATH\" \"$AURA_LISTEN_ADDRESS\" \"$AURA_WORKSPACE_ROOT\" > \"{}\"\n",
                "sleep 30 &\n",
                "CHILD=$!\n",
                "trap 'kill $CHILD 2>/dev/null; exit 0' TERM INT\n",
                "wait $CHILD\n"
            ),
            env_log.display()
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = sha256_file_hex(&script);

    let supervisor = DaemonSupervisor::new(Duration::from_secs(2));

    let bad_start = supervisor
        .start(DaemonStartRequest {
            profile_id: "local".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: "f".repeat(64),
            profile_dir: profile_dir.clone(),
            workspace_root: ws1.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap_err();
    assert_eq!(bad_start.code, ErrorCode::SidecarHashMismatch);

    let started = supervisor
        .start(DaemonStartRequest {
            profile_id: "local".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws1.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();
    assert_eq!(started.state, DaemonLifecycleState::Running);
    let pid1 = started.pid.unwrap();
    let bind1 = started.bind_address.unwrap();
    assert!(!profile_dir.join("aura.yaml").exists());
    assert!(!profile_dir.join("node.yaml").exists());
    let log_deadline = Instant::now() + Duration::from_secs(3);
    let recorded1 = loop {
        if let Ok(content) = fs::read_to_string(&env_log) {
            if content.contains("LEGACY_WS=\n") {
                break content;
            }
        }
        assert!(
            Instant::now() < log_deadline,
            "timed out waiting for fake sidecar env log at {}",
            env_log.display()
        );
        tokio::time::sleep(Duration::from_millis(25)).await;
    };
    let want_storage = format!("STORAGE={}\n", profile_dir.join("data").display());
    let want_xdg = format!("XDG={}\n", profile_dir.join("config").display());
    assert!(recorded1.contains("ARGS=server\n"));
    assert!(!recorded1.contains("--config"));
    assert!(recorded1.contains(&want_storage));
    assert!(recorded1.contains(&want_xdg));
    assert!(recorded1.contains("ENABLED=true\n"));
    assert!(recorded1.contains(&format!("LISTEN={bind1}\n")));
    assert!(recorded1.contains(&format!("BASE=http://{bind1}\n")));
    assert!(recorded1.contains("CFG=\n"));
    assert!(recorded1.contains("CFG_PATH=\n"));
    assert!(recorded1.contains("LEGACY_LISTEN=\n"));
    assert!(recorded1.contains("LEGACY_WS=\n"));

    let switched = supervisor.switch_workspace_root(ws2.clone()).await.unwrap();
    let want_ws2 = ws2.to_string_lossy().into_owned();
    assert_eq!(switched.state, DaemonLifecycleState::Running);
    assert_eq!(switched.workspace_root.as_deref(), Some(want_ws2.as_str()));
    assert_eq!(switched.bind_address.as_deref(), Some(bind1.as_str()));
    assert!(!profile_dir.join("aura.yaml").exists());

    let pid2 = switched.pid.unwrap();
    assert_ne!(pid1, pid2);

    let stopped = supervisor.stop().await.unwrap();
    assert_eq!(stopped.state, DaemonLifecycleState::Stopped);

    let deadline = Instant::now() + Duration::from_secs(2);
    loop {
        let pgid_alive = unsafe { libc::kill(-(pid2 as libc::pid_t), 0) };
        if pgid_alive == -1 {
            break;
        }
        assert!(
            Instant::now() < deadline,
            "process group did not exit cleanly"
        );
        tokio::task::yield_now().await;
    }

    let now = Instant::now();
    supervisor.record_crash_at(now).unwrap();
    supervisor
        .record_crash_at(now + Duration::from_secs(5))
        .unwrap();
    let third = supervisor
        .record_crash_at(now + Duration::from_secs(10))
        .unwrap();
    assert_eq!(third, BackoffDecision::RequireSafeMode);

    let blocked = supervisor
        .start(DaemonStartRequest {
            profile_id: "local".to_string(),
            sidecar_path: script,
            expected_sha256: digest,
            profile_dir: profile_dir.clone(),
            workspace_root: ws2,
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap_err();
    assert_eq!(blocked.code, ErrorCode::DaemonSafeModeRequired);

    let recovered = supervisor.restart_safe_mode().await.unwrap();
    assert_eq!(recovered.state, DaemonLifecycleState::SafeMode);
    assert!(recovered.safe_mode);
    assert!(!profile_dir.join("aura.yaml").exists());
    tokio::time::sleep(Duration::from_millis(120)).await;
    let recorded_safe = fs::read_to_string(&env_log).unwrap();
    assert!(recorded_safe.contains("ARGS=server --safe-mode\n"));
    assert!(!recorded_safe.contains("--config"));
    supervisor.stop().await.unwrap();
}

#[cfg(unix)]
#[tokio::test]
async fn daemon_supervisor_restarts_exit_75_ten_times_same_port_fresh_ipc_without_safe_mode() {
    use std::os::unix::fs::PermissionsExt;

    assert_eq!(EXIT_CODE_RESTART_REQUESTED, 75);

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("profile");
    let ws = dir.path().join("workspace");
    fs::create_dir_all(&ws).unwrap();

    let runs_log = dir.path().join("runs.log");
    let counter_file = dir.path().join("count");
    let script = dir.path().join("fake-aura-restart75");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "COUNT=0\n",
                "if [ -f \"{counter}\" ]; then COUNT=$(cat \"{counter}\"); fi\n",
                "COUNT=$((COUNT + 1))\n",
                "printf '%s' \"$COUNT\" > \"{counter}\"\n",
                "IPC_JSON=''\n",
                "for arg in \"$@\"; do\n",
                "  case \"$arg\" in\n",
                "    --astral-ipc-fd=*)\n",
                "      FD=\"${{arg#--astral-ipc-fd=}}\"\n",
                "      IPC_JSON=$(cat \"/dev/fd/$FD\" 2>/dev/null || true)\n",
                "      ;;\n",
                "  esac\n",
                "done\n",
                "printf '%s|%s|%s\\n' \"$COUNT\" \"$AURA_CHANNELS_APP_LISTEN_ADDRESS\" \"$IPC_JSON\" >> \"{log}\"\n",
                "if [ \"$COUNT\" -le 10 ]; then\n",
                "  exit 75\n",
                "fi\n",
                "sleep 30 &\n",
                "CHILD=$!\n",
                "trap 'kill $CHILD 2>/dev/null; exit 0' TERM INT\n",
                "wait $CHILD\n"
            ),
            counter = counter_file.display(),
            log = runs_log.display(),
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = sha256_file_hex(&script);

    let astral = Arc::new(AstralController::new());
    let runtime = Arc::new(AstralRuntime::new(astral.driver()));
    let supervisor = DaemonSupervisor::with_astral(Duration::from_secs(2), runtime, None);

    let started = supervisor
        .start(DaemonStartRequest {
            profile_id: "local-r75".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();
    let initial_bind = started.bind_address.expect("resolved bind address");
    assert!(!initial_bind.ends_with(":0"));

    let deadline = Instant::now() + Duration::from_secs(15);
    let lines: Vec<String> = loop {
        if let Ok(content) = fs::read_to_string(&runs_log) {
            let collected: Vec<String> = content.lines().map(ToOwned::to_owned).collect();
            if collected.len() >= 11 {
                break collected;
            }
        }
        assert!(
            Instant::now() < deadline,
            "timed out waiting for 10 exit-75 restarts"
        );
        tokio::time::sleep(Duration::from_millis(30)).await;
    };

    let mut seen_ipc = HashSet::new();
    for line in &lines[..11] {
        let mut parts = line.splitn(3, '|');
        let _idx = parts.next().unwrap();
        let listen = parts.next().unwrap();
        let ipc_json = parts.next().unwrap();
        assert_eq!(listen, initial_bind, "restart must keep the resolved port");
        assert!(
            ipc_json.contains("ipc_addr") && ipc_json.contains("token"),
            "each restart must receive a fresh Astral IPC bootstrap payload, got: {ipc_json}"
        );
        assert!(
            seen_ipc.insert(ipc_json.to_string()),
            "each restart must receive a distinct Astral IPC bootstrap pipe/token"
        );
    }

    let st = supervisor.status().unwrap();
    assert_eq!(st.state, DaemonLifecycleState::Running);
    assert_eq!(st.crashes_in_window, 0);
    assert_eq!(st.bind_address.as_deref(), Some(initial_bind.as_str()));
    supervisor.stop().await.unwrap();

    let crash_script = dir.path().join("fake-aura-crash");
    fs::write(&crash_script, "#!/bin/sh\nexit 1\n").unwrap();
    fs::set_permissions(&crash_script, fs::Permissions::from_mode(0o755)).unwrap();
    let crash_digest = sha256_file_hex(&crash_script);

    let crash_sup = DaemonSupervisor::new(Duration::from_secs(1));
    crash_sup
        .start(DaemonStartRequest {
            profile_id: "local-crash".to_string(),
            sidecar_path: crash_script,
            expected_sha256: crash_digest,
            profile_dir,
            workspace_root: ws,
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();

    let crash_deadline = Instant::now() + Duration::from_secs(10);
    loop {
        let st = crash_sup.status().unwrap();
        if st.state == DaemonLifecycleState::SafeModeRequired {
            assert!(st.crashes_in_window >= 3);
            break;
        }
        assert!(
            Instant::now() < crash_deadline,
            "non-75 exits must still trigger safe mode, last state: {:?}",
            st.state
        );
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    crash_sup.stop().await.unwrap();
}

#[cfg(unix)]
#[tokio::test]
async fn daemon_supervisor_status_from_non_tokio_thread_relaunches_exit_75_same_port() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("profile");
    let ws = dir.path().join("workspace");
    fs::create_dir_all(&ws).unwrap();

    let runs_log = dir.path().join("runs.log");
    let counter_file = dir.path().join("count");
    let script = dir.path().join("fake-aura-sync-status-75");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "COUNT=0\n",
                "if [ -f \"{counter}\" ]; then COUNT=$(cat \"{counter}\"); fi\n",
                "COUNT=$((COUNT + 1))\n",
                "printf '%s' \"$COUNT\" > \"{counter}\"\n",
                "printf '%s|%s\\n' \"$COUNT\" \"$AURA_CHANNELS_APP_LISTEN_ADDRESS\" >> \"{log}\"\n",
                "if [ \"$COUNT\" -eq 1 ]; then\n",
                "  exit 75\n",
                "fi\n",
                "sleep 30 &\n",
                "CHILD=$!\n",
                "trap 'kill $CHILD 2>/dev/null; exit 0' TERM INT\n",
                "wait $CHILD\n"
            ),
            counter = counter_file.display(),
            log = runs_log.display(),
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = sha256_file_hex(&script);

    let supervisor = DaemonSupervisor::new(Duration::from_secs(2));
    let started = supervisor
        .start(DaemonStartRequest {
            profile_id: "local-sync-status".to_string(),
            sidecar_path: script,
            expected_sha256: digest,
            profile_dir,
            workspace_root: ws,
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();
    let initial_bind = started.bind_address.expect("resolved bind address");
    assert!(!initial_bind.ends_with(":0"));

    let sup_for_thread = supervisor.clone();
    let reaped_outside_tokio = std::thread::spawn(move || {
        let deadline = Instant::now() + Duration::from_secs(5);
        while Instant::now() < deadline {
            let st = sup_for_thread.status().unwrap();
            if st.state == DaemonLifecycleState::Stopped {
                return true;
            }
            std::thread::sleep(Duration::from_millis(5));
        }
        false
    })
    .join()
    .expect("sync status thread panicked");
    assert!(
        reaped_outside_tokio,
        "non-Tokio status() thread should observe and reap exit-75 child"
    );

    let relaunch_deadline = Instant::now() + Duration::from_secs(10);
    let lines: Vec<String> = loop {
        if let Ok(content) = fs::read_to_string(&runs_log) {
            let collected: Vec<String> = content.lines().map(ToOwned::to_owned).collect();
            if collected.len() >= 2 {
                break collected;
            }
        }
        assert!(
            Instant::now() < relaunch_deadline,
            "timed out waiting for sidecar relaunch after non-Tokio status() reaped exit 75"
        );
        tokio::time::sleep(Duration::from_millis(25)).await;
    };

    assert_eq!(lines[0], format!("1|{initial_bind}"));
    assert_eq!(lines[1], format!("2|{initial_bind}"));

    let st = supervisor.status().unwrap();
    assert_eq!(st.state, DaemonLifecycleState::Running);
    assert_eq!(st.crashes_in_window, 0);
    assert_eq!(st.bind_address.as_deref(), Some(initial_bind.as_str()));
    supervisor.stop().await.unwrap();
}
