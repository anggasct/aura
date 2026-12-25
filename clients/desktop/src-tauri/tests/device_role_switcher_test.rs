use std::fs;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use aura_desktop_lib::daemon::{
    ensure_role_allows_local_server, honest_containment_profile_for_os, DaemonSupervisor,
};
#[cfg(unix)]
use aura_desktop_lib::daemon::{
    DaemonLifecycleState, DaemonRuntimeMode, DaemonStartRequest, ExecutorTunnelStartRequest,
    NodeCredentialsFile, StandaloneMeshStartRequest,
};
use aura_desktop_lib::desktop_ops::{
    execute_panic_kill_switch_with_station, PanicKillSwitchRequest,
};
use aura_desktop_lib::error::ErrorCode;
use aura_desktop_lib::keychain::{KeychainService, MemorySecretStore};
#[cfg(unix)]
use aura_desktop_lib::mesh::HybridMeshConfig;
use aura_desktop_lib::profiles::{
    validate_workspace_allowlist, ConnectionMode, DeviceRole, DeviceRoleUpdateInput, ProfileStore,
    ProfileUpsertInput, WorkspaceAllowlistEntry,
};
use aura_desktop_lib::transport::{IdentityProof, TransportService, WsFrameSink, WsManager};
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

struct NoopSink;
impl WsFrameSink for NoopSink {
    fn on_text(&self, _connection_id: &str, _text: String) {}
    fn on_binary(&self, _connection_id: &str, _bytes: Vec<u8>) {}
    fn on_closed(&self, _connection_id: &str, _reason: String) {}
}

