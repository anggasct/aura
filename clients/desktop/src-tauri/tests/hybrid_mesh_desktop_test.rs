#[cfg(unix)]
use std::fs;
#[cfg(unix)]
use std::time::Duration;

#[cfg(unix)]
use aura_desktop_lib::daemon::{DaemonStartRequest, DaemonSupervisor};
use aura_desktop_lib::error::ErrorCode;
use aura_desktop_lib::mesh::{FencingInvariant, HybridMeshConfig, MESH_ENVELOPE_VERSION};
#[cfg(unix)]
use sha2::{Digest, Sha256};
#[cfg(unix)]
use tempfile::tempdir;

#[test]
fn hybrid_mesh_standby_enforces_single_leader_fencing_invariant() {
    let cfg = HybridMeshConfig::new_standby(
        "https://aura.kirana.dev",
        "laptop-standby",
        "mesh-home-1",
        false,
    )
    .unwrap();
    assert!(cfg.enabled);
    assert_eq!(cfg.role, "standby");
    assert_eq!(cfg.envelope_version, MESH_ENVELOPE_VERSION);

    let mut fencing = cfg.fencing_invariant(42).unwrap();
    assert!(!fencing.can_acquire_leader_lease);
    assert!(!fencing.can_fire_cron);
    assert!(!fencing.can_fire_proactive);
    assert!(!fencing.can_fire_external_effects);
    fencing.validate_standby().unwrap();

    fencing.advance_epoch(43).unwrap();
    let regress = fencing.advance_epoch(41).unwrap_err();
    assert_eq!(regress.code, ErrorCode::MeshFencingViolation);

    let status = cfg.status_summary(43, 0).unwrap();
    assert!(!status.is_leader);
    assert_eq!(
        status.header_label,
        "Local Standby · Synced with aura.kirana.dev"
    );

    let envs = cfg.env_vars().unwrap();
    assert_eq!(
        envs,
        [
            ("AURA_MESH_ENABLED", "true".to_string()),
            ("AURA_MESH_NODE_NAME", "laptop-standby".to_string()),
            ("AURA_MESH_ROLE", "standby".to_string()),
            ("AURA_MESH_RELAY_URL", "https://aura.kirana.dev".to_string()),
        ]
    );
}

#[test]
fn hybrid_mesh_rejects_primary_role_and_active_active_effects() {
    let mut bad_role = HybridMeshConfig::new_standby(
        "https://aura.kirana.dev",
        "laptop-standby",
        "mesh-home-1",
        false,
    )
    .unwrap();
    bad_role.role = "primary".to_string();
    assert_eq!(
        bad_role.validate_standby().unwrap_err().code,
        ErrorCode::MeshFencingViolation
    );

    let bad_fencing = FencingInvariant {
        role: "standby".to_string(),
        can_acquire_leader_lease: true,
        can_fire_cron: false,
        can_fire_proactive: false,
        can_fire_external_effects: false,
        fencing_epoch: 1,
    };
    assert_eq!(
        bad_fencing.validate_standby().unwrap_err().code,
        ErrorCode::MeshFencingViolation
    );

    let bad_cron = FencingInvariant {
        role: "standby".to_string(),
        can_acquire_leader_lease: false,
        can_fire_cron: true,
        can_fire_proactive: false,
        can_fire_external_effects: false,
        fencing_epoch: 1,
    };
    assert_eq!(
        bad_cron.validate_standby().unwrap_err().code,
        ErrorCode::MeshFencingViolation
    );

    let non_https = HybridMeshConfig::new_standby("http://aura.kirana.dev", "laptop", "grp", false)
        .unwrap_err();
    assert_eq!(non_https.code, ErrorCode::InvalidArgument);
}

#[cfg(unix)]
#[tokio::test]
async fn daemon_supervisor_writes_standby_mesh_config_and_blocks_primary_violation() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempdir().unwrap();
    let profile_dir = dir.path().join("hybrid-profile");
    let ws = dir.path().join("repo");
    fs::create_dir_all(&ws).unwrap();

    let env_log = dir.path().join("hybrid_env.log");
    let script = dir.path().join("fake-aura");
    fs::write(
        &script,
        format!(
            concat!(
                "#!/bin/sh\n",
                "printf 'ARGS=%s\\nMESH_ENABLED=%s\\nMESH_NODE=%s\\nMESH_ROLE=%s\\nMESH_RELAY=%s\\nSTORAGE=%s\\n' ",
                "\"$*\" \"$AURA_MESH_ENABLED\" \"$AURA_MESH_NODE_NAME\" \"$AURA_MESH_ROLE\" ",
                "\"$AURA_MESH_RELAY_URL\" \"$AURA_STORAGE_PATH\" > \"{}\"\n",
                "sleep 30\n"
            ),
            env_log.display()
        ),
    )
    .unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    let digest = hex::encode(Sha256::digest(fs::read(&script).unwrap()));

    let supervisor = DaemonSupervisor::new(Duration::from_secs(2));

    let mut invalid_mesh =
        HybridMeshConfig::new_standby("https://aura.kirana.dev", "laptop-1", "grp-1", false)
            .unwrap();
    invalid_mesh.role = "primary".to_string();

    let err = supervisor
        .start(DaemonStartRequest {
            profile_id: "hybrid".to_string(),
            sidecar_path: script.clone(),
            expected_sha256: digest.clone(),
            profile_dir: profile_dir.clone(),
            workspace_root: ws.clone(),
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: Some(invalid_mesh),
        })
        .await
        .unwrap_err();
    assert_eq!(err.code, ErrorCode::MeshFencingViolation);

    let valid_mesh =
        HybridMeshConfig::new_standby("https://aura.kirana.dev", "laptop-1", "grp-1", false)
            .unwrap();
    supervisor
        .start(DaemonStartRequest {
            profile_id: "hybrid".to_string(),
            sidecar_path: script,
            expected_sha256: digest,
            profile_dir: profile_dir.clone(),
            workspace_root: ws,
            bind_address: "127.0.0.1:0".to_string(),
            safe_mode: false,
            hybrid_mesh: Some(valid_mesh),
        })
        .await
        .unwrap();

    assert!(!profile_dir.join("aura.yaml").exists());
    tokio::time::sleep(Duration::from_millis(120)).await;
    let recorded = fs::read_to_string(&env_log).unwrap();
    let want_storage = format!("STORAGE={}\n", profile_dir.join("data").display());
    assert!(recorded.contains("ARGS=server\n"));
    assert!(!recorded.contains("--config"));
    assert!(recorded.contains("MESH_ENABLED=true\n"));
    assert!(recorded.contains("MESH_NODE=laptop-1\n"));
    assert!(recorded.contains("MESH_ROLE=standby\n"));
    assert!(recorded.contains("MESH_RELAY=https://aura.kirana.dev\n"));
    assert!(recorded.contains(&want_storage));
    supervisor.stop().await.unwrap();
}