#[test]
fn executor_node_validates_workspace_allowlist_fail_closed_and_reports_honest_posture() {
    let dir = tempdir().unwrap();
    let repo_dir = dir.path().join("repo");
    fs::create_dir_all(&repo_dir).unwrap();
    let regular_file = dir.path().join("notes.txt");
    fs::write(&regular_file, "hello").unwrap();

    let root_path = if cfg!(windows) { "C:\\" } else { "/" };
    let root_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "root".to_string(),
        path: root_path.to_string(),
        read_only: true,
        label: "Root".to_string(),
    }])
    .unwrap_err();
    assert_eq!(root_err.code, ErrorCode::InvalidArgument);

    let traversal_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "escape".to_string(),
        path: format!("{}/../etc", repo_dir.display()),
        read_only: true,
        label: "Escape".to_string(),
    }])
    .unwrap_err();
    assert_eq!(traversal_err.code, ErrorCode::InvalidArgument);

    let file_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "file".to_string(),
        path: regular_file.to_string_lossy().into_owned(),
        read_only: true,
        label: "File".to_string(),
    }])
    .unwrap_err();
    assert_eq!(file_err.code, ErrorCode::InvalidArgument);

    let dup_err = validate_workspace_allowlist(&[
        WorkspaceAllowlistEntry {
            alias: "work".to_string(),
            path: repo_dir.to_string_lossy().into_owned(),
            read_only: false,
            label: "Work A".to_string(),
        },
        WorkspaceAllowlistEntry {
            alias: "work".to_string(),
            path: repo_dir.to_string_lossy().into_owned(),
            read_only: true,
            label: "Work B".to_string(),
        },
    ])
    .unwrap_err();
    assert_eq!(dup_err.code, ErrorCode::InvalidArgument);

    let dup_path_err = validate_workspace_allowlist(&[
        WorkspaceAllowlistEntry {
            alias: "work_ro".to_string(),
            path: repo_dir.to_string_lossy().into_owned(),
            read_only: true,
            label: "Work RO".to_string(),
        },
        WorkspaceAllowlistEntry {
            alias: "work_rw".to_string(),
            path: repo_dir.to_string_lossy().into_owned(),
            read_only: false,
            label: "Work RW".to_string(),
        },
    ])
    .unwrap_err();
    assert_eq!(dup_path_err.code, ErrorCode::InvalidArgument);

    let tilde_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "tilde".to_string(),
        path: "~/projects".to_string(),
        read_only: true,
        label: "Tilde".to_string(),
    }])
    .unwrap_err();
    assert_eq!(tilde_err.code, ErrorCode::InvalidArgument);

    let null_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "null".to_string(),
        path: format!("{}\0bad", repo_dir.display()),
        read_only: true,
        label: "Null".to_string(),
    }])
    .unwrap_err();
    assert_eq!(null_err.code, ErrorCode::InvalidArgument);

    let ssh_dir = dir.path().join(".ssh");
    fs::create_dir_all(&ssh_dir).unwrap();
    let ssh_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "ssh".to_string(),
        path: ssh_dir.to_string_lossy().into_owned(),
        read_only: true,
        label: "SSH".to_string(),
    }])
    .unwrap_err();
    assert_eq!(ssh_err.code, ErrorCode::InvalidArgument);

    let aura_cfg_dir = dir.path().join(".config").join("aura");
    fs::create_dir_all(&aura_cfg_dir).unwrap();
    let aura_cfg_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
        alias: "auracfg".to_string(),
        path: aura_cfg_dir.to_string_lossy().into_owned(),
        read_only: true,
        label: "Aura Cfg".to_string(),
    }])
    .unwrap_err();
    assert_eq!(aura_cfg_err.code, ErrorCode::InvalidArgument);

    if let Ok(home) = std::env::var("HOME").or_else(|_| std::env::var("USERPROFILE")) {
        if std::path::Path::new(&home).is_dir() {
            let home_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
                alias: "home".to_string(),
                path: home,
                read_only: true,
                label: "Home".to_string(),
            }])
            .unwrap_err();
            assert_eq!(home_err.code, ErrorCode::InvalidArgument);
        }
    }

    #[cfg(unix)]
    {
        if std::path::Path::new("/etc").is_dir() {
            let etc_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
                alias: "etc".to_string(),
                path: "/etc".to_string(),
                read_only: true,
                label: "Etc".to_string(),
            }])
            .unwrap_err();
            assert_eq!(etc_err.code, ErrorCode::InvalidArgument);
        }

        let link_path = dir.path().join("repo-link");
        std::os::unix::fs::symlink(&repo_dir, &link_path).unwrap();
        let sym_err = validate_workspace_allowlist(&[WorkspaceAllowlistEntry {
            alias: "symlink".to_string(),
            path: link_path.to_string_lossy().into_owned(),
            read_only: true,
            label: "Symlink".to_string(),
        }])
        .unwrap_err();
        assert_eq!(sym_err.code, ErrorCode::InvalidArgument);
    }

    let store = ProfileStore::open(dir.path()).unwrap();
    store
        .upsert(ProfileUpsertInput {
            id: "exec1".to_string(),
            name: "Laptop Executor".to_string(),
            mode: ConnectionMode::Remote,
            base_url: "https://aura.kirana.dev".to_string(),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_exec_1".to_string()),
            pinned_fingerprint: None,
        })
        .unwrap();

    let empty_ws_err = store
        .update_device_role_config(DeviceRoleUpdateInput {
            profile_id: "exec1".to_string(),
            device_role: DeviceRole::ExecutorNode,
            remote_exec_enabled: Some(true),
            workspaces: vec![],
            primary_station_url: Some("https://aura.kirana.dev".to_string()),
        })
        .unwrap_err();
    assert_eq!(empty_ws_err.code, ErrorCode::InvalidArgument);

    let snap = store
        .update_device_role_config(DeviceRoleUpdateInput {
            profile_id: "exec1".to_string(),
            device_role: DeviceRole::ExecutorNode,
            remote_exec_enabled: None,
            workspaces: vec![WorkspaceAllowlistEntry {
                alias: "aura".to_string(),
                path: repo_dir.to_string_lossy().into_owned(),
                read_only: false,
                label: "Aura Repo".to_string(),
            }],
            primary_station_url: Some("https://aura.kirana.dev".to_string()),
        })
        .unwrap();
    assert_eq!(snap.device_role, DeviceRole::ExecutorNode);
    assert!(snap.remote_exec_enabled);
    assert_eq!(snap.workspaces.len(), 1);
    assert_eq!(snap.workspaces[0].alias, "aura");

    assert_eq!(
        ensure_role_allows_local_server(DeviceRole::ExecutorNode)
            .unwrap_err()
            .code,
        ErrorCode::InvalidArgument
    );

    assert_eq!(
        honest_containment_profile_for_os("linux").sandbox_posture,
        "linux_landlock"
    );
    assert_eq!(
        honest_containment_profile_for_os("macos").sandbox_posture,
        "host_os_core"
    );
    assert_eq!(
        honest_containment_profile_for_os("windows").sandbox_posture,
        "host_os_core"
    );
}

#[test]
fn standalone_mesh_defaults_remote_exec_disabled_and_enforces_standby() {
    let dir = tempdir().unwrap();
    let store = ProfileStore::open(dir.path()).unwrap();
    store
        .upsert(ProfileUpsertInput {
            id: "standby1".to_string(),
            name: "Workstation".to_string(),
            mode: ConnectionMode::Hybrid,
            base_url: "http://127.0.0.1:8285".to_string(),
            workspace_path: None,
            mesh_remote_url: Some("https://aura.kirana.dev".to_string()),
            device_id: Some("dev_standby_1".to_string()),
            pinned_fingerprint: None,
        })
        .unwrap();

    let snap = store
        .update_device_role_config(DeviceRoleUpdateInput {
            profile_id: "standby1".to_string(),
            device_role: DeviceRole::StandaloneMesh,
            remote_exec_enabled: None,
            workspaces: vec![],
            primary_station_url: Some("https://aura.kirana.dev".to_string()),
        })
        .unwrap();

    assert_eq!(snap.device_role, DeviceRole::StandaloneMesh);
    assert!(!snap.remote_exec_enabled);
    assert!(snap.mesh_standby_enforced);
    ensure_role_allows_local_server(DeviceRole::StandaloneMesh).unwrap();
}

#[cfg(unix)]
#[tokio::test]
async fn executor_node_spawns_outbound_tunnel_with_zero_local_server_sidecar() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("exec-profile");
    let ws_dir = dir.path().join("project");
    fs::create_dir_all(&ws_dir).unwrap();
    let args_log = dir.path().join("args.log");

    let script = dir.path().join("fake-aura-exec");
    let env_log = dir.path().join("exec_env.log");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "echo \"$@\" > \"{}\"\n",
                "printf 'NODE_CFG=%s\\nNODE_CREDS=%s\\n' \"$AURA_NODE_CONFIG_PATH\" \"$AURA_NODE_CREDENTIALS_PATH\" > \"{}\"\n",
                "sleep 30\n"
            ),
            args_log.display(),
            env_log.display()
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = hex::encode(Sha256::digest(fs::read(&script).unwrap()));

    let supervisor = DaemonSupervisor::new(Duration::from_secs(2));
    supervisor
        .start(DaemonStartRequest {
            profile_id: "prior_local".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: dir.path().join("prior-local"),
            workspace_root: ws_dir.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: None,
        })
        .await
        .unwrap();

    let exec_creds = NodeCredentialsFile {
        server_url: "https://aura.kirana.dev".to_string(),
        server_pubkey_b64: BASE64.encode([3u8; 32]),
        fingerprint: format!("sha256:{}", "a".repeat(64)),
        device_id: "dev_exec_1".to_string(),
        bearer_token: "aura_dev_exec_token".to_string(),
        device_pubkey_b64: BASE64.encode([4u8; 32]),
        device_privkey_b64: BASE64.encode([5u8; 64]),
        role: "executor".to_string(),
    };
    let status = supervisor
        .start_executor_tunnel(ExecutorTunnelStartRequest {
            profile_id: "exec1".to_string(),
            sidecar_path: script,
            expected_sha256: digest,
            profile_dir: profile_dir.clone(),
            primary_station_url: "https://aura.kirana.dev".to_string(),
            workspaces: vec![WorkspaceAllowlistEntry {
                alias: "proj".to_string(),
                path: ws_dir.to_string_lossy().into_owned(),
                read_only: false,
                label: "Project".to_string(),
            }],
            node_credentials: exec_creds,
        })
        .await
        .unwrap();

    assert_eq!(status.state, DaemonLifecycleState::Running);
    assert_eq!(status.runtime_mode, DaemonRuntimeMode::ExecutorTunnel);
    assert_eq!(status.device_role, DeviceRole::ExecutorNode);
    assert!(!status.local_server_running);
    assert!(status.remote_exec_enabled);
    assert!(status.bind_address.is_none());

    assert!(!profile_dir.join("aura.yaml").exists());
    assert!(!profile_dir.join("node.yaml").exists());
    let node_json_raw = fs::read_to_string(profile_dir.join("node.json")).unwrap();
    let node_json: serde_json::Value = serde_json::from_str(&node_json_raw).unwrap();
    let want_ws = ws_dir
        .canonicalize()
        .unwrap()
        .to_string_lossy()
        .into_owned();
    let ws_entry = &node_json["workspaces"][0];
    assert_eq!(node_json["role"].as_str(), Some("executor"));
    assert_eq!(node_json["remote_exec_enabled"].as_bool(), Some(true));
    assert_eq!(
        node_json["capabilities"],
        serde_json::json!([
            "remote.workspace_read",
            "remote.workspace_write",
            "remote.exec"
        ])
    );
    assert_eq!(ws_entry["alias"].as_str(), Some("proj"));
    assert_eq!(ws_entry["root_path"].as_str(), Some(want_ws.as_str()));
    assert!(node_json.get("version").is_none());
    assert!(node_json.get("primary_station_url").is_none());
    assert!(node_json.get("sandbox_posture").is_none());
    assert!(ws_entry.get("path").is_none());

    let creds_file_path = profile_dir.join("node-credentials.json");
    let creds_mode = fs::metadata(&creds_file_path).unwrap().permissions().mode() & 0o777;
    assert_eq!(creds_mode, 0o600);
    let creds_json: serde_json::Value =
        serde_json::from_str(&fs::read_to_string(&creds_file_path).unwrap()).unwrap();
    assert_eq!(
        creds_json["server_url"].as_str(),
        Some("https://aura.kirana.dev")
    );
    assert_eq!(creds_json["device_id"].as_str(), Some("dev_exec_1"));
    assert_eq!(
        creds_json["bearer_token"].as_str(),
        Some("aura_dev_exec_token")
    );

    let safe_err = supervisor.restart_safe_mode().await.unwrap_err();
    assert_eq!(safe_err.code, ErrorCode::InvalidArgument);

    let switch_err = supervisor
        .switch_workspace_root(ws_dir.clone())
        .await
        .unwrap_err();
    assert_eq!(switch_err.code, ErrorCode::InvalidArgument);

    tokio::time::sleep(Duration::from_millis(120)).await;
    let recorded_args = fs::read_to_string(&args_log).unwrap();
    assert!(recorded_args.starts_with("node run --role executor --config "));
    assert!(recorded_args.contains("node.json"));
    assert!(recorded_args.contains("--credentials"));
    assert!(recorded_args.contains("node-credentials.json"));
    assert!(!recorded_args.contains("node.yaml"));
    assert!(!recorded_args.contains("server"));
    let recorded_env = fs::read_to_string(&env_log).unwrap();
    assert!(recorded_env.contains(&format!("NODE_CREDS={}\n", creds_file_path.display())));

    supervisor.stop().await.unwrap();
}

#[cfg(unix)]
#[tokio::test]
async fn standalone_mesh_enforces_standby_role_and_respects_remote_exec_opt_in() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("standalone-profile");
    let ws_dir = dir.path().join("work");
    fs::create_dir_all(&ws_dir).unwrap();

    let env_log = dir.path().join("node_env.log");
    let script = dir.path().join("fake-aura-server");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "printf 'ARGS=%s\\nNODE_CFG=%s\\nNODE_CREDS=%s\\nMESH_ENABLED=%s\\nMESH_ROLE=%s\\nMESH_NODE=%s\\nMESH_RELAY=%s\\nSTORAGE=%s\\nAPP_ENABLED=%s\\n' ",
                "\"$*\" \"$AURA_NODE_CONFIG_PATH\" \"$AURA_NODE_CREDENTIALS_PATH\" \"$AURA_MESH_ENABLED\" \"$AURA_MESH_ROLE\" ",
                "\"$AURA_MESH_NODE_NAME\" \"$AURA_MESH_RELAY_URL\" \"$AURA_STORAGE_PATH\" \"$AURA_CHANNELS_APP_ENABLED\" > \"{}\"\n",
                "sleep 30\n"
            ),
            env_log.display()
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = hex::encode(Sha256::digest(fs::read(&script).unwrap()));

    let supervisor = DaemonSupervisor::new(Duration::from_secs(2));

    let mut bad_mesh =
        HybridMeshConfig::new_standby("https://aura.kirana.dev", "ws-1", "grp-1", false).unwrap();
    bad_mesh.role = "primary".to_string();
    let rejected = supervisor
        .start_standalone_mesh(StandaloneMeshStartRequest {
            profile_id: "standby1".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws_dir.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: bad_mesh,
            remote_exec_enabled: false,
            workspaces: vec![],
            node_credentials: None,
        })
        .await
        .unwrap_err();
    assert_eq!(rejected.code, ErrorCode::MeshFencingViolation);

    let good_mesh =
        HybridMeshConfig::new_standby("https://aura.kirana.dev", "ws-1", "grp-1", false).unwrap();
    let status = supervisor
        .start_standalone_mesh(StandaloneMeshStartRequest {
            profile_id: "standby1".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws_dir.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: good_mesh,
            remote_exec_enabled: false,
            workspaces: vec![],
            node_credentials: None,
        })
        .await
        .unwrap();

    assert_eq!(status.runtime_mode, DaemonRuntimeMode::LocalServer);
    assert_eq!(status.device_role, DeviceRole::StandaloneMesh);
    assert!(status.local_server_running);
    assert!(!status.remote_exec_enabled);

    assert!(!profile_dir.join("aura.yaml").exists());
    assert!(!profile_dir.join("node.yaml").exists());
    assert!(!profile_dir.join("node.json").exists());
    tokio::time::sleep(Duration::from_millis(120)).await;
    let env_off = fs::read_to_string(&env_log).unwrap();
    let want_storage = format!("STORAGE={}\n", profile_dir.join("data").display());
    assert!(env_off.contains("ARGS=server\n"));
    assert!(!env_off.contains("--config"));
    assert!(env_off.contains("NODE_CFG=\n"));
    assert!(env_off.contains("MESH_ENABLED=true\n"));
    assert!(env_off.contains("MESH_ROLE=standby\n"));
    assert!(env_off.contains("MESH_NODE=ws-1\n"));
    assert!(env_off.contains("MESH_RELAY=https://aura.kirana.dev\n"));
    assert!(env_off.contains(&want_storage));
    assert!(env_off.contains("APP_ENABLED=true\n"));

    let opt_in_mesh =
        HybridMeshConfig::new_standby("https://aura.kirana.dev", "ws-1", "grp-1", false).unwrap();
    let standalone_creds = NodeCredentialsFile {
        server_url: "https://aura.kirana.dev".to_string(),
        server_pubkey_b64: BASE64.encode([6u8; 32]),
        fingerprint: format!("sha256:{}", "d".repeat(64)),
        device_id: "dev_standby_1".to_string(),
        bearer_token: "aura_dev_standby_token".to_string(),
        device_pubkey_b64: BASE64.encode([7u8; 32]),
        device_privkey_b64: BASE64.encode([8u8; 64]),
        role: "standalone".to_string(),
    };
    let opt_in = supervisor
        .start_standalone_mesh(StandaloneMeshStartRequest {
            profile_id: "standby1".to_string(),
            sidecar_path: script,
            expected_sha256: digest,
            profile_dir: profile_dir.clone(),
            workspace_root: ws_dir.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: opt_in_mesh,
            remote_exec_enabled: true,
            workspaces: vec![WorkspaceAllowlistEntry {
                alias: "work".to_string(),
                path: ws_dir.to_string_lossy().into_owned(),
                read_only: false,
                label: "Work".to_string(),
            }],
            node_credentials: Some(standalone_creds),
        })
        .await
        .unwrap();
    assert!(opt_in.remote_exec_enabled);
    assert!(!profile_dir.join("aura.yaml").exists());
    assert!(!profile_dir.join("node.yaml").exists());
    tokio::time::sleep(Duration::from_millis(120)).await;
    let env_on = fs::read_to_string(&env_log).unwrap();
    let want_node_cfg = format!("NODE_CFG={}\n", profile_dir.join("node.json").display());
    let want_node_creds = format!(
        "NODE_CREDS={}\n",
        profile_dir.join("node-credentials.json").display()
    );
    assert!(env_on.contains(&want_node_cfg));
    assert!(env_on.contains(&want_node_creds));
    let creds_mode = fs::metadata(profile_dir.join("node-credentials.json"))
        .unwrap()
        .permissions()
        .mode()
        & 0o777;
    assert_eq!(creds_mode, 0o600);
    let node_json_raw = fs::read_to_string(profile_dir.join("node.json")).unwrap();
    let node_json: serde_json::Value = serde_json::from_str(&node_json_raw).unwrap();
    let want_ws = ws_dir
        .canonicalize()
        .unwrap()
        .to_string_lossy()
        .into_owned();
    let ws_entry = &node_json["workspaces"][0];
    assert_eq!(node_json["role"].as_str(), Some("standalone"));
    assert_eq!(node_json["remote_exec_enabled"].as_bool(), Some(true));
    assert_eq!(
        node_json["capabilities"],
        serde_json::json!([
            "remote.workspace_read",
            "remote.workspace_write",
            "remote.exec"
        ])
    );
    assert_eq!(ws_entry["alias"].as_str(), Some("work"));
    assert_eq!(ws_entry["root_path"].as_str(), Some(want_ws.as_str()));
    assert!(node_json.get("version").is_none());
    assert!(node_json.get("primary_station_url").is_none());
    assert!(node_json.get("sandbox_posture").is_none());
    let node_mode = fs::metadata(profile_dir.join("node.json"))
        .unwrap()
        .permissions()
        .mode()
        & 0o777;
    assert_eq!(node_mode, 0o600);

    let safe_restarted = supervisor.restart_safe_mode().await.unwrap();
    assert_eq!(safe_restarted.device_role, DeviceRole::StandaloneMesh);
    assert!(safe_restarted.remote_exec_enabled);
    assert!(!profile_dir.join("aura.yaml").exists());
    assert!(!profile_dir.join("node.yaml").exists());
    tokio::time::sleep(Duration::from_millis(120)).await;
    let env_safe = fs::read_to_string(&env_log).unwrap();
    assert!(env_safe.contains("ARGS=server --safe-mode\n"));
    assert!(!env_safe.contains("--config"));
    let safe_node_raw = fs::read_to_string(profile_dir.join("node.json")).unwrap();
    let safe_node: serde_json::Value = serde_json::from_str(&safe_node_raw).unwrap();
    assert_eq!(safe_node["role"].as_str(), Some("standalone"));
    assert_eq!(safe_node["remote_exec_enabled"].as_bool(), Some(true));
    assert_eq!(safe_node["workspaces"][0]["alias"].as_str(), Some("work"));

    supervisor.stop().await.unwrap();
}

#[tokio::test]
async fn tray_panic_kill_switch_aborts_local_and_dispatches_primary_station_panic() {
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

    let received_ws = Arc::new(Mutex::new(Vec::<String>::new()));
    let received_ws_clone = received_ws.clone();
    let received_panic_path = Arc::new(Mutex::new(Option::<String>::None));
    let received_panic_clone = received_panic_path.clone();
    let ws_notify = Arc::new(Notify::new());
    let ws_notify_clone = ws_notify.clone();

    let server = tokio::spawn(async move {
        loop {
            let Ok((mut sock, _)) = listener.accept().await else {
                break;
            };
            let mut peek_buf = vec![0u8; 4096];
            let Ok(n) = sock.peek(&mut peek_buf).await else {
                continue;
            };
            let head = String::from_utf8_lossy(&peek_buf[..n]).to_string();
            let first = head.lines().next().unwrap_or("");
            let parts: Vec<&str> = first.split_whitespace().collect();
            let method = parts.first().copied().unwrap_or("");
            let target = parts.get(1).copied().unwrap_or("");

            if target == "/v1/app/realtime" {
                let ws_frames = received_ws_clone.clone();
                let notify = ws_notify_clone.clone();
                tokio::spawn(async move {
                    if let Ok(mut stream) = accept_async(sock).await {
                        while let Some(Ok(Message::Text(txt))) = stream.next().await {
                            ws_frames.lock().unwrap().push(txt.to_string());
                            notify.notify_waiters();
                        }
                    }
                });
                continue;
            }

            let mut buf = vec![0u8; 4096];
            let Ok(rn) = sock.read(&mut buf).await else {
                continue;
            };
            let req_text = String::from_utf8_lossy(&buf[..rn]).to_string();
            let body = if method == "GET" && target.starts_with("/v1/app/identity?nonce=") {
                let nonce = target.trim_start_matches("/v1/app/identity?nonce=");
                let nonce_bytes = hex::decode(nonce).unwrap();
                let mut msg = Vec::new();
                msg.extend_from_slice(b"aura-app-identity-v1");
                msg.push(0);
                msg.extend_from_slice(&nonce_bytes);
                msg.push(0);
                msg.extend_from_slice(base_url_clone.as_bytes());
                let sig = server_key.sign(&msg);
                serde_json::to_string(&IdentityProof {
                    protocol_version: 1,
                    api_level: 2,
                    boot_id: String::new(),
                    fingerprint: format!("sha256:{}", hex::encode(Sha256::digest(pub_bytes))),
                    public_key_ed25519: BASE64.encode(pub_bytes),
                    public_base_url: base_url_clone.clone(),
                    nonce: nonce.to_string(),
                    signature: BASE64.encode(sig.to_bytes()),
                })
                .unwrap()
            } else if method == "POST" && target == "/v1/app/node/dev_exec_99/panic" {
                let has_auth = req_text
                    .lines()
                    .any(|l| l.eq_ignore_ascii_case("authorization: bearer aura_dev_station_tok"));
                assert!(has_auth);
                *received_panic_clone.lock().unwrap() = Some(target.to_string());
                serde_json::json!({
                    "device_id": "dev_exec_99",
                    "panic_halted": true
                })
                .to_string()
            } else {
                r#"{"ok":true}"#.to_string()
            };

            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            let _ = sock.write_all(resp.as_bytes()).await;
            let _ = sock.shutdown().await;
        }
    });

    keychain
        .store_bearer_token("execprof", "aura_dev_station_tok")
        .unwrap();
    keychain.store_pinned_fingerprint("execprof", &fp).unwrap();

    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "execprof".to_string(),
            name: "Executor Node".to_string(),
            mode: ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_exec_99".to_string()),
            pinned_fingerprint: Some(fp),
        })
        .unwrap();

    ws.connect(
        "p_exec",
        &profile,
        &transport,
        "/v1/app/realtime",
        Arc::new(NoopSink),
    )
    .await
    .unwrap();

    let report = execute_panic_kill_switch_with_station(
        PanicKillSwitchRequest {
            stop_local_daemon: true,
            active_session_ids: vec!["sess-remote-1".to_string()],
            reason: Some("tray_panic_kill_switch".to_string()),
        },
        &ws,
        &daemon,
        Some(&profile),
        Some(&transport),
    )
    .await
    .unwrap();

    assert_eq!(report.abort_event, "desktop.control.abort");
    assert_eq!(report.notified_ws_connections, 1);
    assert!(report.local_daemon_stopped);
    assert!(report.remote_panic_dispatched);
    assert_eq!(
        report.remote_panic_device_id.as_deref(),
        Some("dev_exec_99")
    );
    assert_eq!(
        received_panic_path.lock().unwrap().as_deref(),
        Some("/v1/app/node/dev_exec_99/panic")
    );

    tokio::time::timeout(Duration::from_secs(3), async {
        loop {
            if received_ws.lock().unwrap().len() >= 3 {
                break;
            }
            ws_notify.notified().await;
        }
    })
    .await
    .unwrap();

    ws.close("p_exec").await.unwrap();
    server.abort();
}

#[tokio::test]
async fn dispatch_node_panic_rejects_malicious_or_oversized_device_ids() {
    let mem = Arc::new(MemorySecretStore::new());
    let keychain = KeychainService::new(mem);
    let transport = TransportService::new(keychain).unwrap();
    let dir = tempdir().unwrap();
    let profiles = ProfileStore::open(dir.path()).unwrap();
    let profile = profiles
        .upsert(ProfileUpsertInput {
            id: "paniccheck".to_string(),
            name: "Check".to_string(),
            mode: ConnectionMode::Remote,
            base_url: "https://aura.kirana.dev".to_string(),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_ok".to_string()),
            pinned_fingerprint: None,
        })
        .unwrap();

    let oversized = "a".repeat(65);
    for bad_id in [
        "",
        "../x",
        "id/panic",
        "id?a=1",
        "id#frag",
        oversized.as_str(),
    ] {
        let err = transport
            .dispatch_node_panic(&profile, bad_id, "test")
            .await
            .unwrap_err();
        assert_eq!(err.code, ErrorCode::InvalidArgument);
    }
}
